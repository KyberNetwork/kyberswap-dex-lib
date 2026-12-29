package efficientprop

import (
	"math/big"
	"slices"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/valueobject"
)

// All figures here are KyberSwap's: a call of the adapter, without its transaction's base. A class has two.
//   - cost: what its least fill used after refunds, the first of its pool and lender in the block, to a receiver that
//     held some of the token before.
//   - need: the least gas in hand that its dearest fill went through with.

// poolToFill turns the gas of a transaction to the pool itself into a fill's: the front and the adapter add 38,087, read
// from Base's receipts, and the transaction's own 23,500 (21,000 and about 2,500 of calldata) isn't a fill's.
const poolToFill int64 = 38_087 - 23_500

// What a loan needs on top where the pool searches for the largest one it may take. At Morpho Blue on Ethereum a first loan
// used 796,122 with that search and 535,868 without. As a second step there, and at Aave V3, it is reckoned.
const morphoSearch, aaveSearch int64 = 306_181, 75_000

// chargeOf is what a swap of these steps at a lender of kind is charged; second is stepOpNone for one step.
func chargeOf(g *stepGasTable, kind, first, second uint8) int64 {
	p := swapStepPlan{status: stepStatusFillable, poolPath: stepPathLender, stepCount: 1,
		step1: stepDesc{op: first, kind: kind}, step2: noStepDesc}
	if second != stepOpNone {
		return chargeOfTwo(g, p.step1, stepDesc{op: second, kind: kind})
	}
	return g.gasForPlan(p, []uint8{kind}, 0)
}

// chargeOfTwo is the same through two lenders, whose kinds may differ.
func chargeOfTwo(g *stepGasTable, first, second stepDesc) int64 {
	return g.gasForPlan(swapStepPlan{status: stepStatusFillable, poolPath: stepPathLender, stepCount: 2, step1: first,
		step2: second}, []uint8{first.kind, second.kind}, 0)
}

// Fills the pool pays straight from its own tokens, on forks or Base's own state and, for Arbitrum One and the buy on
// Base, as they landed. Arbitrum One's holds the charge for its data.
func TestAFillFromThePoolsOwnTokensIsChargedNoMoreThanItCosts(t *testing.T) {
	for _, c := range []struct {
		name         string
		charge, cost int64
	}{
		{"no credit mode, Ethereum", gasPlain, 111_500},
		{"Ethereum", stepGasOn(valueobject.ChainIDEthereum).custody, 138_167},
		{"BNB Chain", stepGasOn(valueobject.ChainIDBSC).custody, 131_450},
		{"Base, WETH/cbBTC", stepGasOn(valueobject.ChainIDBase).custody, 157_099},
		{"Base, WETH/cbBTC, all the pool holds of the output", stepGasOn(valueobject.ChainIDBase).custody, 152_299},
		{"Base, a buy at WETH/USDC whose receiver held none", stepGasOn(valueobject.ChainIDBase).custody, 203_469},
		{"Arbitrum One", stepGasOn(valueobject.ChainIDArbitrumOne).custody, 168_115},
	} {
		assert.LessOrEqual(t, c.charge, c.cost, c.name)
		assert.Greater(t, c.charge*10, c.cost*7, c.name)
	}
}

