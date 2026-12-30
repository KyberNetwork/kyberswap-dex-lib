package efficientprop

import (
	"bytes"
	"context"
	"fmt"
	"maps"
	"math/big"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/goccy/go-json"
	"github.com/holiman/uint256"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/test"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/valueobject"
)

// onEthereum is what fills cost on creditChain's chain.
var onEthereum = stepGasOn(valueobject.ChainIDEthereum)

var swapStepsSelector = hexutil.Encode(poolABI.Methods["swapSteps"].ID)

// packSwapStepsWord encodes a swapStepPlan into the 256-bit uint256 word defined in steps.go.
func packSwapStepsWord(p swapStepPlan) *big.Int {
	w := new(big.Int)
	if p.capFlag {
		w.SetBit(w, stepBitCapFlag, 1)
	}
	if p.multiLenderPair {
		w.SetBit(w, stepBitMultiLender, 1)
	}
	if p.twoWayCross {
		w.SetBit(w, stepBitTwoWayCross, 1)
	}
	orByte := func(v uint8, shift uint) {
		if v != 0 {
			w.Or(w, new(big.Int).Lsh(big.NewInt(int64(v)), shift))
		}
	}
	orByte(p.status, stepShiftStatus)
	orByte(p.stepCount, stepShiftCount)
	orByte(p.maxPoolSteps, stepShiftMaxPoolSteps)
	orByte(p.poolPath, stepShiftPoolPath)
	orByte(p.step1.op, stepShiftStep1+stepOpOff)
	orByte(p.step1.kind, stepShiftStep1+stepKindOff)
	orByte(p.step1.venueID, stepShiftStep1+stepVenueIDOff)
	orByte(p.step2.op, stepShiftStep2+stepOpOff)
	orByte(p.step2.kind, stepShiftStep2+stepKindOff)
	orByte(p.step2.venueID, stepShiftStep2+stepVenueIDOff)
	if p.step1BoundIn != nil && p.step1BoundIn.Sign() > 0 {
		b := new(big.Int).And(p.step1BoundIn, stepBoundInMask)
		w.Or(w, b.Lsh(b, stepShiftBoundIn))
	}
	return w
}

func packSwapStepsRet(p swapStepPlan) []byte {
	return packOut(fakePoolABI, "swapSteps", packSwapStepsWord(p))
}

// Helper constructors for canonical swapSteps words.
func capOnlyWord(multiLender, twoWayCross bool, maxPoolSteps uint8) *big.Int {
	return packSwapStepsWord(swapStepPlan{
		capFlag:         true,
		multiLenderPair: multiLender,
		twoWayCross:     twoWayCross,
		status:          stepStatusCapOnly,
		maxPoolSteps:    maxPoolSteps,
		step1:           noStepDesc,
		step2:           noStepDesc,
	})
}

func ownCoinsWord(multiLender, twoWayCross bool, maxPoolSteps, path uint8) *big.Int {
	return packSwapStepsWord(swapStepPlan{
		capFlag:         true,
		multiLenderPair: multiLender,
		twoWayCross:     twoWayCross,
		status:          stepStatusFillable,
		stepCount:       0,
		maxPoolSteps:    maxPoolSteps,
		poolPath:        path,
		step1:           noStepDesc,
		step2:           noStepDesc,
	})
}

func oneStepWord(multiLender, twoWayCross bool, maxPoolSteps uint8, s1 stepDesc) *big.Int {
	return packSwapStepsWord(swapStepPlan{
		capFlag:         true,
		multiLenderPair: multiLender,
		twoWayCross:     twoWayCross,
		status:          stepStatusFillable,
		stepCount:       1,
		maxPoolSteps:    maxPoolSteps,
		poolPath:        stepPathLender,
		step1:           s1,
		step2:           noStepDesc,
	})
}

func twoStepWord(multiLender, twoWayCross bool, maxPoolSteps uint8, s1, s2 stepDesc, bound *big.Int) *big.Int {
	return packSwapStepsWord(swapStepPlan{
		capFlag:         true,
		multiLenderPair: multiLender,
		twoWayCross:     twoWayCross,
		status:          stepStatusFillable,
		stepCount:       2,
		maxPoolSteps:    maxPoolSteps,
		poolPath:        stepPathLender,
		step1:           s1,
		step2:           s2,
		step1BoundIn:    bound,
	})
}

func TestSwapStepsDecodeAndValidation(t *testing.T) {
	maxU128 := new(big.Int).Sub(new(big.Int).Lsh(big.NewInt(1), 128), big.NewInt(1))

	t.Run("exact bit layout and round-trip", func(t *testing.T) {
		// Verify step1 at bits 32..63, step2 at bits 64..95, no-step = 0x00ffff00, step1BoundIn at 96..223.
		wCap := capOnlyWord(true, true, 2)
		assert.Equal(t, uint64(stepNoStep), bits(wCap, 32, 32), "step1 no-step is 0x00ffff00 at bits 32..63")
		assert.Equal(t, uint64(stepNoStep), bits(wCap, 64, 32), "step2 no-step is 0x00ffff00 at bits 64..95")
		assert.Equal(t, uint(1), wCap.Bit(255), "bit 255 CAP_FLAG")
		assert.Equal(t, uint(1), wCap.Bit(254), "bit 254 CAP_MULTI_LENDER_PAIR")
		assert.Equal(t, uint(1), wCap.Bit(253), "bit 253 CAP_TWO_WAY_CROSS")

		w2 := twoStepWord(true, true, 2,
			stepDesc{op: stepOpRepayFullAndFree, kind: 2, venueID: 4},
			stepDesc{op: stepOpBorrowFirst, kind: 0, venueID: 7},
			big.NewInt(0x123456789abcdef),
		)
		assert.Equal(t, uint64(0x00040202), bits(w2, 32, 32), "step1 packed at 32..63 with trailing zero byte")
		assert.Equal(t, uint64(0x00070004), bits(w2, 64, 32), "step2 packed at 64..95 with trailing zero byte")

		cases := []swapStepPlan{
			{capFlag: true, status: stepStatusCapOnly, poolPath: stepPathOwnSwap, step1: noStepDesc, step2: noStepDesc},
			{
				capFlag: true, status: stepStatusCapOnly, maxPoolSteps: 1,
				step1: noStepDesc, step2: noStepDesc,
			},
			{
				capFlag: true, twoWayCross: true, multiLenderPair: true,
				status: stepStatusCapOnly, maxPoolSteps: 2,
				step1: noStepDesc, step2: noStepDesc,
			},
			{
				capFlag: true, twoWayCross: true, status: stepStatusUnfillable, maxPoolSteps: 2,
				step1: noStepDesc, step2: noStepDesc,
			},
			{
				capFlag: true, twoWayCross: true,
				status: stepStatusFillable, stepCount: 0, maxPoolSteps: 2, poolPath: stepPathCustody,
				step1: noStepDesc, step2: noStepDesc,
			},
			{
				capFlag: true, twoWayCross: true,
				status: stepStatusFillable, stepCount: 0, maxPoolSteps: 2, poolPath: stepPathOwnSwap,
				step1: noStepDesc, step2: noStepDesc,
			},
			{
				capFlag: true, twoWayCross: true,
				status: stepStatusFillable, stepCount: 0, maxPoolSteps: 2, poolPath: stepPathOwnSwapRead,
				step1: noStepDesc, step2: noStepDesc,
			},
			{
				capFlag: true, twoWayCross: true,
				status: stepStatusFillable, stepCount: 1, maxPoolSteps: 2, poolPath: stepPathLender,
				step1: stepDesc{op: stepOpRepayPartial, kind: 0, venueID: 1},
				step2: noStepDesc,
			},
			{
				capFlag: true, twoWayCross: true, multiLenderPair: true,
				status: stepStatusFillable, stepCount: 2, maxPoolSteps: 2, poolPath: stepPathLender,
				step1:        stepDesc{op: stepOpRepayFullAndFree, kind: 2, venueID: 0},
				step2:        stepDesc{op: stepOpBorrowFirst, kind: 2, venueID: 1},
				step1BoundIn: maxU128,
			},
			{
				capFlag: true, multiLenderPair: true,
				status: stepStatusFillable, stepCount: 2, maxPoolSteps: 2, poolPath: stepPathLender,
				step1:        stepDesc{op: stepOpBorrowOwing, kind: lenderMorphoBlue, venueID: 0},
				step2:        stepDesc{op: stepOpBorrowFirst, kind: 16, venueID: 3},
				step1BoundIn: big.NewInt(123_456_789),
			},
			{
				capFlag: true, multiLenderPair: true,
				status: stepStatusFillable, stepCount: 2, maxPoolSteps: 2, poolPath: stepPathLender,
				step1:        stepDesc{op: stepOpFreeZeroDebtPledge, kind: lenderMorphoBlue, venueID: 0},
				step2:        stepDesc{op: stepOpRepayPartial, kind: 1, venueID: 1},
				step1BoundIn: big.NewInt(999_999),
			},
		}
		for i, want := range cases {
			got, ok := decodeSwapSteps(packSwapStepsRet(want))
			require.True(t, ok, "case %d", i)
			assert.Equal(t, want.capFlag, got.capFlag, "case %d", i)
			assert.Equal(t, want.multiLenderPair, got.multiLenderPair, "case %d", i)
			assert.Equal(t, want.twoWayCross, got.twoWayCross, "case %d", i)
			assert.Equal(t, want.status, got.status, "case %d", i)
			assert.Equal(t, want.stepCount, got.stepCount, "case %d", i)
			assert.Equal(t, want.maxPoolSteps, got.maxPoolSteps, "case %d", i)
			assert.Equal(t, want.poolPath, got.poolPath, "case %d", i)
			assert.Equal(t, want.step1, got.step1, "case %d", i)
			assert.Equal(t, want.step2, got.step2, "case %d", i)
			assert.True(t, sameBig(want.step1BoundIn, got.step1BoundIn), "case %d", i)
		}
	})

	t.Run("fail closed on malformed or invalid words", func(t *testing.T) {
		validRet := packOut(fakePoolABI, "swapSteps", capOnlyWord(false, false, 1))
		_, ok := decodeSwapSteps(nil)
		assert.False(t, ok, "revert")
		_, ok = decodeSwapSteps([]byte{})
		assert.False(t, ok, "empty")
		_, ok = decodeSwapSteps(validRet[:31])
		assert.False(t, ok, "short")
		_, ok = decodeSwapSteps(append(append([]byte{}, validRet...), make([]byte, 32)...))
		assert.False(t, ok, "too long")

		badPlans := map[string]swapStepPlan{
			"cap with read":                           {capFlag: true, status: stepStatusCapOnly, poolPath: stepPathOwnSwapRead, step1: noStepDesc, step2: noStepDesc},
			"cap with lender path":                    {capFlag: true, status: stepStatusCapOnly, poolPath: stepPathLender, step1: noStepDesc, step2: noStepDesc},
			"unfillable with count":                   {capFlag: true, status: stepStatusUnfillable, maxPoolSteps: 1, stepCount: 1, step1: noStepDesc, step2: noStepDesc},
			"unfillable with first slot":              {capFlag: true, status: stepStatusUnfillable, step1: stepDesc{op: stepOpRepayPartial}, step2: noStepDesc},
			"unfillable with second slot":             {capFlag: true, status: stepStatusUnfillable, step1: noStepDesc, step2: stepDesc{op: stepOpBorrowFirst}},
			"missing CAP_FLAG":                        {capFlag: false, status: stepStatusCapOnly, maxPoolSteps: 1, step1: noStepDesc, step2: noStepDesc},
			"invalid status 3":                        {capFlag: true, status: 3, step1: noStepDesc, step2: noStepDesc},
			"stepCount > 2":                           {capFlag: true, status: stepStatusFillable, stepCount: 3, maxPoolSteps: 2, poolPath: stepPathLender},
			"maxPoolSteps > 2":                        {capFlag: true, twoWayCross: true, status: stepStatusCapOnly, maxPoolSteps: 3, step1: noStepDesc, step2: noStepDesc},
			"maxPoolSteps > 1 with bits 253..254 off": {capFlag: true, status: stepStatusCapOnly, maxPoolSteps: 2, step1: noStepDesc, step2: noStepDesc},
			"poolPath > 3":                            {capFlag: true, status: stepStatusFillable, poolPath: 4, step1: noStepDesc, step2: noStepDesc},
			"stepCount > maxPoolSteps":                {capFlag: true, status: stepStatusFillable, stepCount: 2, maxPoolSteps: 1, poolPath: stepPathLender, step1: stepDesc{op: stepOpBorrowFirst}, step2: stepDesc{op: stepOpBorrowFirst}},
			"lender path with 0 steps":                {capFlag: true, status: stepStatusFillable, stepCount: 0, maxPoolSteps: 2, poolPath: stepPathLender, step1: noStepDesc, step2: noStepDesc},
			"custody path with 1 step":                {capFlag: true, status: stepStatusFillable, stepCount: 1, maxPoolSteps: 2, poolPath: stepPathCustody, step1: stepDesc{op: stepOpBorrowFirst}, step2: noStepDesc},
			"custody without noStep":                  {capFlag: true, status: stepStatusFillable, stepCount: 0, maxPoolSteps: 2, poolPath: stepPathCustody, step1: stepDesc{}, step2: noStepDesc},
			"step1 op none on 1-step":                 {capFlag: true, status: stepStatusFillable, stepCount: 1, maxPoolSteps: 2, poolPath: stepPathLender, step1: noStepDesc, step2: noStepDesc},
			"step1 op unknown 6":                      {capFlag: true, status: stepStatusFillable, stepCount: 1, maxPoolSteps: 2, poolPath: stepPathLender, step1: stepDesc{op: 6}, step2: noStepDesc},
			"step2 not 0xffff00 on 1step":             {capFlag: true, status: stepStatusFillable, stepCount: 1, maxPoolSteps: 2, poolPath: stepPathLender, step1: stepDesc{op: stepOpBorrowFirst}, step2: stepDesc{}},
			"step2 op set on 1-step":                  {capFlag: true, status: stepStatusFillable, stepCount: 1, maxPoolSteps: 2, poolPath: stepPathLender, step1: stepDesc{op: stepOpBorrowFirst}, step2: stepDesc{op: stepOpBorrowFirst}},
			"step2 op none on 2-step":                 {capFlag: true, status: stepStatusFillable, stepCount: 2, maxPoolSteps: 2, poolPath: stepPathLender, step1: stepDesc{op: stepOpRepayFullAndFree}, step2: noStepDesc},
			"step2 op unknown 6":                      {capFlag: true, status: stepStatusFillable, stepCount: 2, maxPoolSteps: 2, poolPath: stepPathLender, step1: stepDesc{op: stepOpRepayFullAndFree}, step2: stepDesc{op: 6}},
			"capOnly with stepCount != 0":             {capFlag: true, status: stepStatusCapOnly, stepCount: 1, maxPoolSteps: 1, step1: noStepDesc, step2: noStepDesc},
			"capOnly without noStep":                  {capFlag: true, status: stepStatusCapOnly, maxPoolSteps: 1, step1: stepDesc{}, step2: noStepDesc},
			"capOnly with step1BoundIn":               {capFlag: true, status: stepStatusCapOnly, maxPoolSteps: 1, step1: noStepDesc, step2: noStepDesc, step1BoundIn: big.NewInt(1)},
			"step1 partial repay with step2":          {capFlag: true, twoWayCross: true, multiLenderPair: true, status: stepStatusFillable, stepCount: 2, maxPoolSteps: 2, poolPath: stepPathLender, step1: stepDesc{op: stepOpRepayPartial, kind: 2, venueID: 0}, step2: stepDesc{op: stepOpBorrowFirst, kind: 2, venueID: 1}},
			"step1 partial repay with repay step2":    {capFlag: true, twoWayCross: true, multiLenderPair: true, status: stepStatusFillable, stepCount: 2, maxPoolSteps: 2, poolPath: stepPathLender, step1: stepDesc{op: stepOpRepayPartial, kind: 2, venueID: 0}, step2: stepDesc{op: stepOpRepayFullAndFree, kind: 2, venueID: 1}},
			"crossing without bit 253":                {capFlag: true, multiLenderPair: true, status: stepStatusFillable, stepCount: 2, maxPoolSteps: 2, poolPath: stepPathLender, step1: stepDesc{op: stepOpRepayFullAndFree, kind: 2, venueID: 0}, step2: stepDesc{op: stepOpBorrowFirst, kind: 2, venueID: 1}},
			"free-to-borrow without bit 253":          {capFlag: true, multiLenderPair: true, status: stepStatusFillable, stepCount: 2, maxPoolSteps: 2, poolPath: stepPathLender, step1: stepDesc{op: stepOpFreeZeroDebtPledge, kind: 2, venueID: 0}, step2: stepDesc{op: stepOpBorrowOwing, kind: 2, venueID: 1}},
			"two-lender borrow without bit 254":       {capFlag: true, twoWayCross: true, status: stepStatusFillable, stepCount: 2, maxPoolSteps: 2, poolPath: stepPathLender, step1: stepDesc{op: stepOpBorrowFirst, kind: 0, venueID: 0}, step2: stepDesc{op: stepOpBorrowFirst, kind: 0, venueID: 1}},
			"two-lender repay without bit 254":        {capFlag: true, twoWayCross: true, status: stepStatusFillable, stepCount: 2, maxPoolSteps: 2, poolPath: stepPathLender, step1: stepDesc{op: stepOpRepayFullAndFree, kind: 0, venueID: 0}, step2: stepDesc{op: stepOpRepayPartial, kind: 0, venueID: 1}},
			"borrow followed by repay":                {capFlag: true, twoWayCross: true, multiLenderPair: true, status: stepStatusFillable, stepCount: 2, maxPoolSteps: 2, poolPath: stepPathLender, step1: stepDesc{op: stepOpBorrowOwing, kind: 0, venueID: 0}, step2: stepDesc{op: stepOpFreeZeroDebtPledge, kind: 0, venueID: 1}},
		}
		for name, bad := range badPlans {
			_, ok := decodeSwapSteps(packSwapStepsRet(bad))
			assert.False(t, ok, name)
		}

		// Every reserved/zero bit (step1 pad bits 56..63, step2 pad bits 88..95, bits 224..252) must fail closed.
		checkedReserved := 0
		for bit := range 256 {
			if stepReservedMask.Bit(bit) == 0 {
				continue
			}
			checkedReserved++
			w := capOnlyWord(false, false, 1)
			w.SetBit(w, bit, 1)
			_, ok := decodeSwapSteps(packOut(fakePoolABI, "swapSteps", w))
			assert.False(t, ok, "reserved bit %d set", bit)
		}
		assert.Equal(t, 8+8+29, checkedReserved, "step1 pad (8) + step2 pad (8) + bits 224..252 (29)")
	})

	t.Run("readStepCaps", func(t *testing.T) {
		assert.True(t, readStepCaps([2][]byte{}).legacy)
		off := packOut(fakePoolABI, "swapSteps", capOnlyWord(false, false, 1))
		on := packOut(fakePoolABI, "swapSteps", capOnlyWord(true, true, 2))
		c := readStepCaps([2][]byte{on, off})
		assert.False(t, c.legacy)
		assert.Equal(t, [2]bool{true, true}, c.valid)
		assert.Equal(t, [2]bool{true, false}, c.twoWayCross)
		assert.Equal(t, [2]bool{true, false}, c.multiLenderPair)
		assert.Equal(t, [2]uint8{2, 1}, c.maxPoolSteps)

		for _, bad := range [][]byte{
			nil, {}, make([]byte, 32), make([]byte, 64),
			packOut(fakePoolABI, "swapSteps", ownCoinsWord(false, true, 2, stepPathCustody)),
			packOut(fakePoolABI, "swapSteps", capOnlyWord(false, false, 2)),
		} {
			for dir := range 2 {
				views := [2][]byte{on, on}
				views[dir] = bad
				c = readStepCaps(views)
				assert.False(t, c.legacy)
				assert.False(t, c.valid[dir])
				assert.True(t, c.valid[1-dir])
				assert.Equal(t, uint8(2), c.maxPoolSteps[1-dir])
			}
		}
		c = readStepCaps([2][]byte{make([]byte, 32), nil})
		assert.False(t, c.legacy)
		assert.Equal(t, [2]bool{}, c.valid)
	})

	t.Run("golden word vectors", func(t *testing.T) {
		wordHex := func(first4, mid16, last12 string) []byte {
			b := common.FromHex("0x" + first4 + mid16 + last12)
			require.Len(t, b, 32)
			return b
		}
		const zeroMid = "00000000000000000000000000000000"
		venusKinds := []uint8{lenderVenus}

		vectors := []struct {
			name    string
			ret     []byte
			want    swapStepPlan
			wantGas int64 // 0 for capOnly
		}{
			{
				name: "amountIn 0, second step on",
				ret:  wordHex("a0000000", zeroMid, "00ffff0000ffff0000020002"),
				want: swapStepPlan{
					capFlag: true, twoWayCross: true,
					status: stepStatusCapOnly, stepCount: 0, maxPoolSteps: 2, poolPath: stepPathCustody,
					step1: noStepDesc, step2: noStepDesc,
				},
			},
			{
				name: "own coins, cheap fill off",
				ret:  wordHex("a0000000", zeroMid, "00ffff0000ffff0001020001"),
				want: swapStepPlan{
					capFlag: true, twoWayCross: true,
					status: stepStatusFillable, stepCount: 0, maxPoolSteps: 2, poolPath: stepPathOwnSwap,
					step1: noStepDesc, step2: noStepDesc,
				},
				wantGas: gasOwnRoute,
			},
			{
				name: "loan paid back whole",
				ret:  wordHex("a0000000", zeroMid, "00ffff000000020203020101"),
				want: swapStepPlan{
					capFlag: true, twoWayCross: true,
					status: stepStatusFillable, stepCount: 1, maxPoolSteps: 2, poolPath: stepPathLender,
					step1: stepDesc{op: stepOpRepayFullAndFree, kind: lenderVenus, venueID: 0},
					step2: noStepDesc,
				},
				wantGas: gasVenus1StepRepayFull,
			},
			{
				name: "further loan, second step on",
				ret:  wordHex("a0000000", zeroMid, "00ffff000000020503020101"),
				want: swapStepPlan{
					capFlag: true, twoWayCross: true,
					status: stepStatusFillable, stepCount: 1, maxPoolSteps: 2, poolPath: stepPathLender,
					step1: stepDesc{op: stepOpBorrowOwing, kind: lenderVenus, venueID: 0},
					step2: noStepDesc,
				},
				wantGas: gasVenus1StepBorrowOwing,
			},
			{
				name: "further loan, second step off",
				ret:  wordHex("80000000", zeroMid, "00ffff000000020503010101"),
				want: swapStepPlan{
					capFlag: true, twoWayCross: false,
					status: stepStatusFillable, stepCount: 1, maxPoolSteps: 1, poolPath: stepPathLender,
					step1: stepDesc{op: stepOpBorrowOwing, kind: lenderVenus, venueID: 0},
					step2: noStepDesc,
				},
				wantGas: gasVenus1StepBorrowOwing,
			},
			{
				name: "crossing: loan paid whole, first loan of other coin",
				ret:  wordHex("a0000000", zeroMid, "000102040000020203020201"),
				want: swapStepPlan{
					capFlag: true, twoWayCross: true,
					status: stepStatusFillable, stepCount: 2, maxPoolSteps: 2, poolPath: stepPathLender,
					step1: stepDesc{op: stepOpRepayFullAndFree, kind: lenderVenus, venueID: 0},
					step2: stepDesc{op: stepOpBorrowFirst, kind: lenderVenus, venueID: 1},
				},
				wantGas: gasVenus2StepCross,
			},
			{
				name: "crossing with non-zero step1BoundIn in middle 16 bytes",
				ret:  wordHex("a0000000", "000000000000152d02c7e14af6800000", "000102040000020203020201"),
				want: swapStepPlan{
					capFlag: true, twoWayCross: true,
					status: stepStatusFillable, stepCount: 2, maxPoolSteps: 2, poolPath: stepPathLender,
					step1:        stepDesc{op: stepOpRepayFullAndFree, kind: lenderVenus, venueID: 0},
					step2:        stepDesc{op: stepOpBorrowFirst, kind: lenderVenus, venueID: 1},
					step1BoundIn: bi("100000000000000000000000"), // 100,000e18
				},
				wantGas: gasVenus2StepCross,
			},
		}
		for _, tc := range vectors {
			got, ok := decodeSwapSteps(tc.ret)
			require.True(t, ok, tc.name)
			assert.Equal(t, tc.want.capFlag, got.capFlag, tc.name)
			assert.Equal(t, tc.want.multiLenderPair, got.multiLenderPair, tc.name)
			assert.Equal(t, tc.want.twoWayCross, got.twoWayCross, tc.name)
			assert.Equal(t, tc.want.status, got.status, tc.name)
			assert.Equal(t, tc.want.stepCount, got.stepCount, tc.name)
			assert.Equal(t, tc.want.maxPoolSteps, got.maxPoolSteps, tc.name)
			assert.Equal(t, tc.want.poolPath, got.poolPath, tc.name)
			assert.Equal(t, tc.want.step1, got.step1, tc.name)
			assert.Equal(t, tc.want.step2, got.step2, tc.name)
			assert.True(t, sameBig(tc.want.step1BoundIn, got.step1BoundIn), tc.name)
			// Re-encoding matches the exact golden bytes!
			assert.Equal(t, tc.ret, packSwapStepsRet(got), "%s: round-trip bytes", tc.name)
			if tc.wantGas > 0 {
				assert.Equal(t, tc.wantGas, defaultStepGasTable.gasForPlan(got, venusKinds), tc.name)
			}
		}
	})
}

