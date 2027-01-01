package efficientprop

import (
	"maps"
	"math/big"
	"slices"

	"github.com/ethereum/go-ethereum/common"
	"github.com/goccy/go-json"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/valueobject"
)

// Bit layout of pool.swapSteps(address tokenIn, address tokenOut, uint256 amountIn) -> uint256.
// All bitfield constants and per-step gas tables are isolated in this file.
const (
	stepBitCapFlag     = 255
	stepBitMultiLender = 254
	stepBitTwoWayCross = 253

	stepShiftStatus       = 0
	stepShiftCount        = 8
	stepShiftMaxPoolSteps = 16
	stepShiftPoolPath     = 24

	// Each step slot is 32 bits: op (8), kind (8), venueId (8), zero byte (8).
	// An absent step is encoded as stepNoStep (0x00ffff00).
	stepShiftStep1 = 32
	stepShiftStep2 = 64
	stepUsedBits   = 24 // low 24 bits hold op/kind/venueId; high 8 bits (+24..+31) must be zero
	stepOpOff      = 0
	stepKindOff    = 8
	stepVenueIDOff = 16
	stepNoStep     = uint32(0x00ffff00)
	stepNoneByte   = uint8(0xff)

	stepShiftBoundIn = 96
	stepBoundInBits  = 128
)

// swapSteps status field (bits 0..7).
const (
	stepStatusUnfillable uint8 = 0
	stepStatusFillable   uint8 = 1
	stepStatusCapOnly    uint8 = 2
)

// swapSteps path field (bits 24..31).
const (
	// stepPathCustody (0) and stepPathOwnSwap (1): own coins without reading the lender (1 where cheap fill is off).
	stepPathCustody uint8 = 0
	stepPathOwnSwap uint8 = 1
	// stepPathOwnSwapRead (2): own coins after reading the lender.
	stepPathOwnSwapRead uint8 = 2
	// stepPathLender (3): lender step(s) executed.
	stepPathLender uint8 = 3
)

// swapSteps per-step operation codes (8 bits).
const (
	stepOpNone uint8 = 0
	// stepOpRepayPartial pays part of the loan back; the pledge paid out by the swap comes free with it.
	stepOpRepayPartial uint8 = 1
	// stepOpRepayFullAndFree pays the loan back whole and frees its whole pledge.
	stepOpRepayFullAndFree uint8 = 2
	// stepOpFreeZeroDebtPledge frees a pledge that has no loan on it.
	stepOpFreeZeroDebtPledge uint8 = 3
	// stepOpBorrowFirst borrows where nothing was owed.
	stepOpBorrowFirst uint8 = 4
	// stepOpBorrowOwing borrows where something is already owed.
	stepOpBorrowOwing uint8 = 5
	stepOpMax         uint8 = stepOpBorrowOwing
)

// Lender kinds shared by venueInfo and swapSteps. The other named kinds
// used by the tracker are declared in credit.go.
const (
	lenderMorphoBlue  uint8 = 0
	lenderAaveV3      uint8 = 1
	lenderMorphoProof uint8 = 4 // Morpho Blue with price proofs
	lenderAaveV4      uint8 = 16
)

// lenderAs is the lender whose figures stand for one of kind, in what a swap costs and in its limits: a family's kinds
// share them. A lender that isn't known counts as the dearest.
func lenderAs(kind uint8) (cost, limit uint8) {
	switch {
	case kind == lenderMorphoBlue || kind == lenderMoolah:
		return kind, kind
	case kind == lenderMorphoProof: // what its proofs can take wasn't measured
		return lenderMorphoBlue, lenderVenus
	case kind == lenderAaveV3 || kind >= 7 && kind <= 15:
		return lenderAaveV3, lenderAaveV3
	case kind >= lenderAaveV4 && kind < lenderAaveV4+8:
		return lenderAaveV4, lenderAaveV4
	}
	return lenderVenus, lenderVenus
}

// pairAs is the lender whose fills with two steps stand for those of one of kind: Aave V3 also for Aave V4, where each
// step costs more.
func pairAs(kind uint8) uint8 {
	as, _ := lenderAs(kind)
	if as == lenderAaveV4 {
		return lenderAaveV3
	}
	return as
}

// lenderKnown is whether kind is of a family that is known, Venus's (2, 24 to 31) included.
func lenderKnown(kind uint8) bool {
	cost, _ := lenderAs(kind)
	return cost != lenderVenus || kind == lenderVenus || kind >= 24 && kind <= 31
}

// stepMaxCount is the maximum number of lender steps a swap may execute.
const stepMaxCount uint8 = 2

