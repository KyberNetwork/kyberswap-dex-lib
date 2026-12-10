package dexT1

import (
	"encoding/json"
	"math/big"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
)

// chainFixturePool is a tracked wstETH/WETH pool snapshot (block 26591537) including the raw Liquidity
// words in ChainState. chainScenarios holds outputs captured from a same-block anvil fork of that pool:
// single swaps in both directions, boundary last-success quotes, and multi-swap sequences whose steps
// all execute in ONE block. CalcAmountOut + UpdateBalance chained from the tracked state must reproduce
// every step to the wei, including which step reverts. This is F1 pricing (fee applied per leg inside
// getAmountOut); pre-F1 pricing (fee deducted from the input before routing) fails these assertions.
const chainFixturePool = `{"address":"0x0b1a513ee24972daef112bc777a5610d4325c9e7","swapFee":0.05,"timestamp":1796805023,"reserves":["396569015404314000000","377961458276750000000"],"tokens":[{"address":"0x5979d7b546e38e414f7e9822514be443a4800529","decimals":18,"swappable":true},{"address":"0x82af49447d8a07e3bd95bd0d56f35241523fbab1","decimals":18,"swappable":true}],"extra":"{\"CollateralReserves\":{\"token0RealReserves\":206400178018117,\"token1RealReserves\":196716669749590,\"token0ImaginaryReserves\":363323555769384428,\"token1ImaginaryReserves\":454146452946799971},\"DebtReserves\":{\"token0Debt\":145061217031954,\"token1Debt\":237841978517566,\"token0RealReserves\":190168837386197,\"token1RealReserves\":181244788527160,\"token0ImaginaryReserves\":334750097877876042,\"token1ImaginaryReserves\":418430256762258482},\"IsSwapAndArbitragePaused\":false,\"DexLimits\":{\"withdrawableToken0\":{\"available\":206400178018117255041,\"expandsTo\":206400178018117255041,\"expandDuration\":0},\"withdrawableToken1\":{\"available\":196716669749590189909,\"expandsTo\":196716669749590189909,\"expandDuration\":0},\"borrowableToken0\":{\"available\":357890119831836535014,\"expandsTo\":357890119831836535014,\"expandDuration\":0},\"borrowableToken1\":{\"available\":396245661189954179416,\"expandsTo\":396245661189954179416,\"expandDuration\":0}},\"CenterPrice\":1251398161379955310000000000,\"chainState\":{\"rawSupply0\":206054833367084797952,\"rawSupply1\":189914045021032476672,\"rawBorrow0\":144149848926609760256,\"rawBorrow1\":224875584337151672320,\"supply0Interest\":true,\"supply1Interest\":true,\"borrow0Interest\":true,\"borrow1Interest\":true,\"supplyExPrice0\":1001675984229,\"supplyExPrice1\":1035819492591,\"borrowExPrice0\":1006322366011,\"borrowExPrice1\":1057660302334,\"geometricMean\":1250146761966549615251256034,\"upperRange\":1251399412779368089368089368,\"lowerRange\":1248895365057195399380000000,\"fee\":500,\"revenueCut\":99987500,\"colEnabled\":true,\"debtEnabled\":true,\"timestamp\":1796805023,\"userSupplyWord0\":356757922488823418013759759355560892581691567243548021008009835033,\"userSupplyWord1\":214012009079253052847091724730803077437041753100811152112096763417,\"userBorrowWord0\":66347100509113516443106371200472304142132664554944577334551532602071063,\"userBorrowWord1\":79503411736769619092538707894903028531995177700426316141008741017995289,\"configWord0\":904625697166532822707328212391721395438110473472505398146913455545424281608,\"configWord1\":48305359969467285784732706738155161939333387932230719373507,\"totalAmountsWord0\":5799422215222164317324397907738883871787229005749263698193,\"totalAmountsWord1\":3375831705628009841695363657975650069590019639224474596624,\"configs2Word0\":8000,\"configs2Word1\":0,\"maxUtilDex0\":10000,\"maxUtilDex1\":10000}}","staticExtra":"{\"dexResolvesResolver\":\"0x05bd8269a20c472b148246de20e6852091bf16ff\",\"hasNative\":true}","blockNumber":531665701}`

type chainStep struct {
	inWei       string
	dir1to0     bool
	chainOut    string
	chainRevert bool
}

type chainScenario struct {
	name         string
	steps        []chainStep
	maxOkWei     string
	maxOkOut     string
	maxOkDir1to0 bool
}

