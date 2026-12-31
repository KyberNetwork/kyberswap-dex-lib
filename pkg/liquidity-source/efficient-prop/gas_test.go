package efficientprop

import (
	"math/big"
	"slices"
	"strings"
	"testing"
	"unicode"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/valueobject"
)

// All figures here are KyberSwap's: a call of the adapter, without its transaction's base. A class has two.
//   - cost: what its least fill used after refunds, the first of its pool and lender in the block, to a receiver that
//     held some of the token before. Venus's are less 62,000 to 65,105, and 105,198 for two steps, so they lie a little
//     under today's.
//   - need: the least gas in hand that its dearest fill went through with.

// poolToFill turns the gas of a transaction to the pool itself into a fill's: the front and the adapter add 38,087, read
// from Base's receipts, and the transaction's own 23,500 (21,000 and about 2,500 of calldata) isn't a fill's.
const poolToFill int64 = 38_087 - 23_500

// The gas limits of a swap that can take two steps.
const (
	twoAtMorpho int64 = 2_500_000
	twoAtAave   int64 = 2_900_000
	twoAtLista  int64 = 4_500_000
)

// chargeOf is what a swap of these steps at a lender of kind is charged; second is stepOpNone for one step.
func chargeOf(g *stepGasTable, kind, first, second uint8) int64 {
	p := swapStepPlan{status: stepStatusFillable, poolPath: stepPathLender, stepCount: 1,
		step1: stepDesc{op: first, kind: kind}, step2: noStepDesc}
	if second != stepOpNone {
		return chargeOfTwo(g, p.step1, stepDesc{op: second, kind: kind})
	}
	return g.gasForPlan(p, []uint8{kind})
}

// chargeOfTwo is the same through two lenders, whose kinds may differ.
func chargeOfTwo(g *stepGasTable, first, second stepDesc) int64 {
	return g.gasForPlan(swapStepPlan{status: stepStatusFillable, poolPath: stepPathLender, stepCount: 2, step1: first,
		step2: second}, []uint8{first.kind, second.kind})
}

// Fills the pool pays straight from its own tokens are charged what they cost, Base's the average of two; the dearer
// ones only bound the charge. On forks or Base's own state and, for Arbitrum One and the buy on Base, as they landed.
// Arbitrum One's holds the charge for its data.
func TestAFillFromThePoolsOwnTokensIsChargedWhatItCosts(t *testing.T) {
	for _, c := range []struct {
		name         string
		charge, cost int64
	}{
		{"no credit mode, Ethereum", gasPlain, 111_500},
		{"Ethereum", stepGasOn(valueobject.ChainIDEthereum).custody, 138_167},
		{"BNB Chain", stepGasOn(valueobject.ChainIDBSC).custody, 131_450},
		{"Base, a test pool on its state, the average of two", stepGasOn(valueobject.ChainIDBase).custody, (157_099 + 152_299) / 2},
		{"Base, a buy at WETH/USDC whose receiver held none", stepGasOn(valueobject.ChainIDBase).custody, 203_469},
		{"Arbitrum One", stepGasOn(valueobject.ChainIDArbitrumOne).custody, 168_115},
	} {
		assert.LessOrEqual(t, c.charge, c.cost, c.name)
		assert.Greater(t, c.charge*10, c.cost*7, c.name)
	}
	assert.Equal(t, int64(111_500), gasPlain, "no credit mode")
	assert.Equal(t, int64(138_167), stepGasOn(valueobject.ChainIDEthereum).custody, "Ethereum")
	assert.Equal(t, int64(131_450), stepGasOn(valueobject.ChainIDBSC).custody, "BNB Chain")
	assert.Equal(t, int64(157_099+152_299)/2, stepGasOn(valueobject.ChainIDBase).custody, "Base")
}