// A pool that does not answer swapSteps (swapSteps(0) reverts) MUST be billed and quoted bit-for-bit
// as before (one figure a lender, StepGas == nil, StepGaps == nil, zero per-size swapSteps RPC calls).
func TestLegacyPoolNoSwapStepsBitForBitIdentical(t *testing.T) {
	runLegacy := func(t *testing.T, name string, kind uint8, build func() *fakeChain, trackPool func(*testing.T, *fakeChain) (entity.Pool, *node)) {
		t.Helper()
		t.Run(name, func(t *testing.T) {
			ch := build()
			oldPool, oldNode := trackPool(t, ch)
			oldExtra := extraOf(t, oldPool)
			require.NotNil(t, oldExtra.Credit)
			assert.Nil(t, oldExtra.Credit.StepGas, "legacy pool emits no stepGas")
			assert.Nil(t, oldExtra.Credit.StepGaps, "legacy pool emits no stepGaps")
			assert.NotContains(t, oldPool.Extra, `"stepGas"`)
			assert.NotContains(t, oldPool.Extra, `"stepGaps"`)
			require.NotNil(t, oldExtra.Credit.Limit)
			limit, want := gasLimitOf([]uint8{kind}, true), bothClasses(oldExtra, kind)
			assert.Equal(t, [2]int64{limit, limit}, *oldExtra.Credit.Limit)
			assert.Equal(t, want, oldExtra.Credit.Gas)

			// Verify zero per-size (amountIn > 0) swapSteps calls on legacy pool.
			headZeroCalls, nonZeroCalls := 0, 0
			for _, c := range oldNode.calls() {
				if len(c.data) < 4 || hexutil.Encode(c.data[:4]) != swapStepsSelector {
					continue
				}
				args, err := poolABI.Methods["swapSteps"].Inputs.Unpack(c.data[4:])
				require.NoError(t, err)
				if args[2].(*big.Int).Sign() == 0 {
					headZeroCalls++
				} else {
					nonZeroCalls++
				}
			}
			assert.GreaterOrEqual(t, headZeroCalls, 2, "head capability probes sent")
			assert.Zero(t, nonZeroCalls, "no per-size swapSteps calls when swapSteps(0) reverts")

			// CalcAmountOut and CalcAmountIn match exact legacy flat gas and outputs bit for bit.
			sim, err := NewPoolSimulator(pool.FactoryParams{EntityPool: oldPool})
			require.NoError(t, err)
			weth, usdc := hexutil.Encode(testWETH[:]), hexutil.Encode(testUSDC[:])
			from := oldExtra.Credit.From[0]
			require.Greater(t, from, 0)
			require.Less(t, from, len(oldExtra.Credit.Ladders[0]))
			for k, pt := range oldExtra.Credit.Ladders[0] {
				wantGas := want[0][0]
				wantRouted := false
				if k >= from {
					wantGas = want[0][1]
					wantRouted = true
				}
				out, eOut := calc(sim, weth, usdc, pt[0].ToBig(), nil)
				require.NoError(t, eOut)
				expected, err := ch.listings[1].sides[0].quote(pt[0].ToBig())
				require.NoError(t, err)
				assert.Equal(t, expected, out.TokenAmountOut.Amount)
				assert.Equal(t, pt[0].ToBig().Cmp(big.NewInt(2e18)) > 0, wantRouted)
				assert.Equal(t, wantGas, out.Gas)
				assert.Equal(t, SwapInfo{Routed: wantRouted, GasLimit: limit}, out.SwapInfo)

				in, eIn := sim.CalcAmountIn(pool.CalcAmountInParams{
					TokenAmountOut: pool.TokenAmount{Token: usdc, Amount: expected}, TokenIn: weth,
				})
				require.NoError(t, eIn)
				assert.Equal(t, pt[0].ToBig(), in.TokenAmountIn.Amount)
				assert.Equal(t, wantGas, in.Gas)
				assert.Equal(t, SwapInfo{Routed: wantRouted, GasLimit: limit}, in.SwapInfo)
			}
		})
	}

	runLegacy(t, "builder-eth-morpho", lenderMorphoBlue, creditChain, func(t *testing.T, ch *fakeChain) (entity.Pool, *node) {
		p, n, _ := creditTrack(t, ch, false)
		return p, n
	})
	runLegacy(t, "builder-eth-venus", lenderVenus, func() *fakeChain {
		ch := creditChain()
		lentBy(ch, fakeLender{0, 1, lenderVenus})
		return ch
	}, func(t *testing.T, ch *fakeChain) (entity.Pool, *node) {
		p, n, _ := creditTrack(t, ch, false)
		return p, n
	})
	runLegacy(t, "head-base-morpho", lenderMorphoBlue, func() *fakeChain {
		ch := trackedChain()
		lentBy(ch, fakeLender{0, 1, 0})
		return ch
	}, func(t *testing.T, ch *fakeChain) (entity.Pool, *node) {
		n := ch.node(t, 900)
		return track(t, n, listed(t, n)), n
	})
	runLegacy(t, "head-base-venus", lenderVenus, func() *fakeChain {
		ch := trackedChain()
		lentBy(ch, fakeLender{0, 1, lenderVenus})
		return ch
	}, func(t *testing.T, ch *fakeChain) (entity.Pool, *node) {
		n := ch.node(t, 900)
		return track(t, n, listed(t, n)), n
	})

	t.Run("legacy cheap-fill-off preserves gasOwnRoute", func(t *testing.T) {
		ch := trackedChain()
		lentBy(ch, fakeLender{0, 1, lenderMorphoBlue})
		ch.listings[1].route[0] = &fakeRoute{custodyTo: 0}
		ch.balances[[2]common.Address{testUSDC, testPoolA}] = big.NewInt(7_000e6)
		n := ch.node(t, 900)
		p := track(t, n, listed(t, n))
		e := extraOf(t, p)
		require.NotNil(t, e.Credit)
		assert.Nil(t, e.Credit.StepGas)
		assert.Equal(t, [2]int64{twoAtMorpho, twoAtMorpho}, *e.Credit.Limit)
		assert.Equal(t, gasOwnRoute, e.Credit.Gas[0][0])
		assert.Equal(t, gasRoute, e.Credit.Gas[0][1])
	})

	t.Run("unavailable lender plans leave custody available", func(t *testing.T) {
		cases := []struct {
			name string
			edit func(*fakeChain)
		}{
			{
				name: "wrong length 64 bytes",
				edit: func(ch *fakeChain) { ch.poolAnswer(testPoolA, "swapSteps", make([]byte, 64)) },
			},
			{
				name: "bit 255 zero on non-reverting 32-byte word",
				edit: func(ch *fakeChain) {
					w := capOnlyWord(false, false, 1)
					w.SetBit(w, stepBitCapFlag, 0)
					ch.swapStepsAt = func(_ common.Address, _, _ common.Address, _ *big.Int, _, _ uint64) (bool, *big.Int) {
						return true, new(big.Int).Set(w)
					}
				},
			},
			{
				name: "reserved bit set",
				edit: func(ch *fakeChain) {
					w := capOnlyWord(false, true, 2)
					w.SetBit(w, 240, 1)
					ch.swapStepsAt = func(_ common.Address, _, _ common.Address, _ *big.Int, _, _ uint64) (bool, *big.Int) {
						return true, new(big.Int).Set(w)
					}
				},
			},
			{
				name: "bits 253..254 off with maxPoolSteps 2",
				edit: func(ch *fakeChain) {
					ch.swapStepsAt = func(_ common.Address, _, _ common.Address, amountIn *big.Int, _, _ uint64) (bool, *big.Int) {
						if amountIn.Sign() == 0 {
							return true, capOnlyWord(false, false, 2)
						}
						return true, oneStepWord(false, false, 1, stepDesc{op: stepOpBorrowFirst, kind: lenderVenus, venueID: 0})
					}
				},
			},
			{
				name: "half revert across directions",
				edit: func(ch *fakeChain) {
					ch.swapStepsAt = func(_ common.Address, tokenIn, _ common.Address, _ *big.Int, _, _ uint64) (bool, *big.Int) {
						if tokenIn == testWETH {
							return true, capOnlyWord(false, true, 2)
						}
						return false, nil
					}
				},
			},
			{
				name: "distinct capabilities and no size plans",
				edit: func(ch *fakeChain) {
					ch.swapStepsAt = func(_ common.Address, tokenIn, _ common.Address, _ *big.Int, _, _ uint64) (bool, *big.Int) {
						if tokenIn == testWETH {
							return true, capOnlyWord(false, true, 2)
						}
						return true, capOnlyWord(false, false, 1)
					}
				},
			},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				ch := creditChain()
				tc.edit(ch)
				p, _, _ := creditTrack(t, ch, false)
				e := extraOf(t, p)
				assertCustodyOnly(t, p, e.Credit)
				sim, err := NewPoolSimulator(pool.FactoryParams{EntityPool: p})
				require.NoError(t, err)
				weth, usdc := hexutil.Encode(testWETH[:]), hexutil.Encode(testUSDC[:])
				_, err = calc(sim, weth, usdc, big.NewInt(1e17), nil)
				require.NoError(t, err)
				_, err = calc(sim, usdc, weth, big.NewInt(100e6), nil)
				require.NoError(t, err)
			})
		}
	})
}

func TestStepPlansRespectDirectionalCapabilities(t *testing.T) {
	sr := stepRead{
		caps: stepCaps{valid: [2]bool{true, true}, twoWayCross: [2]bool{true, true}, maxPoolSteps: [2]uint8{2, 1}},
	}
	for dir := range 2 {
		sr.venues[dir] = [maxLenders]stepVenue{{kind: lenderMorphoBlue, open: true}, {kind: lenderVenus, open: true}}
	}
	repay := stepDesc{op: stepOpRepayFullAndFree, kind: lenderMorphoBlue}
	borrow := stepDesc{op: stepOpBorrowFirst, kind: lenderVenus, venueID: 1}
	cross := packOut(fakePoolABI, "swapSteps", twoStepWord(false, true, 2, repay, borrow, big.NewInt(1)))
	one := packOut(fakePoolABI, "swapSteps", oneStepWord(false, true, 1, repay))
	changed := packOut(fakePoolABI, "swapSteps", oneStepWord(true, false, 1, repay))
	sizes := [2][]*big.Int{{big.NewInt(2)}, {big.NewInt(1), big.NewInt(2), big.NewInt(3)}}
	plans, ok := sr.readStepPlans(&defaultStepGasTable, [][]byte{cross, one, cross, changed}, sizes)
	require.Equal(t, [2][]bool{{true}, {true, false, false}}, ok)
	assert.Zero(t, defaultStepGasTable.gasForPlan(plans[0][0], []uint8{lenderMorphoBlue}))
	assert.Zero(t, defaultStepGasTable.gasForPlan(plans[1][0], []uint8{lenderVenus}))
	assert.Equal(t, gasVenus1StepBorrowFirst+gasSecondStep,
		defaultStepGasTable.gasForPlan(plans[0][0], []uint8{lenderMorphoBlue, lenderVenus}))
}

func TestDirectionalHeadersAndLoanSizes(t *testing.T) {
	for special := range 2 {
		for _, mode := range []string{"independent", "zero steps", "missing", "malformed", "different size flags", "duplicate lenders"} {
			t.Run(fmt.Sprintf("direction_%d_%s", special, mode), func(t *testing.T) {
				ch := creditChain()
				lentBy(ch, fakeLender{0, 1, lenderVenus}, fakeLender{1, 0, lenderVenus})
				ch.listings[1].route[1] = &fakeRoute{custodyTo: 3_000e6}
				ch.balances[[2]common.Address{testWETH, testPoolA}] = big.NewInt(1e18)
				if mode == "duplicate lenders" {
					loan := packOut(fakePoolABI, "venueInfo", common.HexToAddress("0xacc0"), uint8(0), uint8(0), uint8(1),
						uint8(lenderVenus), lenderOpen|lenderLends, uint32(7), uint8(0), big.NewInt(1e18), uint64(9e17))
					ch.poolAnswer(testPoolA, "venueInfo0", loan)
					ch.poolAnswer(testPoolA, "venueInfo1", loan)
				}
				ch.swapStepsAt = func(_ common.Address, in, _ common.Address, x *big.Int, _, _ uint64) (bool, *big.Int) {
					dir := 0
					if in == testUSDC {
						dir = 1
					}
					multi, cross, ceiling := true, true, uint8(2)
					if dir == special {
						multi, cross, ceiling = false, false, 1
						switch mode {
						case "duplicate lenders":
							cross, ceiling = true, 2
						case "zero steps":
							ceiling = 0
						}
						if x.Sign() == 0 {
							switch mode {
							case "missing":
								return false, nil
							case "malformed":
								return true, capOnlyWord(false, false, 2)
							}
						} else if mode == "different size flags" {
							cross = true
						}
					}
					if x.Sign() == 0 {
						return true, capOnlyWord(multi, cross, ceiling)
					}
					if x.Cmp(big.NewInt([2]int64{2e18, 3_000e6}[dir])) <= 0 {
						return true, ownCoinsWord(multi, cross, ceiling, stepPathCustody)
					}
					first := stepDesc{stepOpBorrowFirst, lenderVenus, 0}
					if dir != special {
						return true, twoStepWord(multi, cross, ceiling, first,
							stepDesc{stepOpBorrowOwing, lenderVenus, 1}, big.NewInt(1))
					}
					return true, oneStepWord(multi, cross, ceiling, first)
				}
				p, _, _ := creditTrack(t, ch, false)
				c := extraOf(t, p).Credit
				require.NotNil(t, c)
				require.NotNil(t, c.Limit)
				require.NotNil(t, c.StepGas)
				sim, err := NewPoolSimulator(pool.FactoryParams{EntityPool: p})
				require.NoError(t, err)
				tokens := [2]string{hexutil.Encode(testWETH[:]), hexutil.Encode(testUSDC[:])}
				for dir := range 2 {
					require.Positive(t, c.From[dir])
					require.NotEmpty(t, c.Ladders[dir])
					assert.Equal(t, onEthereum.custody, c.StepGas[dir][0])
					wantLoan := dir != special || mode == "independent" || mode == "duplicate lenders"
					assert.Equal(t, wantLoan, c.From[dir] < len(c.Ladders[dir]))
					limit := gasLimitMax
					if mode == "duplicate lenders" { // the pair's other lender
						limit += readGasLimit(lenderVenus) + gasLimitSecond
					}
					assert.Equal(t, limit, c.Limit[dir])
					last := c.Ladders[dir][len(c.Ladders[dir])-1]
					res, err := calc(sim, tokens[dir], tokens[1-dir], last[0].ToBig(), nil)
					require.NoError(t, err)
					assert.Equal(t, SwapInfo{Routed: wantLoan, GasLimit: limit}, res.SwapInfo)
					switch {
					case dir != special:
						assert.Equal(t, gasVenus1StepBorrowFirst+gasSecondStep, res.Gas)
					case wantLoan:
						assert.Equal(t, gasVenus1StepBorrowFirst, res.Gas)
					default:
						assert.Equal(t, onEthereum.custody, res.Gas)
					}
					inverse, err := sim.CalcAmountIn(pool.CalcAmountInParams{
						TokenIn: tokens[dir], TokenAmountOut: *res.TokenAmountOut,
					})
					require.NoError(t, err)
					assert.Equal(t, res.Gas, inverse.Gas)
					assert.Equal(t, res.SwapInfo, inverse.SwapInfo)
				}
			})
		}
	}
}

func TestOneStepOperationChangeOnSameLadder(t *testing.T) {
	part, free := chargeOf(&onEthereum, lenderMorphoBlue, stepOpRepayPartial, stepOpNone),
		chargeOf(&onEthereum, lenderMorphoBlue, stepOpFreeZeroDebtPledge, stepOpNone)
	require.NotEqual(t, part, free)
	ch := creditChain()
	ch.listings[1].route[0].custodyTo = 1e18
	ch.swapStepsAt = func(_ common.Address, tokenIn, _ common.Address, x *big.Int, _, _ uint64) (bool, *big.Int) {
		if x.Sign() == 0 {
			return true, capOnlyWord(false, false, 1)
		}
		if tokenIn != testWETH || x.Cmp(big.NewInt(1e18)) <= 0 {
			return true, ownCoinsWord(false, false, 1, stepPathCustody)
		}
		op := stepOpRepayPartial
		if x.Cmp(big.NewInt(45e17)) > 0 {
			op = stepOpFreeZeroDebtPledge
		}
		return true, oneStepWord(false, false, 1, stepDesc{op: op, kind: lenderMorphoBlue})
	}
	p, _, _ := creditTrack(t, ch, false)
	c := extraOf(t, p).Credit
	require.NotNil(t, c)
	require.NotNil(t, c.StepGas)
	sim, err := NewPoolSimulator(pool.FactoryParams{EntityPool: p})
	require.NoError(t, err)
	weth, usdc := hexutil.Encode(testWETH[:]), hexutil.Encode(testUSDC[:])
	bid := c.Ladders[0]
	split := c.From[0]
	for split < len(bid) && bid[split][0].Uint64() <= 45e17 {
		split++
	}
	require.Greater(t, split, c.From[0])
	require.Less(t, split, len(bid))
	for i, want := range []int64{part, free} {
		pt := bid[split-1+i]
		out, err := calc(sim, weth, usdc, pt[0].ToBig(), nil)
		require.NoError(t, err)
		assert.Equal(t, want, out.Gas)
		assert.Equal(t, SwapInfo{Routed: true, GasLimit: gasLimitOf([]uint8{lenderMorphoBlue}, false)}, out.SwapInfo)
		in, err := sim.CalcAmountIn(pool.CalcAmountInParams{
			TokenAmountOut: pool.TokenAmount{Token: usdc, Amount: pt[1].ToBig()}, TokenIn: weth,
		})
		require.NoError(t, err)
		assert.Equal(t, pt[0].ToBig(), in.TokenAmountIn.Amount)
		assert.Equal(t, want, in.Gas)
		assert.Equal(t, out.SwapInfo, in.SwapInfo)
	}
	// between the two the front's walk runs on whatever the step: it pays the chord, charged the higher figure
	mid := new(big.Int).Add(bid[split-1][0].ToBig(), bid[split][0].ToBig())
	mid.Rsh(mid, 1)
	out, err := calc(sim, weth, usdc, mid, nil)
	require.NoError(t, err)
	assert.Equal(t, max(part, free), out.Gas)
	assert.Positive(t, out.TokenAmountOut.Amount.Cmp(bid[split-1][1].ToBig()))
	door, err := ch.listings[1].sides[0].quote(mid)
	require.NoError(t, err)
	assert.LessOrEqual(t, out.TokenAmountOut.Amount.Cmp(door), 0)
	// sizes are asked about a gap alone, which a change of operation is not
	assert.Empty(t, gapSizes(c.Ladders[0], 0, nil, nil))
}

// The size of the loan lies far between two sizes of the grid, on either side of the pair: a payback in part under it and
// in full over it, at two charges. Every size from the first routed point to the top is quoted, at no more than the door
// pays and at the higher of the charges about it, and exact output reaches the same sizes.
func TestNoSizeAboutTheLoanGoesUnquoted(t *testing.T) {
	for _, kind := range []uint8{lenderMorphoBlue, lenderVenus} {
		ch := creditChain()
		ch.lenders[testPoolA] = []fakeLender{{0, 1, kind}}
		l := ch.listings[1]
		l.route = [2]*fakeRoute{{custodyTo: 1e18}, {custodyTo: 2_000e6}}
		ch.balances[[2]common.Address{testWETH, testPoolA}] = big.NewInt(1e18)
		loan := map[common.Address]*big.Int{testWETH: big.NewInt(3e18), testUSDC: big.NewInt(6_000e6)}
		ch.swapStepsAt = func(_ common.Address, tokenIn, _ common.Address, x *big.Int, _, _ uint64) (bool, *big.Int) {
			switch {
			case x.Sign() == 0:
				return true, capOnlyWord(false, false, 1)
			case x.Cmp(big.NewInt(l.route[map[common.Address]int{testWETH: 0, testUSDC: 1}[tokenIn]].custodyTo)) <= 0:
				return true, ownCoinsWord(false, false, 1, stepPathCustody)
			case x.Cmp(loan[tokenIn]) < 0:
				return true, oneStepWord(false, false, 1, stepDesc{op: stepOpRepayPartial, kind: kind})
			}
			return true, oneStepWord(false, false, 1, stepDesc{op: stepOpRepayFullAndFree, kind: kind})
		}
		part := onEthereum.step1Gas[step1Key{stepOpRepayPartial, kind}]
		full := onEthereum.step1Gas[step1Key{stepOpRepayFullAndFree, kind}]
		p, _, _ := creditTrack(t, ch, false)
		c := extraOf(t, p).Credit
		require.NotNil(t, c)
		assert.Nil(t, c.StepGaps)
		sim, err := NewPoolSimulator(pool.FactoryParams{EntityPool: p})
		require.NoError(t, err)
		for dir, in := range []common.Address{testWETH, testUSDC} {
			out := []common.Address{testUSDC, testWETH}[dir]
			run, sg := c.Ladders[dir][c.From[dir]:], c.StepGas[dir][c.From[dir]:]
			require.Contains(t, sg, part)
			require.Contains(t, sg, full)
			at := slices.IndexFunc(run, func(pt Point) bool { return pt[0].ToBig().Cmp(loan[in]) >= 0 })
			require.Positive(t, at)
			require.Greater(t, new(big.Int).Sub(run[at][0].ToBig(), run[at-1][0].ToBig()).Cmp(new(big.Int).Rsh(loan[in], 4)), 0,
				"no size near the loan")
			lo, hi := run[0][0].ToBig(), run[len(run)-1][0].ToBig()
			for k := range int64(257) {
				x := new(big.Int).Sub(hi, lo)
				x.Add(lo, x.Mul(x, big.NewInt(k)).Rsh(x, 8))
				got, err := calc(sim, hexutil.Encode(in[:]), hexutil.Encode(out[:]), x, nil)
				require.NoError(t, err, "%s of direction %d", x, dir)
				door, err := l.sides[dir].quote(x)
				require.NoError(t, err)
				require.LessOrEqual(t, got.TokenAmountOut.Amount.Cmp(door), 0)
				want := part
				if x.Cmp(run[at-1][0].ToBig()) > 0 {
					want = max(part, full)
				}
				if x.Cmp(run[at][0].ToBig()) >= 0 {
					want = full
				}
				require.Equal(t, want, got.Gas, "%s of direction %d", x, dir)
				back, err := sim.CalcAmountIn(pool.CalcAmountInParams{TokenIn: hexutil.Encode(in[:]),
					TokenAmountOut: pool.TokenAmount{Token: hexutil.Encode(out[:]), Amount: got.TokenAmountOut.Amount}})
				require.NoError(t, err)
				require.LessOrEqual(t, back.TokenAmountIn.Amount.Cmp(x), 0)
				again, err := calc(sim, hexutil.Encode(in[:]), hexutil.Encode(out[:]), back.TokenAmountIn.Amount, nil)
				require.NoError(t, err)
				require.GreaterOrEqual(t, again.TokenAmountOut.Amount.Cmp(got.TokenAmountOut.Amount), 0)
				require.Equal(t, again.Gas, back.Gas)
			}
		}
	}
}

// settled is how many refreshes narrow every gap of a side from the grid's width.
const settled = 8

// settle is p refreshed until its gaps are narrow, on a chain whose words stand in storage.
func settle(t *testing.T, tr *PoolTracker, p entity.Pool) entity.Pool {
	t.Helper()
	for range settled {
		var err error
		p, err = tr.GetNewPoolState(context.Background(), p, pool.GetNewPoolStateParams{})
		require.NoError(t, err)
	}
	return p
}

// creditSettled is creditTrack's listing refreshed until its gaps are narrow.
func creditSettled(t *testing.T, chain *fakeChain) entity.Pool {
	t.Helper()
	n := builderNode(t, chain, 1234)
	st := newStateServer(t)
	st.set(slotAfter(n.time), 1235, map[common.Address]*big.Int{testCellA: deskSlot0(1235, false)})
	cfg := ethConfig(st.URL)
	p := ethListed(t, n, cfg)
	for range settled {
		p = ethTrack(t, n, cfg, p)
	}
	return p
}

// lentAs is one lender step a size, another where the charge is another.
func lentAs(gas []int64) (lent [][2]stepDesc) {
	for _, g := range gas {
		lent = append(lent, [2]stepDesc{{op: stepOpRepayPartial, venueID: uint8(slices.Index(gas, g))}, noStepDesc})
	}
	return lent
}