var chainScenarios = []chainScenario{
	{name: "single ETH->wstETH 1", steps: []chainStep{
		{inWei: "1000000000000000000", dir1to0: true, chainOut: "799613157036000000", chainRevert: false},
	},
	},
	{name: "single ETH->wstETH 100", steps: []chainStep{
		{inWei: "100000000000000000000", dir1to0: true, chainOut: "79952249101408000000", chainRevert: false},
	},
	},
	{name: "single ETH->wstETH 500", steps: []chainStep{
		{inWei: "500000000000000000000", dir1to0: true, chainOut: "", chainRevert: true},
	},
	},
	{name: "boundary single ETH->wstETH", steps: []chainStep{},
		maxOkWei: "495172444000000000000", maxOkOut: "395722401314013000000", maxOkDir1to0: true,
	},
	{name: "single wstETH->ETH 1", steps: []chainStep{
		{inWei: "1000000000000000000", dir1to0: false, chainOut: "1249351222569000000", chainRevert: false},
	},
	},
	{name: "single wstETH->ETH 100", steps: []chainStep{
		{inWei: "100000000000000000000", dir1to0: false, chainOut: "124917415496394000000", chainRevert: false},
	},
	},
	{name: "single wstETH->ETH 250", steps: []chainStep{
		{inWei: "250000000000000000000", dir1to0: false, chainOut: "312226491581791000000", chainRevert: false},
	},
	},
	{name: "boundary single wstETH->ETH", steps: []chainStep{},
		maxOkWei: "301845684000000000000", maxOkOut: "376948903806030000000", maxOkDir1to0: false,
	},
	{name: "6x45 ETH", steps: []chainStep{
		{inWei: "45000000000000000000", dir1to0: true, chainOut: "35980778631963000000", chainRevert: false},
		{inWei: "45000000000000000000", dir1to0: true, chainOut: "35977069016709000000", chainRevert: false},
		{inWei: "45000000000000000000", dir1to0: true, chainOut: "35973359980979000000", chainRevert: false},
		{inWei: "45000000000000000000", dir1to0: true, chainOut: "35969651524663000000", chainRevert: false},
		{inWei: "45000000000000000000", dir1to0: true, chainOut: "35965943647651000000", chainRevert: false},
		{inWei: "45000000000000000000", dir1to0: true, chainOut: "35962236349832000000", chainRevert: false},
	},
	},
	{name: "6x120 ETH", steps: []chainStep{
		{inWei: "120000000000000000000", dir1to0: true, chainOut: "95940501257069000000", chainRevert: false},
		{inWei: "120000000000000000000", dir1to0: true, chainOut: "95914128620234000000", chainRevert: false},
		{inWei: "120000000000000000000", dir1to0: true, chainOut: "95887766967554000000", chainRevert: false},
		{inWei: "120000000000000000000", dir1to0: true, chainOut: "95861416293632000000", chainRevert: false},
		{inWei: "120000000000000000000", dir1to0: true, chainOut: "", chainRevert: true},
		{inWei: "120000000000000000000", dir1to0: true, chainOut: "", chainRevert: true},
	},
	},
	{name: "boundary 6th after 5x100 ETH", steps: []chainStep{
		{inWei: "100000000000000000000", dir1to0: true, chainOut: "79952249101408000000", chainRevert: false},
		{inWei: "100000000000000000000", dir1to0: true, chainOut: "79933933502045000000", chainRevert: false},
		{inWei: "100000000000000000000", dir1to0: true, chainOut: "79915624260070000000", chainRevert: false},
		{inWei: "100000000000000000000", dir1to0: true, chainOut: "79897321372849000000", chainRevert: false},
		{inWei: "100000000000000000000", dir1to0: true, chainOut: "", chainRevert: true},
	},
		maxOkWei: "95250381000000000000", maxOkOut: "76085489199494000000", maxOkDir1to0: true,
	},
	{name: "boundary 6th after 5x109 ETH", steps: []chainStep{
		{inWei: "109000000000000000000", dir1to0: true, chainOut: "87147053213804000000", chainRevert: false},
		{inWei: "109000000000000000000", dir1to0: true, chainOut: "87125293128273000000", chainRevert: false},
		{inWei: "109000000000000000000", dir1to0: true, chainOut: "87103541275265000000", chainRevert: false},
		{inWei: "109000000000000000000", dir1to0: true, chainOut: "87081797651082000000", chainRevert: false},
		{inWei: "109000000000000000000", dir1to0: true, chainOut: "", chainRevert: true},
	},
		maxOkWei: "59257395000000000000", maxOkOut: "47332534640289000000", maxOkDir1to0: true,
	},
	{name: "boundary 5th after 4x109 ETH", steps: []chainStep{
		{inWei: "109000000000000000000", dir1to0: true, chainOut: "87147053213804000000", chainRevert: false},
		{inWei: "109000000000000000000", dir1to0: true, chainOut: "87125293128273000000", chainRevert: false},
		{inWei: "109000000000000000000", dir1to0: true, chainOut: "87103541275265000000", chainRevert: false},
		{inWei: "109000000000000000000", dir1to0: true, chainOut: "87081797651082000000", chainRevert: false},
	},
		maxOkWei: "59257395000000000000", maxOkOut: "47332534640289000000", maxOkDir1to0: true,
	},
	{name: "6x45 wstETH", steps: []chainStep{
		{inWei: "45000000000000000000", dir1to0: false, chainOut: "56217263384653000000", chainRevert: false},
		{inWei: "45000000000000000000", dir1to0: false, chainOut: "56210018722024000000", chainRevert: false},
		{inWei: "45000000000000000000", dir1to0: false, chainOut: "56202775474096000000", chainRevert: false},
		{inWei: "45000000000000000000", dir1to0: false, chainOut: "56195533640540000000", chainRevert: false},
		{inWei: "45000000000000000000", dir1to0: false, chainOut: "56188293221036000000", chainRevert: false},
		{inWei: "45000000000000000000", dir1to0: false, chainOut: "56181054215269000000", chainRevert: false},
	},
	},
	{name: "boundary 6th after 5x45 wstETH", steps: []chainStep{
		{inWei: "45000000000000000000", dir1to0: false, chainOut: "56217263384653000000", chainRevert: false},
		{inWei: "45000000000000000000", dir1to0: false, chainOut: "56210018722024000000", chainRevert: false},
		{inWei: "45000000000000000000", dir1to0: false, chainOut: "56202775474096000000", chainRevert: false},
		{inWei: "45000000000000000000", dir1to0: false, chainOut: "56195533640540000000", chainRevert: false},
		{inWei: "45000000000000000000", dir1to0: false, chainOut: "56188293221036000000", chainRevert: false},
	},
		maxOkWei: "76889523000000000000", maxOkOut: "95989718005793000000", maxOkDir1to0: false,
	},
	{name: "alternating 100 ETH / 80 wstETH", steps: []chainStep{
		{inWei: "100000000000000000000", dir1to0: true, chainOut: "79952249101408000000", chainRevert: false},
		{inWei: "80000000000000000000", dir1to0: false, chainOut: "99959692751572000000", chainRevert: false},
		{inWei: "100000000000000000000", dir1to0: true, chainOut: "79952250871780000000", chainRevert: false},
		{inWei: "80000000000000000000", dir1to0: false, chainOut: "99959690538434000000", chainRevert: false},
		{inWei: "100000000000000000000", dir1to0: true, chainOut: "79952252641720000000", chainRevert: false},
		{inWei: "80000000000000000000", dir1to0: false, chainOut: "99959688325835000000", chainRevert: false},
	},
	},
}