// stepReservedMask marks every bit in the 256-bit swapSteps word that must be zero:
// step1's zero byte (56..63), step2's zero byte (88..95), and bits 224..252.
// Any non-zero reserved bit causes decoding to fail closed.
var stepReservedMask = func() *big.Int {
	all := new(big.Int).Sub(new(big.Int).Lsh(big.NewInt(1), 256), big.NewInt(1))
	valid := new(big.Int)
	setRange := func(lo, width uint) {
		m := new(big.Int).Sub(new(big.Int).Lsh(big.NewInt(1), width), big.NewInt(1))
		valid.Or(valid, m.Lsh(m, lo))
	}
	setRange(stepShiftStatus, 8)
	setRange(stepShiftCount, 8)
	setRange(stepShiftMaxPoolSteps, 8)
	setRange(stepShiftPoolPath, 8)
	setRange(stepShiftStep1, stepUsedBits)
	setRange(stepShiftStep2, stepUsedBits)
	setRange(stepShiftBoundIn, stepBoundInBits)
	valid.SetBit(valid, stepBitTwoWayCross, 1)
	valid.SetBit(valid, stepBitMultiLender, 1)
	valid.SetBit(valid, stepBitCapFlag, 1)
	return new(big.Int).AndNot(all, valid)
}()

var stepBoundInMask = new(big.Int).Sub(new(big.Int).Lsh(big.NewInt(1), stepBoundInBits), big.NewInt(1))

// stepDesc is one lender step descriptor unpacked from swapSteps (32-bit slot with trailing zero byte).
type stepDesc struct {
	op      uint8
	kind    uint8
	venueID uint8
}

// noStepDesc is the canonical empty step descriptor (0x00ffff00).
var noStepDesc = stepDesc{op: stepOpNone, kind: stepNoneByte, venueID: stepNoneByte}

// swapStepPlan is the decoded 256-bit word returned by pool.swapSteps(tokenIn, tokenOut, amountIn).
type swapStepPlan struct {
	capFlag         bool
	multiLenderPair bool
	twoWayCross     bool
	status          uint8
	stepCount       uint8
	maxPoolSteps    uint8
	poolPath        uint8
	step1           stepDesc
	step2           stepDesc
	step1BoundIn    *big.Int // nil when 0
	// ownRead is what the size costs where the pool pays it from its own tokens behind a lender's read (ownReads).
	ownRead int64
}

// decodeSwapSteps strictly decodes a 32-byte swapSteps return word; returns ok == false on revert,
// malformed length, missing CAP_FLAG, non-zero reserved/padding bits, or inconsistent fields.
func decodeSwapSteps(ret []byte) (swapStepPlan, bool) {
	vals, ok := exactly(&poolABI, "swapSteps", ret)
	if !ok {
		return swapStepPlan{}, false
	}
	return decodeSwapStepsWord(vals[0].(*big.Int))
}

func decodeStepSlot(w *big.Int, shift uint) (uint32, stepDesc) {
	raw := uint32(bits(w, shift, 32))
	return raw, stepDesc{
		op:      uint8(raw >> stepOpOff),
		kind:    uint8(raw >> stepKindOff),
		venueID: uint8(raw >> stepVenueIDOff),
	}
}

func validActiveStep(raw uint32, d stepDesc) bool {
	return raw != stepNoStep && d.op >= stepOpRepayPartial && d.op <= stepOpMax &&
		d.kind != stepNoneByte && d.venueID != stepNoneByte
}

// A repayment or release followed by a loan crosses the pair. Two
// repayments or two loans need the multiple-lender flag. A partial
// repayment first can only use the Morpho Blue fallback charge.
func validTwoStepPair(first, second stepDesc, twoWayCross, multiLenderPair bool) bool {
	if first.op == stepOpRepayPartial &&
		(first.kind != lenderMorphoBlue || second.kind != lenderMorphoBlue) {
		return false
	}
	switch first.op {
	case stepOpRepayPartial, stepOpRepayFullAndFree, stepOpFreeZeroDebtPledge:
		switch second.op {
		case stepOpBorrowFirst, stepOpBorrowOwing:
			return twoWayCross
		case stepOpRepayPartial, stepOpRepayFullAndFree, stepOpFreeZeroDebtPledge:
			return multiLenderPair
		}
	case stepOpBorrowFirst, stepOpBorrowOwing:
		return multiLenderPair && (second.op == stepOpBorrowFirst || second.op == stepOpBorrowOwing)
	}
	return false
}