// What stays a gap whatever the charges beside it: a size left out or fallen between, a step more or less, and where the
// pool may refuse a size between two that it fills any other step. There the run goes on past a refused size.
func TestWhereARoutedLadderBreaks(t *testing.T) {
	const a, b int64 = 750_000, 680_000
	for name, tc := range map[string]struct {
		flipped, holes bool
		refused        int  // the size the door refuses, if any
		others         bool // each size takes a step of its own, whatever its charge
		outs           [5]int64
		tiers          [5]uint8
		gas            [5]int64
		gaps           []int
	}{
		"another charge":                   {gas: [5]int64{1, a, a, b, b}},
		"another charge, a size left out":  {flipped: true, gas: [5]int64{1, a, a, b, b}, gaps: []int{2}},
		"the same charge, a size left out": {flipped: true, gas: [5]int64{1, a, a, a, a}, gaps: []int{2}},
		"another charge, an output fallen": {outs: [5]int64{100, 200, 190, 400, 500}, gas: [5]int64{1, a, b, b, b}, gaps: []int{2}},
		"one step more":                    {tiers: [5]uint8{0, 3, 3, 4, 4}, gas: [5]int64{1, a, a, b, b}, gaps: []int{3}},
		"one step more at one charge":      {tiers: [5]uint8{0, 3, 3, 4, 4}, gas: [5]int64{1, a, a, a, a}, gaps: []int{3}},
		"the pool's own swap, then a step": {tiers: [5]uint8{0, 1, 1, 3, 3}, gas: [5]int64{1, a, a, b, b}, gaps: []int{3}},
		"another charge at a least loan":   {holes: true, gas: [5]int64{1, a, a, b, b}, gaps: []int{3}},
		"another step at one charge":       {others: true, gas: [5]int64{1, a, a, a, a}},
		"another step at one charge, an output fallen": {others: true, outs: [5]int64{100, 200, 190, 400, 500},
			gas: [5]int64{1, a, a, a, a}, gaps: []int{2}},
		"another step at one charge at a least loan": {others: true, holes: true, gas: [5]int64{1, a, a, a, a},
			gaps: []int{2, 3, 4}},
		// of two lenders, the first with its loan at the second behind it, then the second alone
		"two steps, then one": {tiers: [5]uint8{0, 3, 4, 3, 3}, gas: [5]int64{1, a, b, a, a}, gaps: []int{2, 3}},
		"two steps, a size refused, then one": {tiers: [5]uint8{0, 4, 4, 3, 3}, gas: [5]int64{1, b, b, a, a}, holes: true,
			refused: 2, gaps: []int{2}},
	} {
		if tc.outs[0] == 0 {
			tc.outs = [5]int64{100, 200, 300, 400, 500}
		}
		if tc.tiers[1] == 0 {
			tc.tiers = [5]uint8{0, 3, 3, 3, 3}
		}
		var sizes, outs []*big.Int
		lent := lentAs(tc.gas[:])
		for i, out := range tc.outs {
			sizes, outs = append(sizes, big.NewInt(int64(i+1)*1000)), append(outs, big.NewInt(out))
			if tc.others {
				lent[i][1] = stepDesc{op: uint8(i)}
			}
		}
		ok := []bool{true, true, !tc.flipped, true, true}
		if tc.refused > 0 {
			ok[tc.refused], outs[tc.refused] = false, nil
		}
		run, from, sg, _, gaps := collectStepRun(sizes, outs, ok, []bool{false, true, true, true, true},
			[]bool{false, false, tc.flipped, false, false}, tc.tiers[:], lent, tc.gas[:], tc.holes)
		require.Equal(t, 1, from, name)
		require.Equal(t, run[len(run)-1][0].Uint64(), uint64(5_000), "%s: the run reaches the last size", name)
		assert.Equal(t, tc.gaps, gaps, name)
		c, err := newStepCurve(run, from, sg, gaps)
		require.NoError(t, err)
		for k := 2; k < len(run); k++ {
			x := new(uint256.Int).AddUint64(run[k-1][0], 500)
			var out uint256.Int
			err := c.quote(x, &out)
			if slices.Contains(tc.gaps, k) {
				assert.ErrorIs(t, err, ErrCreditStep, name)
				continue
			}
			require.NoError(t, err, name)
			g, ok := c.gasAt(x)
			require.True(t, ok)
			assert.Equal(t, max(sg[k-1], sg[k]), g, name)
		}
	}
}

func TestOneStepGasWithCapabilityBitOnly(t *testing.T) {
	t.Run("Morpho Blue and Venus all five one-step ops", func(t *testing.T) {
		cases := []struct {
			name string
			kind uint8
			op   uint8
		}{
			{"Morpho op 1 RepayPartial", lenderMorphoBlue, stepOpRepayPartial},
			{"Morpho op 2 RepayFullAndFree", lenderMorphoBlue, stepOpRepayFullAndFree},
			{"Morpho op 3 FreeZeroDebtPledge", lenderMorphoBlue, stepOpFreeZeroDebtPledge},
			{"Morpho op 4 BorrowFirst", lenderMorphoBlue, stepOpBorrowFirst},
			{"Morpho op 5 BorrowOwing", lenderMorphoBlue, stepOpBorrowOwing},
			{"Venus op 1 RepayPartial", lenderVenus, stepOpRepayPartial},
			{"Venus op 2 RepayFullAndFree", lenderVenus, stepOpRepayFullAndFree},
			{"Venus op 3 FreeZeroDebtPledge", lenderVenus, stepOpFreeZeroDebtPledge},
			{"Venus op 4 BorrowFirst", lenderVenus, stepOpBorrowFirst},
			{"Venus op 5 BorrowOwing", lenderVenus, stepOpBorrowOwing},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				ch := creditChain()
				lentBy(ch, fakeLender{0, 1, tc.kind})
				ch.swapStepsAt = func(_ common.Address, tokenIn, _ common.Address, amountIn *big.Int, _, _ uint64) (bool, *big.Int) {
					if amountIn.Sign() == 0 {
						return true, capOnlyWord(false, false, 1)
					}
					if tokenIn != testWETH || amountIn.Cmp(big.NewInt(2e18)) <= 0 {
						// Even if swapSteps reverts on custody sizes, FillPath::Custody stays billed at gasCustody.
						return false, nil
					}
					return true, oneStepWord(false, false, 1, stepDesc{op: tc.op, kind: tc.kind, venueID: 0})
				}
				p, n, _ := creditTrack(t, ch, false)
				c := extraOf(t, p).Credit
				require.NotNil(t, c)
				require.NotNil(t, c.StepGas)
				require.NotNil(t, c.Limit)
				limit, wantGas := gasLimitOf([]uint8{tc.kind}, false), chargeOf(&onEthereum, tc.kind, tc.op, stepOpNone)
				assert.Equal(t, [2]int64{limit, limit}, *c.Limit)

				nonZeroCalls := 0
				for _, cl := range n.calls() {
					if len(cl.data) < 4 || hexutil.Encode(cl.data[:4]) != swapStepsSelector {
						continue
					}
					args, err := poolABI.Methods["swapSteps"].Inputs.Unpack(cl.data[4:])
					require.NoError(t, err)
					if args[2].(*big.Int).Sign() > 0 {
						nonZeroCalls++
					}
				}
				assert.Positive(t, nonZeroCalls, "bit 255 alone must query per-size swapSteps")

				sim, err := NewPoolSimulator(pool.FactoryParams{EntityPool: p})
				require.NoError(t, err)
				weth, usdc := hexutil.Encode(testWETH[:]), hexutil.Encode(testUSDC[:])
				from := c.From[0]
				require.Greater(t, from, 0)
				require.Less(t, from, len(c.Ladders[0]))
				for k, pt := range c.Ladders[0] {
					res, err := calc(sim, weth, usdc, pt[0].ToBig(), nil)
					require.NoError(t, err)
					in, err := sim.CalcAmountIn(pool.CalcAmountInParams{
						TokenAmountOut: pool.TokenAmount{Token: usdc, Amount: pt[1].ToBig()}, TokenIn: weth,
					})
					require.NoError(t, err)
					assert.Equal(t, pt[0].ToBig(), in.TokenAmountIn.Amount)
					assert.Equal(t, res.Gas, in.Gas)
					assert.Equal(t, res.SwapInfo, in.SwapInfo)
					if k < from {
						assert.Equal(t, onEthereum.custody, res.Gas)
						assert.Equal(t, SwapInfo{Routed: false, GasLimit: limit}, res.SwapInfo)
					} else {
						assert.Equal(t, wantGas, res.Gas)
						assert.Equal(t, SwapInfo{Routed: true, GasLimit: limit}, res.SwapInfo)
					}
				}
			})
		}
	})

	t.Run("the front distinguishes custody from a routed path zero", func(t *testing.T) {
		ch := creditChain()
		ch.balances[[2]common.Address{testUSDC, testPoolA}] = big.NewInt(40_000e6)
		ch.swapStepsAt = func(_ common.Address, _, _ common.Address, x *big.Int, _, _ uint64) (bool, *big.Int) {
			if x.Sign() == 0 {
				return true, capOnlyWord(false, false, 1)
			}
			return true, ownCoinsWord(false, false, 1, stepPathCustody)
		}
		p, _, _ := creditTrack(t, ch, false)
		c := extraOf(t, p).Credit
		require.NotNil(t, c)
		require.NotNil(t, c.StepGas)
		from := c.From[0]
		require.Greater(t, from, 0)
		require.Less(t, from, len(c.StepGas[0]))
		assert.Equal(t, onEthereum.custody, c.StepGas[0][from-1])
		assert.Equal(t, onEthereum.ownRoute, c.StepGas[0][from])
	})

	t.Run("cheap fill off path 1 bills the pool's own swap, path 2 the lender's read, and op 1..5 ask nothing about a bound", func(t *testing.T) {
		const fakeBound int64 = 4e18
		ch := creditChain()
		ch.listings[1].route[0] = &fakeRoute{custodyTo: 0}
		ch.balances[[2]common.Address{testUSDC, testPoolA}] = big.NewInt(6_000e6)
		ch.swapStepsAt = func(_ common.Address, tokenIn, _ common.Address, amountIn *big.Int, _, _ uint64) (bool, *big.Int) {
			if amountIn.Sign() == 0 {
				return true, capOnlyWord(false, false, 1)
			}
			if tokenIn != testWETH {
				return true, ownCoinsWord(false, false, 1, stepPathCustody)
			}
			switch {
			case amountIn.Cmp(big.NewInt(1e18)) <= 0:
				return true, ownCoinsWord(false, false, 1, stepPathOwnSwap)
			case amountIn.Cmp(big.NewInt(2e18)) <= 0:
				return true, ownCoinsWord(false, false, 1, stepPathOwnSwapRead)
			default:
				return true, packSwapStepsWord(swapStepPlan{
					capFlag: true, status: stepStatusFillable, stepCount: 1, maxPoolSteps: 1,
					poolPath:     stepPathLender,
					step1:        stepDesc{op: stepOpBorrowFirst, kind: lenderMorphoBlue, venueID: 0},
					step2:        noStepDesc,
					step1BoundIn: big.NewInt(fakeBound), // names no size to ask about
				})
			}
		}
		p, n, _ := creditTrack(t, ch, false)
		c := extraOf(t, p).Credit
		require.NotNil(t, c)
		require.NotNil(t, c.StepGas)
		assert.Equal(t, [2]int64{1_615_492, 1_615_492}, *c.Limit)

		delta := fakeBound >> 8
		wantLo, wantHi := big.NewInt(fakeBound-delta), big.NewInt(fakeBound+delta)
		for _, cl := range n.calls() {
			if len(cl.data) < 4 || hexutil.Encode(cl.data[:4]) != swapStepsSelector {
				continue
			}
			args, err := poolABI.Methods["swapSteps"].Inputs.Unpack(cl.data[4:])
			require.NoError(t, err)
			sz := args[2].(*big.Int)
			assert.NotEqual(t, 0, sz.Cmp(wantLo), "a 1-step pool is asked nothing below a bound")
			assert.NotEqual(t, 0, sz.Cmp(wantHi), "a 1-step pool is asked nothing above a bound")
		}

		sim, err := NewPoolSimulator(pool.FactoryParams{EntityPool: p})
		require.NoError(t, err)
		weth, usdc := hexutil.Encode(testWETH[:]), hexutil.Encode(testUSDC[:])
		var sawOwn, sawBorrow bool
		for _, pt := range c.Ladders[0] {
			res, err := calc(sim, weth, usdc, pt[0].ToBig(), nil)
			require.NoError(t, err)
			if pt[0].Uint64() <= 2e18 {
				assert.Equal(t, onEthereum.ownRoute, res.Gas, "reading Morpho Blue adds nothing")
				assert.False(t, res.SwapInfo.(SwapInfo).Routed)
				sawOwn = true
			} else {
				assert.Equal(t, chargeOf(&onEthereum, lenderMorphoBlue, stepOpBorrowFirst, stepOpNone), res.Gas)
				assert.True(t, res.SwapInfo.(SwapInfo).Routed)
				sawBorrow = true
			}
		}
		assert.True(t, sawOwn && sawBorrow)
		assert.Nil(t, c.StepGaps, "equally priced own-fund paths share one tier")
	})

}

// A Moolah lender's loans are quoted, whichever way the front fills the pool's own coins. Past those the pool refuses
// every size until the loan reaches the lender's least: that stretch is not quoted, and the loans above it are.
func TestLoansAboveALendersLeastAreQuoted(t *testing.T) {
	const own, least = int64(2e18), int64(25e17)
	for name, cheapFill := range map[string]bool{"cheap fill on": true, "cheap fill off": false} {
		t.Run(name, func(t *testing.T) {
			ch := creditChain()
			lentBy(ch, fakeLender{0, 1, lenderMoolah})
			if !cheapFill {
				ch.listings[1].route[0].custodyTo = 0
			}
			ch.listings[1].route[0].refused = [2]int64{own, least}
			// The balance pays own exactly, so a refresh asks sizes just past it.
			paid, err := ch.listings[1].sides[0].quote(big.NewInt(own))
			require.NoError(t, err)
			ch.balances[[2]common.Address{testUSDC, testPoolA}] = paid
			ch.swapStepsAt = func(_ common.Address, in, _ common.Address, x *big.Int, _, _ uint64) (bool, *big.Int) {
				switch {
				case x.Sign() == 0:
					return true, capOnlyWord(false, false, 1)
				case in != testWETH || x.Cmp(big.NewInt(own)) <= 0:
					return true, ownCoinsWord(false, false, 1, stepPathOwnSwap)
				case x.Cmp(big.NewInt(least)) <= 0:
					return false, nil
				}
				return true, oneStepWord(false, false, 1, stepDesc{stepOpBorrowFirst, lenderMoolah, 0})
			}
			n := builderNode(t, ch, 1234)
			st := newStateServer(t)
			st.set(slotAfter(n.time), 1235, map[common.Address]*big.Int{testCellA: deskSlot0(1235, false)})
			cfg := ethConfig(st.URL)
			p := ethListed(t, n, cfg)
			for range 3 {
				p = ethTrack(t, n, cfg, p)
			}
			c := extraOf(t, p).Credit
			require.NotNil(t, c)
			require.NotNil(t, c.StepGas)
			bid, from := c.Ladders[0], c.From[0]
			require.Positive(t, from)
			require.Less(t, from, len(bid), "loans above the least")
			for k, pt := range bid {
				x := pt[0].ToBig().Int64()
				assert.False(t, x > own && x <= least, "a refused size at %d", x)
				if k < from {
					assert.LessOrEqual(t, x, own)
					assert.Equal(t, map[bool]int64{true: onEthereum.custody, false: onEthereum.ownRoute}[cheapFill], c.StepGas[0][k])
				} else {
					assert.Equal(t, gasLista1StepBorrowFirst, c.StepGas[0][k])
				}
			}
			assert.Equal(t, gasLimitOf([]uint8{lenderMoolah}, false), c.Limit[0])

			sim, err := NewPoolSimulator(pool.FactoryParams{EntityPool: p})
			require.NoError(t, err)
			weth, usdc := hexutil.Encode(testWETH[:]), hexutil.Encode(testUSDC[:])
			_, err = calc(sim, weth, usdc, big.NewInt((own+least)/2), nil)
			assert.ErrorIs(t, err, ErrCreditStep, "a loan under the least")
			res, err := calc(sim, weth, usdc, bid[len(bid)-1][0].ToBig(), nil)
			require.NoError(t, err)
			assert.Equal(t, gasLista1StepBorrowFirst, res.Gas)
			assert.Equal(t, SwapInfo{Routed: true, GasLimit: c.Limit[0]}, res.SwapInfo)
		})
	}
}

// Whatever leaves two neighbouring sizes of a side without a price between them, the refreshes narrow it to about 1/128
// of the size, or to three times what the door itself refuses there, and hold it: at every kind of lender, whatever the
// pool owes, and again once its own tokens and its debt have changed. The sizes above are quoted to the side's end. Beside
// a Venus lender the steps before and past the debt share Venus's charge.
func TestNoGapStaysWide(t *testing.T) {
	test.SkipCI(t) // minutes under -race
	const top = int64(8e18)
	const none, venusFirst, venusNext = 0, 1, 2 // whether the pool owes a Venus lender too, paid before or behind
	type state struct{ own, debt, strip int64 } // strip: the width of the sizes a lender with a least loan refuses
	for _, c := range []struct {
		name  string
		steps uint8
		venus int
		held  int64 // the input its balance pays, over its own part's end
		was   state
		is    state
	}{
		{"nothing owed", 1, none, 0, state{2e18, 0, 2e16}, state{14e17, 0, 3e17}},
		{"nothing owed, its own part ends before its balance", 1, none, 1e18, state{2e18, 0, 2e16}, state{14e17, 0, 3e17}},
		{"a loan", 1, none, 0, state{2e18, 37e17, 0}, state{17e17, 26e17, 0}},
		{"a small loan", 1, none, 0, state{2e18, 37e17, 2e16}, state{17e17, 26e17, 3e17}},
		{"a loan and a second step", 2, none, 0, state{2e18, 37e17, 0}, state{17e17, 26e17, 0}},
		{"a small loan and a second step", 2, none, 0, state{2e18, 37e17, 2e16}, state{17e17, 26e17, 3e17}},
		{"a loan at a stopped pool", 1, none, 0, state{0, 37e17, 2e16}, state{0, 26e17, 3e17}},
		{"a small loan behind Venus's", 2, venusFirst, 0, state{0, 37e17, 2e16}, state{0, 26e17, 3e17}},
		{"a small loan before Venus's", 2, venusNext, 0, state{0, 37e17, 2e16}, state{0, 26e17, 3e17}},
	} {
		for _, kind := range []uint8{0, 1, lenderVenus, lenderMoolah, 16} {
			for _, cheapFill := range []bool{true, false} {
				t.Run(fmt.Sprintf("%s, kind %d, cheap fill %t", c.name, kind, cheapFill), func(t *testing.T) {
					t.Parallel()
					var now state
					ch := creditChain()
					lenders := []fakeLender{{0, 1, kind}}
					if c.venus != none {
						lenders = append(lenders, fakeLender{0, 1, lenderVenus})
					}
					lentBy(ch, lenders...)
					ch.listings[1].sides[0] = fakeSide{rungs: []fakeRung{{top, 3, 1e9}}, minOut: 1e6}
					become := func(s state) {
						if kind != lenderMoolah {
							s.strip = 0
						}
						now = s
						r := &fakeRoute{refused: [2]int64{s.own, s.own + s.strip}}
						if s.debt != 0 {
							r.refused = [2]int64{s.debt - s.strip, s.debt - 1}
						}
						if cheapFill {
							r.custodyTo = s.own
						}
						ch.listings[1].route[0] = r
						paid := new(big.Int)
						if s.own != 0 {
							var err error
							paid, err = ch.listings[1].sides[0].quote(big.NewInt(s.own + c.held))
							require.NoError(t, err)
						}
						ch.balances[[2]common.Address{testUSDC, testPoolA}] = paid
					}
					become(c.was)
					ch.swapStepsAt = func(_ common.Address, in, _ common.Address, x *big.Int, _, _ uint64) (bool, *big.Int) {
						both := c.venus != none
						cross := c.steps > 1 && !both
						venus := stepDesc{stepOpRepayFullAndFree, lenderVenus, 1}
						step := func(op uint8) (bool, *big.Int) {
							lent := stepDesc{op, kind, 0}
							if c.venus == venusFirst {
								return true, twoStepWord(true, false, c.steps, venus, lent, big.NewInt(now.debt/2))
							}
							return true, oneStepWord(both, cross, c.steps, lent)
						}
						refused := ch.listings[1].route[0].refused
						switch {
						case x.Sign() == 0:
							return true, capOnlyWord(both, cross, c.steps)
						case in != testWETH || x.Cmp(big.NewInt(now.own)) <= 0:
							return true, ownCoinsWord(both, cross, c.steps, stepPathOwnSwap)
						case x.Cmp(big.NewInt(refused[0])) > 0 && x.Cmp(big.NewInt(refused[1])) <= 0:
							return false, nil
						case now.debt == 0:
							return step(stepOpBorrowFirst)
						case c.venus == venusFirst && x.Cmp(big.NewInt(now.debt/2)) <= 0:
							venus.op = stepOpRepayPartial
							return true, oneStepWord(true, false, c.steps, venus)
						case x.Cmp(big.NewInt(now.debt)) < 0:
							return step(stepOpRepayPartial)
						case c.venus == venusNext && x.Cmp(big.NewInt(now.debt)) > 0:
							return true, twoStepWord(true, false, c.steps, stepDesc{stepOpRepayFullAndFree, kind, 0}, venus,
								big.NewInt(now.debt))
						case cross && x.Cmp(big.NewInt(now.debt)) > 0:
							return true, twoStepWord(false, true, c.steps, stepDesc{stepOpRepayFullAndFree, kind, 0},
								stepDesc{stepOpBorrowFirst, kind, 0}, big.NewInt(now.debt))
						}
						return step(stepOpRepayFullAndFree)
					}
					n := builderNode(t, ch, 1234)
					st := newStateServer(t)
					st.set(slotAfter(n.time), 1235, map[common.Address]*big.Int{testCellA: deskSlot0(1235, false)})
					cfg := ethConfig(st.URL)
					p := ethListed(t, n, cfg)
					check := func(refresh int) {
						credit := extraOf(t, p).Credit
						require.NotNil(t, credit)
						run, gaps := credit.Ladders[0], []int(nil)
						if now.own != 0 {
							gaps = append(gaps, credit.From[0])
						}
						if credit.StepGaps != nil {
							gaps = append(gaps, credit.StepGaps[0]...)
						}
						about := func(x int64) (found bool) {
							for _, k := range gaps {
								require.Positive(t, k)
								require.Less(t, k, len(run))
								found = found || run[k-1][0].ToBig().Int64() <= x && x <= run[k][0].ToBig().Int64()
							}
							return found
						}
						assert.Equal(t, now.own != 0, about(now.own), "refresh %d: the gap at its own part's end", refresh)
						if now.debt != 0 && (kind == lenderMoolah || c.steps > 1 && c.venus != venusFirst) {
							assert.True(t, about(now.debt), "refresh %d: no gap at the debt", refresh)
						}
						if c.venus == venusFirst {
							assert.True(t, about(now.debt/2), "refresh %d: no gap at the second step", refresh)
						}
						for _, k := range gaps {
							lo, hi := run[k-1][0].ToBig().Int64(), run[k][0].ToBig().Int64()
							most := hi / 100
							if r := ch.listings[1].route[0].refused; lo <= r[0] && r[1] < hi {
								most += 3 * now.strip
							}
							assert.LessOrEqual(t, hi-lo, most, "refresh %d: no price between %d and %d", refresh, lo, hi)
						}
						assert.Greater(t, run[len(run)-1][0].ToBig().Int64(), top-top/100, "refresh %d: the top", refresh)
					}
					for _, s := range []state{c.was, c.is} {
						become(s)
						pastDebt := false
						for refresh := range 24 {
							p = ethTrack(t, n, cfg, p)
							if credit := extraOf(t, p).Credit; credit != nil && len(credit.Ladders[0]) != 0 {
								run := credit.Ladders[0]
								was := pastDebt
								pastDebt = run[len(run)-1][0].ToBig().Int64() > now.debt
								assert.True(t, pastDebt || !was, "refresh %d: the sizes past the debt are gone", refresh)
							}
							if refresh >= 10 {
								check(refresh)
							}
						}
					}
				})
			}
		}
	}
}

// Of a pool's two lenders of one pair the first can hold less room than its cash and caps say. Then the pool splits a
// loan between the two, can refuse a larger one, and gives one larger still from the second alone. The refreshes find
// those sizes, narrow what stays without a price, and quote the side to its end.
func TestALoanTheSecondLenderGivesAlone(t *testing.T) {
	const own, first, top = int64(12e17), int64(3e18), int64(8e18)
	for _, edges := range [][2]int64{{5e18, 5e18}, {5e18, 6e18}, {first, first}, {first, 4e18}} {
		both, second := edges[0], edges[1]
		splits := both > first // with its second step off the pool gives each loan from one of the two
		most := uint8(1)
		if splits {
			most = 2
		}
		t.Run(fmt.Sprint(edges), func(t *testing.T) {
			ch := creditChain()
			lentBy(ch, fakeLender{0, 1, lenderMorphoBlue}, fakeLender{0, 1, lenderMorphoBlue})
			lends := packOut(fakePoolABI, "venueInfo", common.HexToAddress("0xacc0"), uint8(0), uint8(0), uint8(1),
				uint8(lenderMorphoBlue), lenderOpen|lenderLends, uint32(7), uint8(0), big.NewInt(1e18), uint64(9e17))
			ch.poolAnswer(testPoolA, "venueInfo0", lends)
			ch.poolAnswer(testPoolA, "venueInfo1", lends)
			l := ch.listings[1]
			l.sides[0] = fakeSide{rungs: []fakeRung{{top, 3, 1e9}}, minOut: 1e6}
			l.route[0] = &fakeRoute{custodyTo: own, refused: [2]int64{both, second}}
			loan := func(id uint8) stepDesc { return stepDesc{stepOpBorrowOwing, lenderMorphoBlue, id} }
			ch.swapStepsAt = func(_ common.Address, in, _ common.Address, x *big.Int, _, _ uint64) (bool, *big.Int) {
				switch size := x.Int64(); {
				case size == 0:
					return true, capOnlyWord(splits, false, most)
				case in != testWETH || size <= own:
					return true, ownCoinsWord(splits, false, most, stepPathOwnSwap)
				case size <= first:
					return true, oneStepWord(splits, false, most, loan(0))
				case size <= both:
					return true, twoStepWord(splits, false, most, loan(0), loan(1), big.NewInt(first))
				case size <= second:
					return false, nil
				}
				return true, oneStepWord(splits, false, most, loan(1))
			}
			credit := extraOf(t, creditSettled(t, ch)).Credit
			require.NotNil(t, credit)
			run, gaps := credit.Ladders[0], credit.StepGaps[0]
			at := [][2]int64{{first, first}, {both, second}}
			if !splits {
				at = at[1:]
			}
			require.Len(t, gaps, len(at))
			for i, at := range at {
				lo, hi := run[gaps[i]-1][0].ToBig().Int64(), run[gaps[i]][0].ToBig().Int64()
				assert.LessOrEqual(t, lo, at[0])
				assert.GreaterOrEqual(t, hi, at[1])
				assert.LessOrEqual(t, hi-lo, hi/100+3*(at[1]-at[0]))
			}
			assert.Greater(t, run[len(run)-1][0].ToBig().Int64(), top-top/100)
		})
	}
}

