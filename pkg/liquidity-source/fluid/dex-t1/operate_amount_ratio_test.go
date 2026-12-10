package dexT1

import (
	"testing"

	"github.com/holiman/uint256"
	"github.com/stretchr/testify/require"
)

// _checkMaxOperateAmountRatio (UserModule__OperateAmountRatioExcess, 11017, liq_impl userModule
// main.sol): a withdraw/payback delta above 2^80 raw AND above half the existing total, or a
// deposit/borrow delta above 2^80 AND above 10,000x the existing total, reverts before the totals
// update. Both bounds are strict (>), and the 2^80 floor applies to every direction.

func ratioTotalsToken(total *uint256.Int, interest, supply bool) fastToken {
	var t fastToken
	t.sInterest, t.bInterest = interest, interest
	packed := fpack(total, 56, false)
	shift := uint(64)
	if interest {
		shift = 0
	}
	if !supply {
		shift += 128
	}
	t.totalsWord.Lsh(&packed, shift)
	switch {
	case supply && interest:
		t.pSRaw, t.tSRaw = packed, *total
	case supply:
		t.pSFree, t.tSFree = packed, *total
	case interest:
		t.pBRaw, t.tBRaw = packed, *total
	default:
		t.pBFree, t.tBFree = packed, *total
	}
	return t
}

func u2pow(n uint) *uint256.Int {
	var v uint256.Int
	v.Lsh(uint256.NewInt(1), n)
	return &v
}

func TestOperateRatio_WithdrawPaybackHalfTotal(t *testing.T) {
	t.Parallel()
	var delta, zero uint256.Int
	delta.Add(u2pow(80), uint256.NewInt(1)) // 2^80+1: above the raw floor
	for _, interest := range []bool{true, false} {
		for _, supply := range []bool{true, false} {
			// total 2^81 -> half 2^80 < delta -> revert 11017
			tk := ratioTotalsToken(u2pow(81), interest, supply)
			_, _, err := fTotalsWord(&tk, &delta, true, &zero, false)
			if !supply {
				_, _, err = fTotalsWord(&tk, &zero, false, &delta, true)
			}
			require.ErrorIs(t, err, ErrOperateAmountRatioExcess, "interest=%v supply=%v", interest, supply)

			// total 2^82 -> half 2^81 >= delta -> ratio check passes
			tk = ratioTotalsToken(u2pow(82), interest, supply)
			_, _, err = fTotalsWord(&tk, &delta, true, &zero, false)
			if !supply {
				_, _, err = fTotalsWord(&tk, &zero, false, &delta, true)
			}
			require.NoError(t, err, "interest=%v supply=%v", interest, supply)
		}
	}
	// delta exactly 2^80 is NOT above the raw floor, even against a tiny total
	tk := ratioTotalsToken(u2pow(81), true, true)
	_, _, err := fTotalsWord(&tk, u2pow(80), true, &zero, false)
	require.NoError(t, err)
}

func TestOperateRatio_DepositBorrowTenThousandTimes(t *testing.T) {
	t.Parallel()
	var zero uint256.Int
	delta := u2pow(90) // > 2^80 and > 10000*2^76 (~2^89.29)
	for _, interest := range []bool{true, false} {
		for _, supply := range []bool{true, false} {
			tk := ratioTotalsToken(u2pow(76), interest, supply)
			_, _, err := fTotalsWord(&tk, delta, false, &zero, false)
			if !supply {
				_, _, err = fTotalsWord(&tk, &zero, false, delta, false)
			}
			require.ErrorIs(t, err, ErrOperateAmountRatioExcess, "interest=%v supply=%v", interest, supply)
		}
	}
	// delta exactly 10000x the total is NOT above the bound
	tk := ratioTotalsToken(u2pow(76), true, true)
	var exact uint256.Int
	exact.Mul(u2pow(76), uint256.NewInt(10000))
	_, _, err := fTotalsWord(&tk, &exact, false, &zero, false)
	require.NoError(t, err)

	// delta above 10000x a tiny total but below the 2^80 raw floor passes
	tk = ratioTotalsToken(uint256.NewInt(1), true, true)
	_, _, err = fTotalsWord(&tk, u2pow(80), false, &zero, false)
	require.NoError(t, err)
}

// bsc's pre-2026 userModule (Sourcify-verified source, round-8 diff) contains the identical
// _checkMaxOperateAmountRatio: same 11017 error, 2^80 floor, half/10000x bounds and constants.
// The check therefore applies to OldModule pools too; pin it on the real bsc fixture words.
func TestOperateRatio_OldModuleBscPool(t *testing.T) {
	t.Parallel()
	cs := bscChainState(t, bscPool(t, bscFixture1))
	require.True(t, cs.OldModule)
	var zero uint256.Int
	above := func(lim *uint256.Int) *uint256.Int {
		d := u2pow(80)
		if lim.Cmp(d) > 0 {
			d = new(uint256.Int).Set(lim)
		}
		d.AddUint64(d, 1)
		return d
	}
	for idx := range 2 {
		tk, ok := decodeFastToken(cs, idx)
		require.True(t, ok)
		sTotal, bTotal := &tk.tSFree, &tk.tBFree
		if tk.sInterest {
			sTotal = &tk.tSRaw
		}
		if tk.bInterest {
			bTotal = &tk.tBRaw
		}
		var half, tenK uint256.Int
		half.Rsh(sTotal, 1)
		tenK.Mul(sTotal, &fu1e4)                                        // unchecked on-chain: wraps mod 2^256
		_, _, err := fTotalsWord(&tk, above(&half), true, &zero, false) // withdraw
		require.ErrorIs(t, err, ErrOperateAmountRatioExcess, "token%d withdraw", idx)
		_, _, err = fTotalsWord(&tk, above(&tenK), false, &zero, false) // deposit
		require.ErrorIs(t, err, ErrOperateAmountRatioExcess, "token%d deposit", idx)
		half.Rsh(bTotal, 1)
		tenK.Mul(bTotal, &fu1e4)
		_, _, err = fTotalsWord(&tk, &zero, false, above(&half), true) // payback
		require.ErrorIs(t, err, ErrOperateAmountRatioExcess, "token%d payback", idx)
		_, _, err = fTotalsWord(&tk, &zero, false, above(&tenK), false) // borrow
		require.ErrorIs(t, err, ErrOperateAmountRatioExcess, "token%d borrow", idx)
		// exactly 2^80 is not above the floor, even against a tiny total
		_, _, err = fTotalsWord(&tk, u2pow(80), true, &zero, false)
		require.NoError(t, err, "token%d at floor", idx)
	}
}