func decodeSwapStepsWord(w *big.Int) (swapStepPlan, bool) {
	if w == nil || w.Sign() < 0 || w.BitLen() > 256 {
		return swapStepPlan{}, false
	}
	if w.Bit(stepBitCapFlag) != 1 {
		return swapStepPlan{}, false
	}
	if new(big.Int).And(w, stepReservedMask).Sign() != 0 {
		return swapStepPlan{}, false
	}
	raw1, s1 := decodeStepSlot(w, stepShiftStep1)
	raw2, s2 := decodeStepSlot(w, stepShiftStep2)
	p := swapStepPlan{
		capFlag:         true,
		multiLenderPair: w.Bit(stepBitMultiLender) == 1,
		twoWayCross:     w.Bit(stepBitTwoWayCross) == 1,
		status:          uint8(bits(w, stepShiftStatus, 8)),
		stepCount:       uint8(bits(w, stepShiftCount, 8)),
		maxPoolSteps:    uint8(bits(w, stepShiftMaxPoolSteps, 8)),
		poolPath:        uint8(bits(w, stepShiftPoolPath, 8)),
		step1:           s1,
		step2:           s2,
	}
	if p.status > stepStatusCapOnly || p.stepCount > stepMaxCount || p.maxPoolSteps > stepMaxCount ||
		p.poolPath > stepPathLender {
		return swapStepPlan{}, false
	}
	if !p.twoWayCross && !p.multiLenderPair && p.maxPoolSteps > 1 {
		return swapStepPlan{}, false
	}
	bound := new(big.Int).Rsh(w, stepShiftBoundIn)
	bound.And(bound, stepBoundInMask)
	if bound.Sign() > 0 {
		p.step1BoundIn = bound
	}
	switch p.status {
	case stepStatusCapOnly, stepStatusUnfillable:
		if p.stepCount != 0 || raw1 != stepNoStep || raw2 != stepNoStep {
			return swapStepPlan{}, false
		}
		if p.status == stepStatusCapOnly && (p.poolPath > stepPathOwnSwap || p.step1BoundIn != nil) {
			return swapStepPlan{}, false
		}
	case stepStatusFillable:
		if p.stepCount > p.maxPoolSteps {
			return swapStepPlan{}, false
		}
		if p.poolPath == stepPathLender {
			if p.stepCount == 0 || !validActiveStep(raw1, p.step1) {
				return swapStepPlan{}, false
			}
			if p.stepCount == 2 {
				if !validActiveStep(raw2, p.step2) ||
					!validTwoStepPair(p.step1, p.step2, p.twoWayCross, p.multiLenderPair) {
					return swapStepPlan{}, false
				}
			} else if raw2 != stepNoStep {
				return swapStepPlan{}, false
			}
		} else {
			if p.stepCount != 0 || raw1 != stepNoStep || raw2 != stepNoStep {
				return swapStepPlan{}, false
			}
		}
	}
	return p, true
}

// stepCaps keeps the zero-input answers in token-in order. Only two
// reverts select flat gas. A missing header cannot authorize lender sizes.
type stepCaps struct {
	legacy          bool
	valid           [2]bool
	multiLenderPair [2]bool
	twoWayCross     [2]bool
	maxPoolSteps    [2]uint8
}

func readStepCaps(views [2][]byte) (c stepCaps) {
	if views[0] == nil && views[1] == nil {
		c.legacy = true
		return c
	}
	for dir, view := range views {
		if p, ok := decodeSwapSteps(view); ok && p.status == stepStatusCapOnly {
			c.valid[dir] = true
			c.multiLenderPair[dir] = p.multiLenderPair
			c.twoWayCross[dir] = p.twoWayCross
			c.maxPoolSteps[dir] = p.maxPoolSteps
		}
	}
	return c
}

// bound is the input at which the first of p's two steps ends, nil where it takes fewer.
func (p swapStepPlan) bound() *big.Int {
	if p.stepCount < 2 {
		return nil
	}
	return p.step1BoundIn
}

// two is whether a swap can take two lender steps, one way or the other. A side that doesn't say can.
func (c stepCaps) two() bool {
	for dir, steps := range c.maxPoolSteps {
		if !c.valid[dir] || steps > 1 {
			return true
		}
	}
	return false
}

func (c stepCaps) matches(dir int, p swapStepPlan) bool {
	return c.valid[dir] && c.maxPoolSteps[dir] == p.maxPoolSteps &&
		c.multiLenderPair[dir] == p.multiLenderPair && c.twoWayCross[dir] == p.twoWayCross
}

// step1Key identifies a 1-step lender execution plan for per-op/kind gas lookup.
type step1Key struct {
	op, kind uint8
}

// step2Key identifies a 2-step lender execution plan for per-rung gas lookup.
type step2Key struct {
	op1, kind1 uint8
	op2, kind2 uint8
}