// Every other class is charged its cost, and its lender's gas limit holds its need and a tenth. Morpho Blue's costs are
// Ethereum's or Base's, as named, Aave V3's Base's, Aave V4's Ethereum's, the cheapest of four pairs, and Lista's and
// Venus's BNB Chain's, on copies of the chains. Aave V4's needs are the least gas limit of a whole transaction, less
// its 23,500, at the dearest of the four. The needs of Morpho Blue and Aave V3 are of swaps at pools on Base's state
// that lend both ways, given gas in steps of 20,000, but for the ones that say Ethereum, by the front on a copy.
// Venus's are the dearest of a sweep over sizes and over loans, pledges and loan room, on a copy of BNB Chain: its
// first price source late, 50,000 blocks of interest to book, and a receiver that held none of the token.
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

		{"Aave V3, part back", others, lenderAaveV3, partBack, 0, 748_033, 880_000 + poolToFill, measured},
		{"Aave V3, whole back, nearly all it frees paid out", others, lenderAaveV3, wholeBack, 0, 712_921, 1_040_000 + poolToFill, measured},
		{"Aave V3, pledge freed, more of it than a new loan may give", others, lenderAaveV3, pledge, 0, 717_111, 1_100_000 + poolToFill, measured},
		// 1,280,000 where 1,085,694 is used without a pledge there; another pool used 1,110,722
		{"Aave V3, first loan beside a freed pledge", others, lenderAaveV3, first, 0, 779_838, 1_280_000*1_110_722/1_085_694 + poolToFill, reckoned},
		{"Aave V3, further loan, the same", others, lenderAaveV3, further, 0, 698_560, 1_160_000 + poolToFill, reckoned},
		{"Aave V3, whole back, first loan", others, lenderAaveV3, wholeBack, first, 1_199_092, 1_500_000, measured},
		{"Aave V3, pledge freed, first loan, less room for it than the pledge", others, lenderAaveV3, pledge, first, 1_341_941, 1_580_000 + poolToFill, measured},

		{"Aave V4, part back", others, lenderAaveV4, partBack, 0, 849_599 - 23_500, 1_063_564 - 23_500, measured},
		{"Aave V4, whole back", others, lenderAaveV4, wholeBack, 0, 832_937 - 23_500, 1_026_647 - 23_500, measured},
		{"Aave V4, pledge freed", others, lenderAaveV4, pledge, 0, 780_636 - 23_500, 937_435 - 23_500, measured},
		{"Aave V4, first loan", others, lenderAaveV4, first, 0, 987_373 - 23_500, 1_180_478 - 23_500, measured},
		{"Aave V4, further loan", others, lenderAaveV4, further, 0, 911_294 - 23_500, 1_106_083 - 23_500, measured},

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
		{"Venus, the dearest two, with room for what reading its account can take", others, lenderVenus, pledge, first, 2_577_008, 4_669_712, reckoned},
		// not reached in the sweep: 3,306,247 without that interest and with a receiver that held the token, and what the two
		// added to a crossing
		{"Venus, whole back, further loan", others, lenderVenus, wholeBack, further, 2_121_266, 3_306_247 + 107_495 + 17_100, reckoned},

		// from its own tokens by its own swap, without a lender's read and behind one
		{"Ethereum, all the pool holds of the output", eth, noLender, stepOpNone, 0, 276_288, 380_041, measured},
		{"BNB Chain, the same", others, noLender, stepOpNone, 0, 232_749, 301_242, measured},
		// Morpho Blue's and Venus's cost the least where new loans are shut
		{"Morpho Blue, a small rest of a pledge left", others, lenderMorphoBlue, stepOpNone, 0, 291_621, 480_000 + poolToFill, measured},
		// a dearer fill's need, which is below
		{"Aave V3, a payback as the next larger size", others, lenderAaveV3, stepOpNone, 0, 391_240, 740_000 + poolToFill, reckoned},
		{"Venus, a small rest of a pledge left, its first price source late", others, lenderVenus, stepOpNone, 0, 814_876, 1_657_870, measured},
		// the last term is what a swap needs over one that differs in that read alone
		{"Lista, the base token bought", others, lenderMoolah, stepOpNone, 0, 441_688, 711_000 + poolToFill + 370_000, reckoned},
	} {
		charge, limit := int64(0), gasLimitOf([]uint8{m.kind}, m.second != 0)
		switch {
		case m.kind == noLender:
			charge, limit = m.g.ownRoute, gasLimitOf([]uint8{}, true)
		case m.first == stepOpNone:
			charge = m.g.ownReadGas(m.kind)
		case m.second == 0:
			charge = chargeOf(m.g, m.kind, m.first, stepOpNone)
		default:
			charge = chargeOf(m.g, m.kind, m.first, m.second)
		}
		assert.LessOrEqual(t, charge, m.cost, "%s: charged more than it costs", m.name)
		assert.Equal(t, m.cost, charge, "%s: charged other than it costs", m.name)
		assert.GreaterOrEqual(t, limit*10, m.need*11, "%s: runs out of gas, or nearly", m.name)
		assert.LessOrEqual(t, m.need*2, charge*5, "%s: needs more than two and a half times its charge", m.name)
	}

	// Behind Aave V3's read two kinds of fill were measured on Base's state, and nothing that the pool answers tells them
	// apart: 391,240 with a payback as the next larger size, 461,928 with a small rest of a pledge left and new loans shut.
	// The lesser one's cost is charged, so that no fill is charged more than it costs.
	assert.Equal(t, min(int64(391_240), 461_928), others.ownReadGas(lenderAaveV3))
	// Ethereum's behind Morpho Blue's read wasn't measured, and is charged as one without
	assert.Equal(t, eth.ownRoute, eth.ownReadGas(lenderMorphoBlue))

	// a safety hook that reads the pool's worth reads each of its tokens, 64 at most: at a plain price feed about 32,000 a
	// token past the second
	assert.GreaterOrEqual(t, gasLimitHook*10, int64(211_309+62*32_000)*11)
	// a fee door's own cost, the average of two on forks
	assert.Equal(t, int64(50_124+50_396)/2, gasFeeDoor)
	assert.GreaterOrEqual(t, gasLimitFeeDoor*10, int64(50_396)*11)
}