// A side whose maker shows more than the pool can fill through its lender is quoted to within 1/64 of the most it fills,
// though the door names no such size, and again after that has moved.
func TestTheTopOfASideThatBorrows(t *testing.T) {
	test.SkipCI(t)
	for _, own := range []int64{0, 79e16} {
		t.Run(fmt.Sprint(own), func(t *testing.T) {
			ch := creditChain()
			l := ch.listings[1]
			l.sides[0] = fakeSide{rungs: []fakeRung{{9e18, 3, 1e9}}, minOut: 1e6}
			paid := big.NewInt(1)
			if own != 0 {
				var err error
				paid, err = l.sides[0].quote(big.NewInt(own))
				require.NoError(t, err)
			}
			ch.balances[[2]common.Address{testUSDC, testPoolA}] = paid
			l.outCap[0], l.fillableUnderCap = paid.Int64(), true // quoteFillable answers the pool's own part alone
			n := builderNode(t, ch, 1234)
			st := newStateServer(t)
			st.set(slotAfter(n.time), 1235, map[common.Address]*big.Int{testCellA: deskSlot0(1235, false)})
			cfg := ethConfig(st.URL)
			p := ethListed(t, n, cfg)
			for _, most := range []int64{79e17, 76e17, 31e17, 88e17} {
				l.route[0] = &fakeRoute{custodyTo: own, routeTo: most}
				for refresh := range 24 {
					p = ethTrack(t, n, cfg, p)
					if refresh >= 16 {
						c := extraOf(t, p).Credit
						require.NotNil(t, c)
						run := c.Ladders[0]
						require.NotEmpty(t, run)
						top := run[len(run)-1][0].ToBig().Int64()
						assert.LessOrEqual(t, top, most, "refresh %d", refresh)
						assert.Greater(t, top, most-most/64, "refresh %d", refresh)
					}
				}
			}
		})
	}
}

// A size refused behind the pool's own coins, themselves routed, ends the run of every other lender, and at a Moolah one
// only the own coins' part of it. Within its loans a refusal still ends it.
func TestStepRunPastALendersLeastLoan(t *testing.T) {
	sizes := []*big.Int{big.NewInt(100), big.NewInt(200), big.NewInt(300), big.NewInt(400), big.NewInt(500), big.NewInt(600)}
	outs := []*big.Int{big.NewInt(1000), nil, big.NewInt(3000), big.NewInt(4000), nil, big.NewInt(6000)}
	ok := []bool{true, false, true, true, false, true}
	routed := []bool{true, false, true, true, false, true}
	tiers := []uint8{1, 0, 3, 3, 0, 3}
	const own, loan = gasOwnRoute, gasLista1StepBorrowFirst
	gases := []int64{own, 0, loan, loan, 0, loan}

	run, from, sg, _, gaps := collectStepRun(sizes, outs, ok, routed, nil, tiers, lentAs(gases), gases, true)
	require.Len(t, run, 3)
	assert.Zero(t, from)
	assert.Equal(t, []int64{own, loan, loan}, sg)
	assert.Equal(t, uint64(400), run[2][0].Uint64())
	c, err := newStepCurve(run, from, sg, gaps)
	require.NoError(t, err)
	var out uint256.Int
	assert.ErrorIs(t, c.quote(uint256.NewInt(200), &out), ErrCreditStep)

	run, _, _, _, _ = collectStepRun(sizes, outs, ok, routed, nil, tiers, lentAs(gases), gases, false)
	assert.Len(t, run, 1)
}

// In routable(), two lenders giving new loans on the same pairId are refused unless CAP_MULTI_LENDER_PAIR == 1.
func TestMultiLenderSingleDirectionUnlockStrict(t *testing.T) {
	const live, lends = 1 << 0, 1 << 2
	lender := func(pairID, coll, debt, kind, flags uint8) []byte {
		return packOut(fakePoolABI, "venueInfo", common.HexToAddress("0xacc0"), pairID, coll, debt, kind, flags,
			uint32(7), uint8(0), big.NewInt(1e18), uint64(9e17))
	}
	count := packOut(fakePoolABI, "venueCount", big.NewInt(2))
	morphoA := lender(0, 0, 1, 0, live|lends)
	morphoB := lender(0, 0, 1, 0, live|lends)
	venusB := lender(0, 0, 1, lenderVenus, live|lends)
	moolahB := lender(0, 0, 1, lenderMoolah, live|lends)

	assert.Zero(t, routable([][]byte{count, morphoA, morphoB}, 0, 1), "a pool that answers no swapSteps")

	multi := &stepRead{caps: stepCaps{multiLenderPair: [2]bool{true, false}}}
	for dir := range 2 { // with the multi-lender bit and without it
		g, kinds := routableLenders([][]byte{count, morphoA, morphoB}, 0, 1, multi, dir)
		assert.Equal(t, gasRoute, g)
		assert.Equal(t, []uint8{0}, kinds)
		assert.True(t, multi.twoLend[dir])
		assert.False(t, multi.incomplete[dir])
		assert.Equal(t, gasMorphoOwnRead, multi.ownRead[dir], "it may read one alone")
	}
	routableLenders([][]byte{count, morphoA, lender(0, 0, 1, 0, live)}, 0, 1, multi, 0)
	assert.False(t, multi.twoLend[0], "one of the two lends")
	routableLenders([][]byte{count, morphoA, lender(1, 1, 0, 0, live|lends)}, 0, 1, multi, 0)
	assert.Equal(t, gasMorphoOwnRead, multi.ownRead[0], "a lender for each direction")
	routableLenders([][]byte{count, morphoA, nil}, 0, 1, multi, 0)
	assert.Equal(t, gasVenusOwnRead, multi.ownRead[0], "one that can't be read")

	g, kinds := routableLenders([][]byte{count, morphoA, venusB}, 0, 1, multi, 0)
	assert.Equal(t, gasVenus, g, "the dearest of the two")
	assert.ElementsMatch(t, []uint8{0, lenderVenus}, kinds)

	g, kinds = routableLenders([][]byte{count, morphoA, moolahB}, 0, 1, multi, 0)
	assert.Equal(t, gasLista1StepFreePledge, g, "the dearest of the two")
	assert.Equal(t, []uint8{0, lenderMoolah}, kinds)
	assert.Equal(t, gasMorphoOwnRead, multi.ownRead[0], "the least of the two")
	assert.False(t, multi.incomplete[0])
	assert.Zero(t, routable([][]byte{count, morphoA, moolahB}, 0, 1), "a pool that answers no swapSteps")

	setupTwoLenders := func(multiCap, crossCap bool) entity.Pool {
		ch := creditChain()
		ch.lenders[testPoolA] = []fakeLender{{0, 1, 0}, {0, 1, 0}}
		ch.poolAnswer(testPoolA, "venueInfo0", morphoA)
		ch.poolAnswer(testPoolA, "venueInfo1", morphoB)
		ch.swapStepsAt = func(_ common.Address, tokenIn, _ common.Address, amountIn *big.Int, _, _ uint64) (bool, *big.Int) {
			if amountIn.Sign() == 0 {
				return true, capOnlyWord(multiCap, crossCap, 2)
			}
			if tokenIn == testWETH && amountIn.Cmp(big.NewInt(2e18)) > 0 {
				return true, oneStepWord(multiCap, crossCap, 2, stepDesc{op: stepOpBorrowFirst, kind: 0, venueID: 0})
			}
			return true, ownCoinsWord(multiCap, crossCap, 2, stepPathCustody)
		}
		p, _, _ := creditTrack(t, ch, false)
		return p
	}

	for _, both := range []bool{false, true} {
		c := extraOf(t, setupTwoLenders(both, !both)).Credit
		require.NotNil(t, c)
		assert.Less(t, c.From[0], len(c.Ladders[0]), "a loan at one of the two needs no multi-lender bit")
		limit := twoAtMorpho + readGasLimit(lenderMorphoBlue) + gasLimitSecond // the other one
		assert.Equal(t, [2]int64{limit, limit}, *c.Limit)
	}
}

func assertCustodyOnly(t *testing.T, p entity.Pool, c *Credit) {
	t.Helper()
	require.NotNil(t, c)
	require.NotNil(t, c.Limit)
	for dir := range 2 {
		require.NotEmpty(t, c.Ladders[dir])
		assert.Equal(t, len(c.Ladders[dir]), c.From[dir])
		assert.NotEqual(t, "0", p.Reserves[1-dir])
	}
}

func TestUnavailableLendersKeepCustody(t *testing.T) {
	t.Run("unread lender with different step ceilings", func(t *testing.T) {
		ch := creditChain()
		lentBy(ch, fakeLender{0, 1, lenderVenus}, fakeLender{0, 1, lenderVenus})
		ch.poolAnswer(testPoolA, "venueInfo1", nil)
		ch.swapStepsAt = func(_ common.Address, tokenIn, _ common.Address, amountIn *big.Int, _, _ uint64) (bool, *big.Int) {
			maxSteps := uint8(1)
			if tokenIn == testWETH {
				maxSteps = 2
			}
			if amountIn.Sign() == 0 {
				return true, capOnlyWord(false, true, maxSteps)
			}
			return true, ownCoinsWord(false, true, maxSteps, stepPathCustody)
		}
		p, _, _ := creditTrack(t, ch, false)
		c := extraOf(t, p).Credit
		assertCustodyOnly(t, p, c)
		limit := gasLimitMax + readGasLimit(lenderVenus) // the unread one beside the other
		assert.Equal(t, [2]int64{limit, limit}, *c.Limit)
	})

	t.Run("unreadable venueCount with two steps", func(t *testing.T) {
		ch := creditChain()
		ch.poolAnswer(testPoolA, "venueCount", nil)
		ch.swapStepsAt = func(_ common.Address, _, _ common.Address, amountIn *big.Int, _, _ uint64) (bool, *big.Int) {
			if amountIn.Sign() == 0 {
				return true, capOnlyWord(false, true, 2)
			}
			return true, ownCoinsWord(false, true, 2, stepPathCustody)
		}
		p, _, _ := creditTrack(t, ch, false)
		c := extraOf(t, p).Credit
		assertCustodyOnly(t, p, c)
		assert.Equal(t, [2]int64{gasLimitMax, gasLimitMax}, *c.Limit)
	})
}

// A lender whose record can't be read may lend beside a known one, and the pool then refuses sizes between two it fills:
// nothing is quoted between two samples whose steps differ.
func TestALenderThatCantBeReadCountsAsOneThatLends(t *testing.T) {
	for _, unread := range []bool{false, true} {
		ch := creditChain()
		lentBy(ch, fakeLender{0, 1, lenderVenus}, fakeLender{0, 1, lenderVenus})
		if unread {
			ch.poolAnswer(testPoolA, "venueInfo1", nil)
		}
		ch.swapStepsAt = func(_ common.Address, in, _ common.Address, x *big.Int, _, _ uint64) (bool, *big.Int) {
			op := stepOpRepayPartial
			switch {
			case x.Sign() == 0:
				return true, capOnlyWord(true, true, 2)
			case in != testWETH || x.Cmp(big.NewInt(2e18)) <= 0:
				return true, ownCoinsWord(true, true, 2, stepPathCustody)
			case x.Cmp(big.NewInt(4e18)) > 0:
				op = stepOpRepayFullAndFree
			}
			return true, oneStepWord(true, true, 2, stepDesc{op, lenderVenus, 0})
		}
		c := extraOf(t, creditSettled(t, ch)).Credit
		require.NotNil(t, c.StepGas)
		require.Contains(t, c.StepGas[0], gasVenus1StepRepayPartial)
		require.Contains(t, c.StepGas[0], gasVenus1StepRepayFull)
		assert.Equal(t, unread, c.StepGaps != nil)
	}
}

func TestOwnSwapWithoutReadableLenders(t *testing.T) {
	ch := creditChain()
	ch.poolAnswer(testPoolA, "venueCount", nil)
	ch.listings[1].route[0].custodyTo = 0
	ch.swapStepsAt = func(_ common.Address, in, _ common.Address, x *big.Int, _, _ uint64) (bool, *big.Int) {
		if x.Sign() == 0 {
			return true, capOnlyWord(false, true, 2)
		}
		if in == testWETH && x.Cmp(big.NewInt(2e18)) > 0 {
			return true, oneStepWord(false, true, 2, stepDesc{stepOpBorrowFirst, lenderMorphoBlue, 0})
		}
		return true, ownCoinsWord(false, true, 2, stepPathOwnSwap)
	}
	p, _, _ := creditTrack(t, ch, false)
	c := extraOf(t, p).Credit
	assertCustodyOnly(t, p, c)
	require.NotNil(t, c.StepGas)
	assert.Equal(t, onEthereum.ownRoute, c.StepGas[0][0])
	assert.Equal(t, gasLimitMax, c.Limit[0])
	sim, err := NewPoolSimulator(pool.FactoryParams{EntityPool: p})
	require.NoError(t, err)
	last := c.Ladders[0][len(c.Ladders[0])-1]
	assert.LessOrEqual(t, last[0].Uint64(), uint64(2e18))
	result, err := calc(sim, hexutil.Encode(testWETH[:]), hexutil.Encode(testUSDC[:]), last[0].ToBig(), nil)
	require.NoError(t, err)
	assert.Equal(t, SwapInfo{Routed: false, GasLimit: gasLimitMax}, result.SwapInfo)
}

// Every charge as a literal, by chain, lender and step: a change of the limits moves none of them.
func TestEveryChargeByItsLiteral(t *testing.T) {
	const morpho, aave, venus, lista, aaveV4 = lenderMorphoBlue, lenderAaveV3, lenderVenus, lenderMoolah, lenderAaveV4
	type charges struct {
		one           [5]int64 // by the step's operation, from 1
		flat, ownRead int64    // ownRead at Morpho Blue on Ethereum: the pool's own swap, as without a read
	}
	kinds := map[uint8]charges{
		morpho: {[5]int64{442_935, 441_874, 411_359, 480_357, 479_362}, 411_359, 291_621},
		aave:   {[5]int64{748_033, 712_921, 717_111, 779_838, 698_560}, 698_560, 391_240},
		aaveV4: {[5]int64{826_099, 809_437, 757_136, 963_873, 887_794}, 757_136, 391_240},
		venus:  {[5]int64{1_340_042, 1_274_309, 1_283_895, 1_723_784, 1_498_078}, 1_274_309, 814_876},
		lista:  {[5]int64{731_383, 693_472, 675_801, 802_812, 752_596}, 675_801, 441_688},
	}
	// The first lender and its operation, then the second, Aave V4 as Aave V3. Any other pair, and one that this says less
	// for: the dearer and 115,000.
	two := map[[4]uint8]int64{
		{venus, 2, venus, 4}: 2_435_470, {venus, 3, venus, 4}: 2_577_008, {venus, 3, venus, 5}: 2_465_807,
		{venus, 2, venus, 5}: 2_121_266, {aave, 2, aave, 4}: 1_199_092, {aave, 3, aave, 4}: 1_341_941,
		{morpho, 2, morpho, 4}: 795_631, {morpho, 3, morpho, 4}: 840_251,
		{morpho, 2, aave, 4}: 1_025_321, {morpho, 3, aave, 4}: 1_115_268, {morpho, 4, aave, 4}: 1_156_735,
		{aave, 2, morpho, 4}: 949_513, {aave, 3, morpho, 4}: 955_414, {aave, 4, morpho, 4}: 1_218_318,
		{morpho, 2, aave, 2}: 875_210, {aave, 2, morpho, 2}: 882_028,
	}
	ethereum := map[[4]uint8]int64{
		{morpho, 2, morpho, 1}: 673_559, {morpho, 2, morpho, 2}: 681_092, {morpho, 2, morpho, 3}: 636_970,
		{morpho, 3, morpho, 3}: 615_511, {morpho, 4, morpho, 4}: 923_167, {morpho, 5, morpho, 5}: 921_332,
		{morpho, 4, morpho, 5}: 944_915, {morpho, 5, morpho, 4}: 899_903, {morpho, 2, morpho, 4}: 790_698,
		{morpho, 3, morpho, 4}: 807_716, {morpho, 3, morpho, 5}: 817_680, {morpho, 2, morpho, 5}: 746_968,
	}
	assert.Equal(t, [2]int64{111_500, 50_260}, [2]int64{gasPlain, gasFeeDoor}, "no credit mode, and a fee door's part")
	for _, c := range []struct {
		chain            valueobject.ChainID
		straight, routed int64 // from the pool's own tokens
	}{
		{valueobject.ChainIDBSC, 131_450, 232_749}, {valueobject.ChainIDBase, 154_699, 232_749},
		{valueobject.ChainIDArbitrumOne, 131_450, 232_749}, {valueobject.ChainIDRobinhood, 131_450, 232_749},
		{valueobject.ChainIDEthereum, 138_167, 276_288}, // last: its own figures at Morpho Blue
	} {
		if c.chain == valueobject.ChainIDEthereum {
			kinds[morpho] = charges{[5]int64{495_096, 498_372, 443_173, 563_693, 574_501}, 443_173, 276_288}
			maps.Copy(two, ethereum)
		}
		g := stepGasOn(c.chain)
		assert.Equal(t, [2]int64{c.straight, c.routed}, [2]int64{g.custody, g.ownRoute}, "chain %d", c.chain)
		for kind, of := range kinds {
			assert.Equal(t, [2]int64{of.flat, of.ownRead}, [2]int64{g.flatGas(kind), g.ownReadGas(kind)}, "chain %d, kind %d", c.chain, kind)
			for a, first := range of.one {
				op := uint8(a) + 1
				assert.Equal(t, first, chargeOf(&g, kind, op, stepOpNone), "chain %d, kind %d, step %d", c.chain, kind, op)
				for other, and := range kinds {
					for b, second := range and.one {
						steps := [4]uint8{kind, op, other, uint8(b) + 1}
						as := steps
						for i := 0; i < 4; i += 2 {
							if as[i] == aaveV4 {
								as[i] = aave
							}
						}
						want := max(two[as], max(first, second)+115_000)
						assert.Equal(t, want, chargeOfTwo(&g, stepDesc{op: op, kind: kind}, stepDesc{op: steps[3], kind: other}),
							"chain %d, steps %v", c.chain, steps)
					}
				}
			}
		}
	}
}

// A family's lenders share its figures. A lender that isn't known counts as the dearest, and a pair of steps not measured
// as the dearer of the two alone and gasSecondStep. Each stays inside the gas limit of the lenders it uses. Only a step op
// outside 1..5 or an invalid two-step pairing closes that size/route.
func TestUnmeasuredOneAndTwoStepGas(t *testing.T) {
	step := func(op, kind, id uint8) stepDesc { return stepDesc{op, kind, id} }
	type figures struct{ flat, first, cross, ownRead, oneStep, twoSteps, readLimit int64 }
	morpho := figures{411_359, 480_357, 795_631, 291_621, 1_615_492, twoAtMorpho, 165_000}
	aaveV3 := figures{698_560, 779_838, 1_199_092, 391_240, 2_500_000, twoAtAave, 600_000}
	aaveV4 := figures{757_136, 963_873, 1_199_092, 391_240, 2_500_000, 4_500_000, 850_000} // two steps at Aave V3's
	venus := figures{1_274_309, 1_723_784, 2_435_470, 814_876, 4_200_000, 5_650_000, 1_370_000}
	proof := morpho // Morpho Blue's cost, and the dearest limits
	proof.oneStep, proof.twoSteps, proof.readLimit = venus.oneStep, venus.twoSteps, venus.readLimit
	for kind, want := range map[uint8]figures{
		lenderMorphoBlue: morpho,
		lenderMoolah:     {675_801, 802_812, 802_812 + 115_000, 441_688, 2_500_000, twoAtLista, 850_000},
		4:                proof,
		lenderAaveV3:     aaveV3, 7: aaveV3, 15: aaveV3,
		16: aaveV4, 23: aaveV4,
		lenderVenus: venus, 24: venus, 31: venus,
		5: venus, 6: venus, 32: venus, 39: venus, 40: venus, 254: venus, // not known
	} {
		g := &defaultStepGasTable
		assert.Equal(t, want, figures{g.flatGas(kind), chargeOf(g, kind, stepOpBorrowFirst, stepOpNone),
			chargeOf(g, kind, stepOpRepayFullAndFree, stepOpBorrowFirst), g.ownReadGas(kind), gasLimitOf([]uint8{kind}, false),
			gasLimitOf([]uint8{kind}, true),
			readGasLimit(kind)}, "lender kind %d", kind)
	}
	assert.Equal(t, int64(550_000), gasLimitOf([]uint8{}, true), "no open lender")
	assert.Equal(t, int64(5_650_000), gasLimitOf(nil, true), "the lenders aren't known")

	for _, tc := range []struct {
		name    string
		s1, s2  stepDesc
		wantGas int64
	}{
		{"Morpho Blue, pledge freed + part back", step(stepOpFreeZeroDebtPledge, lenderMorphoBlue, 0),
			step(stepOpRepayPartial, lenderMorphoBlue, 1), gasMorpho1StepRepayPartial + gasSecondStep},
		{"Aave V3, whole back + further loan", step(stepOpRepayFullAndFree, 1, 0), step(stepOpBorrowOwing, 1, 1),
			gasAave1StepRepayFull + gasSecondStep},
		{"Aave V3, two first loans", step(stepOpBorrowFirst, 1, 0), step(stepOpBorrowFirst, 1, 1),
			gasAave1StepBorrowFirst + gasSecondStep},
		{"Venus, whole back + further loan, measured", step(stepOpRepayFullAndFree, lenderVenus, 0),
			step(stepOpBorrowOwing, lenderVenus, 1), gasVenus2StepBothOwed},
		{"Venus, two first loans", step(stepOpBorrowFirst, lenderVenus, 0), step(stepOpBorrowFirst, lenderVenus, 1),
			gasVenus1StepBorrowFirst + gasSecondStep},
		{"Lista, whole back + first loan", step(stepOpRepayFullAndFree, lenderMoolah, 0),
			step(stepOpBorrowFirst, lenderMoolah, 1), gasLista1StepBorrowFirst + gasSecondStep},
		{"Morpho Blue + Venus", step(stepOpBorrowFirst, lenderMorphoBlue, 0), step(stepOpBorrowFirst, lenderVenus, 1),
			gasVenus1StepBorrowFirst + gasSecondStep},
		{"Lista + Morpho Blue", step(stepOpBorrowFirst, lenderMoolah, 0), step(stepOpBorrowFirst, lenderMorphoBlue, 1),
			gasLista1StepBorrowFirst + gasSecondStep},
		{"two unknown lenders", step(stepOpRepayFullAndFree, 5, 0), step(stepOpBorrowFirst, 6, 1), gasVenus2StepCross},
		// at Aave V4 the larger of Aave V3's figure and the dearer step and 115,000
		{"two spokes of Aave V4, pledge freed + first loan", step(stepOpFreeZeroDebtPledge, 17, 0),
			step(stepOpBorrowFirst, 22, 1), 1_341_941},
		{"Aave V3 + Aave V4, whole back + first loan", step(stepOpRepayFullAndFree, lenderAaveV3, 0),
			step(stepOpBorrowFirst, lenderAaveV4, 1), 1_199_092},
		{"Aave V4 + Morpho Blue, two first loans", step(stepOpBorrowFirst, lenderAaveV4, 0),
			step(stepOpBorrowFirst, lenderMorphoBlue, 1), 1_218_318},
		{"Morpho Blue + Aave V4, whole back + first loan", step(stepOpRepayFullAndFree, lenderMorphoBlue, 0),
			step(stepOpBorrowFirst, lenderAaveV4, 1), 963_873 + 115_000},
	} {
		p := swapStepPlan{
			capFlag: true, twoWayCross: true, multiLenderPair: true,
			status: stepStatusFillable, stepCount: 2, maxPoolSteps: 2, poolPath: stepPathLender,
			step1: tc.s1, step2: tc.s2, step1BoundIn: big.NewInt(1e18),
		}
		kinds := slices.Compact([]uint8{tc.s1.kind, tc.s2.kind})
		assert.Equal(t, tc.wantGas, defaultStepGasTable.gasForPlan(p, kinds), tc.name)
	}

	// End to end: a kind 1 two-step crossing is charged its own figure;
	// an invalid step op (> 5) or invalid 2-step pairing closes that size.
	const bound = 4e18
	makeCrossing := func(badOpPastBound uint8, badPair bool) *fakeChain {
		ch := creditChain()
		lentBy(ch, fakeLender{0, 1, 1}, fakeLender{1, 0, 1})
		ch.swapStepsAt = func(_ common.Address, tokenIn, _ common.Address, amountIn *big.Int, _, _ uint64) (bool, *big.Int) {
			maxSteps := uint8(1)
			if tokenIn == testWETH {
				maxSteps = 2
			}
			if amountIn.Sign() == 0 {
				return true, capOnlyWord(false, true, maxSteps)
			}
			if tokenIn != testWETH || amountIn.Cmp(big.NewInt(2e18)) <= 0 {
				return true, ownCoinsWord(false, true, maxSteps, stepPathCustody)
			}
			if amountIn.Cmp(big.NewInt(bound)) <= 0 {
				return true, oneStepWord(false, true, maxSteps, stepDesc{op: stepOpRepayFullAndFree, kind: 1, venueID: 0})
			}
			if badPair {
				// A partial repayment at kind 1 ends the plan.
				return true, twoStepWord(false, true, maxSteps,
					stepDesc{op: stepOpRepayPartial, kind: 1, venueID: 0},
					stepDesc{op: stepOpBorrowFirst, kind: 1, venueID: 1},
					big.NewInt(bound),
				)
			}
			op2 := stepOpBorrowFirst
			if badOpPastBound != 0 {
				op2 = badOpPastBound
			}
			return true, twoStepWord(false, true, maxSteps,
				stepDesc{op: stepOpRepayFullAndFree, kind: 1, venueID: 0},
				stepDesc{op: op2, kind: 1, venueID: 1},
				big.NewInt(bound),
			)
		}
		return ch
	}

	// Valid kind 1 crossing: quotes all the way past bound.
	got, _, _ := creditTrack(t, makeCrossing(0, false), false)
	c := extraOf(t, got).Credit
	require.NotNil(t, c)
	require.NotNil(t, c.StepGas)
	require.NotNil(t, c.Limit)
	assert.Equal(t, [2]int64{twoAtAave, twoAtAave}, *c.Limit)
	bid := c.Ladders[0]
	require.Greater(t, bid[len(bid)-1][0].Uint64(), uint64(bound), "kind 1 2-step stays quoted")
	for k, pt := range bid {
		switch {
		case pt[0].Uint64() <= 2e18:
			assert.Equal(t, onEthereum.custody, c.StepGas[0][k])
		case pt[0].Uint64() <= uint64(bound):
			assert.Equal(t, gasAave1StepRepayFull, c.StepGas[0][k])
		default:
			assert.Equal(t, gasAave2StepCross, c.StepGas[0][k])
		}
	}

	// Unknown op == 6 past bound -> closes sizes past bound!
	gotBadOp, _, _ := creditTrack(t, makeCrossing(6, false), false)
	bidBadOp := extraOf(t, gotBadOp).Credit.Ladders[0]
	require.NotEmpty(t, bidBadOp)
	assert.LessOrEqual(t, bidBadOp[len(bidBadOp)-1][0].Uint64(), uint64(bound), "op outside 1..5 closes that size")

	// Invalid pairing (step1.op == 1 with stepCount == 2) -> closes sizes past bound!
	gotBadPair, _, _ := creditTrack(t, makeCrossing(0, true), false)
	bidBadPair := extraOf(t, gotBadPair).Credit.Ladders[0]
	require.NotEmpty(t, bidBadPair)
	assert.LessOrEqual(t, bidBadPair[len(bidBadPair)-1][0].Uint64(), uint64(bound), "invalid 2-step pairing closes that size")

	// End to end: a lender that isn't known (kind 40) stays quoted, as the dearest.
	otherCh := creditChain()
	lentBy(otherCh, fakeLender{0, 1, 40})
	otherCh.swapStepsAt = func(_ common.Address, tokenIn, _ common.Address, amountIn *big.Int, _, _ uint64) (bool, *big.Int) {
		if amountIn.Sign() == 0 {
			return true, capOnlyWord(false, true, 1)
		}
		if tokenIn != testWETH || amountIn.Cmp(big.NewInt(2e18)) <= 0 {
			return true, ownCoinsWord(false, true, 1, stepPathCustody)
		}
		return true, oneStepWord(false, true, 1, stepDesc{op: stepOpBorrowFirst, kind: 40, venueID: 0})
	}
	gotOther, _, _ := creditTrack(t, otherCh, false)
	cOther := extraOf(t, gotOther).Credit
	require.NotNil(t, cOther)
	require.NotNil(t, cOther.StepGas)
	require.Less(t, cOther.From[0], len(cOther.Ladders[0]), "a lender that isn't known stays quoted")
	assert.Equal(t, [2]int64{4_200_000, 4_200_000}, *cOther.Limit)
	assert.Equal(t, gasVenus1StepBorrowFirst, cOther.StepGas[0][cOther.From[0]])
}