// stepGasTable is what a fill costs on a chain, by what pays it. A figure is the least first fill of its class measured,
// after refunds, or the average of two such fills (gas_test.go). Venus's are the fills measured less 62,000 to 65,105 (105,198 for
// two steps), so they lie a little under today's cost. Except for two steps over two kinds, a later fill at a lender used
// before can cost up to about a seventh less. What a fill has to be given is more, and stands apart, in the gas limit
// (gasLimitOf).
type stepGasTable struct {
	// custody is a fill the pool pays straight from its own tokens, on a listing with a credit mode, and ownRoute one it
	// pays from them by its own swap. morphoRead is the latter behind Morpho Blue's read.
	custody, ownRoute, morphoRead int64
	// step1Gas maps a lender's operation to a swap that does it alone.
	step1Gas map[step1Key]int64
	// step2Gas maps two operations, in execution order, to a swap that does both.
	step2Gas map[step2Key]int64
}

// One lender step, by operation. Morpho Blue's are of every chain but Ethereum (stepGasOn).
const (
	gasMorpho1StepRepayPartial int64 = 442_935
	gasMorpho1StepRepayFull    int64 = 441_874
	gasMorpho1StepFreePledge   int64 = gasRoute
	gasMorpho1StepBorrowFirst  int64 = 480_357
	gasMorpho1StepBorrowOwing  int64 = 479_362

	gasAave1StepRepayPartial int64 = 748_033
	gasAave1StepRepayFull    int64 = 712_921
	gasAave1StepFreePledge   int64 = 717_111
	gasAave1StepBorrowFirst  int64 = 779_838
	gasAave1StepBorrowOwing  int64 = gasOther

	gasVenus1StepRepayPartial int64 = 1_340_042
	gasVenus1StepRepayFull    int64 = gasVenus
	gasVenus1StepFreePledge   int64 = 1_283_895 // a fill can need 2.47 times this: never less
	gasVenus1StepBorrowFirst  int64 = 1_723_784
	gasVenus1StepBorrowOwing  int64 = 1_498_078

	gasLista1StepRepayPartial int64 = 731_383
	gasLista1StepRepayFull    int64 = 693_472
	gasLista1StepFreePledge   int64 = 675_801
	gasLista1StepBorrowFirst  int64 = 802_812
	gasLista1StepBorrowOwing  int64 = 752_596

	// Swaps from the pool's own tokens for which it reads its lender first. Morpho Blue's is of every chain but Ethereum,
	// where it wasn't measured and isn't charged.
	gasMorphoOwnRead int64 = 291_621
	gasAaveOwnRead   int64 = 391_240
	gasVenusOwnRead  int64 = 814_876
	gasListaOwnRead  int64 = 441_688
)

// Two lender steps cost at least gasSecondStep over the dearer of them alone, and those with a figure that.
const (
	gasVenus2StepCross     int64 = 2_435_470 // a loan paid back, then a first one the other way
	gasVenus2StepFreeFirst int64 = 2_577_008
	gasVenus2StepFreeMore  int64 = 2_465_807
	gasVenus2StepBothOwed  int64 = 2_121_266 // a loan paid back, then more on the other one
	gasAave2StepCross      int64 = 1_199_092
	gasMorpho2StepCross    int64 = 795_631
	gasSecondStep          int64 = 115_000
)

