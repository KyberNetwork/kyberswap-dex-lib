package dexT1

import (
	"encoding/json"
	"math/big"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
)

func bscPool(t *testing.T, fixture string) entity.Pool {
	t.Helper()
	var ep entity.Pool
	require.NoError(t, json.Unmarshal([]byte(fixture), &ep))
	return ep
}

func bscChainState(t *testing.T, ep entity.Pool) *ChainState {
	t.Helper()
	var ex PoolExtra
	require.NoError(t, json.Unmarshal([]byte(ep.Extra), &ex))
	require.NotNil(t, ex.ChainState)
	ex.ChainState.OldModule = oldModuleConfig(ex.ChainState.ConfigWord0) || oldModuleConfig(ex.ChainState.ConfigWord1)
	return ex.ChainState
}

// The bsc config words carry the old 14-bit storage-update threshold (10) at bits 44-57; the new
// layout stores token decimals (bits 44-48) there, which the new module requires to be in [6,18]\{10}.
func TestOldModuleConfig_Detection(t *testing.T) {
	t.Parallel()
	cs := bscChainState(t, bscPool(t, bscFixture0))
	assert.True(t, oldModuleConfig(cs.ConfigWord0))
	assert.True(t, oldModuleConfig(cs.ConfigWord1))
	newWord := new(big.Int).Set(cs.ConfigWord0)
	newWord = setBits(newWord, new(big.Int).Not(new(big.Int).Lsh(big.NewInt(31), 44)), big.NewInt(18), 44)
	assert.False(t, oldModuleConfig(newWord))
}

func TestBuild_DetectsOldModule(t *testing.T) {
	t.Parallel()
	cs := bscChainState(t, bscPool(t, bscFixture0))
	f := NewChainStateFetch()
	f.config0, f.config1 = cs.ConfigWord0, cs.ConfigWord1
	f.timestamp = big.NewInt(cs.Timestamp)
	f.pex.SupplyToken0ExchangePrice = cs.SupplyExPrice0
	f.pex.BorrowToken0ExchangePrice = cs.BorrowExPrice0
	f.pex.SupplyToken1ExchangePrice = cs.SupplyExPrice1
	f.pex.BorrowToken1ExchangePrice = cs.BorrowExPrice1
	built, err := f.Build(new(big.Int))
	require.NoError(t, err)
	assert.True(t, built.OldModule)
}

// bscUserWordsPause clears pause mode bits 254-255 on every non-zero user word and optionally sets a
// new mode. The bsc snapshots are user-paused on-chain (mode 2); clearing the bits isolates the
// old-module math under test from the pause gate (covered by TestEvolve_UserPaused).
func bscSetPauseMode(t *testing.T, ep entity.Pool, mode int64) entity.Pool {
	t.Helper()
	var ex PoolExtra
	require.NoError(t, json.Unmarshal([]byte(ep.Extra), &ex))
	keep := new(big.Int).Not(new(big.Int).Lsh(big.NewInt(3), 254))
	for _, p := range []*big.Int{ex.ChainState.UserSupplyWord0, ex.ChainState.UserSupplyWord1,
		ex.ChainState.UserBorrowWord0, ex.ChainState.UserBorrowWord1} {
		if p != nil && p.Sign() != 0 {
			p.And(p, keep)
			if mode != 0 {
				p.Or(p, new(big.Int).Lsh(big.NewInt(mode), 254))
			}
		}
	}
	b, err := json.Marshal(ex)
	require.NoError(t, err)
	ep.Extra = string(b)
	return ep
}

// Before the old-module fix every bsc quote failed with TokenDecimalsOutOfRange: minOperateAmount
// read the threshold field (10) as token decimals. The old module has no such check.
func TestEvolve_BscOldModule_QuoteSucceeds(t *testing.T) {
	t.Parallel()
	for _, fx := range []string{bscFixture0, bscFixture1} {
		ep := bscSetPauseMode(t, bscPool(t, fx), 0)
		sim, err := NewPoolSimulator(ep)
		require.NoError(t, err)
		res, err := sim.CalcAmountOut(pool.CalcAmountOutParams{
			TokenAmountIn: pool.TokenAmount{Token: ep.Tokens[0].Address, Amount: big.NewInt(1e15)},
			TokenOut:      ep.Tokens[1].Address,
		})
		require.NoError(t, err)
		assert.Positive(t, res.TokenAmountOut.Amount.Sign())
	}
}

// The bsc snapshots carry pause mode 2 (all operations paused) in their user words, so the chain
// rejects every swap with 11002. Modes 1 (withdraw/payback) and 3 (supply/borrow) each pause one
// direction; a swap operates both directions, so every mode rejects both swap directions.
func TestEvolve_UserPaused(t *testing.T) {
	t.Parallel()
	for _, fx := range []string{bscFixture0, bscFixture1} {
		for _, mode := range []int64{1, 2, 3} {
			ep := bscSetPauseMode(t, bscPool(t, fx), mode)
			sim, err := NewPoolSimulator(ep)
			require.NoError(t, err)
			for _, dir := range []int{0, 1} {
				_, err := sim.CalcAmountOut(pool.CalcAmountOutParams{
					TokenAmountIn: pool.TokenAmount{Token: ep.Tokens[dir].Address, Amount: big.NewInt(1e15)},
					TokenOut:      ep.Tokens[1-dir].Address,
				})
				require.ErrorContains(t, err, "11002", "fixture mode=%d dir=%d", mode, dir)
			}
		}
	}
}

// The old module rounds the borrow exchange-price increase DOWN (no +den-1); with a forced elapsed
// time the two variants differ by 1 whenever the division has a remainder.
func TestOperatePrices_OldModuleFloorsBorrowIncrease(t *testing.T) {
	t.Parallel()
	cs := bscChainState(t, bscPool(t, bscFixture0)).clone()
	lastTs := wbits(cs.ConfigWord0, 58, 33).Int64()
	cs.Timestamp = lastTs + 999999
	rate := wbits(cs.ConfigWord0, 0, 16)
	bEx := wbits(cs.ConfigWord0, 155, 64)
	num := new(big.Int).Mul(new(big.Int).Mul(bEx, rate), big.NewInt(cs.Timestamp-lastTs))
	require.NotZero(t, new(big.Int).Mod(num, spyTimes1e4).Sign(), "test needs a fractional increase")
	wantFloor := new(big.Int).Add(bEx, new(big.Int).Div(num, spyTimes1e4))
	_, bEx0, _, _ := cs.operatePrices()
	assert.Zero(t, bEx0.Cmp(wantFloor))
}

// The old module floors the supply ratio when interest-free supply dominates; the new one rounds up.
func TestRatiosUtil_OldModuleFloorsSupplyRatio(t *testing.T) {
	t.Parallel()
	sRaw, sFree := big.NewInt(3), big.NewInt(7)
	one := big.NewInt(1)
	_, sRatioOld, _ := ratiosUtil(sRaw, sFree, one, one, bI1e12, bI1e12, false)
	_, sRatioNew, _ := ratiosUtil(sRaw, sFree, one, one, bI1e12, bI1e12, true)
	// sw=3e12 < sf=7e12: ratio = (3e12*1e4/7e12)<<1|1, floor vs ceil differ by 2 (one ratio step).
	assert.Equal(t, int64(2), new(big.Int).Sub(sRatioNew, sRatioOld).Int64())
}
