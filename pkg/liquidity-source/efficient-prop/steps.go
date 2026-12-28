package efficientprop

import (
	"math/big"
	"slices"

	"github.com/ethereum/go-ethereum/common"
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
	lenderMorphoBlue uint8 = 0
	lenderAaveV3     uint8 = 1
)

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

// step2LimitKey identifies an unordered pair of lender kinds (kindA <= kindB) reachable in a 2-step swap.
type step2LimitKey struct {
	kindA, kindB uint8
}

func makeStep2LimitKey(a, b uint8) step2LimitKey {
	if a > b {
		a, b = b, a
	}
	return step2LimitKey{kindA: a, kindB: b}
}

// stepGasTable selects a charge per fill and a gas limit per direction.
type stepGasTable struct {
	// step1Gas optionally overrides 1-step gas by (op, kind).
	// When unset, falls back to gasVenus for Venus and gasRoute for every other kind.
	step1Gas map[step1Key]int64
	// step2Gas maps (op1, kind1, op2, kind2) to its measured receipt-gas lower bound.
	// Unmeasured valid pairs fall back to the larger of their two steps' own charges.
	step2Gas map[step2Key]int64
	// limit2Step maps an unordered reachable venue kind pair to its measured 2-step worst-case gas limit.
	// Unmeasured pairs fall back to limitUnmeasuredFallback.
	limit2Step map[step2LimitKey]int64
}

// One-step charges by operation. See gas_test.go for the receipt bounds.
const (
	gasMorpho1StepRepayPartial int64 = 490_000
	gasMorpho1StepRepayFull    int64 = 515_000
	gasMorpho1StepFreePledge   int64 = 440_000
	gasMorpho1StepBorrowFirst  int64 = 555_000
	gasMorpho1StepBorrowOwing  int64 = 565_000

	gasAave1StepRepay  int64 = 650_000
	gasAave1StepBorrow int64 = 690_000

	gasVenus1StepRepayPartial int64 = 1_265_000
	gasVenus1StepRepayFull    int64 = 1_300_000
	gasVenus1StepFreePledge   int64 = 1_265_000
	gasVenus1StepBorrowFirst  int64 = 1_700_000
	gasVenus1StepBorrowOwing  int64 = 1_500_000

	gasLista1StepRepayPartial int64 = 705_000
	gasLista1StepRepayFull    int64 = 670_000
	gasLista1StepFreePledge   int64 = 650_000
	gasLista1StepBorrowFirst  int64 = 780_000
	gasLista1StepBorrowOwing  int64 = 725_000
)

// Two-step charges and limits. A pair without a row uses the larger charge of its two steps, and the largest limit.
const (
	gasVenus2Step           int64 = 2_430_000
	gasLimitVenus2Step      int64 = 4_500_000 // over the about 3,942,000 its dearest crossing needs (gas_test.go)
	gasMorpho2StepCross     int64 = 780_000
	gasMorpho2StepBorrow    int64 = 910_000
	gasMorpho2StepRepay     int64 = 670_000
	gasLimitMorpho2Step     int64 = gasLimitRoute
	limitUnmeasuredFallback int64 = gasLimitVenus2Step // unmeasured 2-step: falls back to dearest measured row
)

