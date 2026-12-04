package shared

import (
	"testing"

	"github.com/holiman/uint256"
	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/big256"
)

// A GSP keeps its maintainer fees in the pool and takes balanceOf - _MT_FEE_* - reserve as the input: the
// unsynced balance is balance - (reserve + accrued fee), a surplus or a deficit.
func TestGasSavingUnsyncedCountsAccruedFees(t *testing.T) {
	t.Parallel()
	reserve, accruedFee := uint256.NewInt(1_000_000), uint256.NewInt(3_000)
	extra := V2Extra{
		B: reserve, Q: reserve, MtFeeBase: accruedFee, MtFeeQuote: accruedFee,
		BaseBalance: uint256.NewInt(1_003_500), QuoteBalance: uint256.NewInt(2_000),
	}
	u := extra.Unsynced()
	require.Equal(t, [2]uint256.Int{*uint256.NewInt(500), {}}, u.Surplus)
	require.Equal(t, [2]uint256.Int{{}, *uint256.NewInt(1_001_000)}, u.Deficit, "reserve + fee - balance")

	// selling quote: balanceOf - _MT_FEE_QUOTE_ - reserve > 0 needs amount > reserve + fee - balance
	_, err := u.PayAmount(1, uint256.NewInt(1_001_000))
	require.ErrorIs(t, err, ErrBalanceBelowReserve)
	pay, err := u.PayAmount(1, uint256.NewInt(1_001_007))
	require.NoError(t, err)
	require.Equal(t, uint256.NewInt(7), pay)
	// after sellQuote the base reserve is balance - receive - (fee + mtFee)
	require.Equal(t, uint256.NewInt(1_000_400), u.OutReserve(0, reserve, uint256.NewInt(90), uint256.NewInt(10)))

	// a balance below the accrued fee pays nothing out: the GSP's balanceOf - _MT_FEE_QUOTE_ underflows
	u = V2Extra{Q: reserve, MtFeeQuote: uint256.NewInt(500), QuoteBalance: uint256.NewInt(400)}.Unsynced()
	require.Equal(t, *uint256.NewInt(1_000_100), u.Deficit[1])
	require.ErrorIs(t, u.CheckOut(1, reserve, uint256.NewInt(1), uint256.NewInt(0)), ErrBalanceBelowReserve)

	extra.MtFeeBase, extra.MtFeeQuote = nil, nil
	require.Equal(t, [2]uint256.Int{*uint256.NewInt(3_500), {}}, extra.Unsynced().Surplus, "no fee read: none counted")
}

func TestUnsynced(t *testing.T) {
	t.Parallel()
	extra := V2Extra{B: uint256.NewInt(100), Q: uint256.NewInt(100)}
	require.Equal(t, V2Unsynced{}, extra.Unsynced(), "no balance read")

	extra.BaseBalance, extra.QuoteBalance = uint256.NewInt(90), uint256.NewInt(130)
	u := extra.Unsynced()
	require.Equal(t, [2]uint256.Int{{}, *uint256.NewInt(30)}, u.Surplus)
	require.Equal(t, [2]uint256.Int{*uint256.NewInt(10), {}}, u.Deficit)

	_, err := u.PayAmount(0, uint256.NewInt(10))
	require.ErrorIs(t, err, ErrBalanceBelowReserve)
	pay, err := u.PayAmount(0, uint256.NewInt(15))
	require.NoError(t, err)
	require.Equal(t, uint256.NewInt(5), pay)
	pay, err = u.PayAmount(1, uint256.NewInt(15))
	require.NoError(t, err)
	require.Equal(t, uint256.NewInt(45), pay)

	require.NoError(t, u.CheckOut(0, uint256.NewInt(100), uint256.NewInt(85), uint256.NewInt(5)))
	require.ErrorIs(t, u.CheckOut(0, uint256.NewInt(100), uint256.NewInt(86), uint256.NewInt(5)), ErrBalanceBelowReserve)
	require.Equal(t, uint256.NewInt(0), u.OutReserve(0, uint256.NewInt(100), uint256.NewInt(85), uint256.NewInt(5)))
	require.Equal(t, uint256.NewInt(120), u.OutReserve(1, uint256.NewInt(100), uint256.NewInt(5), uint256.NewInt(5)))

	// the balance of token out bounds the output also without a deficit, and includes a surplus
	require.NoError(t, u.CheckOut(1, uint256.NewInt(100), uint256.NewInt(125), uint256.NewInt(5)))
	require.ErrorIs(t, u.CheckOut(1, uint256.NewInt(100), uint256.NewInt(126), uint256.NewInt(5)), ErrBalanceBelowReserve)
	var synced V2Unsynced
	require.ErrorIs(t, synced.CheckOut(0, uint256.NewInt(100), uint256.NewInt(100), uint256.NewInt(1)), ErrBalanceBelowReserve)

	var max V2Unsynced
	max.Surplus[0].SetUint64(1)
	_, err = max.PayAmount(0, new(uint256.Int).SetAllOne())
	require.ErrorIs(t, err, ErrBalanceBelowReserve, "amount + surplus overflows")
}

// The contract stores both reserves after a swap, and on an R change the new target, as uint112 (OVERFLOW).
func TestCheckSwapOverflow(t *testing.T) {
	t.Parallel()
	maxU112 := big256.UMaxU112
	one, ten := uint256.NewInt(1), uint256.NewInt(10)
	var synced V2Unsynced
	require.NoError(t, synced.CheckSwap(1, ten, ten, new(uint256.Int).Sub(maxU112, ten), one, one, maxU112),
		"reserves and target at the maximum")
	require.ErrorIs(t, synced.CheckSwap(1, ten, ten, new(uint256.Int).Sub(maxU112, uint256.NewInt(9)), one, one, nil),
		ErrReserveOverflow, "reserve of token in above uint112")
	require.ErrorIs(t, synced.CheckSwap(1, ten, ten, new(uint256.Int).SetAllOne(), one, one, nil),
		ErrReserveOverflow, "reserve + pay wraps uint256")
	require.ErrorIs(t, synced.CheckSwap(1, ten, ten, one, one, one, new(uint256.Int).Add(maxU112, one)),
		ErrReserveOverflow, "new target above uint112")

	var surplus V2Unsynced // the balance of token out (reserve + surplus) above uint112 after paying out
	surplus.Surplus[1].Set(maxU112)
	require.ErrorIs(t, surplus.CheckSwap(1, ten, ten, one, one, one, nil), ErrReserveOverflow)
	require.NoError(t, surplus.CheckSwap(1, ten, ten, one, ten, one, nil), "reserve of token out back at the maximum")
	require.ErrorIs(t, synced.CheckSwap(1, ten, ten, one, ten, one, nil), ErrBalanceBelowReserve, "CheckOut first")
}