var defaultStepGasTable = stepGasTable{
	custody:    gasCustody,
	ownRoute:   gasOwnRoute,
	morphoRead: gasMorphoOwnRead,
	step1Gas: map[step1Key]int64{
		{stepOpRepayPartial, lenderMorphoBlue}:       gasMorpho1StepRepayPartial,
		{stepOpRepayFullAndFree, lenderMorphoBlue}:   gasMorpho1StepRepayFull,
		{stepOpFreeZeroDebtPledge, lenderMorphoBlue}: gasMorpho1StepFreePledge,
		{stepOpBorrowFirst, lenderMorphoBlue}:        gasMorpho1StepBorrowFirst,
		{stepOpBorrowOwing, lenderMorphoBlue}:        gasMorpho1StepBorrowOwing,

		{stepOpRepayPartial, lenderAaveV3}:       gasAave1StepRepayPartial,
		{stepOpRepayFullAndFree, lenderAaveV3}:   gasAave1StepRepayFull,
		{stepOpFreeZeroDebtPledge, lenderAaveV3}: gasAave1StepFreePledge,
		{stepOpBorrowFirst, lenderAaveV3}:        gasAave1StepBorrowFirst,
		{stepOpBorrowOwing, lenderAaveV3}:        gasAave1StepBorrowOwing,

		// the cheapest of four pairs, each at another spoke of it
		{stepOpRepayPartial, lenderAaveV4}:       826_099,
		{stepOpRepayFullAndFree, lenderAaveV4}:   809_437,
		{stepOpFreeZeroDebtPledge, lenderAaveV4}: 757_136,
		{stepOpBorrowFirst, lenderAaveV4}:        963_873,
		{stepOpBorrowOwing, lenderAaveV4}:        887_794,

		{stepOpRepayPartial, lenderVenus}:       gasVenus1StepRepayPartial,
		{stepOpRepayFullAndFree, lenderVenus}:   gasVenus1StepRepayFull,
		{stepOpFreeZeroDebtPledge, lenderVenus}: gasVenus1StepFreePledge,
		{stepOpBorrowFirst, lenderVenus}:        gasVenus1StepBorrowFirst,
		{stepOpBorrowOwing, lenderVenus}:        gasVenus1StepBorrowOwing,

		{stepOpRepayPartial, lenderMoolah}:       gasLista1StepRepayPartial,
		{stepOpRepayFullAndFree, lenderMoolah}:   gasLista1StepRepayFull,
		{stepOpFreeZeroDebtPledge, lenderMoolah}: gasLista1StepFreePledge,
		{stepOpBorrowFirst, lenderMoolah}:        gasLista1StepBorrowFirst,
		{stepOpBorrowOwing, lenderMoolah}:        gasLista1StepBorrowOwing,
	},
	step2Gas: map[step2Key]int64{
		{stepOpRepayFullAndFree, lenderVenus, stepOpBorrowFirst, lenderVenus}:   gasVenus2StepCross,
		{stepOpFreeZeroDebtPledge, lenderVenus, stepOpBorrowFirst, lenderVenus}: gasVenus2StepFreeFirst,
		{stepOpFreeZeroDebtPledge, lenderVenus, stepOpBorrowOwing, lenderVenus}: gasVenus2StepFreeMore,
		{stepOpRepayFullAndFree, lenderVenus, stepOpBorrowOwing, lenderVenus}:   gasVenus2StepBothOwed,

		{stepOpRepayFullAndFree, lenderAaveV3, stepOpBorrowFirst, lenderAaveV3}:   gasAave2StepCross,
		{stepOpFreeZeroDebtPledge, lenderAaveV3, stepOpBorrowFirst, lenderAaveV3}: 1_341_941,

		{stepOpRepayFullAndFree, lenderMorphoBlue, stepOpBorrowFirst, lenderMorphoBlue}:   gasMorpho2StepCross,
		{stepOpFreeZeroDebtPledge, lenderMorphoBlue, stepOpBorrowFirst, lenderMorphoBlue}: 840_251,

		{stepOpRepayFullAndFree, lenderMorphoBlue, stepOpBorrowFirst, lenderAaveV3}:      1_025_321,
		{stepOpRepayFullAndFree, lenderAaveV3, stepOpBorrowFirst, lenderMorphoBlue}:      949_513,
		{stepOpFreeZeroDebtPledge, lenderMorphoBlue, stepOpBorrowFirst, lenderAaveV3}:    1_115_268,
		{stepOpFreeZeroDebtPledge, lenderAaveV3, stepOpBorrowFirst, lenderMorphoBlue}:    955_414,
		{stepOpBorrowFirst, lenderMorphoBlue, stepOpBorrowFirst, lenderAaveV3}:           1_156_735,
		{stepOpBorrowFirst, lenderAaveV3, stepOpBorrowFirst, lenderMorphoBlue}:           1_218_318,
		{stepOpRepayFullAndFree, lenderMorphoBlue, stepOpRepayFullAndFree, lenderAaveV3}: 875_210,
		{stepOpRepayFullAndFree, lenderAaveV3, stepOpRepayFullAndFree, lenderMorphoBlue}: 882_028,
	},
}

// ethereumMorphoGas is Morpho Blue's figures on Ethereum by the first and the second operation, stepOpNone for one alone.
var ethereumMorphoGas = map[[2]uint8]int64{
	{stepOpRepayPartial, stepOpNone}:       495_096,
	{stepOpRepayFullAndFree, stepOpNone}:   498_372,
	{stepOpFreeZeroDebtPledge, stepOpNone}: 443_173,
	{stepOpBorrowFirst, stepOpNone}:        563_693,
	{stepOpBorrowOwing, stepOpNone}:        574_501,

	{stepOpRepayFullAndFree, stepOpRepayPartial}:         673_559,
	{stepOpRepayFullAndFree, stepOpRepayFullAndFree}:     681_092,
	{stepOpRepayFullAndFree, stepOpFreeZeroDebtPledge}:   636_970,
	{stepOpFreeZeroDebtPledge, stepOpFreeZeroDebtPledge}: 615_511,
	{stepOpBorrowFirst, stepOpBorrowFirst}:               923_167,
	{stepOpBorrowOwing, stepOpBorrowOwing}:               921_332,
	{stepOpBorrowFirst, stepOpBorrowOwing}:               944_915,
	{stepOpBorrowOwing, stepOpBorrowFirst}:               899_903,
	{stepOpRepayFullAndFree, stepOpBorrowFirst}:          790_698,
	{stepOpFreeZeroDebtPledge, stepOpBorrowFirst}:        807_716,
	{stepOpFreeZeroDebtPledge, stepOpBorrowOwing}:        817_680,
	{stepOpRepayFullAndFree, stepOpBorrowOwing}:          746_968,
}

