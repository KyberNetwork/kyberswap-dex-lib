package efficientprop

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

// fillsMeasured are the fills this source's gas is set from, each the first of its pool and its lender in its block,
// through KyberSwap's adapter with the executor keeping one unit of the input: by pool, the figure its class is charged
// (from its own tokens, straight or by way of its own swap, or by its credit route, through a lender with no figure of
// its own or through Venus), least the least any of them cost, and dearest the most any had to be given, before
// refunds.
var fillsMeasured = []struct {
	pool                   string
	charge, least, dearest int64
}{
	{"Ethereum, a stored price", gasCustody, 117_323, 137_676},
	{"Ethereum, a stored price, all the pool holds of the output", gasCustody, 112_523, 120_123},
	{"Ethereum, a price print", gasCustody, 127_976, 162_635},
	{"Ethereum, credit mode 2", gasCustody, 140_958, 190_498},
	{"BNB Chain, credit mode 2", gasCustody, 131_418, 190_254},
	{"Ethereum, one safety hook", gasCustody, 295_458, 401_807},
	{"Ethereum, three safety hooks", gasCustody, 341_716, 532_931},
	{"Ethereum, a fork's pool and the live one, its own tokens by its own swap", gasOwnRoute, 276_367, 314_335},
	{"Ethereum, the same two, all the pool holds of the output", gasOwnRoute, 286_885, 380_041},
	{"BNB Chain, its own tokens by its own swap", gasOwnRoute, 239_280, 248_647},
	{"BNB Chain, the same, no cap a swap and no proxy token", gasOwnRoute, 232_581, 236_219},
	{"BNB Chain, the same, all the pool holds of the output, Venus read", gasOwnRoute, 1_220_404, 1_228_021},
	{"Ethereum, Morpho Blue", gasRoute, 498_340, 675_820},
	{"Ethereum, Morpho Blue, no debt, all the collateral taken back", gasRoute, 444_972, 462_172},
	{"Ethereum, Morpho Blue, the same, the lender paying the taker", gasRoute, 443_192, 455_592},
	{"Ethereum, Morpho Blue, three safety hooks", gasRoute, 608_418, 845_730},
	{"BNB Chain, Venus", gasVenus, 1_355_579, 2_315_263},
}

// A fill is charged under the least any of its class cost, by 2 % at most but through Venus, so no charge stands above
// what a route pays for its first fill of a pool in a block, and the limit a listing that may route carries is over
// what the dearest fill had to be given: a later change of either, or a fill measured outside them, fails here.
func TestTheChargesAndTheLimitHoldEveryFillMeasured(t *testing.T) {
	least := map[int64]int64{}
	for _, m := range fillsMeasured {
		assert.LessOrEqual(t, m.charge, m.least, "%s: the charge is above its least fill", m.pool)
		assert.GreaterOrEqual(t, gasLimitRoute, m.dearest, "%s: the limit is under its dearest fill", m.pool)
		if v, ok := least[m.charge]; !ok || m.least < v {
			least[m.charge] = m.least
		}
	}
	assert.GreaterOrEqual(t, gasCustody, least[gasCustody]*98/100, "far under the least fill from a pool's own tokens")
	assert.GreaterOrEqual(t, gasOwnRoute, least[gasOwnRoute]*98/100, "far under the least fill of them by the pool's swap")
	assert.GreaterOrEqual(t, gasRoute, least[gasRoute]*98/100, "far under the least fill through any other lender")
}

const (
	venusLoanAdjustment  int64 = 62_000
	venusRepayAdjustment int64 = 65_105
	venusCrossAdjustment int64 = 105_198
	txIntrinsicEst       int64 = 23_500 // 21,000 base tx + ~2,500 calldata
)

// The charge uses the net leg cost. The limit covers the full call before refunds.
var venusTwoStepMeasured = []struct {
	name                   string
	charge, least, dearest int64
}{
	{"BNB Chain, Venus two-step crossing, USDT loan to USDC borrow", gasVenus2Step, 2_655_913 - venusCrossAdjustment - txIntrinsicEst, 3_278_368},
	{"BNB Chain, Venus two-step crossing, USDC loan to USDT borrow", gasVenus2Step, 2_582_312 - venusCrossAdjustment - txIntrinsicEst, 3_191_210},
	{"BNB Chain, Venus two-step crossing, 50,000 blocks of interest to book", gasVenus2Step, 2_735_457 - venusCrossAdjustment - txIntrinsicEst, 3_385_863},
	{"BNB Chain, Venus two-step crossing, real state", gasVenus2Step, 2_564_168 - venusCrossAdjustment - txIntrinsicEst, 3_009_000},
}