// Every other class is charged its cost, rounded down to 5,000, and its lender's gas limit holds its need and a tenth.
// Morpho Blue's costs are Ethereum's or Base's, as named, Aave V3's Base's, and Lista's and Venus's BNB Chain's, on
// copies of the chains. The needs of Morpho Blue and Aave V3 are of swaps at pools on Base's state that lend both ways,
// given gas in steps of 20,000, but for the ones that say Ethereum, by the front on a copy. Venus's are the dearest of a
// sweep over sizes and over loans, pledges and loan room, on a copy of BNB Chain: its first price source late, 50,000
// blocks of interest to book, and a receiver that held none of the token.
func TestAFillIsChargedWhatItCostsAndItsLimitHoldsItsNeed(t *testing.T) {
	const (
		partBack, wholeBack, pledge, first, further = stepOpRepayPartial, stepOpRepayFullAndFree,
			stepOpFreeZeroDebtPledge, stepOpBorrowFirst, stepOpBorrowOwing
		// what the dearest swap from a pool's own tokens needs over one that reads no lender, at Lista: its needs come from
		// pools that lend one way, and one that lends both ways reads another lender for all but a payback in part
		listaRead = 711_000 - 222_043
	)
	eth, others := &onEthereum, &defaultStepGasTable
	// Lista's needs are what a swap at the pool used before its refund, without the transaction's base of 22,720. One had
	// to be given up to 616,000 where it used 596,530, so that share goes on top.
	lista := func(used int64) int64 { return (used+22_720)*616_000/596_530 + poolToFill }
	const measured, reckoned = false, true
	for _, m := range []struct {
		name                string
		g                   *stepGasTable
		kind, first, second uint8
		cost, need          int64
		reckoned            bool // the need
	}{
		{"Ethereum, part back, a second lender owed too", eth, lenderMorphoBlue, partBack, 0, 495_096, 677_421, measured},
		{"Ethereum, whole back, nearly all it frees paid out", eth, lenderMorphoBlue, wholeBack, 0, 498_372, 660_000 + poolToFill, reckoned},
		{"Ethereum, pledge freed, more of it than a new loan may give", eth, lenderMorphoBlue, pledge, 0, 443_173, 760_000 + poolToFill, reckoned},
		{"Ethereum, first loan beside a freed pledge", eth, lenderMorphoBlue, first, 0, 563_693, 740_000 + poolToFill, reckoned},
		{"Ethereum, further loan, the same", eth, lenderMorphoBlue, further, 0, 574_501, 700_000 + poolToFill, reckoned},
		{"Base, part back", others, lenderMorphoBlue, partBack, 0, 442_935, 677_421, reckoned},
		{"Base, whole back, nearly all it frees paid out", others, lenderMorphoBlue, wholeBack, 0, 441_874, 660_000 + poolToFill, measured},
		{"Base, pledge freed, more of it than a new loan may give", others, lenderMorphoBlue, pledge, 0, 411_359, 760_000 + poolToFill, measured},
		{"Base, first loan beside a freed pledge", others, lenderMorphoBlue, first, 0, 480_357, 740_000 + poolToFill, measured},
		// 640,000 beside a small rest of one, and what a whole one adds to a first loan
		{"Base, further loan, the same", others, lenderMorphoBlue, further, 0, 479_362, 700_000 + poolToFill, reckoned},

		{"Ethereum, whole back, part back", eth, lenderMorphoBlue, wholeBack, partBack, 673_559, 815_422, measured},
		// these three without the read of a loan's lender, which is taken as what it adds to one step above
		{"Ethereum, whole back twice", eth, lenderMorphoBlue, wholeBack, wholeBack, 681_092, 797_265 + 660_000 - 540_000, reckoned},
		{"Ethereum, whole back, pledge freed", eth, lenderMorphoBlue, wholeBack, pledge, 636_970, 729_716 + 760_000 - 500_000, reckoned},
		{"Ethereum, pledge freed twice", eth, lenderMorphoBlue, pledge, pledge, 615_511, 702_116 + 760_000 - 500_000, reckoned},
		{"Ethereum, two first loans", eth, lenderMorphoBlue, first, first, 923_167, 1_061_644, measured},
		{"Ethereum, two further loans", eth, lenderMorphoBlue, further, further, 921_332, 1_059_465, measured},
		{"Ethereum, first loan, further loan", eth, lenderMorphoBlue, first, further, 944_915, 1_084_886, measured},
		{"Ethereum, further loan, first loan", eth, lenderMorphoBlue, further, first, 899_903, 1_036_949, measured},
		{"Ethereum, whole back, first loan", eth, lenderMorphoBlue, wholeBack, first, 790_698, 931_296, measured},
		{"Ethereum, pledge freed, first loan, less room for it than the pledge", eth, lenderMorphoBlue, pledge, first, 807_716, 980_000 + poolToFill, reckoned},
		{"Ethereum, pledge freed, further loan, the same", eth, lenderMorphoBlue, pledge, further, 817_680, 980_000 + poolToFill, reckoned},
		{"Ethereum, whole back, further loan", eth, lenderMorphoBlue, wholeBack, further, 746_968, 884_423, measured},
		{"Base, whole back, first loan", others, lenderMorphoBlue, wholeBack, first, 795_631, 860_000 + poolToFill, measured},
		{"Base, pledge freed, first loan, less room for it than the pledge", others, lenderMorphoBlue, pledge, first, 840_251, 980_000 + poolToFill, measured},
		{"Base, the same, with a search for the largest loan", others, lenderMorphoBlue, pledge, first, 840_251, 980_000 + poolToFill + morphoSearch, reckoned},

		{"Aave V3, part back", others, lenderAaveV3, partBack, 0, 748_033, 880_000 + poolToFill, measured},
		{"Aave V3, whole back, nearly all it frees paid out", others, lenderAaveV3, wholeBack, 0, 712_921, 1_040_000 + poolToFill, measured},
		{"Aave V3, pledge freed, more of it than a new loan may give", others, lenderAaveV3, pledge, 0, 717_111, 1_100_000 + poolToFill, measured},
		// 1,280,000 where 1,085,694 is used without a pledge there; another pool used 1,110,722
		{"Aave V3, first loan beside a freed pledge", others, lenderAaveV3, first, 0, 779_838, 1_280_000*1_110_722/1_085_694 + poolToFill, reckoned},
		{"Aave V3, further loan, the same", others, lenderAaveV3, further, 0, 698_560, 1_160_000 + poolToFill, reckoned},
		{"Aave V3, whole back, first loan", others, lenderAaveV3, wholeBack, first, 1_199_092, 1_500_000, measured},
		{"Aave V3, pledge freed, first loan, less room for it than the pledge", others, lenderAaveV3, pledge, first, 1_341_941, 1_580_000 + poolToFill, measured},
		{"Aave V3, the same, with a search for the largest loan", others, lenderAaveV3, pledge, first, 1_341_941, 1_580_000 + poolToFill + aaveSearch, reckoned},

		{"Lista, part back", others, lenderMoolah, partBack, 0, 731_383, lista(944_598), reckoned},
		{"Lista, whole back", others, lenderMoolah, wholeBack, 0, 693_472, lista(853_141) + listaRead, reckoned},
		{"Lista, pledge freed", others, lenderMoolah, pledge, 0, 675_801, lista(812_676) + listaRead, reckoned},
		{"Lista, first loan", others, lenderMoolah, first, 0, 802_812, lista(983_227) + listaRead, reckoned},
		{"Lista, further loan", others, lenderMoolah, further, 0, 752_596, lista(933_060) + listaRead, reckoned},

		{"Venus, part back", others, lenderVenus, partBack, 0, 1_340_042, 2_051_731, measured},
		{"Venus, whole back, nearly all it frees paid out", others, lenderVenus, wholeBack, 0, 1_274_309, 2_795_883, measured},
		{"Venus, pledge freed, more of it than a new loan may give", others, lenderVenus, pledge, 0, 1_283_895, 3_174_960, measured},
		{"Venus, first loan beside a small rest of a pledge", others, lenderVenus, first, 0, 1_723_784, 3_169_125, measured},
		{"Venus, further loan beside a freed pledge", others, lenderVenus, further, 0, 1_498_078, 2_953_232, measured},
		{"Venus, whole back, first loan", others, lenderVenus, wholeBack, first, 2_435_470, 3_998_117, measured},
		{"Venus, pledge freed, first loan, less room for it than the pledge", others, lenderVenus, pledge, first, 2_577_008, 4_485_141, measured},
		{"Venus, pledge freed, further loan, the same", others, lenderVenus, pledge, further, 2_465_807, 4_271_933, measured},
		// not reached in the sweep: 3,306,247 without that interest and with a receiver that held the token, and what the two
		// added to a crossing
		{"Venus, whole back, further loan", others, lenderVenus, wholeBack, further, 2_121_266, 3_306_247 + 107_495 + 17_100, reckoned},

		// from its own tokens by its own swap, without a lender's read and behind one
		{"Ethereum, all the pool holds of the output", eth, noLender, stepOpNone, 0, 276_288, 380_041, measured},
		{"BNB Chain, the same", others, noLender, stepOpNone, 0, 232_749, 301_242, measured},
		// each of these three costs the least where new loans are shut
		{"Morpho Blue, a small rest of a pledge left", others, lenderMorphoBlue, stepOpNone, 0, 291_621, 480_000 + poolToFill, measured},
		{"Aave V3, the same", others, lenderAaveV3, stepOpNone, 0, 461_928, 740_000 + poolToFill, measured},
		{"Venus, the same, its first price source late", others, lenderVenus, stepOpNone, 0, 814_876, 1_657_870, measured},
		// the last term is what a swap needs over one that differs in that read alone
		{"Lista, BTCB bought", others, lenderMoolah, stepOpNone, 0, 441_688, 711_000 + poolToFill + 370_000, reckoned},
	} {
		charge, limit := int64(0), gasLimitOf([]uint8{m.kind})
		switch {
		case m.kind == noLender:
			charge, limit = m.g.ownRoute, gasLimitOf([]uint8{})
		case m.first == stepOpNone:
			charge = m.g.ownReadGas(m.kind)
		case m.second == 0:
			charge = chargeOf(m.g, m.kind, m.first, stepOpNone)
		default:
			charge = chargeOf(m.g, m.kind, m.first, m.second)
		}
		assert.LessOrEqual(t, charge, m.cost, "%s: charged more than it costs", m.name)
		if m.first != stepOpNone || m.kind == noLender || m.kind == lenderMoolah {
			assert.Less(t, m.cost, charge+5_000, "%s: far under what it costs", m.name)
		} else { // the pool may read its lender without a loan to take there, and Morpho Blue's read isn't charged
			assert.Less(t, m.cost*3, charge*4, "%s: a third over its charge", m.name)
		}
		assert.GreaterOrEqual(t, limit*10, m.need*11, "%s: runs out of gas, or nearly", m.name)
		assert.LessOrEqual(t, m.need*2, charge*5, "%s: needs more than two and a half times its charge", m.name)
	}

	// Two lenders at Morpho Blue on one side, a loan at each and a search at each: reckoned. With many lenders and a debt cap
	// on the pair about 1,831,000, which it holds without the tenth.
	twoMorpho := gasLimitOf([]uint8{lenderMorphoBlue}) + readGasLimit(lenderMorphoBlue)
	assert.GreaterOrEqual(t, twoMorpho*10, (1_084_886+2*morphoSearch)*11)
	assert.GreaterOrEqual(t, twoMorpho, int64(1_831_000))
	// a safety hook that reads the pool's worth reads each of its tokens, 64 at most: about 32,000 a token past the second
	assert.GreaterOrEqual(t, gasLimitHook*10, int64(211_309+62*32_000)*11)
	// Lista's two steps aren't measured, nor any of Aave V4's (kind 16): twice the dearest one, a quarter over Aave V3's
	assert.GreaterOrEqual(t, gasLimitOf([]uint8{lenderMoolah})*10, 2*(lista(983_227)+listaRead)*11)
	assert.GreaterOrEqual(t, gasLimitOf([]uint8{16})*10, 2*(1_280_000*5/4+poolToFill)*11)
	// a fee door's own cost, on forks
	assert.LessOrEqual(t, gasFeeDoor, int64(50_124))
	assert.GreaterOrEqual(t, gasLimitFeeDoor*10, int64(50_396)*11)
}