// Whatever a swap is charged, its lenders' gas limit holds it, and two steps never cost less than either alone.
func TestLimitsHoldTheCharges(t *testing.T) {
	kinds := []uint8{lenderMorphoBlue, lenderAaveV3, lenderVenus, lenderMoolah, lenderMorphoProof, lenderAaveV4, 40}
	for _, chain := range []valueobject.ChainID{valueobject.ChainIDEthereum, valueobject.ChainIDBase, valueobject.ChainIDBSC} {
		g := stepGasOn(chain)
		assert.LessOrEqual(t, max(gasPlain, g.custody, g.ownRoute), gasLimitOf([]uint8{}, true))
		for _, kind := range kinds {
			limit := gasLimitOf([]uint8{kind}, true)
			assert.LessOrEqual(t, limit, gasLimitMax)
			assert.LessOrEqual(t, max(g.custody, g.ownRoute, g.ownReadGas(kind), g.flatGas(kind)), limit)
			assert.LessOrEqual(t, defaultStepGasTable.ownReadGas(kind)-gasOwnRoute, readGasLimit(kind))
			for a := stepOpRepayPartial; a <= stepOpBorrowOwing; a++ {
				assert.LessOrEqual(t, g.flatGas(kind), chargeOf(&g, kind, a, stepOpNone), "kind %d", kind)
				for b := stepOpRepayPartial; b <= stepOpBorrowOwing; b++ {
					for _, other := range kinds {
						two := chargeOfTwo(&g, stepDesc{op: a, kind: kind}, stepDesc{op: b, kind: other})
						assert.Greater(t, two, max(chargeOf(&g, kind, a, stepOpNone), chargeOf(&g, other, b, stepOpNone)))
						assert.LessOrEqual(t, two, gasLimitOf([]uint8{kind, other}, true), "kinds %d, %d: %d then %d", kind, other, a, b)
					}
				}
			}
		}
	}
}

