package upshiftvaultv2

import (
	"math/big"
	"testing"
	"time"

	"github.com/goccy/go-json"
	"github.com/holiman/uint256"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/testutil"
)

const (
	usdc      = "0xa0b86991c6218b36c1d19d4a2e9eb0ce3606eb48"
	sdusdcLP  = "0x5735e52fd969b94def1c68fbae2bd83f9df6059a"
	sentUSD   = "0xe8aa1a9ec6b9bc455d8f33e4bdc685dedff82407"
	farFuture = int64(1) << 40
)

// sdExtra is ethereum sentDUSDC at block 26743551, which also takes sentUSD at 0.940494 per USDC.
func sdExtra(expiry int64) Extra {
	return Extra{
		Supply: u("40248500100343"), Valuation: u("40720714690372"), TotalAssets: u("40720714690372"),
		MaxDeposit: u("200000000000000"), DepositCap: u("200000000000000"), RefDecimals: 6,
		Assets: []Asset{{Rate: u("940494"), Balance: u("0"), Expiry: expiry, Decimals: 6, OracleDecimals: 6}},
		Redeem: &Redeem{FeeBps: u("20"), MaxAmount: u("200000000000000"), Idle: u("36631268985")},
	}
}

func newAssetSim(t *testing.T, e Extra, staleCheck bool) *PoolSimulator {
	t.Helper()
	extraBytes, err := json.Marshal(e)
	require.NoError(t, err)
	var reserves []string
	for _, r := range e.Reserves() {
		reserves = append(reserves, r.String())
	}
	sim, err := NewPoolSimulator(pool.FactoryParams{Opts: pool.FactoryOpts{StaleCheck: staleCheck}, EntityPool: entity.Pool{
		Address: sentDUSDCVault, Exchange: DexType, Type: DexType, Reserves: reserves, Extra: string(extraBytes),
		Tokens: []*entity.PoolToken{{Address: usdc}, {Address: sdusdcLP}, {Address: sentUSD}},
	}})
	require.NoError(t, err)
	return sim
}

func swap(sim *PoolSimulator, in, out string, amount int64) (*pool.CalcAmountOutResult, error) {
	return sim.CalcAmountOut(pool.CalcAmountOutParams{
		TokenAmountIn: pool.TokenAmount{Token: in, Amount: big.NewInt(amount)}, TokenOut: out})
}

// Expected values are vault.previewDeposit(sentUSD, amount) at the same block.
func TestAsset_MatchesPreviewDeposit(t *testing.T) {
	t.Parallel()
	sim := newAssetSim(t, sdExtra(farFuture), true)
	testutil.TestCalcAmountOut(t, sim, map[int]map[int]map[string]string{
		2: {1: {
			"1": "", "1000000": "1050940", "123456789": "129745784",
			"999999999999": "1050940865161", "150000000000000": "", // over depositCap
		}},
	})
	assert.ElementsMatch(t, []string{usdc, sentUSD}, sim.CanSwapTo(sdusdcLP))
	assert.Equal(t, []string{sdusdcLP}, sim.CanSwapFrom(sentUSD))
	// redemption pays the reference asset only
	assert.Equal(t, []string{usdc}, sim.CanSwapFrom(sdusdcLP))
	_, err := swap(sim, sdusdcLP, sentUSD, 1000000)
	assert.ErrorIs(t, err, ErrInvalidSwapPath)
}

// R=18: the reference-decimal asset branch prices by the answer a second time.
func TestAsset_ToReference18(t *testing.T) {
	t.Parallel()
	a := Asset{Rate: u("99973100"), Decimals: 6, OracleDecimals: 8}
	var res uint256.Int
	require.NoError(t, a.toReference(&res, u("1000000"), 18))
	assert.Equal(t, "1000269072300000000", res.String())
}

func TestAsset_StaleOracle(t *testing.T) {
	t.Parallel()
	past := time.Now().Unix() - 1
	_, err := swap(newAssetSim(t, sdExtra(past), true), sentUSD, sdusdcLP, 1000000)
	assert.ErrorIs(t, err, ErrOracle)
	_, err = swap(newAssetSim(t, sdExtra(past), false), sentUSD, sdusdcLP, 1000000)
	assert.NoError(t, err, "StaleCheck off")
	_, err = swap(newAssetSim(t, sdExtra(0), false), sentUSD, sdusdcLP, 1000000)
	assert.ErrorIs(t, err, ErrOracle, "unusable answer")

	// A stale oracle of an unheld asset does not touch the reference asset; of a held one it does.
	e := sdExtra(past)
	_, err = swap(newAssetSim(t, e, true), usdc, sdusdcLP, 1000000)
	assert.NoError(t, err)
	e.Assets[0].Balance = u("1")
	sim := newAssetSim(t, e, true)
	_, err = swap(sim, usdc, sdusdcLP, 1000000)
	assert.ErrorIs(t, err, ErrOracle)
	_, err = swap(sim, sdusdcLP, usdc, 1000000)
	assert.ErrorIs(t, err, ErrOracle)
}

func TestAsset_UpdateBalance(t *testing.T) {
	t.Parallel()
	sim := newAssetSim(t, sdExtra(farFuture), true)
	clone := sim.CloneState().(*PoolSimulator)
	for range 2 {
		res, err := swap(clone, sentUSD, sdusdcLP, 1000001)
		require.NoError(t, err)
		clone.UpdateBalance(pool.UpdateBalanceParams{
			TokenAmountIn:  pool.TokenAmount{Token: sentUSD, Amount: big.NewInt(1000001)},
			TokenAmountOut: *res.TokenAmountOut, SwapInfo: res.SwapInfo})
	}
	// valuation moves by the value of the whole balance, not by the sum of per-deposit floors
	var whole uint256.Int
	require.NoError(t, clone.Assets[0].toReference(&whole, u("2000002"), 6))
	assert.Equal(t, "2000002", clone.Assets[0].Balance.String())
	assert.Equal(t, new(uint256.Int).Add(u("40720714690372"), &whole), clone.Valuation)
	assert.Equal(t, "36631268985", clone.Redeem.Idle.String(), "only the reference asset is redeemable")
	assert.Equal(t, "0", sim.Assets[0].Balance.String(), "clone must not touch the original")
}

// Pools stored before Assets existed have two tokens and no "a" in Extra.
func TestAsset_StoredPoolWithoutAssets(t *testing.T) {
	t.Parallel()
	sim := newSim(t, earnExtra())
	res, err := quote(sim, "1000000")
	require.NoError(t, err)
	assert.Equal(t, "954526", res.TokenAmountOut.Amount.String())
	assert.Equal(t, []string{ausd}, sim.CanSwapTo(earnLP))
}

func TestAsset_Gas(t *testing.T) {
	t.Parallel()
	gas := func(e Extra, in string) int64 {
		res, err := swap(newAssetSim(t, e, false), in, sdusdcLP, 1000000)
		require.NoError(t, err)
		return res.Gas
	}
	unheld, held := sdExtra(farFuture), sdExtra(farFuture)
	held.Assets[0].Balance = u("1000000")
	assert.Equal(t, gasSentDUSDC, gas(unheld, usdc))
	assert.Equal(t, gasSentDUSDC+107969, gas(unheld, sentUSD))
	assert.Equal(t, gasSentDUSDC+111558, gas(held, usdc))
	assert.Equal(t, gasSentDUSDC+111558+20366, gas(held, sentUSD))
}