// Whatever a swap is charged, its lenders' gas limit holds it, and two steps never cost less than either alone.
func TestLimitsHoldTheCharges(t *testing.T) {
	kinds := []uint8{lenderMorphoBlue, lenderAaveV3, lenderVenus, lenderMoolah, lenderMorphoProof, lenderAaveV4, 40}
	for _, chain := range []valueobject.ChainID{valueobject.ChainIDEthereum, valueobject.ChainIDBase, valueobject.ChainIDBSC} {
		g := stepGasOn(chain)
		assert.LessOrEqual(t, max(gasPlain, g.custody, g.ownRoute), gasLimitOf([]uint8{}))
		for _, kind := range kinds {
			limit := gasLimitOf([]uint8{kind})
			assert.LessOrEqual(t, limit, gasLimitMax)
			assert.LessOrEqual(t, max(g.custody, g.ownRoute, g.ownReadGas(kind), g.flatGas(kind)), limit)
			assert.LessOrEqual(t, defaultStepGasTable.ownReadGas(kind)-gasOwnRoute, readGasLimit(kind))
			for a := stepOpRepayPartial; a <= stepOpBorrowOwing; a++ {
				if kind != lenderMoolah { // no loan of it is quoted at a pool without swapSteps
					assert.LessOrEqual(t, g.flatGas(kind), chargeOf(&g, kind, a, stepOpNone), "kind %d", kind)
				}
				for b := stepOpRepayPartial; b <= stepOpBorrowOwing; b++ {
					for _, other := range kinds {
						two := chargeOfTwo(&g, stepDesc{op: a, kind: kind}, stepDesc{op: b, kind: other})
						assert.Greater(t, two, max(chargeOf(&g, kind, a, stepOpNone), chargeOf(&g, other, b, stepOpNone)))
						assert.LessOrEqual(t, two, gasLimitOf([]uint8{kind, other}), "kinds %d, %d: %d then %d", kind, other, a, b)
					}
				}
			}
		}
	}
}