func TestChainState_WeiExactVsChain(t *testing.T) {
	t.Parallel()
	var ep entity.Pool
	require.NoError(t, json.Unmarshal([]byte(chainFixturePool), &ep))
	for _, sc := range chainScenarios {
		t.Run(sc.name, func(t *testing.T) {
			sim, err := NewPoolSimulator(ep)
			require.NoError(t, err)
			for i, st := range sc.steps {
				tIn, tOut := sim.Info.Tokens[1], sim.Info.Tokens[0]
				if !st.dir1to0 {
					tIn, tOut = sim.Info.Tokens[0], sim.Info.Tokens[1]
				}
				amt, ok := new(big.Int).SetString(st.inWei, 10)
				require.True(t, ok)
				res, err := sim.CalcAmountOut(pool.CalcAmountOutParams{
					TokenAmountIn: pool.TokenAmount{Token: tIn, Amount: amt}, TokenOut: tOut})
				if st.chainRevert {
					require.Error(t, err, "step %d must revert like the chain", i+1)
					continue
				}
				require.NoError(t, err, "step %d", i+1)
				require.Equal(t, st.chainOut, res.TokenAmountOut.Amount.String(), "step %d wei-exact", i+1)
				sim.UpdateBalance(pool.UpdateBalanceParams{
					TokenAmountIn:  pool.TokenAmount{Token: tIn, Amount: amt},
					TokenAmountOut: *res.TokenAmountOut,
					SwapInfo:       res.SwapInfo,
				})
			}
			if sc.maxOkWei != "" {
				tIn, tOut := sim.Info.Tokens[1], sim.Info.Tokens[0]
				if !sc.maxOkDir1to0 {
					tIn, tOut = sim.Info.Tokens[0], sim.Info.Tokens[1]
				}
				amt, _ := new(big.Int).SetString(sc.maxOkWei, 10)
				res, err := sim.CalcAmountOut(pool.CalcAmountOutParams{
					TokenAmountIn: pool.TokenAmount{Token: tIn, Amount: amt}, TokenOut: tOut})
				require.NoError(t, err, "boundary maxOk")
				require.Equal(t, sc.maxOkOut, res.TokenAmountOut.Amount.String(), "boundary maxOk wei-exact")
			}
		})
	}
}

