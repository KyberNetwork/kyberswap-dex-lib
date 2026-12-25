package etherfivampire

import (
	"math/big"
	"testing"

	"github.com/goccy/go-json"
	"github.com/holiman/uint256"
	"github.com/stretchr/testify/assert"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/etherfi/common"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/testutil"
)

func TestPoolSimulator(t *testing.T) {
	t.Parallel()
	entityStr := "{\"address\":\"0x9ffdf407cde9a93c47611799da23924af3ef764f\",\"exchange\":\"eeth-or-weeth\",\"type\":\"eeth-or-weeth\",\"timestamp\":1732816463,\"reserves\":[\"1000000000000000000000\",\"1000000000000000000000\",\"1000000000000000000000\",\"1000000000000000000000\"],\"tokens\":[{\"address\":\"0xae7ab96520de3a18e5e111b5eaab095312d7fe84\",\"symbol\":\"stETH\",\"decimals\":18,\"swappable\":true},{\"address\":\"0x7f39c581f595b53c5cb19bd0b3f8da6c935e2ca0\",\"symbol\":\"wstETH\",\"decimals\":18,\"swappable\":true},{\"address\":\"0x35fa164735182de50811e8e2e824cfb9b6118ac2\",\"symbol\":\"eETH\",\"decimals\":18,\"swappable\":true},{\"address\":\"0xcd5fe23c85820f7b72d0926fc9b05b43e359b7ee\",\"symbol\":\"weETH\",\"decimals\":18,\"swappable\":true}],\"extra\":\"{\\\"StETH\\\":{\\\"TotalPooledEther\\\":9796738809418974583538078,\\\"TotalShares\\\":8258952045397760272638590},\\\"StETHTokenInfo\\\":{\\\"DiscountInBasisPoints\\\":0,\\\"TotalDepositedThisPeriod\\\":39990256514091518,\\\"TotalDeposited\\\":512171900270894130150671,\\\"TimeBoundCapClockStartTime\\\":1732799075,\\\"TimeBoundCapInEther\\\":6000,\\\"TotalCapInEther\\\":1000000},\\\"Vampire\\\":{\\\"QuoteStEthWithCurve\\\":true,\\\"TimeBoundCapRefreshInterval\\\":3600},\\\"LiquidityPool\\\":{\\\"TotalPooledEther\\\":2232186054140230276362460},\\\"EETH\\\":{\\\"TotalShares\\\":2117963364874273931196687},\\\"CurveStETHToETH\\\":{\\\"Reserves\\\":[\\\"25582722458228443901566\\\",\\\"29152736312348263774387\\\",\\\"0\\\"],\\\"Extra\\\":\\\"{\\\\\\\"InitialA\\\\\\\":20000,\\\\\\\"FutureA\\\\\\\":90000,\\\\\\\"InitialATime\\\\\\\":1731805535,\\\\\\\"FutureATime\\\\\\\":1732495784,\\\\\\\"SwapFee\\\\\\\":1000000,\\\\\\\"AdminFee\\\\\\\":5000000000}\\\",\\\"StaticExtra\\\":\\\"{\\\\\\\"APrecision\\\\\\\":\\\\\\\"100\\\\\\\",\\\\\\\"LpToken\\\\\\\":\\\\\\\"0x06325440D014e39736583c165C2963BA99fAf14E\\\\\\\",\\\\\\\"IsNativeCoin\\\\\\\":[true,false]}\\\"}}\"}"

	var entity entity.Pool
	err := json.Unmarshal([]byte(entityStr), &entity)
	assert.NoError(t, err)

	simulator, err := NewPoolSimulator(entity)
	assert.NoError(t, err)

	calc := func(out string) (*testutil.CalcAmountOutResult, error) {
		return testutil.LegacySim{IPoolSim: simulator}.CalcAmountOut(testutil.CalcAmountOutParams{
			TokenAmountIn: pool.TokenAmount{Token: common.STETH, Amount: big.NewInt(1000000000000000000)},
			TokenOut:      out,
		})
	}

	// eETH is delivered as amountForShare(minted shares) read after the deposit, not as raw shares.
	// share = dx*S/P; delivered = share*(P+dx)/(S+share) with P=pooled ether, S=eETH total shares.
	eeth, err := calc(common.EETH)
	assert.NoError(t, err)
	assert.Equal(t, "999753967142391403", eeth.TokenAmountOut.Amount.String())

	// weETH == shares: wrap mints sharesForAmount(eETH amount) on the post-deposit totals (floor, so
	// at most 1 wei below the minted shares 948595782312992511).
	weeth, err := calc(common.WEETH)
	assert.NoError(t, err)
	assert.Equal(t, "948595782312992510", weeth.TokenAmountOut.Amount.String())

	// The guard must still let wstETH in: 1 wstETH unwraps to more than 1 stETH, so it yields more.
	for out, stETHOut := range map[string]*big.Int{common.EETH: eeth.TokenAmountOut.Amount,
		common.WEETH: weeth.TokenAmountOut.Amount} {
		res, err := testutil.LegacySim{IPoolSim: simulator}.CalcAmountOut(testutil.CalcAmountOutParams{
			TokenAmountIn: pool.TokenAmount{Token: common.WSTETH, Amount: big.NewInt(1e18)}, TokenOut: out})
		assert.NoError(t, err)
		assert.Equal(t, out, res.TokenAmountOut.Token)
		assert.Equal(t, 1, res.TokenAmountOut.Amount.Cmp(stETHOut))
	}

	// A pair the pool cannot swap must be rejected, not priced as eETH (stETH -> wstETH came out 1:1).
	for _, out := range []string{common.WSTETH, common.STETH} {
		_, err = calc(out)
		assert.ErrorIs(t, err, ErrInvalidTokenPair)
	}
	_, err = testutil.LegacySim{IPoolSim: simulator}.CalcAmountOut(testutil.CalcAmountOutParams{
		TokenAmountIn: pool.TokenAmount{Token: common.EETH, Amount: big.NewInt(1e18)}, TokenOut: common.WEETH})
	assert.ErrorIs(t, err, ErrInvalidTokenPair)

	// UpdateBalance must move both pooled ether and eETH shares; the old code left shares unchanged.
	sharesBefore := simulator.EETH.TotalShares.Clone()
	simulator.UpdateState(pool.UpdateStateParams{SwapInfo: eeth.SwapInfo})
	assert.Equal(t, "948595782312992511", new(uint256.Int).Sub(simulator.EETH.TotalShares, sharesBefore).Dec())
}