var defaultStepGasTable = stepGasTable{
	step1Gas: map[step1Key]int64{
		// Morpho Blue (kind 0), one-step ops 1..5.
		{op: stepOpRepayPartial, kind: lenderMorphoBlue}:       gasMorpho1StepRepayPartial,
		{op: stepOpRepayFullAndFree, kind: lenderMorphoBlue}:   gasMorpho1StepRepayFull,
		{op: stepOpFreeZeroDebtPledge, kind: lenderMorphoBlue}: gasMorpho1StepFreePledge,
		{op: stepOpBorrowFirst, kind: lenderMorphoBlue}:        gasMorpho1StepBorrowFirst,
		{op: stepOpBorrowOwing, kind: lenderMorphoBlue}:        gasMorpho1StepBorrowOwing,

		// Aave V3 (kind 1), its loans and paybacks. Freeing a pledge alone isn't measured.
		{op: stepOpRepayPartial, kind: lenderAaveV3}:     gasAave1StepRepay,
		{op: stepOpRepayFullAndFree, kind: lenderAaveV3}: gasAave1StepRepay,
		{op: stepOpBorrowFirst, kind: lenderAaveV3}:      gasAave1StepBorrow,
		{op: stepOpBorrowOwing, kind: lenderAaveV3}:      gasAave1StepBorrow,

		// Venus (kind 2), one-step ops 1..5.
		{op: stepOpRepayPartial, kind: lenderVenus}:       gasVenus1StepRepayPartial,
		{op: stepOpRepayFullAndFree, kind: lenderVenus}:   gasVenus1StepRepayFull,
		{op: stepOpFreeZeroDebtPledge, kind: lenderVenus}: gasVenus1StepFreePledge,
		{op: stepOpBorrowFirst, kind: lenderVenus}:        gasVenus1StepBorrowFirst,
		{op: stepOpBorrowOwing, kind: lenderVenus}:        gasVenus1StepBorrowOwing,

		// Lista's Moolah (kind 3), one-step ops 1..5.
		{op: stepOpRepayPartial, kind: lenderMoolah}:       gasLista1StepRepayPartial,
		{op: stepOpRepayFullAndFree, kind: lenderMoolah}:   gasLista1StepRepayFull,
		{op: stepOpFreeZeroDebtPledge, kind: lenderMoolah}: gasLista1StepFreePledge,
		{op: stepOpBorrowFirst, kind: lenderMoolah}:        gasLista1StepBorrowFirst,
		{op: stepOpBorrowOwing, kind: lenderMoolah}:        gasLista1StepBorrowOwing,
	},
	step2Gas: map[step2Key]int64{
		// BNB Chain Venus crossing (measured).
		{op1: stepOpRepayFullAndFree, kind1: lenderVenus, op2: stepOpBorrowFirst, kind2: lenderVenus}: gasVenus2Step,

		// Morpho Blue, in execution order.
		{stepOpRepayFullAndFree, lenderMorphoBlue, stepOpRepayPartial, lenderMorphoBlue}:         665_000,
		{stepOpRepayFullAndFree, lenderMorphoBlue, stepOpRepayFullAndFree, lenderMorphoBlue}:     gasMorpho2StepRepay,
		{stepOpRepayFullAndFree, lenderMorphoBlue, stepOpFreeZeroDebtPledge, lenderMorphoBlue}:   630_000,
		{stepOpFreeZeroDebtPledge, lenderMorphoBlue, stepOpFreeZeroDebtPledge, lenderMorphoBlue}: 605_000,
		{stepOpBorrowFirst, lenderMorphoBlue, stepOpBorrowFirst, lenderMorphoBlue}:               gasMorpho2StepBorrow,
		{stepOpBorrowOwing, lenderMorphoBlue, stepOpBorrowOwing, lenderMorphoBlue}:               gasMorpho2StepBorrow,
		{stepOpBorrowFirst, lenderMorphoBlue, stepOpBorrowOwing, lenderMorphoBlue}:               935_000,
		{stepOpBorrowOwing, lenderMorphoBlue, stepOpBorrowFirst, lenderMorphoBlue}:               890_000,
		{stepOpRepayFullAndFree, lenderMorphoBlue, stepOpBorrowFirst, lenderMorphoBlue}:          gasMorpho2StepCross,
		{stepOpFreeZeroDebtPledge, lenderMorphoBlue, stepOpBorrowFirst, lenderMorphoBlue}:        795_000,
		{stepOpFreeZeroDebtPledge, lenderMorphoBlue, stepOpBorrowOwing, lenderMorphoBlue}:        805_000,
		{stepOpRepayFullAndFree, lenderMorphoBlue, stepOpBorrowOwing, lenderMorphoBlue}:          735_000,
	},
	limit2Step: map[step2LimitKey]int64{
		makeStep2LimitKey(lenderVenus, lenderVenus):           gasLimitVenus2Step,
		makeStep2LimitKey(lenderMorphoBlue, lenderMorphoBlue): gasLimitMorpho2Step,
	},
}

// gasForStep prices a swap whose one lender operation is s.
func (g *stepGasTable) gasForStep(s stepDesc) int64 {
	if v := g.step1Gas[step1Key{op: s.op, kind: s.kind}]; v > 0 {
		return v
	}
	if s.kind == lenderVenus {
		return gasVenus
	}
	// Other one-step lenders keep the flat charge.
	return gasRoute
}