// A pool can read every lender of both its pairs for a step at one of them, and a limit holds one lender a pair, of the
// step's own kind. So a further one, or one of a dearer kind, adds what its read can take to the limit, at a pool with
// swapSteps or without. The kind isn't known before the step is named: the cheapest is taken as held.
func TestAFurtherLenderOnAPairAddsItsReadToTheLimit(t *testing.T) {
	for _, c := range []struct {
		name    string
		lenders []fakeLender
		pairs   []uint8
		more    int64
	}{
		{"one", []fakeLender{{0, 1, lenderVenus}}, []uint8{0}, 0},
		{"one on each pair, of one kind", []fakeLender{{0, 1, lenderVenus}, {1, 0, lenderVenus}}, []uint8{0, 1}, 0},
		{"one on each pair, of two kinds", []fakeLender{{0, 1, lenderMorphoBlue}, {1, 0, lenderAaveV3}}, []uint8{0, 1},
			380_000 - 90_000},
		{"the same, the other way round", []fakeLender{{0, 1, lenderVenus}, {1, 0, lenderMoolah}}, []uint8{0, 1},
			1_370_000 - 850_000},
		{"two on one pair, a dearer one on the other", []fakeLender{{0, 1, lenderMorphoBlue}, {0, 1, lenderMorphoBlue},
			{1, 0, lenderAaveV3}}, []uint8{0, 0, 1}, 380_000},
		{"two at Morpho Blue", []fakeLender{{0, 1, lenderMorphoBlue}, {0, 1, lenderMorphoBlue}}, []uint8{0, 0},
			90_000},
		{"Morpho Blue, then Aave V3", []fakeLender{{0, 1, lenderMorphoBlue}, {0, 1, lenderAaveV3}}, []uint8{0, 0},
			380_000},
		{"Aave V3, then Morpho Blue", []fakeLender{{0, 1, lenderAaveV3}, {0, 1, lenderMorphoBlue}}, []uint8{0, 0},
			380_000},
		{"three, and another pair's two", []fakeLender{{0, 1, lenderMorphoBlue}, {0, 1, lenderAaveV3}, {0, 1, lenderVenus},
			{1, 0, lenderMorphoBlue}, {1, 0, lenderMorphoBlue}}, []uint8{0, 0, 0, 1, 1},
			90_000 + 380_000 + 1_370_000},
		{"Morpho Blue, then one that isn't known", []fakeLender{{0, 1, lenderMorphoBlue}, {0, 1, 40}}, []uint8{0, 0}, 1_370_000},
		{"a further one of another pair of tokens", []fakeLender{{0, 1, lenderMorphoBlue}, {2, 1, lenderVenus}}, []uint8{0, 1}, 0},
	} {
		t.Run(c.name, func(t *testing.T) {
			views := [][]byte{packOut(fakePoolABI, "venueCount", big.NewInt(int64(len(c.lenders))))}
			for i, l := range c.lenders {
				info := l.info()
				info[32+31] = c.pairs[i]
				views = append(views, info)
			}
			_, _, more := defaultStepGasTable.routable(views, 0, 1)
			assert.Equal(t, c.more, more)
			steps := &stepRead{}
			for dir := range 2 {
				_, _, more = defaultStepGasTable.routableLenders(views, 0, 1, steps, dir)
				assert.Equal(t, c.more, more)
				assert.False(t, steps.incomplete[dir])
			}
		})
	}
}