// Pins edge cases found by the multi-chain fork comparison: zero expand duration, zero user
// words with zero operate legs, and zero-debt reserve derivation must error like the chain, not panic.
func TestChainState_ZeroWordAndZeroDebt(t *testing.T) {
	t.Parallel()

	// borrow word with a base limit but expandDuration 0 and no borrow yet: the chain returns the
	// base limit before ever dividing by the duration.
	base := new(big.Int).Lsh(big.NewInt(1000), 57) // exactly representable with a 10-bit coefficient
	word := new(big.Int).Lsh(bigMathPack(base, 10, false), 200)
	require.Equal(t, base, borrowLimitBefore(word, new(big.Int), 100))

	// fully-zero (unconfigured / smart-debt-off) borrow word has expandDuration 0: must not divide by
	// zero, and yields a 0 limit (chain never expands an unconfigured borrow side).
	require.Zero(t, borrowLimitBefore(new(big.Int), new(big.Int), 100).Sign())

	// non-zero operate on an all-zero word reverts UserNotDefined on-chain
	_, err := evolveBorrowWord(new(big.Int), big.NewInt(1), 100)
	require.ErrorIs(t, err, ErrUserNotDefined)
	_, err = evolveSupplyWord(new(big.Int), big.NewInt(1), 100)
	require.ErrorIs(t, err, ErrUserNotDefined)

	var ep entity.Pool
	require.NoError(t, json.Unmarshal([]byte(chainFixturePool), &ep))
	sim, err := NewPoolSimulator(ep)
	require.NoError(t, err)

	// operate skips zero-amount legs on-chain: a zero borrow word with zero payback must be left
	// untouched, not evolved or rejected.
	cs := sim.ChainState.clone()
	cs.UserBorrowWord0 = new(big.Int)
	_, err = cs.evolveFast(true, big.NewInt(1e18), big.NewInt(1e18), new(big.Int), new(big.Int), big.NewInt(1e18))
	require.NoError(t, err)

	// an ENABLED debt pool with no debt makes the on-chain reserve view divide by zero; sim must error.
	cs = sim.ChainState.clone()
	cs.DebtEnabled = true
	cs.RawBorrow0 = new(big.Int)
	cs.RawBorrow1 = new(big.Int)
	_, _, err = cs.deriveReserves(18, 18)
	require.ErrorIs(t, err, ErrReservesMathPanic)

	// smart debt OFF (dexVariables2 bit 1 = 0, e.g. every plasma pool): the chain never derives debt
	// reserves, so zero raw borrow must NOT panic — debt stays zero and collateral is still derived.
	cs = sim.ChainState.clone()
	cs.ColEnabled = true
	cs.DebtEnabled = false
	cs.RawBorrow0 = new(big.Int)
	cs.RawBorrow1 = new(big.Int)
	col, debt, err := cs.deriveReserves(18, 18)
	require.NoError(t, err)
	require.Zero(t, debt.Token0Debt.Sign())
	require.Zero(t, debt.Token1Debt.Sign())
	require.Zero(t, debt.Token0RealReserves.Sign())
	require.Zero(t, debt.Token1RealReserves.Sign())
	require.Positive(t, col.Token0RealReserves.Sign())

	// smart collateral OFF: collateral reserves stay zero, debt (enabled) still derived.
	cs = sim.ChainState.clone()
	cs.ColEnabled = false
	cs.DebtEnabled = true
	col, _, err = cs.deriveReserves(18, 18)
	require.NoError(t, err)
	require.Zero(t, col.Token0RealReserves.Sign())
	require.Zero(t, col.Token1RealReserves.Sign())
}