// End-to-end 2-step crossing test (populated mock gas table): verifies that refreshes narrow the gap at the second step,
// each but the first in one request though the boundary moves, per-rung StepGas by path and steps,
// no chord across Step-1/Step-2 edge (ErrCreditStep), CalcAmountIn across all regimes, GasLimit escalation safety,
// two refreshes at once, and window step-class flip.
func TestTwoStepCrossingEndToEnd(t *testing.T) {
	const (
		bound         int64 = 4e18 // Step 1 -> Step 2 boundary at 4 WETH
		step2CrossGas int64 = 920_000
	)
	mockTable := onEthereum
	mockTable.step2Gas = map[step2Key]int64{
		{op1: stepOpRepayFullAndFree, kind1: 0, op2: stepOpBorrowFirst, kind2: 0}: step2CrossGas,
	}
	oneStep := chargeOf(&onEthereum, lenderMorphoBlue, stepOpRepayFullAndFree, stepOpNone)

	var moved atomic.Int64 // what the boundary has moved by
	makeChain := func(flipAtBlock uint64, flipBound int64) *fakeChain {
		ch := creditChain()
		lentBy(ch, fakeLender{0, 1, 0}, fakeLender{1, 0, 0})
		ch.swapStepsAt = func(_ common.Address, tokenIn, _ common.Address, amountIn *big.Int, _, number uint64) (bool, *big.Int) {
			b := bound + moved.Load()
			if flipAtBlock != 0 && number >= flipAtBlock {
				b = flipBound
			}
			maxSteps := uint8(1)
			if tokenIn == testWETH {
				maxSteps = 2
			}
			if amountIn.Sign() == 0 {
				return true, capOnlyWord(false, true, maxSteps)
			}
			if tokenIn != testWETH || amountIn.Cmp(big.NewInt(2e18)) <= 0 {
				return true, ownCoinsWord(false, true, maxSteps, stepPathCustody)
			}
			if amountIn.Cmp(big.NewInt(b)) <= 0 {
				// step1BoundIn is 0 for 1 step or none.
				return true, oneStepWord(false, true, maxSteps, stepDesc{op: stepOpRepayFullAndFree, kind: 0, venueID: 0})
			}
			return true, twoStepWord(false, true, maxSteps,
				stepDesc{op: stepOpRepayFullAndFree, kind: 0, venueID: 0},
				stepDesc{op: stepOpBorrowFirst, kind: 0, venueID: 1},
				big.NewInt(b),
			)
		}
		return ch
	}

	t.Run("the gap narrows, per-rung gas, GasLimit escalation safety, CalcAmountIn, prefetch", func(t *testing.T) {
		ch := makeChain(0, 0)
		n := builderNode(t, ch, 1234)
		st := newStateServer(t)
		slot := slotAfter(n.time)
		post := func(k int) {
			w := deskSlot0(1235, false)
			w.SetBit(w, 100+k, 1)
			st.set(slot, 1235, map[common.Address]*big.Int{testCellA: w})
		}
		cfg := ethConfig(st.URL)
		clock := time.Now()
		tr := ethTracker(t, n, cfg, clock)
		tr.now = func() time.Time { return clock }
		tr.stepGas = mockTable

		p, err := ethListed(t, n, cfg), error(nil)
		for k := range 12 {
			clock = clock.Add(time.Second)
			post(k)
			moved.Store([]int64{0, 1, bound / 10_000}[k%3])
			before := n.callTrips()
			p, err = tr.GetNewPoolState(context.Background(), p, pool.GetNewPoolStateParams{})
			require.NoError(t, err)
			if k > 0 {
				assert.Equal(t, 1, n.callTrips()-before, "refresh %d: quotes, plans and steps in one request", k)
			}
		}
		c := extraOf(t, p).Credit
		require.NotNil(t, c)
		require.NotNil(t, c.StepGas)
		require.NotNil(t, c.Limit)

		assert.Equal(t, [2]int64{twoAtMorpho, twoAtMorpho}, *c.Limit, "one limit a lender, however many steps")

		// The last size of one step and the first of two hold the boundary between them, about 1/128 apart.
		bid, sg := c.Ladders[0], c.StepGas[0]
		require.Len(t, sg, len(bid))
		idxAbove := slices.IndexFunc(bid, func(p Point) bool { return p[0].Uint64() > uint64(bound) })
		require.Greater(t, idxAbove, 1)
		idxBelow := idxAbove - 1
		assert.Less(t, bid[idxAbove][0].Uint64()-bid[idxBelow][0].Uint64(), uint64(bound/100))
		assert.Equal(t, oneStep, sg[idxBelow], "below bound is 1-step")
		assert.Equal(t, step2CrossGas, sg[idxAbove], "above bound is 2-step")

		// Simulator checks across all three regimes.
		sim, err := NewPoolSimulator(pool.FactoryParams{EntityPool: p})
		require.NoError(t, err)
		weth, usdc := hexutil.Encode(testWETH[:]), hexutil.Encode(testUSDC[:])

		// Custody point: custody gas, Routed=false, with the same GasLimit, as the front picks the class when it lands.
		resCust, err := calc(sim, weth, usdc, bid[0][0].ToBig(), nil)
		require.NoError(t, err)
		assert.Equal(t, onEthereum.custody, resCust.Gas)
		assert.Equal(t, SwapInfo{Routed: false, GasLimit: twoAtMorpho}, resCust.SwapInfo)

		// 1-step point: 1-step gas, Routed=true.
		res1, err := calc(sim, weth, usdc, bid[idxBelow][0].ToBig(), nil)
		require.NoError(t, err)
		assert.Equal(t, oneStep, res1.Gas)
		assert.Equal(t, SwapInfo{Routed: true, GasLimit: twoAtMorpho}, res1.SwapInfo)

		// Strictly between the two: ErrCreditStep!
		midStep := big.NewInt(bound)
		_, err = calc(sim, weth, usdc, midStep, nil)
		assert.ErrorIs(t, err, ErrCreditStep)

		// 2-step point & interior 2-step chord: 2-step gas, Routed=true.
		res2, err := calc(sim, weth, usdc, bid[idxAbove][0].ToBig(), nil)
		require.NoError(t, err)
		assert.Equal(t, step2CrossGas, res2.Gas)
		assert.Equal(t, SwapInfo{Routed: true, GasLimit: twoAtMorpho}, res2.SwapInfo)

		if idxAbove+1 < len(bid) {
			mid2 := new(big.Int).Add(bid[idxAbove][0].ToBig(), bid[idxAbove+1][0].ToBig())
			mid2.Rsh(mid2, 1)
			resMid2, err := calc(sim, weth, usdc, mid2, nil)
			require.NoError(t, err)
			assert.Equal(t, step2CrossGas, resMid2.Gas)
			assert.Equal(t, SwapInfo{Routed: true, GasLimit: twoAtMorpho}, resMid2.SwapInfo)
		}

		// Opposite direction (maxPoolSteps == 1): the same limit.
		ask := c.Ladders[1]
		require.NotEmpty(t, ask)
		resAsk, err := calc(sim, usdc, weth, ask[0][0].ToBig(), nil)
		require.NoError(t, err)
		assert.Equal(t, onEthereum.custody, resAsk.Gas)
		assert.Equal(t, SwapInfo{Routed: false, GasLimit: twoAtMorpho}, resAsk.SwapInfo)

		// CalcAmountIn across custody, 1-step, step-edge gap, 2-step, and partial fill!
		in1, err := sim.CalcAmountIn(pool.CalcAmountInParams{
			TokenAmountOut: pool.TokenAmount{Token: usdc, Amount: bid[idxBelow][1].ToBig()}, TokenIn: weth,
		})
		require.NoError(t, err)
		assert.Equal(t, oneStep, in1.Gas)
		assert.Nil(t, in1.RemainingTokenAmountOut)

		gapOut := new(big.Int).Add(bid[idxBelow][1].ToBig(), big.NewInt(1))
		inGap, err := sim.CalcAmountIn(pool.CalcAmountInParams{
			TokenAmountOut: pool.TokenAmount{Token: usdc, Amount: gapOut}, TokenIn: weth,
		})
		require.NoError(t, err)
		assert.Equal(t, bid[idxAbove][0].ToBig(), inGap.TokenAmountIn.Amount)
		assert.Equal(t, step2CrossGas, inGap.Gas)

		in2, err := sim.CalcAmountIn(pool.CalcAmountInParams{
			TokenAmountOut: pool.TokenAmount{Token: usdc, Amount: bid[len(bid)-1][1].ToBig()}, TokenIn: weth,
		})
		require.NoError(t, err)
		assert.Equal(t, step2CrossGas, in2.Gas)
		assert.Nil(t, in2.RemainingTokenAmountOut)

		overTop := new(big.Int).Add(bid[len(bid)-1][1].ToBig(), big.NewInt(1_000_000e6))
		inPart, err := sim.CalcAmountIn(pool.CalcAmountInParams{
			TokenAmountOut: pool.TokenAmount{Token: usdc, Amount: overTop}, TokenIn: weth,
		})
		require.NoError(t, err)
		assert.Equal(t, step2CrossGas, inPart.Gas)
		require.NotNil(t, inPart.RemainingTokenAmountOut)

		// Two refreshes at once, both on the sizes the last one named: each is what a fresh tracker finds.
		clock = clock.Add(time.Second)
		post(12)
		fresh := ethTracker(t, n, cfg, clock)
		fresh.now = func() time.Time { return clock }
		fresh.stepGas = mockTable
		var wg sync.WaitGroup
		var at [2]entity.Pool
		var errs [2]error
		for i := range at {
			wg.Go(func() { at[i], errs[i] = tr.GetNewPoolState(context.Background(), p, pool.GetNewPoolStateParams{}) })
		}
		wg.Wait()
		want2, err := fresh.GetNewPoolState(context.Background(), p, pool.GetNewPoolStateParams{})
		require.NoError(t, err)
		for i, p2 := range at {
			require.NoError(t, errs[i])
			assert.Equal(t, want2.Extra, p2.Extra)
			assert.Equal(t, want2.Reserves, p2.Reserves)
		}
	})

	t.Run("step class flipping in carried block drops flipping sizes", func(t *testing.T) {
		ch := makeChain(1236, 3e18)
		ch.listings[1].view.Scopes = 2 | 8
		n := builderNode(t, ch, 1234)
		st := newStateServer(t)
		st.set(slotAfter(n.time), 1235, map[common.Address]*big.Int{testCellA: deskSlot0(1235, true)})
		cfg := ethConfig(st.URL)
		tr := ethTracker(t, n, cfg, time.Now())
		tr.stepGas = mockTable
		got, err := tr.GetNewPoolState(context.Background(), ethListed(t, n, cfg), pool.GetNewPoolStateParams{})
		require.NoError(t, err)
		c := extraOf(t, got).Credit
		require.NotNil(t, c)
		for k, pt := range c.Ladders[0] {
			x := pt[0].Uint64()
			assert.False(t, x > 3e18 && x <= 4e18, "flipping size %d must not be quoted", x)
			if x > 4e18 {
				assert.Equal(t, step2CrossGas, c.StepGas[0][k], "non-flipping 2-step size keeps 2-step gas")
			}
		}

		// When non-flipping 1-step sizes exist below the flipping band AND non-flipping 2-step sizes exist above,
		// BOTH sides survive cleanly with an unquoted step gap across the flipping band (no amputation of 2-step).
		chB := makeChain(1236, 3e18)
		chB.listings[1].view.Scopes = 2 | 8
		chB.listings[1].route[0].custodyTo = 1e18
		chB.swapStepsAt = func(_ common.Address, tokenIn, _ common.Address, amountIn *big.Int, _, number uint64) (bool, *big.Int) {
			b := bound
			if number >= 1236 {
				b = 3e18
			}
			maxSteps := uint8(1)
			if tokenIn == testWETH {
				maxSteps = 2
			}
			if amountIn.Sign() == 0 {
				return true, capOnlyWord(false, true, maxSteps)
			}
			if tokenIn != testWETH || amountIn.Cmp(big.NewInt(1e18)) <= 0 {
				return true, ownCoinsWord(false, true, maxSteps, stepPathCustody)
			}
			if amountIn.Cmp(big.NewInt(b)) <= 0 {
				return true, oneStepWord(false, true, maxSteps, stepDesc{op: stepOpRepayFullAndFree, kind: 0, venueID: 0})
			}
			return true, twoStepWord(false, true, maxSteps,
				stepDesc{op: stepOpRepayFullAndFree, kind: 0, venueID: 0},
				stepDesc{op: stepOpBorrowFirst, kind: 0, venueID: 1},
				big.NewInt(b),
			)
		}
		nB := builderNode(t, chB, 1234)
		stB := newStateServer(t)
		stB.set(slotAfter(nB.time), 1235, map[common.Address]*big.Int{testCellA: deskSlot0(1235, true)})
		cfgB := ethConfig(stB.URL)
		trB := ethTracker(t, nB, cfgB, time.Now())
		trB.stepGas = mockTable
		gotB, err := trB.GetNewPoolState(context.Background(), ethListed(t, nB, cfgB), pool.GetNewPoolStateParams{})
		require.NoError(t, err)
		cB := extraOf(t, gotB).Credit
		require.NotNil(t, cB)
		require.NotNil(t, cB.StepGas)
		var saw1StepB, saw2StepB bool
		for k, pt := range cB.Ladders[0] {
			x := pt[0].Uint64()
			assert.False(t, x > 3e18 && x <= 4e18, "flipping size %d must be skipped", x)
			if x > 1e18 && x <= 3e18 {
				assert.Equal(t, oneStep, cB.StepGas[0][k])
				saw1StepB = true
			}
			if x > 4e18 {
				assert.Equal(t, step2CrossGas, cB.StepGas[0][k])
				saw2StepB = true
			}
		}
		assert.True(t, saw1StepB && saw2StepB, "both 1-step rungs below and 2-step rungs above flipping band survive")
		simB, err := NewPoolSimulator(pool.FactoryParams{EntityPool: gotB})
		require.NoError(t, err)
		wethB, usdcB := hexutil.Encode(testWETH[:]), hexutil.Encode(testUSDC[:])
		_, err = calc(simB, wethB, usdcB, big.NewInt(35e17), nil)
		assert.ErrorIs(t, err, ErrCreditStep, "flipping band between surviving 1-step and 2-step rungs is an unquoted gap")
	})
}

// A pool can have 64 lenders. A listing is quoted by those of its own two tokens, wherever they stand among them: each
// step is charged by its own lender's kind, and the limit is the higher of theirs and the dearer read.
func TestAPairsLendersAreReadWhereverTheyStand(t *testing.T) {
	test.SkipCI(t)
	const morpho, aave = lenderMorphoBlue, lenderAaveV3
	for _, c := range []struct {
		name                  string
		lenders               int
		back, loan            uint8 // the places of the one that is paid back and of the one that lends
		backKind, loanKind    uint8
		wholeBack, first, two int64
	}{
		{"14, the pair's past the eighth", 14, 9, 12, morpho, aave, 498_372, 779_838, 1_025_321},
		{"the same, the other way round", 14, 12, 9, aave, morpho, 712_921, 563_693, 949_513},
		{"14, the pair's first", 14, 0, 1, morpho, aave, 498_372, 779_838, 1_025_321},
		{"64, one of the pair's last", 64, 63, 2, aave, morpho, 712_921, 563_693, 949_513},
		{"no other", 2, 0, 1, morpho, aave, 498_372, 779_838, 1_025_321},
		{"no other, the other way round", 2, 0, 1, aave, morpho, 712_921, 563_693, 949_513},
	} {
		t.Run(c.name, func(t *testing.T) {
			lenders := make([]fakeLender, c.lenders)
			for i := range lenders {
				lenders[i] = []fakeLender{{0, 2, morpho}, {2, 1, aave}, {2, 3, morpho}, {3, 2, aave}}[i%4]
			}
			lenders[c.back], lenders[c.loan] = fakeLender{1, 0, c.backKind}, fakeLender{0, 1, c.loanKind}
			ch := creditChain()
			lentBy(ch, lenders...)
			ch.swapStepsAt = func(_ common.Address, in, _ common.Address, x *big.Int, _, _ uint64) (bool, *big.Int) {
				back := stepDesc{stepOpRepayFullAndFree, c.backKind, c.back}
				loan := stepDesc{stepOpBorrowFirst, c.loanKind, c.loan}
				switch {
				case x.Sign() == 0:
					return true, capOnlyWord(false, true, 2)
				case in != testWETH || x.Cmp(big.NewInt(2e18)) <= 0:
					return true, ownCoinsWord(false, true, 2, stepPathCustody)
				case x.Cmp(big.NewInt(3e18)) <= 0:
					return true, oneStepWord(false, true, 2, back)
				case x.Cmp(big.NewInt(4e18)) <= 0:
					return true, twoStepWord(false, true, 2, back, loan, big.NewInt(3e18))
				}
				return true, oneStepWord(false, true, 2, loan)
			}
			credit := extraOf(t, creditSettled(t, ch)).Credit
			require.NotNil(t, credit)
			assert.Equal(t, [2]int64{twoAtAave, twoAtAave}, *credit.Limit, "neither pair has a second lender")
			require.NotNil(t, credit.StepGas)
			seen := map[int64]bool{}
			for k, p := range credit.Ladders[0] {
				want := c.first
				switch x := p[0].Uint64(); {
				case x <= 2e18:
					want = onEthereum.custody
				case x <= 3e18:
					want = c.wholeBack
				case x <= 4e18:
					want = c.two
				}
				assert.Equal(t, want, credit.StepGas[0][k], "size %s", p[0])
				seen[want] = true
			}
			assert.Len(t, seen, 4, "sizes of each kind")
		})
	}
}

// 2-lender single-direction borrow split (Lender A -> Lender B on same pairId) with mixed kinds (Morpho + Venus)
// verifies CAP_MULTI_LENDER_PAIR unlock, per-rung gas, and the largest GasLimit.
func TestTwoLenderTwoStepSplitEndToEnd(t *testing.T) {
	const (
		live, lends       = 1 << 0, 1 << 2
		lenderACap  int64 = 35e17     // 3.5 WETH ceiling on Morpho A; above that, splits into Venus B
		split2Gas   int64 = 1_850_000 // over the dearer step and 115,000
	)
	lender := func(pairID, coll, debt, kind, flags uint8) []byte {
		return packOut(fakePoolABI, "venueInfo", common.HexToAddress("0xacc0"), pairID, coll, debt, kind, flags,
			uint32(7), uint8(0), big.NewInt(1e18), uint64(9e17))
	}
	ch := trackedChain()
	lentBy(ch, fakeLender{0, 1, 0}, fakeLender{0, 1, lenderVenus})
	ch.poolAnswer(testPoolA, "venueInfo0", lender(0, 0, 1, 0, live|lends))
	ch.poolAnswer(testPoolA, "venueInfo1", lender(0, 0, 1, lenderVenus, live|lends))
	ch.swapStepsAt = func(_ common.Address, tokenIn, _ common.Address, amountIn *big.Int, _, _ uint64) (bool, *big.Int) {
		maxSteps := uint8(1)
		if tokenIn == testWETH {
			maxSteps = 2
		}
		if amountIn.Sign() == 0 {
			return true, capOnlyWord(true, false, maxSteps)
		}
		if tokenIn != testWETH || amountIn.Cmp(big.NewInt(2e18)) <= 0 {
			return true, ownCoinsWord(true, false, maxSteps, stepPathCustody)
		}
		if amountIn.Cmp(big.NewInt(lenderACap)) <= 0 {
			return true, oneStepWord(true, false, maxSteps, stepDesc{op: stepOpBorrowFirst, kind: 0, venueID: 0})
		}
		return true, twoStepWord(true, false, maxSteps,
			stepDesc{op: stepOpBorrowFirst, kind: 0, venueID: 0},
			stepDesc{op: stepOpBorrowFirst, kind: lenderVenus, venueID: 1},
			big.NewInt(lenderACap),
		)
	}

	n := ch.node(t, 900)
	tr, err := NewPoolTracker(testConfig(), n.client())
	require.NoError(t, err)
	tr.stepGas.step2Gas = map[step2Key]int64{
		{op1: stepOpBorrowFirst, kind1: 0, op2: stepOpBorrowFirst, kind2: lenderVenus}: split2Gas,
	}

	p := settle(t, tr, listed(t, n))
	c := extraOf(t, p).Credit
	require.NotNil(t, c)
	require.NotNil(t, c.StepGas)
	require.NotNil(t, c.Limit)

	limit := gasLimitMax + readGasLimit(lenderVenus) + gasLimitSecond // the dearer of the two beside the one a step uses
	assert.Equal(t, [2]int64{limit, limit}, *c.Limit)

	bid, sg := c.Ladders[0], c.StepGas[0]
	var hasCustody, has1Step, has2Step bool
	for k, pt := range bid {
		switch {
		case pt[0].Uint64() <= 2e18:
			assert.Equal(t, tr.stepGas.custody, sg[k])
			hasCustody = true
		case pt[0].Uint64() <= uint64(lenderACap):
			assert.Equal(t, gasMorpho1StepBorrowFirst, sg[k])
			has1Step = true
		default:
			assert.Equal(t, split2Gas, sg[k])
			has2Step = true
		}
	}
	assert.True(t, hasCustody && has1Step && has2Step, "ladder spans custody, 1-step Lender A, and 2-step Lender A+B")

	sim, err := NewPoolSimulator(pool.FactoryParams{EntityPool: p})
	require.NoError(t, err)
	weth, usdc := hexutil.Encode(testWETH[:]), hexutil.Encode(testUSDC[:])
	res, err := calc(sim, weth, usdc, bid[len(bid)-1][0].ToBig(), nil)
	require.NoError(t, err)
	assert.Equal(t, split2Gas, res.Gas)
	assert.Equal(t, SwapInfo{Routed: true, GasLimit: limit}, res.SwapInfo)
}