// Two steps at Morpho Blue and Aave V3 are charged by their order: the least that each took at a pool on a copy of Base,
// as a fill of it. A pair of steps without a figure there, or at any other two kinds, is the dearer one and gasSecondStep.
func TestTwoStepsOverTwoKindsAreChargedByTheirOrder(t *testing.T) {
	const morpho, aave = lenderMorphoBlue, lenderAaveV3
	at := func(op, kind uint8) stepDesc { return stepDesc{op: op, kind: kind} }
	for _, c := range []struct {
		first, second uint8 // the operations
		kinds         [2]uint8
		used          int64 // at the pool
	}{
		{stepOpRepayFullAndFree, stepOpBorrowFirst, [2]uint8{morpho, aave}, 1_010_734},
		{stepOpRepayFullAndFree, stepOpBorrowFirst, [2]uint8{aave, morpho}, 934_926},
		{stepOpFreeZeroDebtPledge, stepOpBorrowFirst, [2]uint8{morpho, aave}, 1_100_681},
		{stepOpFreeZeroDebtPledge, stepOpBorrowFirst, [2]uint8{aave, morpho}, 940_827},
		{stepOpBorrowFirst, stepOpBorrowFirst, [2]uint8{morpho, aave}, 1_142_148},
		{stepOpBorrowFirst, stepOpBorrowFirst, [2]uint8{aave, morpho}, 1_203_731},
		{stepOpRepayFullAndFree, stepOpRepayFullAndFree, [2]uint8{morpho, aave}, 860_623},
		{stepOpRepayFullAndFree, stepOpRepayFullAndFree, [2]uint8{aave, morpho}, 867_441},
	} {
		for _, g := range []*stepGasTable{&onEthereum, &defaultStepGasTable} {
			charge, cost := chargeOfTwo(g, at(c.first, c.kinds[0]), at(c.second, c.kinds[1])), c.used+poolToFill
			assert.LessOrEqual(t, charge, cost, "%v", c)
			assert.Less(t, cost, charge+5_000, "%v", c)
			// 7 is of Aave V3's family
			assert.Equal(t, charge, chargeOfTwo(g, at(c.first, c.kinds[0]*7), at(c.second, c.kinds[1]*7)), "%v", c)
		}
	}
	assert.Equal(t, gasAave1StepBorrowFirst+gasSecondStep,
		chargeOfTwo(&defaultStepGasTable, at(stepOpBorrowOwing, morpho), at(stepOpBorrowFirst, aave)))
}