// stepGasOn is chain's table: defaultStepGasTable, but for what was measured to cost more there.
func stepGasOn(chain valueobject.ChainID) stepGasTable {
	g := defaultStepGasTable
	switch chain {
	case valueobject.ChainIDBase:
		g.custody = 154_699
	case valueobject.ChainIDEthereum:
		g.custody, g.ownRoute, g.morphoRead = 138_167, 276_288, 276_288
		g.step1Gas, g.step2Gas = maps.Clone(g.step1Gas), maps.Clone(g.step2Gas)
		for ops, gas := range ethereumMorphoGas {
			if ops[1] == stepOpNone {
				g.step1Gas[step1Key{ops[0], lenderMorphoBlue}] = gas
			} else {
				g.step2Gas[step2Key{ops[0], lenderMorphoBlue, ops[1], lenderMorphoBlue}] = gas
			}
		}
	}
	return g
}

// gasForStep prices a swap whose one lender operation is s.
func (g *stepGasTable) gasForStep(s stepDesc) int64 {
	kind, _ := lenderAs(s.kind)
	return g.step1Gas[step1Key{op: s.op, kind: kind}]
}

// flatGas is a swap through a lender of kind whose step isn't known: the cheapest one's.
func (g *stepGasTable) flatGas(kind uint8) int64 {
	least := g.gasForStep(stepDesc{op: stepOpRepayPartial, kind: kind})
	for op := stepOpRepayFullAndFree; op <= stepOpBorrowOwing; op++ {
		least = min(least, g.gasForStep(stepDesc{op: op, kind: kind}))
	}
	return least
}

// ownReadGas is a swap from the pool's own tokens that reads a lender of kind first.
func (g *stepGasTable) ownReadGas(kind uint8) int64 {
	switch as, _ := lenderAs(kind); as {
	case lenderMorphoBlue:
		return g.morphoRead
	case lenderVenus:
		return gasVenusOwnRead
	case lenderMoolah:
		return gasListaOwnRead
	}
	return gasAaveOwnRead
}

// gasForPlan prices a size the front routes through pool.swap. The tracker
// prices direct custody before consulting the pool's step plan.
func (g *stepGasTable) gasForPlan(p swapStepPlan, kinds []uint8) int64 {
	if p.status != stepStatusFillable {
		return 0
	}
	switch p.poolPath {
	case stepPathCustody, stepPathOwnSwap:
		return g.ownRoute
	case stepPathOwnSwapRead:
		if p.maxPoolSteps == 0 {
			return g.ownRoute // no lender this side can use, so none is read
		}
		return p.ownRead
	case stepPathLender:
		// Use only lenders included in the limit for this pair.
		if !slices.Contains(kinds, p.step1.kind) || (p.stepCount == 2 && !slices.Contains(kinds, p.step2.kind)) {
			return 0
		}
		switch p.stepCount {
		case 1:
			return g.gasForStep(p.step1)
		case 2:
			measured := g.step2Gas[step2Key{p.step1.op, pairAs(p.step1.kind), p.step2.op, pairAs(p.step2.kind)}]
			return max(measured, max(g.gasForStep(p.step1), g.gasForStep(p.step2))+gasSecondStep)
		}
	}
	return 0
}

// gasLimitOf is a gas limit that holds any fill of a pair whose open lenders are of kinds, the highest of theirs, on a
// pool whose swaps take one lender step at most, or two. nil where the lenders aren't known.
// Every size of the side carries it: the front picks how it fills as the fill lands, and a loan, a payback or a second
// step can come in between.
func gasLimitOf(kinds []uint8, two bool) int64 {
	if kinds == nil {
		kinds = []uint8{lenderVenus}
	}
	limit := gasLimitOwn
	for _, kind := range kinds {
		of := stepGasLimits(kind)
		if two {
			of[0] = of[1]
		}
		limit = max(limit, of[0])
	}
	return limit
}