func TestCollectStepRunOutputDropAndSimulatorValidation(t *testing.T) {
	sizes := []*big.Int{big.NewInt(100), big.NewInt(200), big.NewInt(300), big.NewInt(400), big.NewInt(500)}
	outs := []*big.Int{big.NewInt(1000), big.NewInt(2000), big.NewInt(1950), big.NewInt(2500), big.NewInt(3000)}
	ok := []bool{true, true, true, true, true}
	routed := []bool{false, true, true, true, true}
	tiers := []uint8{0, 3, 4, 4, 4}
	gases := []int64{gasCustody, gasRoute, 900_000, 900_000, 900_000}

	run, from, sg, runTiers, gaps := collectStepRun(sizes, outs, ok, routed, nil, tiers, lentAs(gases), gases, false)
	require.Len(t, run, 4, "dipping 2-step point (300 -> 1950) skipped")
	assert.Equal(t, 1, from)
	assert.Equal(t, []uint64{100, 200, 400, 500}, []uint64{run[0][0].Uint64(), run[1][0].Uint64(), run[2][0].Uint64(), run[3][0].Uint64()})
	assert.Equal(t, []int64{gasCustody, gasRoute, 900_000, 900_000}, sg)
	assert.Equal(t, []uint8{0, 3, 4, 4}, runTiers)
	assert.Equal(t, []int{2}, gaps, "the second step, behind a fallen output")

	p := creditPool(t, from, func(e *Extra) {
		e.Credit.Ladders[0] = run
		e.Credit.From[0] = from
		e.Credit.Gas[0] = [2]int64{gasCustody, gasRoute}
		lim := [2]int64{2_200_000, 1_300_000}
		e.Credit.Limit = &lim
		sgs := [2][]int64{sg, nil}
		e.Credit.StepGas = &sgs
		e.Credit.StepGaps = &[2][]int{gaps, nil}
	})
	sim, err := NewPoolSimulator(pool.FactoryParams{EntityPool: p})
	require.NoError(t, err)
	_, err = calc(sim, simWETH, simUSDC, big.NewInt(300), nil)
	assert.ErrorIs(t, err, ErrCreditStep, "no chord where the output fell")

	for name, edit := range map[string]func(*Extra){
		"wrong length": func(e *Extra) {
			sgs := [2][]int64{{gasCustody}, nil}
			e.Credit.StepGas = &sgs
		},
		"zero step gas": func(e *Extra) {
			sgs := [2][]int64{{gasCustody, 0, gasRoute, gasRoute}, nil}
			e.Credit.StepGas = &sgs
		},
		"negative step gas": func(e *Extra) {
			sgs := [2][]int64{{gasCustody, -5, gasRoute, gasRoute}, nil}
			e.Credit.StepGas = &sgs
		},
		"limit below step gas": func(e *Extra) {
			sgs := [2][]int64{{gasCustody, gasCustody, gasRoute, 2_500_000}, nil}
			e.Credit.StepGas = &sgs
			lim := [2]int64{2_000_000, 1_300_000}
			e.Credit.Limit = &lim
		},
		"step gap index zero": func(e *Extra) {
			gaps := [2][]int{{0}, nil}
			e.Credit.StepGaps = &gaps
		},
		"step gap index negative": func(e *Extra) {
			gaps := [2][]int{{-1}, nil}
			e.Credit.StepGaps = &gaps
		},
		"step gap index out of range": func(e *Extra) {
			gaps := [2][]int{{len(e.Credit.Ladders[0])}, nil}
			e.Credit.StepGaps = &gaps
		},
	} {
		bad := creditPool(t, 2, edit)
		_, err := NewPoolSimulator(pool.FactoryParams{EntityPool: bad})
		assert.ErrorIs(t, err, ErrInvalidState, name)
	}

	legacy := creditPool(t, 2, nil)
	var e Extra
	require.NoError(t, json.Unmarshal([]byte(legacy.Extra), &e))
	assert.Nil(t, e.Credit.StepGas)
	assert.Nil(t, e.Credit.StepGaps)
	b, err := json.Marshal(e)
	require.NoError(t, err)
	assert.NotContains(t, string(b), `"stepGas"`)
	assert.NotContains(t, string(b), `"stepGaps"`)
}

// A gap already narrow is asked about its middle alone, and a wide one at its ends and its thirds.
func TestGapSizes(t *testing.T) {
	run := []Point{
		{uint256.NewInt(100_000), uint256.NewInt(100_000)},
		{uint256.NewInt(255_000), uint256.NewInt(255_000)},
		{uint256.NewInt(257_000), uint256.NewInt(257_000)},
		{uint256.NewInt(557_000), uint256.NewInt(557_000)},
	}
	narrow := []*big.Int{big.NewInt(255_000), big.NewInt(257_000)}
	wide := []*big.Int{big.NewInt(257_000), big.NewInt(357_000), big.NewInt(457_000), big.NewInt(557_000)}
	assert.Equal(t, narrow, gapSizes(run, 2, nil, nil), "the end of the pool's own tokens")
	assert.Equal(t, narrow, gapSizes(run, 0, []int{2}, nil), "a step gap")
	assert.Equal(t, wide, gapSizes(run, 3, nil, nil))
	assert.Equal(t, append(narrow, wide...), gapSizes(run, 2, []int{3}, nil))
	assert.Nil(t, gapSizes(run, 0, nil, nil))
	assert.Nil(t, gapSizes(run, len(run), nil, nil), "no size past the pool's own tokens")
	assert.Nil(t, gapSizes(nil, 0, []int{1}, nil))

	for _, own := range []int64{gasOwnRoute, onEthereum.ownRoute} {
		assert.Equal(t, 2, readStart([]int64{own, own, gasVenusOwnRead, gasVenusOwnRead}, own))
		assert.Equal(t, 2, readStart([]int64{gasCustody, own, gasVenusOwnRead}, own))
		assert.Zero(t, readStart([]int64{own, own}, own), "no lender read, or one at the same charge")
		assert.Zero(t, readStart([]int64{gasCustody, gasVenusOwnRead}, own), "the front routes from there: a gap")
		assert.Zero(t, readStart(nil, own))
	}

	// what is asked of a gap lies in it and holds its ends or narrows it, to the unit
	for _, gap := range [][2]uint64{{50, 51}, {50, 52}, {50, 53}, {200, 201}, {99_609, 100_391}, {99_610, 100_391}, {99_610, 100_390}} {
		low, high := gap[0], gap[1]
		asked := gapSizes([]Point{{uint256.NewInt(low), uint256.NewInt(1)}, {uint256.NewInt(high), uint256.NewInt(2)}}, 1, nil, nil)
		holds, inside := [2]bool{}, false
		for _, x := range asked {
			holds[0], holds[1] = holds[0] || x.Uint64() <= low, holds[1] || x.Uint64() >= high
			inside = inside || x.Uint64() > low && x.Uint64() < high
		}
		assert.Equal(t, [2]bool{true, true}, holds, gap)
		assert.Equal(t, len(asked) == 4 && high-low > 1, inside, gap)
	}

	// many gaps add no more than 16 sizes in one refresh, and none in part
	var many []Point
	var gaps []int
	for k := range 12 {
		many = append(many, Point{uint256.NewInt(1000 << k), uint256.NewInt(1000 << k)})
		gaps = append(gaps, k)
	}
	assert.Len(t, gapSizes(many, 0, gaps, nil), 16)
	assert.Len(t, gapSizes(run, 2, []int{3, 3, 3}, nil), 14)
}

// On a pool whose cheap fill is off (front routes every size into pool.swap()), gas is selected strictly by
// path and steps: path 1 (own coins without lender read) -> gasOwnRoute and path 2 (own coins after Morpho Blue's read)
// -> gasMorphoOwnRead, before From, with CalcAmountIn handling both, path 3 1-step -> step1 gas, path 3 2-step -> step2
// gas — all carrying the lender's GasLimit.
func TestTwoStepCheapFillOffOwnSwapAndPath2ToTwoStep(t *testing.T) {
	const (
		plainCap int64 = 1e18 // <= 1 WETH: path 1 (own coins, no lender read)
		readCap  int64 = 2e18 // (1, 2] WETH: path 2 (own coins after lender read)
		bound    int64 = 4e18 // (2, 4] WETH: 1-step; > 4 WETH: 2-step
		step2Gas int64 = 930_000
	)
	ch := trackedChain()
	lentBy(ch, fakeLender{0, 1, 0}, fakeLender{1, 0, 0})
	ch.listings[1].route[0] = &fakeRoute{custodyTo: 0} // cheap fill off: front tags every size ROUTED
	ch.balances[[2]common.Address{testUSDC, testPoolA}] = big.NewInt(6_000e6)
	ch.swapStepsAt = func(_ common.Address, tokenIn, _ common.Address, amountIn *big.Int, _, _ uint64) (bool, *big.Int) {
		maxSteps := uint8(1)
		if tokenIn == testWETH {
			maxSteps = 2
		}
		if amountIn.Sign() == 0 {
			return true, capOnlyWord(false, true, maxSteps)
		}
		if tokenIn != testWETH {
			return true, ownCoinsWord(false, true, maxSteps, stepPathCustody)
		}
		switch {
		case amountIn.Cmp(big.NewInt(plainCap)) <= 0:
			return true, ownCoinsWord(false, true, maxSteps, stepPathOwnSwap)
		case amountIn.Cmp(big.NewInt(readCap)) <= 0:
			return true, ownCoinsWord(false, true, maxSteps, stepPathOwnSwapRead)
		case amountIn.Cmp(big.NewInt(bound)) <= 0:
			return true, oneStepWord(false, true, maxSteps, stepDesc{op: stepOpRepayFullAndFree, kind: 0, venueID: 0})
		default:
			return true, twoStepWord(false, true, maxSteps,
				stepDesc{op: stepOpRepayFullAndFree, kind: 0, venueID: 0},
				stepDesc{op: stepOpBorrowFirst, kind: 0, venueID: 1},
				big.NewInt(bound),
			)
		}
	}

	n := ch.node(t, 900)
	tr, err := NewPoolTracker(testConfig(), n.client())
	require.NoError(t, err)
	tr.stepGas.step2Gas = map[step2Key]int64{
		{op1: stepOpRepayFullAndFree, kind1: 0, op2: stepOpBorrowFirst, kind2: 0}: step2Gas,
	}

	p := settle(t, tr, listed(t, n))
	c := extraOf(t, p).Credit
	require.NotNil(t, c)
	require.NotNil(t, c.StepGas)
	assert.Equal(t, [2]int64{twoAtMorpho, twoAtMorpho}, *c.Limit)
	assert.Positive(t, c.From[0], "own-coins points (path 1 & path 2) covered by balance stay before From")
	assert.Equal(t, gasMorphoOwnRead, c.Gas[0][0], "the dearest of the own tokens' charges")

	sim, err := NewPoolSimulator(pool.FactoryParams{EntityPool: p})
	require.NoError(t, err)
	weth, usdc := hexutil.Encode(testWETH[:]), hexutil.Encode(testUSDC[:])
	var sawPath1, sawPath2, saw1Step, saw2Step bool
	for k, pt := range c.Ladders[0] {
		res, err := calc(sim, weth, usdc, pt[0].ToBig(), nil)
		require.NoError(t, err)
		si := res.SwapInfo.(SwapInfo)
		assert.Equal(t, twoAtMorpho, si.GasLimit, "every size carries one GasLimit")
		switch {
		case pt[0].Uint64() <= uint64(plainCap):
			assert.Equal(t, gasOwnRoute, res.Gas)
			assert.False(t, si.Routed)
			assert.Less(t, k, c.From[0])
			sawPath1 = true
		case pt[0].Uint64() <= uint64(readCap):
			assert.Equal(t, gasMorphoOwnRead, res.Gas)
			assert.False(t, si.Routed)
			assert.Less(t, k, c.From[0])
			sawPath2 = true
		case pt[0].Uint64() <= uint64(bound):
			assert.Equal(t, gasMorpho1StepRepayFull, res.Gas)
			assert.True(t, si.Routed)
			assert.GreaterOrEqual(t, k, c.From[0])
			saw1Step = true
		default:
			assert.Equal(t, step2Gas, res.Gas)
			assert.True(t, si.Routed)
			assert.GreaterOrEqual(t, k, c.From[0])
			saw2Step = true
		}
	}
	assert.True(t, sawPath1 && sawPath2 && saw1Step && saw2Step,
		"ladder covers path 1 (own swap), path 2 (own swap + lender read), 1-step, and 2-step")

	// CalcAmountIn targeting path 2 output succeeds and charges own coins' figure.
	inPath2, err := sim.CalcAmountIn(pool.CalcAmountInParams{
		TokenAmountOut: pool.TokenAmount{Token: usdc, Amount: big.NewInt(5_000e6)}, TokenIn: weth,
	})
	require.NoError(t, err)
	assert.Equal(t, gasMorphoOwnRead, inPath2.Gas)
	assert.False(t, inPath2.SwapInfo.(SwapInfo).Routed)
}

// A swap from the pool's own tokens behind a lender's read doesn't say which lender was read: the least of their figures
// is charged, and Venus's where one of them isn't known or can't be read.
func TestTheLeastOfSeveralLendersReadsIsCharged(t *testing.T) {
	const morpho, aave, unread = lenderMorphoBlue, lenderAaveV3, 255
	for name, c := range map[string]struct {
		kinds []uint8
		want  int64
	}{
		"Morpho Blue and Aave V3":     {[]uint8{morpho, aave}, gasMorphoOwnRead},
		"Aave V3 and Venus":           {[]uint8{aave, lenderVenus}, gasAaveOwnRead},
		"Aave V3 and Venus's 24":      {[]uint8{aave, 24}, gasAaveOwnRead},
		"Aave V3's 7 and Lista":       {[]uint8{7, lenderMoolah}, gasAaveOwnRead},
		"Lista and Venus's 31":        {[]uint8{lenderMoolah, 31}, gasListaOwnRead},
		"Morpho Blue and one unknown": {[]uint8{morpho, 40}, gasVenusOwnRead},
		"Aave V3 and Euler":           {[]uint8{aave, 32}, gasVenusOwnRead},
		"Aave V3 and one not read":    {[]uint8{aave, unread}, gasVenusOwnRead},
	} {
		for other := range uint8(2) { // both for one token, or one for each
			views := [][]byte{packOut(fakePoolABI, "venueCount", big.NewInt(int64(len(c.kinds)))), nil, nil}
			for i, kind := range c.kinds {
				if kind != unread {
					views[1+i] = fakeLender{uint8(i) * other, 1 - uint8(i)*other, kind}.info()
				}
			}
			for range 2 {
				views[1], views[2] = views[2], views[1] // in either order
				steps := &stepRead{}
				routableLenders(views, 0, 1, steps, 0)
				assert.Equal(t, c.want, steps.ownRead[0], name)
			}
		}
	}
}

// Near the end of its own tokens a pool reads its lenders before it pays from them (path 2), and is charged for it.
func TestOwnTokensBehindALenderReadCharge(t *testing.T) {
	charge := func(path, maxPoolSteps uint8) int64 {
		return defaultStepGasTable.gasForPlan(
			swapStepPlan{status: stepStatusFillable, maxPoolSteps: maxPoolSteps, poolPath: path, ownRead: gasVenusOwnRead},
			[]uint8{lenderVenus})
	}
	assert.Equal(t, gasVenusOwnRead, charge(stepPathOwnSwapRead, 1))
	assert.Equal(t, gasOwnRoute, charge(stepPathOwnSwap, 1), "no lender read")
	assert.Equal(t, gasOwnRoute, charge(stepPathOwnSwapRead, 0), "no lender to use")

	const plainCap, readCap int64 = 1e18, 2e18 // path 1 up to 1 WETH, path 2 up to 2 WETH, a first loan past it
	ch := creditChain()
	lentBy(ch, fakeLender{0, 1, lenderVenus})
	ch.listings[1].route[0] = &fakeRoute{custodyTo: 0} // the front routes every size
	ch.balances[[2]common.Address{testUSDC, testPoolA}] = big.NewInt(6_000e6)
	ch.swapStepsAt = func(_ common.Address, tokenIn, _ common.Address, amountIn *big.Int, _, _ uint64) (bool, *big.Int) {
		switch {
		case amountIn.Sign() == 0:
			return true, capOnlyWord(false, false, 1)
		case tokenIn != testWETH:
			return true, ownCoinsWord(false, false, 1, stepPathCustody)
		case amountIn.Cmp(big.NewInt(plainCap)) <= 0:
			return true, ownCoinsWord(false, false, 1, stepPathOwnSwap)
		case amountIn.Cmp(big.NewInt(readCap)) <= 0:
			return true, ownCoinsWord(false, false, 1, stepPathOwnSwapRead)
		default:
			return true, oneStepWord(false, false, 1, stepDesc{op: stepOpBorrowFirst, kind: lenderVenus, venueID: 0})
		}
	}
	p := creditSettled(t, ch)
	c := extraOf(t, p).Credit
	require.NotNil(t, c)
	require.NotNil(t, c.StepGas)
	assert.Equal(t, gasVenusOwnRead, c.Gas[0][0], "the dearest of the own tokens' charges")

	sim, err := NewPoolSimulator(pool.FactoryParams{EntityPool: p})
	require.NoError(t, err)
	weth, usdc := hexutil.Encode(testWETH[:]), hexutil.Encode(testUSDC[:])
	quoted := func(amount *big.Int) int64 {
		res, err := calc(sim, weth, usdc, amount, nil)
		require.NoError(t, err)
		return res.Gas
	}
	seen := map[int64]int{}
	for k, pt := range c.Ladders[0] {
		size, want := pt[0].ToBig(), gasVenus1StepBorrowFirst
		if size.Cmp(big.NewInt(plainCap)) <= 0 {
			want = onEthereum.ownRoute
		} else if size.Cmp(big.NewInt(readCap)) <= 0 {
			want = gasVenusOwnRead
		}
		assert.Equal(t, want, quoted(size))
		assert.Equal(t, want != gasVenus1StepBorrowFirst, k < c.From[0], "its own tokens stand before From")
		if seen[want]++; seen[gasVenusOwnRead] == 1 && want == gasVenusOwnRead {
			require.Positive(t, k)
			mid := new(big.Int).Add(c.Ladders[0][k-1][0].ToBig(), size)
			assert.Equal(t, gasVenusOwnRead, quoted(mid.Rsh(mid, 1)), "quoted between the two, at the upper's charge")
			width := new(big.Int).Sub(size, c.Ladders[0][k-1][0].ToBig())
			assert.LessOrEqual(t, width.Lsh(width, 7).Cmp(size), 0, "and the span between them has narrowed")
		}
	}
	assert.Len(t, seen, 3, "all three classes were sampled")
}

// End-to-end verification using the production figures (no test overrides) on a Venus pool, whose every size carries the
// largest GasLimit:
//   - legacy pool (swapSteps reverts): StepGas = nil, flat gasVenus;
//   - bit 255 == 1, bits 253 == 0 && 254 == 0: activates the 1-step row (op 4);
//   - bit 253 == 1 (two-way crossing), maxPoolSteps = [2, 1]: dir 0 quotes 0-step, 1-step Venus op 2 and the 2-step
//     Venus crossing;
//   - valid unmeasured Venus two-step op pairs (e.g. BORROW_FIRST -> BORROW_FIRST with bit 254 set) stay open
//     at the dearer of the two steps and gasSecondStep.
func TestVenusTwoStepCrossingDefaultTable(t *testing.T) {
	const bound int64 = 4e18

	// 1. Legacy Venus pool (swapSteps reverts) stays flat at gasVenus with StepGas == nil;
	// upgraded Venus pool with bit 255 == 1 and bits 253 & 254 off activates 1-step gas.
	oldCh := creditChain()
	lentBy(oldCh, fakeLender{0, 1, lenderVenus})
	oldPool, _, _ := creditTrack(t, oldCh, false)

	offCh := creditChain()
	lentBy(offCh, fakeLender{0, 1, lenderVenus})
	offCh.swapStepsAt = func(_ common.Address, tokenIn, _ common.Address, amountIn *big.Int, _, _ uint64) (bool, *big.Int) {
		if amountIn.Sign() == 0 {
			return true, capOnlyWord(false, false, 1)
		}
		if tokenIn != testWETH || amountIn.Cmp(big.NewInt(2e18)) <= 0 {
			return true, ownCoinsWord(false, false, 1, stepPathCustody)
		}
		return true, oneStepWord(false, false, 1, stepDesc{op: stepOpBorrowFirst, kind: lenderVenus, venueID: 0})
	}
	offPool, _, _ := creditTrack(t, offCh, false)
	oldExtra, offExtra := extraOf(t, oldPool), extraOf(t, offPool)
	require.NotNil(t, oldExtra.Credit)
	assert.Nil(t, oldExtra.Credit.StepGas)
	assert.Equal(t, gasVenus, oldExtra.Credit.Gas[0][1])
	assert.Equal(t, [2]int64{gasLimitMax, gasLimitMax}, *oldExtra.Credit.Limit)
	require.NotNil(t, offExtra.Credit.StepGas)
	assert.Equal(t, [2]int64{4_200_000, 4_200_000}, *offExtra.Credit.Limit, "one step at most")
	assert.Equal(t, gasVenus1StepBorrowFirst, offExtra.Credit.StepGas[0][offExtra.Credit.From[0]])

	// 2. Venus two-way crossing enabled (default production table, zero overrides).
	crossCh := creditChain()
	lentBy(crossCh, fakeLender{0, 1, lenderVenus}, fakeLender{1, 0, lenderVenus})
	crossCh.swapStepsAt = func(_ common.Address, tokenIn, _ common.Address, amountIn *big.Int, _, _ uint64) (bool, *big.Int) {
		maxSteps := uint8(1)
		if tokenIn == testWETH {
			maxSteps = 2
		}
		if amountIn.Sign() == 0 {
			return true, capOnlyWord(false, true, maxSteps)
		}
		if tokenIn != testWETH || amountIn.Cmp(big.NewInt(2e18)) <= 0 {
			return true, ownCoinsWord(false, true, maxSteps, stepPathCustody)
		}
		if amountIn.Cmp(big.NewInt(bound)) <= 0 {
			return true, oneStepWord(false, true, maxSteps, stepDesc{op: stepOpRepayFullAndFree, kind: lenderVenus, venueID: 0})
		}
		return true, twoStepWord(false, true, maxSteps,
			stepDesc{op: stepOpRepayFullAndFree, kind: lenderVenus, venueID: 0},
			stepDesc{op: stepOpBorrowFirst, kind: lenderVenus, venueID: 1},
			big.NewInt(bound),
		)
	}
	got := creditSettled(t, crossCh)
	c := extraOf(t, got).Credit
	require.NotNil(t, c)
	require.NotNil(t, c.StepGas)
	require.NotNil(t, c.Limit)
	assert.Equal(t, [2]int64{gasLimitMax, gasLimitMax}, *c.Limit)

	sim, err := NewPoolSimulator(pool.FactoryParams{EntityPool: got})
	require.NoError(t, err)
	weth, usdc := hexutil.Encode(testWETH[:]), hexutil.Encode(testUSDC[:])
	bid := c.Ladders[0]
	var sawCustody, saw1Step, saw2Step bool
	for _, pt := range bid {
		res, err := calc(sim, weth, usdc, pt[0].ToBig(), nil)
		require.NoError(t, err)
		si := res.SwapInfo.(SwapInfo)
		assert.Equal(t, gasLimitMax, si.GasLimit)
		switch {
		case pt[0].Uint64() <= 2e18:
			assert.Equal(t, onEthereum.custody, res.Gas)
			assert.False(t, si.Routed)
			sawCustody = true
		case pt[0].Uint64() <= uint64(bound):
			assert.Equal(t, gasVenus1StepRepayFull, res.Gas)
			assert.True(t, si.Routed)
			saw1Step = true
		default:
			assert.Equal(t, gasVenus2StepCross, res.Gas)
			assert.True(t, si.Routed)
			saw2Step = true
		}
	}
	assert.True(t, sawCustody && saw1Step && saw2Step, "default table quotes custody, 1-step Venus, and 2-step Venus crossing")

	// Direction 1 (maxPoolSteps == 1) carries it too.
	resAsk, err := calc(sim, usdc, weth, c.Ladders[1][0][0].ToBig(), nil)
	require.NoError(t, err)
	assert.Equal(t, SwapInfo{Routed: false, GasLimit: gasLimitMax}, resAsk.SwapInfo)

	// 3. Valid unmeasured Venus 2-step op pair (BORROW_FIRST -> BORROW_FIRST with bit 254 set) stays OPEN
	// never closing the pool.
	unmeasuredCh := creditChain()
	lentBy(unmeasuredCh, fakeLender{0, 1, lenderVenus}, fakeLender{1, 0, lenderVenus})
	unmeasuredCh.swapStepsAt = func(_ common.Address, tokenIn, _ common.Address, amountIn *big.Int, _, _ uint64) (bool, *big.Int) {
		if amountIn.Sign() == 0 {
			return true, capOnlyWord(true, false, 2)
		}
		if tokenIn != testWETH || amountIn.Cmp(big.NewInt(2e18)) <= 0 {
			return true, ownCoinsWord(true, false, 2, stepPathCustody)
		}
		if amountIn.Cmp(big.NewInt(bound)) <= 0 {
			return true, oneStepWord(true, false, 2, stepDesc{op: stepOpBorrowFirst, kind: lenderVenus, venueID: 0})
		}
		return true, twoStepWord(true, false, 2,
			stepDesc{op: stepOpBorrowFirst, kind: lenderVenus, venueID: 0},
			stepDesc{op: stepOpBorrowFirst, kind: lenderVenus, venueID: 1},
			big.NewInt(bound),
		)
	}
	gotUnm, _, _ := creditTrack(t, unmeasuredCh, false)
	cUnm := extraOf(t, gotUnm).Credit
	require.NotNil(t, cUnm)
	require.NotNil(t, cUnm.StepGas)
	bidUnm := cUnm.Ladders[0]
	require.Greater(t, bidUnm[len(bidUnm)-1][0].Uint64(), uint64(bound),
		"unmeasured valid Venus borrow+borrow stays open")
	assert.Equal(t, gasVenus1StepBorrowFirst+gasSecondStep, cUnm.StepGas[0][len(bidUnm)-1])
	assert.Equal(t, [2]int64{gasLimitMax, gasLimitMax}, *cUnm.Limit)
}