// A pair with lenders of several kinds has the highest of their limits, and the reads of the lenders that a step leaves on
// top. At Morpho Blue and Aave V3 it holds the need of the dearest fill measured on a copy of Base: where both lend one
// token and Aave V3 the other as well, that of both ways at both. On top come the searches for the largest loan, one a loan,
// which are reckoned. With Lista the whole need is reckoned: twice its dearest step.
func TestLendersOfTwoKindsHaveTheHigherLimit(t *testing.T) {
	const (
		eachWay, oneSide, bothSides int64 = 1_324_462 + poolToFill, 1_463_476 + poolToFill, 1_636_766 + poolToFill
		withLista                   int64 = 2 * 1_542_323
	)
	require.Equal(t, [3]int64{1_339_049, 1_478_063, 1_651_353}, [3]int64{eachWay, oneSide, bothSides})
	usdc := func(kind uint8) fakeLender { return fakeLender{0, 1, kind} } // by what they lend
	weth := func(kind uint8) fakeLender { return fakeLender{1, 0, kind} }
	const morpho, aave, lista = lenderMorphoBlue, lenderAaveV3, lenderMoolah
	for _, c := range []struct {
		name        string
		lenders     []fakeLender
		limit, need int64
	}{
		{"Morpho Blue one way, Aave V3 the other", []fakeLender{usdc(morpho), weth(aave)}, 2_140_000,
			eachWay + morphoSearch},
		{"both on one side", []fakeLender{usdc(morpho), usdc(aave)}, 2_230_000, oneSide + morphoSearch + aaveSearch},
		{"both on one side, Morpho Blue the other way", []fakeLender{usdc(morpho), usdc(aave), weth(morpho)}, 2_230_000,
			oneSide + readGasLimit(morpho) + morphoSearch + aaveSearch}, // reckoned from the two measured
		{"both on one side, Aave V3 the other way", []fakeLender{usdc(morpho), usdc(aave), weth(aave)}, 2_520_000,
			bothSides + morphoSearch + aaveSearch},
		{"both on both sides", []fakeLender{usdc(morpho), usdc(aave), weth(morpho), weth(aave)}, 2_610_000,
			bothSides + morphoSearch + aaveSearch},
		{"Lista one way, Morpho Blue the other", []fakeLender{usdc(lista), weth(morpho)}, 4_160_000, withLista + morphoSearch},
		{"Lista one way, Aave V3 the other", []fakeLender{usdc(lista), weth(aave)}, 3_870_000, withLista + aaveSearch},
		{"Lista beside Morpho Blue", []fakeLender{usdc(lista), usdc(morpho)}, 4_250_000, withLista + morphoSearch},
		{"Lista beside Aave V3", []fakeLender{usdc(lista), usdc(aave)}, 4_250_000, withLista + aaveSearch},
	} {
		for range 2 {
			slices.Reverse(c.lenders) // in whatever order the pool names them
			views := [][]byte{packOut(fakePoolABI, "venueCount", big.NewInt(int64(len(c.lenders))))}
			for _, l := range c.lenders {
				views = append(views, l.info())
			}
			_, kinds, more := defaultStepGasTable.routableLenders(views, 0, 1, &stepRead{}, 0)
			assert.Equal(t, c.limit, gasLimitOf(kinds)+more, c.name)
			assert.GreaterOrEqual(t, c.limit*10, c.need*11, c.name)
		}
	}
	for _, kind := range []uint8{lenderVenus, lenderMorphoProof, 40} {
		assert.Equal(t, gasLimitMax, gasLimitOf([]uint8{morpho, kind, aave}), "kind %d", kind)
	}
}

