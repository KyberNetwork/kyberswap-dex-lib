package shared

import (
	"math/big"
	"testing"

	"github.com/holiman/uint256"
	"github.com/stretchr/testify/require"
)

// A GSP keeps its maintainer fees in the pool and takes balanceOf - _MT_FEE_* - reserve as the input: the
// surplus must not count the accrued fees.
func TestGasSavingSurplusExcludesAccruedFees(t *testing.T) {
	t.Parallel()
	reserve, accruedFee, surplus := big.NewInt(1_000_000), big.NewInt(3_000), big.NewInt(500)
	balance := new(big.Int).Add(new(big.Int).Add(reserve, accruedFee), surplus)

	net := netOfFee(true, balance, accruedFee)
	extra := V2Extra{B: uint256.MustFromBig(reserve), BaseBalance: uint256.MustFromBig(net)}
	require.Equal(t, uint256.MustFromBig(surplus), extra.BaseSurplus())

	require.Nil(t, netOfFee(false, balance, accruedFee), "an unread balance gives no surplus")
	require.Nil(t, netOfFee(true, big.NewInt(2_999), accruedFee), "a balance below the fee gives no surplus")
}

func TestSurplus(t *testing.T) {
	t.Parallel()
	extra := V2Extra{B: uint256.NewInt(100), Q: uint256.NewInt(100)}
	require.True(t, extra.BaseSurplus().IsZero(), "no balance read")
	extra.BaseBalance, extra.QuoteBalance = uint256.NewInt(90), uint256.NewInt(130)
	require.True(t, extra.BaseSurplus().IsZero(), "a balance below the reserve is no surplus")
	require.Equal(t, uint256.NewInt(30), extra.QuoteSurplus())
}