// stepGasLimits is that limit at a lender of kind, for one step and for two.
func stepGasLimits(kind uint8) [2]int64 {
	switch _, as := lenderAs(kind); as {
	case lenderMorphoBlue:
		return [2]int64{1_615_492, 2_500_000} // one step: the reckoned need 1,346,243 x 1.2, rounded up
	case lenderAaveV3:
		return [2]int64{2_500_000, 2_900_000}
	case lenderMoolah, lenderAaveV4:
		return [2]int64{2_500_000, 4_500_000}
	}
	return [2]int64{4_200_000, gasLimitMax}
}

// readGasLimit is the most that reading a lender of kind which a fill doesn't use takes.
func readGasLimit(kind uint8) int64 {
	switch _, as := lenderAs(kind); as {
	case lenderMorphoBlue:
		return 165_000
	case lenderAaveV3:
		return 600_000
	case lenderVenus:
		return 1_370_000
	}
	return 850_000
}

// stepRead names a pool whose per-size swapSteps plans are asked beside quotes and plans.
type stepRead struct {
	pool       common.Address
	caps       stepCaps
	venues     [2][maxLenders]stepVenue
	incomplete [2]bool
	twoLend    [2]bool // two lenders of one pair lend
	// ownRead is what a swap from the pool's own tokens costs where it reads a lender first and nothing tells which
	// (ownReads): the least of theirs, and the dearest there is where one can't be read or isn't known.
	ownRead [2]int64
	// hooks is whether the pool has safety hooks. It is then charged as one that reads its lender: hookReads is whether its
	// own swap in that direction is, though its plan names no read.
	hooks     bool
	hookReads [2]bool
	limit     [2]int64 // routableLenders
	route     [2]int64
	kinds     [2][]uint8
}

// holes is collectStepRun's holes in direction dir.
func (sr *stepRead) holes(dir int) bool {
	return slices.ContainsFunc(sr.kinds[dir], leastLoan) || sr.twoLend[dir] || sr.incomplete[dir]
}

// leastLoan is whether a lender of kind may leave no small loan, and so refuse a size between two that it fills.
func leastLoan(kind uint8) bool { return kind == lenderMoolah || !lenderKnown(kind) }

// Match a step to its exact venue even when lenders share a kind.
type stepVenue struct {
	kind uint8
	open bool
}

func (sr *stepRead) accepts(dir int, s stepDesc) bool {
	return s.op == stepOpNone || (s.venueID < maxLenders &&
		sr.venues[dir][s.venueID] == (stepVenue{kind: s.kind, open: true}))
}

// calls asks pool.swapSteps(tokenIn, tokenOut, size) for every size of both directions, in quoteCalls' order.
func (sr *stepRead) calls(tokens [2]common.Address, points [2][]*big.Int) []call {
	if sr == nil {
		return nil
	}
	var calls []call
	for dir := range points {
		for _, size := range points[dir] {
			calls = append(calls, call{abi: &poolABI, target: sr.pool, method: "swapSteps",
				params: []any{tokens[dir], tokens[1-dir], size}})
		}
	}
	return calls
}

// ownReads gives each of direction dir's plans, those of sizes, its ownRead. A size that the pool pays from its own
// tokens behind a lender's read names no lender. The next larger one that takes a step does. Where that one first pays
// back a loan or frees a pledge, it does so at the lender that was read. Where it first takes a loan, its lender was
// read too if it is the only one of its pair that lends, and if no size between the two frees a pledge at another: so
// they have to be as near as a gap between them gets (settled). Else the least of the lenders' reads counts. So it does
// before a loan at a pool with safety hooks, where sizes that name no read are charged one (hookReads).
func (sr *stepRead) ownReads(g *stepGasTable, dir int, sizes []*big.Int, plans []swapStepPlan) {
	alone := !sr.twoLend[dir] && !sr.hooks
	read, next := sr.ownRead[dir], -1 // next is the next larger size that takes a step
	for i := len(plans) - 1; i >= 0; i-- {
		p := &plans[i]
		if p.poolPath == stepPathLender {
			read, next = sr.ownRead[dir], i
			if p.step1.op <= stepOpFreeZeroDebtPledge {
				read = g.ownReadGas(p.step1.kind)
			}
		} else if alone && next >= 0 && p.poolPath == stepPathOwnSwapRead && within(sizes[i], sizes[next], 7) {
			read = g.ownReadGas(plans[next].step1.kind)
		}
		p.ownRead = read
	}
}