// Every size of every listing leaves with the gas to give it, at least its own Gas, and GasLimit reads it from the quote
// as the simulator hands it out or behind a pointer. What it can't read as this source's gets the largest limit.
func TestEveryQuoteSaysTheGasToGiveIt(t *testing.T) {
	quotes := func(p entity.Pool, limit int64) {
		t.Helper()
		sim, err := NewPoolSimulator(pool.FactoryParams{EntityPool: p})
		require.NoError(t, err)
		n := 0
		for dir := range 2 {
			for _, x := range sim.curves[dir].x {
				res, err := calc(sim, sim.Info.Tokens[dir], sim.Info.Tokens[1-dir], x.ToBig(), nil)
				require.NoError(t, err)
				info := res.SwapInfo.(SwapInfo)
				assert.Equal(t, limit, GasLimit(info))
				assert.Equal(t, limit, GasLimit(&info))
				assert.GreaterOrEqual(t, limit, res.Gas)
				n++
			}
		}
		assert.Positive(t, n)
	}
	for _, rig := range hookRigs {
		quotes(rig(t).refresh(1), gasLimitOwn)
	}
	for _, kind := range []uint8{lenderMorphoBlue, lenderAaveV3, lenderVenus, 16} {
		chain := creditChain()
		lentBy(chain, fakeLender{0, 1, kind})
		p, _, _ := creditTrack(t, chain, false)
		quotes(p, gasLimitOf([]uint8{kind}))
	}
	chain := creditChain()
	lentBy(chain)
	p, _, _ := creditTrack(t, chain, false)
	quotes(p, gasLimitOwn)
	quotes(creditPool(t, 2, func(e *Extra) { e.LimitOver = 5 }), gasLimitMax+5) // a state that names none

	for _, unset := range []any{(*SwapInfo)(nil), SwapInfo{}, &SwapInfo{Routed: true}, SwapInfo{GasLimit: -1}} {
		assert.Equal(t, gasLimitMax, GasLimit(unset), "%#v", unset)
	}
	for _, other := range []any{nil, struct{ GasLimit int64 }{7}, map[string]any{"gasLimit": 7}, 7} {
		assert.Zero(t, GasLimit(other), "%#v: another source's swap", other)
	}
}