// lendersOf are the pool's answers of the lenders named, a letter each, a small one fenced off: those of one pair, which
// lend the token that those of the other take.
func lendersOf(oneSide, otherSide string) [][]byte {
	kinds := map[rune]uint8{'M': lenderMorphoBlue, 'A': lenderAaveV3, 'V': lenderVenus, 'L': lenderMoolah, 'F': 16, 'U': 40}
	views := [][]byte{packOut(fakePoolABI, "venueCount", big.NewInt(int64(len(oneSide)+len(otherSide))))}
	for pair, side := range []string{oneSide, otherSide} {
		for _, name := range side {
			info := fakeLender{uint8(pair), 1 - uint8(pair), kinds[unicode.ToUpper(name)]}.info()
			info[32+31] = uint8(pair)
			if unicode.IsLower(name) {
				info[5*32+31] |= lenderFenced
			}
			views = append(views, info)
		}
	}
	return views
}

// The limit holds what a swap needs, whatever lenders stand on the pair's two sides, fenced off ones among them. The needs
// are reckoned: the dearest fills measured, a loan whose size the pool looks for twice, room for what reading a lender's
// account can take, a price read over another token's, and a debt cap where a pair has several lenders.
func TestTheLimitHoldsWhatThePairsLendersNeed(t *testing.T) {
	for _, c := range []struct {
		name               string
		two                bool
		oneSide, otherSide string
		need, limit        int64
	}{
		{"none", true, "", "", 380_041, 550_000},
		{"Morpho Blue", false, "", "M", 1_346_243, 1_615_492},
		{"Morpho Blue each way", false, "M", "M", 1_346_243, 1_615_492},
		{"Aave V3", false, "", "A", 1_773_094, 2_500_000},
		{"Aave V3 each way", false, "A", "A", 2_021_795, 2_500_000},
		{"Morpho Blue one way, Aave V3 the other", false, "M", "A", 2_205_350, 2_500_000},
		{"Lista each way", false, "L", "L", 1_655_923, 2_500_000},
		{"Aave V3 one way, Aave V4 the other", false, "A", "F", 2_059_388, 2_500_000},
		{"Venus each way", false, "V", "V", 3_359_532, 4_200_000},
		{"Morpho Blue one way, Venus the other", false, "M", "V", 3_746_615, 4_200_000},
		{"two steps at Morpho Blue", true, "M", "M", 2_137_898, 2_500_000},
		{"two steps at Aave V3", true, "A", "A", 2_431_687, 2_900_000},
		{"two steps at Morpho Blue and Aave V3", true, "M", "A", 2_527_262, 2_900_000},
		{"two steps at Lista", true, "L", "L", 3_089_803, 4_500_000},
		{"two steps at Morpho Blue and Lista", true, "M", "L", 4_005_914, 4_500_000},
		{"two steps at Morpho Blue and Aave V4", true, "M", "F", 4_150_441, 4_500_000},
		{"two steps at Venus", true, "V", "V", 4_854_283, 5_650_000},
		{"two steps at Aave V3 and Venus", true, "A", "V", 5_089_319, 5_650_000},
		{"two at Morpho Blue", true, "M", "MM", 2_446_796, 3_265_000},
		{"two at Aave V3", true, "A", "AA", 3_660_546, 4_100_000},
		{"both on one side", true, "A", "MA", 3_230_962, 4_100_000},
		{"both on both sides", true, "MA", "MA", 3_396_698, 4_700_000},
		{"two at Aave V3 beside Morpho Blue", true, "M", "AA", 3_704_701, 4_100_000},
		{"two at Venus", true, "V", "VV", 6_247_884, 7_620_000},
		{"Morpho Blue, one fenced", false, "M", "Mm", 1_634_542, 2_380_492},
		{"Aave V3, one fenced", false, "A", "Aa", 2_715_194, 3_700_000},
		{"Lista, one fenced", false, "L", "Ll", 2_474_223, 3_950_000},
		{"Aave V4, one fenced", false, "F", "Ff", 2_628_988, 3_950_000},
		{"Venus, one fenced", false, "V", "Vv", 4_742_831, 6_170_000},
		{"Venus fenced beside Morpho Blue", false, "M", "Mv", 2_729_542, 3_585_492},
		{"two steps, Aave V3 fenced beside it", true, "A", "Aa", 3_135_387, 4_100_000},
		{"two steps, Venus fenced beside it", true, "V", "Vv", 6_247_884, 7_620_000},
		{"ten at Morpho Blue", true, "", strings.Repeat("M", 10), 3_646_796, 4_585_000},
		{"the most at Morpho Blue", true, "", strings.Repeat("M", 64), 11_746_796, 13_495_000},
	} {
		views := lendersOf(c.oneSide, c.otherSide)
		for range 2 {
			slices.Reverse(views[1:]) // in whatever order the pool names them
			for dir := range 2 {
				steps := &stepRead{caps: stepCaps{valid: [2]bool{true, true}, maxPoolSteps: [2]uint8{1, 1}}}
				if c.two {
					steps.caps.maxPoolSteps[1-dir] = 2 // the other side's step counts too
				}
				_, _, limit := defaultStepGasTable.routableLenders(views, uint8(dir), 1-uint8(dir), steps, dir)
				assert.Equal(t, c.limit, limit, c.name)
			}
		}
		assert.GreaterOrEqual(t, c.limit, c.need, c.name)
		if len(c.otherSide) < 2 && (c.oneSide == "" || c.oneSide == c.otherSide) { // one kind, one lender a side
			assert.GreaterOrEqual(t, c.limit*10, c.need*11, c.name)
		}
	}
	// the most that one more lender's read takes, reckoned too: Aave V3's is held without the whole tenth
	assert.GreaterOrEqual(t, readGasLimit(lenderMorphoBlue)*10, int64(150_000)*11)
	assert.GreaterOrEqual(t, readGasLimit(lenderAaveV3), int64(555_100))
}