// readStepPlans decodes stepRead.calls' answers by direction and size.
func (sr *stepRead) readStepPlans(g *stepGasTable, rets [][]byte, points [2][]*big.Int) (plans [2][]swapStepPlan,
	ok [2][]bool) {
	k := 0
	for dir := range points {
		plans[dir] = make([]swapStepPlan, len(points[dir]))
		ok[dir] = make([]bool, len(points[dir]))
		for i := range points[dir] {
			if k < len(rets) {
				p, valid := decodeSwapSteps(rets[k])
				if valid && sr.caps.matches(dir, p) &&
					sr.accepts(dir, p.step1) && sr.accepts(dir, p.step2) {
					if p.poolPath == stepPathOwnSwap && sr.hookReads[dir] {
						p.poolPath = stepPathOwnSwapRead
					}
					plans[dir][i], ok[dir][i] = p, true
				}
			}
			k++
		}
		sr.ownReads(g, dir, points[dir], plans[dir])
	}
	return plans, ok
}

// gapSizes are the sizes that narrow the gaps of a ladder (run), the pairs of neighbouring sizes it quotes nothing
// between, whatever left them: the end of the pool's own tokens (from, Credit.From) and those of stepGaps
// (Credit.StepGaps). A gap is asked about at its two ends and at two sizes a third apart between them, so the next is a
// third as wide, or at most three times what the door refuses in it. At 1/128 of its middle it is narrow, and asked about
// 1/256 to either side of that, which holds both ends. So is bound, where the pool now says that the first of two steps
// ends (stepBounds, nil: it didn't), which finds that gap at once after a fill has moved it. A refresh asks for
// maxGapSizes at most, bound's first and then whole gaps from the smallest on.
func gapSizes(run []Point, from int, stepGaps []int, bound *big.Int) (sizes []*big.Int) {
	beside := func(at *big.Int) []*big.Int {
		off := new(big.Int).Rsh(at, 8)
		return []*big.Int{new(big.Int).Sub(at, off), new(big.Int).Add(at, off)}
	}
	if bound != nil {
		sizes = beside(bound)
	}
	for _, k := range append([]int{from}, stepGaps...) {
		if k < 1 || k >= len(run) || run[k-1][0] == nil || run[k][0] == nil {
			continue
		}
		lo, hi := run[k-1][0].ToBig(), run[k][0].ToBig()
		width := new(big.Int).Sub(hi, lo)
		mid := new(big.Int).Add(lo, new(big.Int).Rsh(width, 1))
		about := beside(mid)
		if width.Cmp(new(big.Int).Sub(about[1], about[0])) > 0 {
			third := new(big.Int).Quo(width.Add(width, big.NewInt(2)), big.NewInt(3))
			about = []*big.Int{lo, new(big.Int).Add(lo, third), new(big.Int).Sub(hi, third), hi}
		}
		if len(sizes)+len(about) <= maxGapSizes {
			sizes = append(sizes, about...)
		}
	}
	return sizes
}

// stepsAt are the sizes at which a refresh's head read asks the pool's steps, by p's last state: at a pool whose swaps
// take two, one in each direction, half way from the end of the ladder's last gap to its top. There the answer names where
// the first step ends now, unless a fill since took more than half of that part.
func stepsAt(p entity.Pool) (at [2]*big.Int) {
	var last Extra
	if p.Extra != "" {
		_ = json.Unmarshal([]byte(p.Extra), &last)
	}
	c := last.Credit
	if c == nil || !c.TwoSteps {
		return at
	}
	for dir, run := range c.Ladders {
		k := c.From[dir]
		if c.StepGaps != nil {
			k = max(k, slices.Max(append([]int{0}, c.StepGaps[dir]...)))
		}
		if k < 0 || k >= len(run) || run[k][0] == nil || run[len(run)-1][0] == nil {
			continue
		}
		sum := new(big.Int).Add(run[k][0].ToBig(), run[len(run)-1][0].ToBig())
		at[dir] = sum.Rsh(sum, 1)
	}
	return at
}

// stepAsks are the calls that ask the pool's steps at sizes at (stepsAt), and stepBounds what their answers name: the
// input at which the first of two steps ends in each direction, nil where none does.
func stepAsks(custody common.Address, tokens [2]common.Address, at [2]*big.Int) (calls []call) {
	for dir, size := range at {
		if size != nil {
			calls = append(calls, call{abi: &poolABI, target: custody, method: "swapSteps",
				params: []any{tokens[dir], tokens[1-dir], size}})
		}
	}
	return calls
}

func stepBounds(rets [][]byte, at [2]*big.Int) (bounds [2]*big.Int) {
	for dir, size := range at {
		if size == nil || len(rets) == 0 {
			continue
		}
		if p, ok := decodeSwapSteps(rets[0]); ok {
			bounds[dir] = p.bound()
		}
		rets = rets[1:]
	}
	return bounds
}