// When step1BoundIn shifts between the pinned block and a later window block (e.g. +1 wei from interest
// accrual or +10 bps from price drift), any grid point near the shifting boundary that flips 1-step <-> 2-step
// is skipped WITHOUT amputating 2-step liquidity above it: the 1-step rungs below it AND the 2-step rungs
// above it both survive cleanly with an unquoted step gap (ErrCreditStep) between them.
// Genuine refusals or invalid ops above a routed rung still terminate the ladder.
func TestWindowStepBoundShiftPreservesBothSides(t *testing.T) {
	// Discover an actual routed grid point in (1.5 WETH, 4.5 WETH) so we can place step1BoundIn right next
	// to it and guarantee a real grid point flips 1-step <-> 2-step on even a +1 wei shift across the window.
	var gridPt int64
	{
		ch0 := creditChain()
		lentBy(ch0, fakeLender{0, 1, lenderVenus})
		ch0.listings[1].route[0].custodyTo = 1e18
		p0, _, _ := creditTrack(t, ch0, false)
		for _, pt := range extraOf(t, p0).Credit.Ladders[0] {
			x := int64(pt[0].Uint64())
			if x > 15e17 && x < 45e17 {
				gridPt = x
				break
			}
		}
		require.Positive(t, gridPt, "expected a routed grid point between 1.5 and 4.5 WETH")
	}

	for _, tc := range []struct {
		name       string
		baseBound  int64
		laterBound int64
	}{
		// At T: gridPt > baseBound -> 2-step; at T+1 (+1 wei interest accrual): gridPt <= laterBound -> 1-step!
		{"+1 wei interest accrual shift across live grid point", gridPt - 1, gridPt},
		// At T: gridPt == baseBound -> RepayFullAndFree (op 2); at T+1 (+1 wei): RepayPartial (op 1).
		{"+1 wei op-code shift at exact bound", gridPt, gridPt + 1},
		// At T: gridPt is 2-step; at T+1 (+10 bps): gridPt flips to 1-step!
		{"+10 bps shift across live grid point", gridPt - gridPt/2000, gridPt + gridPt/2000},
		// At T: gridPt is 1-step; at T+1 (-10 bps): gridPt flips to 2-step!
		{"-10 bps shift across live grid point", gridPt + gridPt/2000, gridPt - gridPt/2000},
	} {
		t.Run("Venus crossing "+tc.name, func(t *testing.T) {
			ch := creditChain()
			lentBy(ch, fakeLender{0, 1, lenderVenus}, fakeLender{1, 0, lenderVenus}, fakeLender{0, 1, lenderVenus})
			giveLoans(ch)
			ch.listings[1].view.Scopes = 2 | 8 // carried update -> sampleWindow reads block 1236 beside pinned 1235
			ch.listings[1].route[0].custodyTo = 1e18
			ch.swapStepsAt = func(_ common.Address, tokenIn, _ common.Address, amountIn *big.Int, _, number uint64) (bool, *big.Int) {
				b := tc.baseBound
				if number >= 1236 {
					b = tc.laterBound
				}
				maxSteps := uint8(1)
				if tokenIn == testWETH {
					maxSteps = 2
				}
				if amountIn.Sign() == 0 {
					return true, capOnlyWord(true, true, maxSteps)
				}
				if tokenIn != testWETH || amountIn.Cmp(big.NewInt(1e18)) <= 0 {
					return true, ownCoinsWord(true, true, maxSteps, stepPathCustody)
				}
				switch amountIn.Cmp(big.NewInt(b)) {
				case -1:
					return true, oneStepWord(true, true, maxSteps, stepDesc{op: stepOpRepayPartial, kind: lenderVenus, venueID: 0})
				case 0:
					return true, oneStepWord(true, true, maxSteps, stepDesc{op: stepOpRepayFullAndFree, kind: lenderVenus, venueID: 0})
				default:
					return true, twoStepWord(true, true, maxSteps,
						stepDesc{op: stepOpRepayFullAndFree, kind: lenderVenus, venueID: 0},
						stepDesc{op: stepOpBorrowFirst, kind: lenderVenus, venueID: 1},
						big.NewInt(b),
					)
				}
			}

			n := builderNode(t, ch, 1234)
			st := newStateServer(t)
			st.set(slotAfter(n.time), 1235, map[common.Address]*big.Int{testCellA: deskSlot0(1235, true)})
			cfg := ethConfig(st.URL)

			got := ethListed(t, n, cfg)
			for range settled {
				got = ethTrack(t, n, cfg, got)
			}
			c := extraOf(t, got).Credit
			require.NotNil(t, c)
			require.NotNil(t, c.StepGas)
			limit := gasLimitMax + readGasLimit(lenderVenus) + gasLimitSecond // the pair's other lender, read beside the step's own
			assert.Equal(t, [2]int64{limit, limit}, *c.Limit)

			bid, sg := c.Ladders[0], c.StepGas[0]
			var idxBelow, idxAbove = -1, -1
			loB, hiB := uint64(min(tc.baseBound, tc.laterBound)), uint64(max(tc.baseBound, tc.laterBound))
			for k, pt := range bid {
				x := pt[0].Uint64()
				if x <= loB {
					idxBelow = k
				}
				if x > hiB && idxAbove < 0 {
					idxAbove = k
				}
				// No unstable size strictly between min(baseBound, laterBound) and max(baseBound, laterBound) may survive.
				assert.False(t, x > loB && x <= hiB, "flipping boundary size %d must not survive", x)
				if x < loB && x > 1e18 {
					assert.Equal(t, gasVenus1StepRepayPartial, sg[k], "1-step rung %d keeps Venus op 1 gas", x)
				}
				if x > hiB {
					assert.Equal(t, gasVenus2StepCross, sg[k], "2-step rung %d keeps Venus 2-step gas", x)
				}
			}
			require.NotEqual(t, -1, idxBelow, "the one-step sizes survive")
			require.NotEqual(t, -1, idxAbove, "the two-step sizes survive")
			assert.Equal(t, gasVenus1StepRepayPartial, sg[idxBelow])
			assert.Equal(t, gasVenus2StepCross, sg[idxAbove])

			// Simulator quotes both sides cleanly and returns ErrCreditStep across the step gap!
			sim, err := NewPoolSimulator(pool.FactoryParams{EntityPool: got})
			require.NoError(t, err)
			weth, usdc := hexutil.Encode(testWETH[:]), hexutil.Encode(testUSDC[:])

			res1, err := calc(sim, weth, usdc, bid[idxBelow][0].ToBig(), nil)
			require.NoError(t, err)
			assert.Equal(t, gasVenus1StepRepayPartial, res1.Gas)
			assert.Equal(t, SwapInfo{Routed: true, GasLimit: limit}, res1.SwapInfo)

			res2, err := calc(sim, weth, usdc, bid[idxAbove][0].ToBig(), nil)
			require.NoError(t, err)
			assert.Equal(t, gasVenus2StepCross, res2.Gas)
			assert.Equal(t, SwapInfo{Routed: true, GasLimit: limit}, res2.SwapInfo)

			// An input strictly between the last 1-step rung and first 2-step rung returns ErrCreditStep!
			var midGap *big.Int
			for k := 1; k < len(bid); k++ {
				if sg[k] != sg[k-1] && sg[k] == gasVenus2StepCross {
					midGap = new(big.Int).Add(bid[k-1][0].ToBig(), bid[k][0].ToBig())
					midGap.Rsh(midGap, 1)
					break
				}
			}
			require.NotNil(t, midGap, "expected 1-step -> 2-step transition")
			_, err = calc(sim, weth, usdc, midGap, nil)
			assert.ErrorIs(t, err, ErrCreditStep, "step edge between surviving 1-step and 2-step rungs is unquoted")
		})
	}

	t.Run("same-gas unmeasured kind shift marks StepGaps and returns ErrCreditStep", func(t *testing.T) {
		ch := creditChain()
		lentBy(ch, fakeLender{0, 1, 5}, fakeLender{1, 0, 5})
		ch.listings[1].view.Scopes = 2 | 8
		ch.listings[1].route[0].custodyTo = 1e18
		ch.swapStepsAt = func(_ common.Address, tokenIn, _ common.Address, amountIn *big.Int, _, number uint64) (bool, *big.Int) {
			b := int64(4e18)
			if number >= 1236 {
				b = 3e18
			}
			if amountIn.Sign() == 0 {
				return true, capOnlyWord(false, true, 2)
			}
			if tokenIn != testWETH || amountIn.Cmp(big.NewInt(1e18)) <= 0 {
				return true, ownCoinsWord(false, true, 2, stepPathCustody)
			}
			if amountIn.Cmp(big.NewInt(b)) <= 0 {
				return true, oneStepWord(false, true, 2, stepDesc{op: stepOpRepayFullAndFree, kind: 5, venueID: 0})
			}
			return true, twoStepWord(false, true, 2,
				stepDesc{op: stepOpRepayFullAndFree, kind: 5, venueID: 0},
				stepDesc{op: stepOpBorrowFirst, kind: 5, venueID: 1},
				big.NewInt(b),
			)
		}
		n := builderNode(t, ch, 1234)
		st := newStateServer(t)
		st.set(slotAfter(n.time), 1235, map[common.Address]*big.Int{testCellA: deskSlot0(1235, true)})
		cfg := ethConfig(st.URL)
		tr := ethTracker(t, n, cfg, time.Now())
		// Use a custom table where 1-step and 2-step share one charge to verify StepGaps.
		tr.stepGas.step1Gas = maps.Clone(tr.stepGas.step1Gas)
		tr.stepGas.step1Gas[step1Key{op: stepOpRepayFullAndFree, kind: lenderVenus}] = gasVenus2StepCross

		got, err := tr.GetNewPoolState(context.Background(), ethListed(t, n, cfg), pool.GetNewPoolStateParams{})
		require.NoError(t, err)
		c := extraOf(t, got).Credit
		require.NotNil(t, c)
		require.NotNil(t, c.StepGas)
		require.NotNil(t, c.StepGaps, "same-gas tier/flip boundary records explicit StepGaps")
		require.NotEmpty(t, c.StepGaps[0])

		sim, err := NewPoolSimulator(pool.FactoryParams{EntityPool: got})
		require.NoError(t, err)
		weth, usdc := hexutil.Encode(testWETH[:]), hexutil.Encode(testUSDC[:])
		// Input strictly inside the skipped (3e18, 4e18] gap returns ErrCreditStep even though both sides share one charge!
		_, err = calc(sim, weth, usdc, big.NewInt(35e17), nil)
		assert.ErrorIs(t, err, ErrCreditStep)
	})

	t.Run("an invalid op still terminates the routed ladder", func(t *testing.T) {
		ch := creditChain()
		lentBy(ch, fakeLender{0, 1, lenderVenus}, fakeLender{1, 0, lenderVenus})
		ch.listings[1].view.Scopes = 2 | 8
		ch.listings[1].route[0].custodyTo = 1e18
		ch.swapStepsAt = func(_ common.Address, tokenIn, _ common.Address, amountIn *big.Int, _, _ uint64) (bool, *big.Int) {
			if amountIn.Sign() == 0 {
				return true, capOnlyWord(false, true, 2)
			}
			if tokenIn != testWETH || amountIn.Cmp(big.NewInt(1e18)) <= 0 {
				return true, ownCoinsWord(false, true, 2, stepPathCustody)
			}
			// Sizes in (3 WETH, 4 WETH] return invalid op 6 (hard failure, not a benign flip).
			if amountIn.Cmp(big.NewInt(3e18)) > 0 && amountIn.Cmp(big.NewInt(4e18)) <= 0 {
				return true, oneStepWord(false, true, 2, stepDesc{op: 6, kind: lenderVenus, venueID: 0})
			}
			if amountIn.Cmp(big.NewInt(4e18)) <= 0 {
				return true, oneStepWord(false, true, 2, stepDesc{op: stepOpRepayFullAndFree, kind: lenderVenus, venueID: 0})
			}
			return true, twoStepWord(false, true, 2,
				stepDesc{op: stepOpRepayFullAndFree, kind: lenderVenus, venueID: 0},
				stepDesc{op: stepOpBorrowFirst, kind: lenderVenus, venueID: 1},
				big.NewInt(4e18),
			)
		}
		n := builderNode(t, ch, 1234)
		st := newStateServer(t)
		st.set(slotAfter(n.time), 1235, map[common.Address]*big.Int{testCellA: deskSlot0(1235, true)})
		cfg := ethConfig(st.URL)

		got := ethListed(t, n, cfg)
		for range settled {
			got = ethTrack(t, n, cfg, got)
		}
		bid := extraOf(t, got).Credit.Ladders[0]
		require.NotEmpty(t, bid)
		assert.LessOrEqual(t, bid[len(bid)-1][0].Uint64(), uint64(3e18), "hard invalid-op failure still breaks the routed ladder")
	})
}

// CalcAmountIn partial fills must try routed regimes in descending yTop order and return the first
// non-nil partial fill above custody's ceiling, so a 1-point-wide (or sub-margin) 2-step top regime
// does not prevent falling back to a valid 1-step routed regime below it.
func TestCalcAmountInPartialFillFallsBackFromNarrowTwoStepRegime(t *testing.T) {
	buildSim := func(t *testing.T, bid []Point, from int, sg []int64, reserveOut string) *PoolSimulator {
		t.Helper()
		p := creditPool(t, from, func(e *Extra) {
			e.Credit.Ladders[0] = bid
			e.Credit.From[0] = from
			e.Credit.Gas[0] = [2]int64{gasCustody, gasVenus}
			lim := [2]int64{gasLimitMax, gasLimitMax}
			e.Credit.Limit = &lim
			sgs := [2][]int64{sg, nil}
			e.Credit.StepGas = &sgs
			e.Credit.StepGaps = &[2][]int{{slices.Index(sg, gasVenus2StepCross)}, nil}
		})
		p.Reserves[1] = reserveOut
		sim, err := NewPoolSimulator(pool.FactoryParams{EntityPool: p})
		require.NoError(t, err)
		return sim
	}

	t.Run("1-point-wide 2-step top regime falls back to 1-step routed regime", func(t *testing.T) {
		bid := []Point{
			{uint256.NewInt(500_000_000), uint256.NewInt(1_000_000_000)},   // custody
			{uint256.NewInt(1_500_000_000), uint256.NewInt(3_000_000_000)}, // custody top (y = 3e9)
			{uint256.NewInt(2_000_000_000), uint256.NewInt(4_000_000_000)}, // 1-step start
			{uint256.NewInt(4_000_000_000), uint256.NewInt(8_000_000_000)}, // 1-step top (y = 8e9)
			{uint256.NewInt(4_020_000_000), uint256.NewInt(8_040_000_000)}, // 2-step: ONLY 1 point wide!
		}
		sg := []int64{gasCustody, gasCustody, gasVenus, gasVenus, gasVenus2StepCross}
		sim := buildSim(t, bid, 2, sg, "10000000000")

		got, err := sim.CalcAmountIn(pool.CalcAmountInParams{
			TokenAmountOut: pool.TokenAmount{Token: simUSDC, Amount: big.NewInt(10_000_000_000)},
			TokenIn:        simWETH,
		})
		require.NoError(t, err)
		require.NotNil(t, got.RemainingTokenAmountOut)
		assert.Equal(t, gasVenus, got.Gas, "must fall back to 1-step routed regime, not custody")
		assert.Equal(t, SwapInfo{Routed: true, GasLimit: gasLimitMax}, got.SwapInfo)
		// Input lies strictly inside the 1-step regime [2e9, 4e9) (margin-trimmed below 4e9).
		assert.GreaterOrEqual(t, got.TokenAmountIn.Amount.Cmp(big.NewInt(2_000_000_000)), 0)
		assert.Less(t, got.TokenAmountIn.Amount.Cmp(big.NewInt(4_000_000_000)), 0)
		// Delivered output is near 8e9 (far above custody's 3e9 ceiling).
		delivered := new(big.Int).Sub(big.NewInt(10_000_000_000), got.RemainingTokenAmountOut.Amount)
		assert.Greater(t, delivered.Cmp(big.NewInt(7_000_000_000)), 0)
	})

	t.Run("sub-margin 2-point 2-step top regime falls back to 1-step routed regime", func(t *testing.T) {
		bid := []Point{
			{uint256.NewInt(500_000_000), uint256.NewInt(1_000_000_000)},
			{uint256.NewInt(1_500_000_000), uint256.NewInt(3_000_000_000)},
			{uint256.NewInt(2_000_000_000), uint256.NewInt(4_000_000_000)},
			{uint256.NewInt(4_000_000_000), uint256.NewInt(8_000_000_000)},
			// 2-step width is 100_000 < 4_020_100_000 / 10_000 (~402_010), so partial returns nil!
			{uint256.NewInt(4_020_000_000), uint256.NewInt(8_040_000_000)},
			{uint256.NewInt(4_020_100_000), uint256.NewInt(8_040_200_000)},
		}
		sg := []int64{gasCustody, gasCustody, gasVenus, gasVenus, gasVenus2StepCross, gasVenus2StepCross}
		sim := buildSim(t, bid, 2, sg, "10000000000")

		got, err := sim.CalcAmountIn(pool.CalcAmountInParams{
			TokenAmountOut: pool.TokenAmount{Token: simUSDC, Amount: big.NewInt(10_000_000_000)},
			TokenIn:        simWETH,
		})
		require.NoError(t, err)
		assert.Equal(t, gasVenus, got.Gas)
		assert.Equal(t, SwapInfo{Routed: true, GasLimit: gasLimitMax}, got.SwapInfo)
	})

	t.Run("when all routed regimes are 1-point-wide falls back to custody partial fill", func(t *testing.T) {
		bid := []Point{
			{uint256.NewInt(500_000_000), uint256.NewInt(1_000_000_000)},
			{uint256.NewInt(1_500_000_000), uint256.NewInt(3_000_000_000)},
			{uint256.NewInt(2_000_000_000), uint256.NewInt(4_000_000_000)}, // 1-step: 1 point wide
			{uint256.NewInt(4_020_000_000), uint256.NewInt(8_040_000_000)}, // 2-step: 1 point wide
		}
		sg := []int64{gasCustody, gasCustody, gasVenus, gasVenus2StepCross}
		sim := buildSim(t, bid, 2, sg, "10000000000")

		got, err := sim.CalcAmountIn(pool.CalcAmountInParams{
			TokenAmountOut: pool.TokenAmount{Token: simUSDC, Amount: big.NewInt(10_000_000_000)},
			TokenIn:        simWETH,
		})
		require.NoError(t, err)
		assert.Equal(t, gasCustody, got.Gas)
		assert.Equal(t, SwapInfo{Routed: false, GasLimit: gasLimitMax}, got.SwapInfo)
	})
}

func TestMorphoTwoStepMeasuredRowsDefaultTable(t *testing.T) {
	kinds := []uint8{lenderMorphoBlue}
	one := map[uint8]int64{1: 495_096, 2: 498_372, 3: 443_173, 4: 563_693, 5: 574_501}
	rows := map[[2]uint8]int64{
		{2, 1}: 673_559, {2, 2}: 681_092, {2, 3}: 636_970, {3, 3}: 615_511,
		{4, 4}: 923_167, {5, 5}: 921_332, {4, 5}: 944_915, {5, 4}: 899_903,
		{2, 4}: 790_698, {3, 4}: 807_716, {3, 5}: 817_680, {2, 5}: 746_968,
	}
	for first := uint8(1); first <= stepOpMax; first++ {
		for second := uint8(1); second <= stepOpMax; second++ {
			t.Run(fmt.Sprintf("ops_%d_%d", first, second), func(t *testing.T) {
				want, measured := rows[[2]uint8{first, second}]
				s1 := stepDesc{first, lenderMorphoBlue, 0}
				s2 := stepDesc{second, lenderMorphoBlue, 1}
				cross := first <= 3 && second >= 4
				p, ok := decodeSwapStepsWord(twoStepWord(!cross, cross, 2, s1, s2, big.NewInt(1)))
				if first >= 4 && second <= 3 {
					require.False(t, ok)
					return
				}
				require.True(t, ok)
				_, otherFlag := decodeSwapStepsWord(twoStepWord(cross, !cross, 2, s1, s2, big.NewInt(1)))
				require.False(t, otherFlag)
				if !measured {
					want = max(one[first], one[second]) + 115_000
				}
				assert.Equal(t, want, onEthereum.gasForPlan(p, kinds))
			})
		}
	}

	t.Run("end-to-end Morpho crossing both ways", func(t *testing.T) {
		const (
			bidCustody int64 = 2e18
			bidBound   int64 = 4e18
			askCustody int64 = 3_000e6
			askBound   int64 = 7_000e6
		)
		ch := creditChain()
		lentBy(ch, fakeLender{0, 1, lenderMorphoBlue}, fakeLender{1, 0, lenderMorphoBlue})
		ch.listings[1].route[1] = &fakeRoute{custodyTo: askCustody}
		ch.balances[[2]common.Address{testWETH, testPoolA}] = big.NewInt(1e18)
		ch.swapStepsAt = func(_ common.Address, tokenIn, _ common.Address, amountIn *big.Int, _, _ uint64) (bool, *big.Int) {
			if amountIn.Sign() == 0 {
				return true, capOnlyWord(false, true, 2)
			}
			cust, bnd := bidCustody, bidBound
			if tokenIn == testUSDC {
				cust, bnd = askCustody, askBound
			}
			if amountIn.Cmp(big.NewInt(cust)) <= 0 {
				return true, ownCoinsWord(false, true, 2, stepPathCustody)
			}
			if amountIn.Cmp(big.NewInt(bnd)) <= 0 {
				return true, oneStepWord(false, true, 2, stepDesc{op: stepOpRepayFullAndFree, kind: lenderMorphoBlue, venueID: 0})
			}
			return true, twoStepWord(false, true, 2,
				stepDesc{op: stepOpRepayFullAndFree, kind: lenderMorphoBlue, venueID: 0},
				stepDesc{op: stepOpBorrowFirst, kind: lenderMorphoBlue, venueID: 1},
				big.NewInt(bnd),
			)
		}

		p := creditSettled(t, ch)
		c := extraOf(t, p).Credit
		require.NotNil(t, c)
		require.NotNil(t, c.StepGas)
		require.NotNil(t, c.Limit)
		assert.Equal(t, [2]int64{twoAtMorpho, twoAtMorpho}, *c.Limit)

		sim, err := NewPoolSimulator(pool.FactoryParams{EntityPool: p})
		require.NoError(t, err)
		weth, usdc := hexutil.Encode(testWETH[:]), hexutil.Encode(testUSDC[:])

		// Check both directions (dir 0: WETH->USDC, dir 1: USDC->WETH) have custody, 1-step op 2, and 2-step.
		for dir, cfg := range []struct {
			in, out   string
			cust, bnd uint64
		}{
			{weth, usdc, uint64(bidCustody), uint64(bidBound)},
			{usdc, weth, uint64(askCustody), uint64(askBound)},
		} {
			var sawCust, saw1, saw2 bool
			for _, pt := range c.Ladders[dir] {
				res, err := calc(sim, cfg.in, cfg.out, pt[0].ToBig(), nil)
				require.NoError(t, err)
				si := res.SwapInfo.(SwapInfo)
				assert.Equal(t, twoAtMorpho, si.GasLimit, "dir %d GasLimit", dir)
				switch {
				case pt[0].Uint64() <= cfg.cust:
					assert.Equal(t, onEthereum.custody, res.Gas)
					assert.False(t, si.Routed)
					sawCust = true
				case pt[0].Uint64() <= cfg.bnd:
					assert.Equal(t, one[2], res.Gas)
					assert.True(t, si.Routed)
					saw1 = true
				default:
					assert.Equal(t, rows[[2]uint8{2, 4}], res.Gas)
					assert.True(t, si.Routed)
					saw2 = true
				}
			}
			assert.True(t, sawCust && saw1 && saw2, "dir %d spans custody, 1-step Morpho, and 2-step Morpho crossing", dir)
			_, err = calc(sim, cfg.in, cfg.out, new(big.Int).SetUint64(cfg.bnd), nil)
			assert.ErrorIs(t, err, ErrCreditStep, "dir %d step edge is unquoted", dir)
		}
	})

	t.Run("two Morpho lenders in execution order", func(t *testing.T) {
		const (
			live, lends       = 1 << 0, 1 << 2
			bound       int64 = 4e18
		)
		lender := func(pairID, coll, debt, kind, flags uint8) []byte {
			return packOut(fakePoolABI, "venueInfo", common.HexToAddress("0xacc0"), pairID, coll, debt, kind, flags,
				uint32(7), uint8(0), big.NewInt(1e18), uint64(9e17))
		}
		morpho0 := lender(0, 0, 1, lenderMorphoBlue, live|lends)
		morpho1 := lender(0, 0, 1, lenderMorphoBlue, live|lends)

		for _, tc := range []struct {
			name     string
			op1, op2 uint8
			wantGas  int64
		}{
			{"borrow first + borrow first", stepOpBorrowFirst, stepOpBorrowFirst, 923_167},
			{"borrow owing + borrow owing", stepOpBorrowOwing, stepOpBorrowOwing, 921_332},
			{"repay whole + repay whole", stepOpRepayFullAndFree, stepOpRepayFullAndFree, 681_092},
			{"repay whole + repay partial", stepOpRepayFullAndFree, stepOpRepayPartial, 673_559},
			{"first + further", stepOpBorrowFirst, stepOpBorrowOwing, 944_915},
			{"further + first", stepOpBorrowOwing, stepOpBorrowFirst, 899_903},
			{"release + repay whole", stepOpFreeZeroDebtPledge, stepOpRepayFullAndFree, 498_372 + 115_000},
			{"partial + repay whole", stepOpRepayPartial, stepOpRepayFullAndFree, 498_372 + 115_000},
		} {
			t.Run(tc.name, func(t *testing.T) {
				ch := creditChain()
				ch.lenders[testPoolA] = []fakeLender{{0, 1, lenderMorphoBlue}, {0, 1, lenderMorphoBlue}}
				ch.poolAnswer(testPoolA, "venueInfo0", morpho0)
				ch.poolAnswer(testPoolA, "venueInfo1", morpho1)
				ch.swapStepsAt = func(_ common.Address, tokenIn, _ common.Address, amountIn *big.Int, _, _ uint64) (bool, *big.Int) {
					maxSteps := uint8(1)
					if tokenIn == testWETH {
						maxSteps = 2
					}
					if amountIn.Sign() == 0 {
						return true, capOnlyWord(true, false, maxSteps)
					}
					if tokenIn != testWETH || amountIn.Cmp(big.NewInt(2e18)) <= 0 {
						return true, ownCoinsWord(true, false, maxSteps, stepPathCustody)
					}
					if amountIn.Cmp(big.NewInt(bound)) <= 0 {
						return true, oneStepWord(true, false, maxSteps, stepDesc{op: tc.op1, kind: lenderMorphoBlue, venueID: 0})
					}
					return true, twoStepWord(true, false, maxSteps,
						stepDesc{op: tc.op1, kind: lenderMorphoBlue, venueID: 0},
						stepDesc{op: tc.op2, kind: lenderMorphoBlue, venueID: 1},
						big.NewInt(bound),
					)
				}

				p, _, _ := creditTrack(t, ch, false)
				c := extraOf(t, p).Credit
				require.NotNil(t, c)
				require.NotNil(t, c.StepGas)
				limit := twoAtMorpho + readGasLimit(lenderMorphoBlue) + gasLimitSecond // two lenders on the pair
				assert.Equal(t, [2]int64{limit, limit}, *c.Limit)

				bid := c.Ladders[0]
				require.Greater(t, bid[len(bid)-1][0].Uint64(), uint64(bound), "2-step rungs survive")
				sim, err := NewPoolSimulator(pool.FactoryParams{EntityPool: p})
				require.NoError(t, err)
				weth, usdc := hexutil.Encode(testWETH[:]), hexutil.Encode(testUSDC[:])
				res, err := calc(sim, weth, usdc, bid[len(bid)-1][0].ToBig(), nil)
				require.NoError(t, err)
				assert.Equal(t, tc.wantGas, res.Gas)
				assert.Equal(t, SwapInfo{Routed: true, GasLimit: limit}, res.SwapInfo)
			})
		}
	})
}