func TestVenusTwoStepChargesAndLimitHoldMeasured(t *testing.T) {
	var minLeast int64
	for _, m := range venusTwoStepMeasured {
		assert.LessOrEqual(t, m.charge, m.least, "%s: charge above measured receipt gas", m.name)
		assert.GreaterOrEqual(t, gasLimitVenus2Step, m.dearest, "%s: limit under measured passing limit", m.name)
		if minLeast == 0 || m.least < minLeast {
			minLeast = m.least
		}
	}
	assert.GreaterOrEqual(t, gasVenus2Step, minLeast*98/100, "far under the least measured two-step Venus crossing")
	// 3,835,000 is what the first crossing needed where Venus's first price source was late. No fill was measured with a late
	// source and that interest together. Their sum has to fit with a tenth to spare, for the calls a router adds around.
	const late, interest int64 = 3_835_000 - 3_278_368, 3_385_863
	assert.GreaterOrEqual(t, gasLimitVenus2Step, (interest+late)*11/10, "the limit is too near the dearest crossing")
	assert.Equal(t, int64(4_500_000), gasLimitVenus2Step)
}

// Net one-step costs and passing call limits. The Venus partial repayment
// shares the collateral release bound.
var oneStepMeasured = []struct {
	name                   string
	charge, least, dearest int64
}{
	{"Morpho Blue, op 1 partial repay", gasMorpho1StepRepayPartial, 518_596 - txIntrinsicEst, 593_895},
	{"Morpho Blue, op 2 full repay and free", gasMorpho1StepRepayFull, 544_577 - txIntrinsicEst, 611_327},
	{"Morpho Blue, op 3 free zero-debt pledge", gasMorpho1StepFreePledge, 443_192, 455_592},
	{"Morpho Blue, op 4 first loan", gasMorpho1StepBorrowFirst, 587_193 - txIntrinsicEst, 657_812},
	{"Morpho Blue, op 5 further loan", gasMorpho1StepBorrowOwing, 598_001 - txIntrinsicEst, 669_433},
	{"Venus, op 1 partial repay (bounded under op 3)", gasVenus1StepRepayPartial, 1_355_579 - venusRepayAdjustment, 2_315_263},
	{"Venus, op 2 full repay and free", gasVenus1StepRepayFull, 1_384_647 - venusRepayAdjustment, 2_315_263},
	{"Venus, op 3 free zero-debt pledge", gasVenus1StepFreePledge, 1_355_579 - venusRepayAdjustment, 2_315_263},
}

func TestOneStepChargesAndLimitHoldMeasured(t *testing.T) {
	for _, m := range oneStepMeasured {
		assert.LessOrEqual(t, m.charge, m.least, "%s: charge above measured bound", m.name)
		assert.GreaterOrEqual(t, m.charge, m.least*98/100, "%s: far under measured bound", m.name)
		assert.GreaterOrEqual(t, gasLimitRoute, m.dearest, "%s: 1-step limit under dearest fill", m.name)
	}
}

// The least fill of each Lista operation: the pool's own swap, net of its refund and without the transaction's base, on
// a copy of BNB Chain (block 141268331), the first in its block at the cheapest of three BTCB markets (USDT), and what
// the front and the adapter add to a pool's swap, read from Base's receipts. dearest is before the refund, at the
// dearest market (USD1), its base included.
func TestListaChargesAndLimitHoldMeasured(t *testing.T) {
	const frontOverhead, base int64 = 38_087 - txIntrinsicEst, 22_720
	for _, m := range []struct {
		op            uint8
		swap, dearest int64
	}{
		{stepOpRepayPartial, 694_112, 944_598},
		{stepOpRepayFullAndFree, 656_201, 853_141},
		{stepOpFreeZeroDebtPledge, 638_530, 812_676},
		{stepOpBorrowFirst, 765_541, 983_227},
		{stepOpBorrowOwing, 715_325, 933_060},
	} {
		charge, least := defaultStepGasTable.step1Gas[step1Key{m.op, lenderMoolah}], m.swap+frontOverhead
		assert.LessOrEqual(t, charge, least, "op %d: charge above the least fill", m.op)
		assert.GreaterOrEqual(t, charge*100, least*98, "op %d: far under the least fill", m.op)
		assert.GreaterOrEqual(t, gasLimitRoute*63/64, m.dearest+base+frontOverhead, "op %d: the limit", m.op)
	}
}