// What isn't known counts as the dearest: a side that doesn't say how many steps it takes as two, a lender of a kind not
// known as Venus, and one that can't be read as such a lender beside all the others.
func TestALimitCountsWhatIsNotKnownAsTheDearest(t *testing.T) {
	limit := func(views [][]byte, steps *stepRead) int64 {
		_, _, limit := defaultStepGasTable.routableLenders(views, 0, 1, steps, 0)
		return limit
	}
	one := func() *stepRead {
		return &stepRead{caps: stepCaps{valid: [2]bool{true, true}, maxPoolSteps: [2]uint8{1, 0}}}
	}
	morpho, unread := lendersOf("M", "M"), lendersOf("M", "M")
	unread[2] = nil
	silent := one()
	silent.caps.valid[1] = false
	assert.Equal(t, int64(1_615_492), limit(morpho, one()))
	assert.Equal(t, int64(2_500_000), limit(morpho, silent))
	assert.Equal(t, int64(2_500_000), limit(morpho, nil), "a pool without swapSteps")
	assert.Equal(t, int64(4_200_000+1_370_000), limit(unread, one()))
	assert.Equal(t, int64(4_200_000), limit(lendersOf("M", "U"), one()))
	assert.Equal(t, int64(4_200_000), limit(nil, one()))
	assert.Equal(t, int64(4_200_000), limit([][]byte{nil}, one()))
	assert.Equal(t, int64(550_000), limit(lendersOf("", ""), one()))
	assert.Equal(t, int64(550_000+165_000), limit(lendersOf("m", ""), one()), "every lender of a pair is shut: no step at one")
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
			assert.Equal(t, cost, charge, "%v", c)
			// 7 is of Aave V3's family
			assert.Equal(t, charge, chargeOfTwo(g, at(c.first, c.kinds[0]*7), at(c.second, c.kinds[1]*7)), "%v", c)
		}
	}
	assert.Equal(t, gasAave1StepBorrowFirst+gasSecondStep,
		chargeOfTwo(&defaultStepGasTable, at(stepOpBorrowOwing, morpho), at(stepOpBorrowFirst, aave)))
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
		quotes(p, gasLimitOf([]uint8{kind}, true))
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