func TestStepRunResumesAcrossSameTierDrop(t *testing.T) {
	const a, b = gasMorpho1StepRepayFull, gasMorpho1StepBorrowFirst
	for _, tc := range []struct {
		name               string
		flipped            bool
		lowGas, resumedGas int64
		wantLen            int
	}{
		{"gas changes", false, b, b, 4},
		{"gas changes then returns", false, b, a, 4},
		{"skipped window sample", true, a, a, 4},
		{"same class stops", false, a, a, 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			sizes := []*big.Int{big.NewInt(100), big.NewInt(200), big.NewInt(300), big.NewInt(400), big.NewInt(500), big.NewInt(600)}
			outs := []*big.Int{big.NewInt(1000), big.NewInt(2000), big.NewInt(1800), big.NewInt(1950), big.NewInt(2500), big.NewInt(2600)}
			ok := []bool{true, true, !tc.flipped, true, true, true}
			routed := []bool{false, true, true, true, true, true}
			flipped := []bool{false, false, tc.flipped, false, false, false}
			tiers := []uint8{0, 3, 3, 3, 3, 3}
			gas := []int64{gasCustody, a, tc.lowGas, tc.lowGas, tc.resumedGas, tc.resumedGas}
			run, from, sg, _, gaps := collectStepRun(sizes, outs, ok, routed, flipped, tiers, lentAs(gas), gas, false)
			require.Len(t, run, tc.wantLen)
			require.Equal(t, 1, from)
			if tc.wantLen == 2 {
				return
			}
			require.Equal(t, uint64(500), run[2][0].Uint64())
			assert.Equal(t, tc.resumedGas, sg[2])
			c, err := newStepCurve(run, from, sg, gaps)
			require.NoError(t, err)
			var out uint256.Int
			assert.ErrorIs(t, c.quote(uint256.NewInt(350), &out), ErrCreditStep)
			require.NoError(t, c.quote(uint256.NewInt(600), &out))
			assert.Equal(t, uint64(2600), out.Uint64())
		})
	}
}

func TestFencedLenderSteps(t *testing.T) {
	const open = lenderOpen | lenderLends
	venue := func(kind, flags uint8) []byte {
		return packOut(fakePoolABI, "venueInfo", common.HexToAddress("0xacc0"), uint8(0), uint8(0), uint8(1), kind, flags,
			uint32(7), uint8(0), big.NewInt(1e18), uint64(9e17))
	}
	morpho := venue(lenderMorphoBlue, open)
	venus := venue(lenderVenus, open|lenderFenced)
	// Same pair ID, with the lending flag set on both venues.
	views := [][]byte{packOut(fakePoolABI, "venueCount", big.NewInt(2)), morpho, venus}
	assert.Equal(t, gasRoute, routable(views, 0, 1))
	assert.Zero(t, routable([][]byte{packOut(fakePoolABI, "venueCount", big.NewInt(1)), venus}, 0, 1))
	headers := packOut(fakePoolABI, "swapSteps", capOnlyWord(true, true, 2))
	for _, flags := range []uint8{open | lenderFenced, open | 1<<6, lenderLends} {
		for _, kind := range []uint8{lenderMorphoBlue, lenderVenus} {
			sr := &stepRead{caps: readStepCaps([2][]byte{headers, headers})}
			list := [][]byte{views[0], morpho, venue(kind, flags)}
			route, kinds := routableLenders(list, 0, 1, sr, 0)
			require.Equal(t, gasRoute, route)
			require.Equal(t, []uint8{lenderMorphoBlue}, kinds)
			assert.Equal(t, twoAtMorpho, gasLimitOf(kinds, true))
			for op := stepOpRepayPartial; op <= stepOpBorrowOwing; op++ {
				desc := stepDesc{op: op, kind: kind, venueID: 1}
				word := oneStepWord(true, true, 2, desc)
				_, ok := sr.readStepPlans(&defaultStepGasTable, [][]byte{packOut(fakePoolABI, "swapSteps", word)}, [2][]*big.Int{{big.NewInt(1)}, nil})
				assert.False(t, ok[0][0])
			}
			for _, closed := range []int{0, 1} {
				pair := [2]stepDesc{{stepOpRepayFullAndFree, lenderMorphoBlue, 0}, {stepOpBorrowFirst, lenderMorphoBlue, 0}}
				pair[closed].kind, pair[closed].venueID = kind, 1
				word := twoStepWord(true, true, 2, pair[0], pair[1], big.NewInt(1))
				_, ok := sr.readStepPlans(&defaultStepGasTable, [][]byte{packOut(fakePoolABI, "swapSteps", word)}, [2][]*big.Int{{big.NewInt(2)}, nil})
				assert.False(t, ok[0][0])
			}
		}
	}

	for _, allFenced := range []bool{false, true} {
		ch := creditChain()
		lentBy(ch, fakeLender{0, 1, lenderMorphoBlue}, fakeLender{0, 1, lenderVenus})
		if allFenced {
			ch.poolAnswer(testPoolA, "venueInfo0", venue(lenderMorphoBlue, open|lenderFenced))
		} else {
			ch.poolAnswer(testPoolA, "venueInfo0", morpho)
		}
		ch.poolAnswer(testPoolA, "venueInfo1", venus)
		ch.swapStepsAt = func(_ common.Address, tokenIn, _ common.Address, x *big.Int, _, _ uint64) (bool, *big.Int) {
			if x.Sign() == 0 {
				return true, capOnlyWord(false, true, 2)
			}
			if tokenIn != testWETH || x.Cmp(big.NewInt(2e18)) <= 0 {
				return true, ownCoinsWord(false, true, 2, stepPathCustody)
			}
			return true, oneStepWord(false, true, 2, stepDesc{op: stepOpRepayFullAndFree, kind: lenderVenus, venueID: 1})
		}
		p, _, _ := creditTrack(t, ch, false)
		c := extraOf(t, p).Credit
		require.NotNil(t, c)
		require.NotNil(t, c.Limit)
		require.NotNil(t, c.StepGas)
		require.Positive(t, c.From[0])
		require.NotEmpty(t, c.Ladders[0])
		limit := twoAtMorpho + readGasLimit(lenderVenus) + gasLimitSecond // the one fenced off is read too
		if allFenced {
			limit = gasLimitOwn + readGasLimit(lenderMorphoBlue) + readGasLimit(lenderVenus) + gasLimitSecond
		}
		assert.Equal(t, limit, c.Limit[0])
		assert.Equal(t, onEthereum.custody, c.StepGas[0][0])
		assert.Equal(t, len(c.Ladders[0]), c.From[0])
		if allFenced {
			assert.Zero(t, c.Gas[0][1])
		}
	}
}

func TestWindowKeepsEqualGasOwnFunds(t *testing.T) {
	for _, paths := range [][2]uint8{{0, 1}, {1, 2}, {2, 0}, {1, 0}, {2, 1}, {0, 2}} {
		steps := uint8(1)
		if slices.Contains(paths[:], stepPathOwnSwapRead) {
			steps = 0 // no lender to use: the pool reads none
		}
		ch := creditChain()
		ch.listings[1].view.Scopes = 2 | 8
		ch.listings[1].route[0] = &fakeRoute{custodyTo: 0}
		ch.balances[[2]common.Address{testUSDC, testPoolA}] = big.NewInt(40_000e6)
		ch.swapStepsAt = func(_ common.Address, _, _ common.Address, x *big.Int, _, block uint64) (bool, *big.Int) {
			if x.Sign() == 0 {
				return true, capOnlyWord(false, false, steps)
			}
			path := paths[0]
			if block >= 1236 {
				path = paths[1]
			}
			return true, ownCoinsWord(false, false, steps, path)
		}
		p, n, _ := creditTrack(t, ch, true)
		sampled := 0
		for _, cl := range n.calls() {
			if cl.number == 1236 && len(cl.data) >= 4 {
				sampled++
				assert.NotEqual(t, swapStepsSelector, hexutil.Encode(cl.data[:4]), "the block's steps answer for the next")
			}
		}
		require.Positive(t, sampled, "second block sampled for %v", paths)
		c := extraOf(t, p).Credit
		require.NotNil(t, c)
		require.NotNil(t, c.StepGas)
		require.NotEmpty(t, c.Ladders[0], "routed own funds at %v", paths)
		assert.Nil(t, c.StepGaps)
		for _, gas := range c.StepGas[0] {
			assert.Equal(t, onEthereum.ownRoute, gas)
		}
	}
}

func TestIndependentLenderSlots(t *testing.T) {
	lender := func(pair, coll, kind uint8) []byte {
		return packOut(fakePoolABI, "venueInfo", common.HexToAddress("0xacc0"), pair, coll, 1-coll, kind, lenderOpen|lenderLends,
			uint32(7), uint8(0), big.NewInt(1e18), uint64(9e17))
	}
	count := packOut(fakePoolABI, "venueCount", big.NewInt(3))
	a := lender(0, 0, lenderMorphoBlue)
	b := lender(1, 1, lenderMorphoBlue)
	for multi := range 2 {
		for _, slot := range [][]byte{a, nil} {
			sr := &stepRead{}
			sr.caps.multiLenderPair[multi] = true
			duplicate := len(slot) != 0 && bytes.Equal(a, slot)
			for dir := range 2 {
				charge, kinds := routableLenders([][]byte{count, slot, b, a}, 0, 1, sr, dir)
				require.Equal(t, gasRoute, charge)
				require.Equal(t, []uint8{lenderMorphoBlue}, kinds)
			}
			// Both directions use the same kind at distinct original slots.
			for dir := range 2 {
				eligible := func(id uint8) bool {
					return sr.accepts(dir, stepDesc{stepOpBorrowFirst, lenderMorphoBlue, id})
				}
				assert.Equal(t, duplicate, eligible(0))
				assert.True(t, eligible(1))
				assert.True(t, eligible(2))
				assert.Equal(t, duplicate, sr.twoLend[dir])
				assert.Equal(t, !duplicate, sr.incomplete[dir])
			}
		}
	}
}

// A fill moves the size at which the first of two lender steps ends. The refresh behind it asks the pool where that now
// is, so it quotes both sides of it, about 1/128 of the size apart. Where the fill took more than half of the second
// step's part, the pool names no such end at the size asked, and the gap narrows over the next refreshes.
func TestTheGapBetweenTwoStepsIsNarrowBehindAFill(t *testing.T) {
	const own int64 = 2e18
	for _, storage := range []bool{false, true} {
		t.Run(fmt.Sprintf("in the desk's storage %t", storage), func(t *testing.T) {
			var bound atomic.Int64
			bound.Store(4e18)
			ch := creditChain()
			if storage {
				ch = trackedChain()
			}
			lentBy(ch, fakeLender{0, 1, lenderMorphoBlue}, fakeLender{1, 0, lenderMorphoBlue})
			ch.swapStepsAt = func(_ common.Address, in, _ common.Address, x *big.Int, _, _ uint64) (bool, *big.Int) {
				b := big.NewInt(bound.Load())
				back := stepDesc{stepOpRepayFullAndFree, lenderMorphoBlue, 1}
				switch {
				case x.Sign() == 0:
					return true, capOnlyWord(false, true, 2)
				case in != testWETH || x.Cmp(big.NewInt(own)) <= 0:
					return true, ownCoinsWord(false, true, 2, stepPathCustody)
				case x.Cmp(b) <= 0:
					return true, oneStepWord(false, true, 2, back)
				}
				return true, twoStepWord(false, true, 2, back, stepDesc{stepOpBorrowFirst, lenderMorphoBlue, 0}, b)
			}
			var p entity.Pool
			var refresh func()
			if storage {
				n := ch.node(t, 900)
				tr, err := NewPoolTracker(testConfig(), n.client())
				require.NoError(t, err)
				p = listed(t, n)
				refresh = func() {
					p, err = tr.GetNewPoolState(context.Background(), p, pool.GetNewPoolStateParams{})
					require.NoError(t, err)
				}
			} else {
				n := builderNode(t, ch, 1234)
				st := newStateServer(t)
				st.set(slotAfter(n.time), 1235, map[common.Address]*big.Int{testCellA: deskSlot0(1235, false)})
				cfg := ethConfig(st.URL)
				p = ethListed(t, n, cfg)
				refresh = func() { p = ethTrack(t, n, cfg, p) }
			}
			// width is the span without a price about b, in parts of a thousand of b
			width := func(b int64) int64 {
				c := extraOf(t, p).Credit
				require.NotNil(t, c)
				require.True(t, c.TwoSteps)
				require.NotNil(t, c.StepGaps)
				for _, k := range c.StepGaps[0] {
					lo, hi := c.Ladders[0][k-1][0].ToBig().Int64(), c.Ladders[0][k][0].ToBig().Int64()
					if lo <= b && b < hi {
						return (hi - lo) / (b / 1000)
					}
				}
				require.Fail(t, "no gap at the end of the first step")
				return 0
			}
			for range settled {
				refresh()
			}
			assert.LessOrEqual(t, width(4e18), int64(10))
			for _, b := range []int64{36e17, 41e17, 33e17} {
				bound.Store(b)
				refresh()
				assert.LessOrEqual(t, width(b), int64(10), "one refresh behind a fill that moved it to %d", b)
			}
			bound.Store(47e17) // over the size asked, half way from 3.3 to 5
			refresh()
			assert.Greater(t, width(47e17), int64(10))
			for range settled {
				refresh()
			}
			assert.LessOrEqual(t, width(47e17), int64(10))
		})
	}
}

// Own tokens behind a lender's read are charged that lender's read where the next larger size that takes a step names it:
// it first pays back a loan or frees a pledge there, or it takes a loan there, is within 1/128, and no other lender of
// that pair lends. Else, and past the last step, nothing names it, and the least of the pool's lenders counts.
func TestOwnTokensBehindAReadAreChargedByTheLenderThatWasRead(t *testing.T) {
	const morpho, aave = lenderMorphoBlue, lenderAaveV3 // 0 and 1, and so are their places in the pool
	step := func(op, kind uint8) *big.Int { return oneStepWord(false, true, 2, stepDesc{op, kind, kind}) }
	read := ownCoinsWord(false, true, 2, stepPathOwnSwapRead)
	first, more, part := step(stepOpBorrowFirst, aave), step(stepOpBorrowOwing, aave), step(stepOpRepayPartial, aave)
	crossing := twoStepWord(false, true, 2, stepDesc{stepOpRepayFullAndFree, aave, 1},
		stepDesc{stepOpBorrowFirst, morpho, 0}, big.NewInt(1))
	type ask struct {
		size int64
		word *big.Int // nil: the pool refuses the size
	}
	for _, c := range []struct {
		name string
		asks []ask
		want int64 // of the first size
	}{
		{"a payback at Aave V3", []ask{{1000, read}, {2000, part}}, gasAaveOwnRead},
		{"a payback at Morpho Blue", []ask{{1000, read}, {2000, step(stepOpRepayFullAndFree, morpho)}}, gasMorphoOwnRead},
		{"a pledge freed at Aave V3", []ask{{1000, read}, {2000, step(stepOpFreeZeroDebtPledge, aave)}}, gasAaveOwnRead},
		{"a payback at Aave V3, then a loan", []ask{{1000, read}, {2000, crossing}}, gasAaveOwnRead},
		{"a first loan at Aave V3", []ask{{1000, read}, {1007, first}}, gasAaveOwnRead},
		{"more on a loan at Aave V3", []ask{{1000, read}, {1007, more}}, gasAaveOwnRead},
		{"smaller sizes behind the same read", []ask{{500, read}, {1000, read}, {1007, first}}, gasAaveOwnRead},
		{"a loan with room for a pledge freed before it", []ask{{1000, read}, {1009, first}}, gasMorphoOwnRead},
		{"the pledge itself", []ask{{1000, read}, {1003, step(stepOpFreeZeroDebtPledge, morpho)}, {1007, first}}, gasMorphoOwnRead},
		{"a refused size beside the loan", []ask{{1000, read}, {1500, nil}, {1504, first}}, gasMorphoOwnRead},
		{"the nearest step counts", []ask{{1000, read}, {1500, first}, {2000, part}}, gasMorphoOwnRead},
		{"and the nearest that answered", []ask{{1000, read}, {1500, nil}, {2000, part}}, gasAaveOwnRead},
		{"another size of the same", []ask{{1000, read}, {1500, read}, {2000, part}}, gasAaveOwnRead},
		{"no larger size", []ask{{1000, read}}, gasMorphoOwnRead},
	} {
		for _, but := range []string{"", "two lenders of the pair lend", "a pool with safety hooks"} {
			sr := &stepRead{pool: testPoolA, caps: stepCaps{valid: [2]bool{true, true}, maxPoolSteps: [2]uint8{2, 2},
				twoWayCross: [2]bool{true, true}}, hooks: but == "a pool with safety hooks"}
			_, kinds, _ := defaultStepGasTable.routableLenders(lendersOf("M", "A"), 0, 1, sr, 0)
			sr.twoLend[0] = but == "two lenders of the pair lend"
			want := c.want
			if next := c.asks[len(c.asks)-1].word; but != "" && (next == first || next == more) {
				want = gasMorphoOwnRead
			}
			var points [2][]*big.Int
			var rets [][]byte
			for _, a := range c.asks {
				points[0] = append(points[0], big.NewInt(a.size))
				var ret []byte
				if a.word != nil {
					ret = common.LeftPadBytes(a.word.Bytes(), 32)
				}
				rets = append(rets, ret)
			}
			plans, ok := sr.readStepPlans(&defaultStepGasTable, rets, points)
			require.True(t, ok[0][0], c.name)
			assert.Equal(t, want, defaultStepGasTable.gasForPlan(plans[0][0], kinds), "%s, %s", c.name, but)
		}
	}
}

// Of a listing whose pool lends one way at Aave V3 and holds a lender at Morpho Blue for the other, the own tokens behind
// a read are charged Morpho Blue's, the lesser, until the gap to the loan is narrow, and Aave V3's from there on.
func TestOwnTokensBeforeALoanAreChargedItsLendersReadOnceTheGapIsNarrow(t *testing.T) {
	const plainCap, readCap int64 = 1e18, 2e18
	ch := trackedChain()
	lentBy(ch, fakeLender{0, 1, lenderAaveV3}, fakeLender{1, 0, lenderMorphoBlue})
	giveLoans(ch)
	ch.listings[1].route[0] = &fakeRoute{custodyTo: 0} // the front routes every size
	ch.balances[[2]common.Address{testUSDC, testPoolA}] = big.NewInt(6_000e6)
	ch.swapStepsAt = func(_ common.Address, tokenIn, _ common.Address, amountIn *big.Int, _, _ uint64) (bool, *big.Int) {
		switch {
		case amountIn.Sign() == 0:
			return true, capOnlyWord(false, false, 1)
		case tokenIn != testWETH:
			return true, ownCoinsWord(false, false, 1, stepPathCustody)
		case amountIn.Cmp(big.NewInt(plainCap)) <= 0:
			return true, ownCoinsWord(false, false, 1, stepPathOwnSwap)
		case amountIn.Cmp(big.NewInt(readCap)) <= 0:
			return true, ownCoinsWord(false, false, 1, stepPathOwnSwapRead)
		}
		return true, oneStepWord(false, false, 1, stepDesc{op: stepOpBorrowFirst, kind: lenderAaveV3, venueID: 0})
	}
	n := ch.node(t, 900)
	tr, err := NewPoolTracker(testConfig(), n.client())
	require.NoError(t, err)
	p := listed(t, n)
	wide, narrow := 0, 0
	for range settled {
		p, err = tr.GetNewPoolState(context.Background(), p, pool.GetNewPoolStateParams{})
		require.NoError(t, err)
		c := extraOf(t, p).Credit
		require.NotNil(t, c)
		for k, x := range c.Ladders[0] {
			if size := x[0].ToBig().Int64(); size <= plainCap || size > readCap || k+1 < c.From[0] {
				continue
			}
			want := gasMorphoOwnRead
			if within(x[0].ToBig(), c.Ladders[0][k+1][0].ToBig(), 7) {
				want = gasAaveOwnRead
				narrow++
			} else {
				wide++
			}
			assert.Equal(t, want, c.StepGas[0][k])
		}
	}
	assert.Positive(t, wide)
	assert.Positive(t, narrow)
}

// What was priced under a head and an answer stands for the next refresh that finds both, unless the node left out one of
// the pool's or the front's answers and nothing could be quoted: that refresh asks again, and the listing isn't dark until the next head.
func TestARefreshIsNotHeldWhereAnAnswerWasMissing(t *testing.T) {
	for _, name := range []string{"poolCodeVersion", "complianceConfig", "safetyHooks", "the front's words"} {
		ch := creditChain()
		n := builderNode(t, ch, 1234)
		st := newStateServer(t)
		st.set(slotAfter(n.time), 1235, map[common.Address]*big.Int{testCellA: deskSlot0(1235, false)})
		cfg := ethConfig(st.URL)
		p, tr := ethListed(t, n, cfg), ethTracker(t, n, cfg, time.Now())
		refresh := func() (trips int) {
			before := n.callTrips()
			var err error
			p, err = tr.GetNewPoolState(context.Background(), p, pool.GetNewPoolStateParams{})
			require.NoError(t, err)
			return n.callTrips() - before
		}
		quoted := func() bool {
			e := extraOf(t, p)
			return len(e.ladders()[0]) > 0
		}
		ch.poolAnswer(testPoolA, name, nil)
		ch.noSloads = name == "the front's words"
		refresh()
		assert.False(t, quoted(), name)
		delete(ch.poolAnswers[testPoolA], name)
		ch.noSloads = false
		assert.Positive(t, refresh(), name)
		assert.True(t, quoted(), "%s: quoted once it answers, at the same head", name)
		assert.Zero(t, refresh(), "%s: held once all have answered", name)
	}
}

// The head read asks the pool's steps in each direction where the last state quotes more than one size past its last gap,
// and only at a pool whose swaps take two. An answer names the end of the first step only where the size takes both.
func TestWhereTheHeadReadAsksForTheFirstStepsEnd(t *testing.T) {
	run := func(sizes ...uint64) (ps []Point) {
		for _, x := range sizes {
			ps = append(ps, Point{uint256.NewInt(x), uint256.NewInt(x)})
		}
		return ps
	}
	state := func(c *Credit) entity.Pool {
		b, err := json.Marshal(Extra{Credit: c})
		require.NoError(t, err)
		return entity.Pool{Extra: string(b)}
	}
	ladders := [2][]Point{run(1, 2, 10, 20, 100, 201), run(1, 2, 3)}
	at := func(c *Credit) [2]*big.Int { return stepsAt(state(c)) }
	assert.Equal(t, [2]*big.Int{big.NewInt(150), nil},
		at(&Credit{Ladders: ladders, From: [2]int{2, 3}, StepGaps: &[2][]int{{4}, nil}, TwoSteps: true}))
	assert.Equal(t, [2]*big.Int{big.NewInt(105), big.NewInt(2)},
		at(&Credit{Ladders: ladders, From: [2]int{2, 0}, TwoSteps: true}), "no gap between steps yet")
	assert.Equal(t, [2]*big.Int{}, at(&Credit{Ladders: ladders, From: [2]int{2, 3}, StepGaps: &[2][]int{{4}, nil}}))
	assert.Equal(t, [2]*big.Int{}, at(nil))
	assert.Equal(t, [2]*big.Int{}, stepsAt(entity.Pool{}))

	back := stepDesc{stepOpRepayFullAndFree, lenderMorphoBlue, 0}
	two := twoStepWord(false, true, 2, back, stepDesc{stepOpBorrowFirst, lenderMorphoBlue, 1}, big.NewInt(150))
	one := new(big.Int).Or(oneStepWord(false, true, 2, back), new(big.Int).Lsh(big.NewInt(150), stepShiftBoundIn))
	word := func(w *big.Int) []byte { return common.LeftPadBytes(w.Bytes(), 32) }
	both := [2]*big.Int{big.NewInt(160), big.NewInt(140)}
	assert.Equal(t, [2]*big.Int{big.NewInt(150), nil}, stepBounds([][]byte{word(two), word(one)}, both))
	assert.Equal(t, [2]*big.Int{nil, big.NewInt(150)}, stepBounds([][]byte{nil, word(two)}, both), "one that didn't answer")
	assert.Equal(t, [2]*big.Int{nil, big.NewInt(150)}, stepBounds([][]byte{word(two)}, [2]*big.Int{nil, both[1]}))
	assert.Equal(t, [2]*big.Int{}, stepBounds(nil, both))
}