// The least fill of each Aave V3 operation: a transaction to the pool itself on Base's state, net of its refund, and
// what the front and the adapter add to it, read from Base's receipts. dearest is the dearest fill of either kind, less
// than a sixth under its gas before the refund. Freeing a pledge alone isn't measured and keeps the flat charge.
func TestAaveChargesAndLimitHoldMeasured(t *testing.T) {
	const frontOverhead int64 = 38_087 - txIntrinsicEst
	for _, m := range []struct {
		name          string
		charge        int64
		swap, dearest int64
	}{
		{"loan", gasAave1StepBorrow, 683_973, 921_037},
		{"payback", gasAave1StepRepay, 698_334, 790_372},
	} {
		assert.LessOrEqual(t, m.charge, m.swap+frontOverhead, "%s: charge above the least fill", m.name)
		assert.GreaterOrEqual(t, gasLimitRoute*63/64, m.dearest*5/4+frontOverhead, "%s: the limit", m.name)
	}
	table := defaultStepGasTable.step1Gas
	for op, want := range map[uint8]int64{stepOpRepayPartial: gasAave1StepRepay, stepOpRepayFullAndFree: gasAave1StepRepay,
		stepOpBorrowFirst: gasAave1StepBorrow, stepOpBorrowOwing: gasAave1StepBorrow, stepOpFreeZeroDebtPledge: 0} {
		assert.Equal(t, want, table[step1Key{op, lenderAaveV3}], "op %d", op)
	}
}

// Both Venus loans use the same BNB Chain receipt. The adjusted figures
// are estimates, with a 5% tolerance on either side.
func TestVenusLoanChargesAndLimit(t *testing.T) {
	const furtherLoanAdjustment int64 = 225_706
	for _, m := range []struct {
		name                        string
		charge, receipt, adjustment int64
	}{
		{"Venus, op 4 first loan", gasVenus1StepBorrowFirst, 1_765_284, venusLoanAdjustment},
		{"Venus, op 5 further loan", gasVenus1StepBorrowOwing, 1_765_284, venusLoanAdjustment + furtherLoanAdjustment},
	} {
		estimate := m.receipt - m.adjustment
		assert.LessOrEqual(t, m.charge, m.receipt, "%s", m.name)
		assert.GreaterOrEqual(t, m.charge*100, estimate*95, "%s", m.name)
		assert.LessOrEqual(t, m.charge*100, estimate*105, "%s", m.name)
	}
	assert.GreaterOrEqual(t, gasLimitRoute, int64(2_315_263))
}

// Charge against the least net fill for each ordered pair. The crossing includes
// the price reads in each direction. Passing limits cover the whole transaction.
func TestMorphoTwoStepChargesAndLimitHoldMeasured(t *testing.T) {
	const morpho = lenderMorphoBlue
	for _, m := range []struct {
		first, second     uint8
		leastNet, dearest int64
	}{
		{stepOpRepayFullAndFree, stepOpBorrowFirst,
			min(788_128+28_000, 811_975+20_000) - txIntrinsicEst,
			max(886_601+28_000, 911_296+20_000)},
		{stepOpBorrowFirst, stepOpBorrowFirst, 946_667 - txIntrinsicEst, 1_061_644},
		{stepOpBorrowOwing, stepOpBorrowOwing, 944_832 - txIntrinsicEst, 1_059_465},
		{stepOpRepayFullAndFree, stepOpRepayFullAndFree, 704_592 - txIntrinsicEst, 797_265},
	} {
		key := step2Key{m.first, morpho, m.second, morpho}
		charge := defaultStepGasTable.step2Gas[key]
		assert.LessOrEqual(t, charge, m.leastNet, "%d then %d: charge above net gas", m.first, m.second)
		assert.GreaterOrEqual(t, charge*100, m.leastNet*98, "%d then %d: far under net gas", m.first, m.second)
		assert.GreaterOrEqual(t, gasLimitMorpho2Step, m.dearest, "%d then %d: limit under passing limit", m.first, m.second)
	}
	assert.Equal(t, gasLimitRoute, gasLimitMorpho2Step)
}