// gasForPlan prices a size the front routes through pool.swap. The tracker
// prices direct custody before consulting the pool's step plan.
func (g *stepGasTable) gasForPlan(p swapStepPlan, kinds []uint8) int64 {
	if p.status != stepStatusFillable {
		return 0
	}
	switch p.poolPath {
	case stepPathCustody, stepPathOwnSwap, stepPathOwnSwapRead:
		return gasOwnRoute
	case stepPathLender:
		// Use only lenders included in the limit for this pair.
		if !slices.Contains(kinds, p.step1.kind) || (p.stepCount == 2 && !slices.Contains(kinds, p.step2.kind)) {
			return 0
		}
		switch p.stepCount {
		case 1:
			return g.gasForStep(p.step1)
		case 2:
			if v := g.step2Gas[step2Key{
				op1: p.step1.op, kind1: p.step1.kind,
				op2: p.step2.op, kind2: p.step2.kind,
			}]; v > 0 {
				return v
			}
			// not measured: a swap that does both steps costs no less than the dearer alone
			return max(g.gasForStep(p.step1), g.gasForStep(p.step2))
		}
	}
	return 0
}

// gasLimitForPool returns the pool-worst-case GasLimit for a direction given maxPoolSteps and the
// live lender kinds reachable for the pair. When maxPoolSteps == 2, takes the maximum
// limit across every reachable unordered kind pair, falling back to limitUnmeasuredFallback
// (4,500,000) for any unmeasured pair. When maxPoolSteps <= 1, keeps gasLimitRoute (3,500,000).
func (g *stepGasTable) gasLimitForPool(maxPoolSteps uint8, kinds []uint8) int64 {
	if maxPoolSteps <= 1 {
		return gasLimitRoute
	}
	// A custody fill can move to a route before settlement. Unknown
	// reachability keeps the upper limit. A verified empty list adds no pair.
	if kinds == nil {
		return max(limitUnmeasuredFallback, gasLimitRoute)
	}
	var worst2 int64
	for i, k1 := range kinds {
		for _, k2 := range kinds[i:] {
			l := g.limit2Step[makeStep2LimitKey(k1, k2)]
			if l <= 0 {
				// unmeasured: falls back to dearest measured row (not measured yet)
				l = limitUnmeasuredFallback
			}
			worst2 = max(worst2, l)
		}
	}
	return max(worst2, gasLimitRoute)
}

// stepRead names a pool whose per-size swapSteps plans are asked beside quotes and plans.
type stepRead struct {
	pool       common.Address
	caps       stepCaps
	venues     [2][maxLenders]stepVenue
	incomplete [2]bool
	twoLend    [2]bool // two lenders of one pair lend
	route      [2]int64
	kinds      [2][]uint8
}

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

// readStepPlans decodes stepRead.calls' answers by direction and size.
func (sr *stepRead) readStepPlans(rets [][]byte, points [2][]*big.Int) (plans [2][]swapStepPlan, ok [2][]bool) {
	k := 0
	for dir := range points {
		plans[dir] = make([]swapStepPlan, len(points[dir]))
		ok[dir] = make([]bool, len(points[dir]))
		for i := range points[dir] {
			if k < len(rets) {
				p, valid := decodeSwapSteps(rets[k])
				if valid && sr.caps.matches(dir, p) &&
					sr.accepts(dir, p.step1) && sr.accepts(dir, p.step2) {
					plans[dir][i], ok[dir][i] = p, true
				}
			}
			k++
		}
	}
	return plans, ok
}

// gapSizes are the sizes that narrow the gaps of a ladder (run), the pairs of neighbouring sizes it quotes nothing
// between, whatever left them: the end of the pool's own tokens (from, Credit.From) and those of stepGaps
// (Credit.StepGaps). A gap is asked about at its two ends and at two sizes a third apart between them, so the next is a
// third as wide, or at most three times what the door refuses in it. At 1/128 of its middle it is narrow, and asked about
// 1/256 to either side of that, which holds both ends. A refresh asks for maxGapSizes at most, whole gaps from the
// smallest on.
func gapSizes(run []Point, from int, stepGaps []int) (sizes []*big.Int) {
	for _, k := range append([]int{from}, stepGaps...) {
		if k < 1 || k >= len(run) || run[k-1][0] == nil || run[k][0] == nil {
			continue
		}
		lo, hi := run[k-1][0].ToBig(), run[k][0].ToBig()
		width := new(big.Int).Sub(hi, lo)
		mid := new(big.Int).Add(lo, new(big.Int).Rsh(width, 1))
		off := new(big.Int).Rsh(mid, 8)
		about := []*big.Int{new(big.Int).Sub(mid, off), new(big.Int).Add(mid, off)}
		if width.Cmp(off.Lsh(off, 1)) > 0 {
			third := new(big.Int).Quo(width.Add(width, big.NewInt(2)), big.NewInt(3))
			about = []*big.Int{lo, new(big.Int).Add(lo, third), new(big.Int).Sub(hi, third), hi}
		}
		if len(sizes)+len(about) <= maxGapSizes {
			sizes = append(sizes, about...)
		}
	}
	return sizes
}
