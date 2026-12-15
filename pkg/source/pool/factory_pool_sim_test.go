package pool

import (
	"math/big"
	"testing"

	"github.com/holiman/uint256"
	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/valueobject"
)

// legacyFake is a legacy big.Int pool. It returns out = in * 2 and records the update it receives.
type legacyFake struct {
	IPoolSimulator
	updated UpdateBalanceParams
}

func (f *legacyFake) CalcAmountOut(p CalcAmountOutParams) (*CalcAmountOutResult, error) {
	out := new(big.Int).Mul(p.TokenAmountIn.Amount, big.NewInt(2))
	return &CalcAmountOutResult{
		TokenAmountOut: &TokenAmount{Token: p.TokenOut, Amount: out},
		Fee:            &TokenAmount{Token: p.TokenOut, Amount: big.NewInt(3)},
		Gas:            7,
	}, nil
}

func (f *legacyFake) CloneState() IPoolSimulator { return f }

func (f *legacyFake) UpdateBalance(p UpdateBalanceParams) { f.updated = p }

func (f *legacyFake) CalculateLimit() map[string]*big.Int {
	return map[string]*big.Int{"a": big.NewInt(50)}
}

func (f *legacyFake) GetReserves() []*big.Int { return []*big.Int{big.NewInt(9)} }

func TestLegacyAdapterCalcAmtOutMatchesBig(t *testing.T) {
	u := &legacyAdapter{IPoolSimulator: &legacyFake{}}
	res, err := u.CalcAmtOut(CalcAmtOutParams{
		TokenAmountIn: TokenAmt{Token: "in", Amount: *uint256.NewInt(21)},
		TokenOut:      "out",
	})
	require.NoError(t, err)
	require.Equal(t, uint64(42), res.TokenAmountOut.Amount.Uint64(), "uint256 out must equal big out")
	require.Equal(t, int64(7), res.Gas)
}

func TestLegacyAdapterUpdateStateReachesLegacyPool(t *testing.T) {
	fake := &legacyFake{}
	u := legacyAdapter{IPoolSimulator: fake}
	u.UpdateState(UpdateStateParams{
		TokenAmountIn:  TokenAmt{Token: "in", Amount: *uint256.NewInt(5)},
		TokenAmountOut: TokenAmt{Token: "out", Amount: *uint256.NewInt(8)},
	})
	require.Equal(t, int64(5), fake.updated.TokenAmountIn.Amount.Int64())
	require.Equal(t, int64(8), fake.updated.TokenAmountOut.Amount.Int64())
}

func TestLegacyAdapterLimitsAndReservesConvert(t *testing.T) {
	u := legacyAdapter{IPoolSimulator: &legacyFake{}}
	require.Equal(t, uint64(50), u.CalcLimit()["a"].Uint64())
	require.Equal(t, uint64(9), u.GetReserves()[0].Uint64())
}

// A legacy result with a nil, negative or oversized quote amount is an error, not a zero. Only a nil fee
// amount zero-fills.
func TestLegacyAdapterRejectsInvalidAmounts(t *testing.T) {
	over := new(big.Int).Lsh(big.NewInt(1), 256)
	for name, amt := range map[string]*big.Int{"nil": nil, "negative": big.NewInt(-4), "oversized": over} {
		_, err := calcAmtOutResultFromBig(&CalcAmountOutResult{TokenAmountOut: &TokenAmount{Amount: amt}})
		require.ErrorIs(t, err, ErrInvalidLegacyAmount, "amount out %s", name)
		_, err = calcAmtOutResultFromBig(&CalcAmountOutResult{TokenAmountOut: &TokenAmount{Amount: big.NewInt(1)},
			RemainingTokenAmountIn: &TokenAmount{Amount: amt}})
		require.ErrorIs(t, err, ErrInvalidLegacyAmount, "remaining %s", name)
	}
	_, err := calcAmtOutResultFromBig(&CalcAmountOutResult{TokenAmountOut: &TokenAmount{Amount: big.NewInt(1)},
		Fee: &TokenAmount{Amount: big.NewInt(-1)}})

	res, err := calcAmtOutResultFromBig(&CalcAmountOutResult{TokenAmountOut: &TokenAmount{Amount: big.NewInt(7)},
		Fee: &TokenAmount{}})
	require.NoError(t, err)
	require.Equal(t, uint64(7), res.TokenAmountOut.Amount.Uint64())
}

// Reserves and limits still clamp to zero.
func TestBigToU256OrZeroClampsReservesAndLimits(t *testing.T) {
	require.True(t, bigToU256OrZero(nil).IsZero())
	require.True(t, bigToU256OrZero(big.NewInt(-4)).IsZero())
	require.Equal(t, uint64(4), bigToU256OrZero(big.NewInt(4)).Uint64())
}

type optionalLegacyFake struct {
	legacyFake
}

func (f *optionalLegacyFake) CalcAmountIn(p CalcAmountInParams) (*CalcAmountInResult, error) {
	return &CalcAmountInResult{TokenAmountIn: &TokenAmount{Token: p.TokenIn, Amount: p.TokenAmountOut.Amount}}, nil
}

func (f *optionalLegacyFake) GetLimitMergePolicy(string) SwapLimitMergePolicy {
	return SwapLimitMergeMin
}

func (f *optionalLegacyFake) SwapReceiveNativeIn(string, string, valueobject.ChainID) bool {
	return true
}

func (f *optionalLegacyFake) SwapReturnNativeOut(string, string, valueobject.ChainID) bool {
	return true
}

func TestLegacyAdapterPreservesOptionalInterfaces(t *testing.T) {
	require.Nil(t, AsIPoolSim(nil))

	raw := &optionalLegacyFake{}
	sim := AsIPoolSim(raw)
	require.Same(t, raw, UnwrapPoolSim(sim), "unwrap returns the original simulator")

	_, ok := sim.(IPoolSupportNativeSwap)
	require.True(t, ok, "native swap capability is forwarded")
	_, ok = sim.(ICalcAmtIn)
	require.True(t, ok, "exact-out capability is exposed")
	exact, ok := AsCalcAmtIn(sim)
	require.True(t, ok)
	require.NotNil(t, exact)

	policy, ok := UnwrapPoolSim(sim).(ISwapLimitMergePolicy)
	require.True(t, ok)
	require.Equal(t, SwapLimitMergeMin, policy.GetLimitMergePolicy("a"))

	limits := map[string]*uint256.Int{"a": uint256.NewInt(100)}
	MergeSwapLimits(limits, sim)
	require.Equal(t, uint64(50), limits["a"].Uint64(), "min policy keeps the clamped limit")
}
