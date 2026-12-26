package cl

import (
	"testing"

	"github.com/holiman/uint256"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/valueobject"
)

type lpFeeHook struct {
	*BaseHook
	fee FeeAmount
}

func (h lpFeeHook) BeforeSwap(*BeforeSwapParams) (*BeforeSwapResult, error) {
	return &BeforeSwapResult{DeltaSpecified: new(uint256.Int), DeltaUnspecified: new(uint256.Int),
		SwapFee: h.fee}, nil
}

// CLPool.swap takes the protocol fee of the swap's own direction, and keeps it when a hook overrides
// the LP fee. Full range at price 1, liquidity 1e24, exact-in 1e18; expected outputs are those of
// uniswap-v4's same test, which shares the fee and swap math.
func TestPoolSimulator_DirectionalProtocolFee(t *testing.T) {
	t.Parallel()
	const (
		outFee3000 = "996999005991991025"
		outFee3997 = "996002007979012046" // 3000 LP + 1000 protocol
	)
	sim := func(fees string, swapFee float64, hook Hook) *PoolSimulator {
		s, err := NewPoolSimulator(entity.Pool{Address: "0x01", Exchange: DexType, Type: DexType, SwapFee: swapFee,
			Reserves: entity.PoolReserves{"1000000000000000000000000", "1000000000000000000000000"},
			Tokens:   []*entity.PoolToken{{Address: "0xa", Swappable: true}, {Address: "0xb", Swappable: true}},
			Extra: `{"liquidity":1000000000000000000000000,"sqrtPriceX96":79228162514264337593543950336,"tickSpacing":60,` +
				`"tick":0,"ticks":[{"index":-887220,"liquidityGross":1000000000000000000000000,"liquidityNet":1000000000000000000000000},` +
				`{"index":887220,"liquidityGross":1000000000000000000000000,"liquidityNet":-1000000000000000000000000}]` + fees + `}`,
			StaticExtra: `{"tS":60,"fee":8388608}`}, valueobject.ChainIDBSC)
		require.NoError(t, err)
		if hook != nil {
			s.hook = hook
		}
		return s
	}
	assertOut := func(s *PoolSimulator, in string, want string) {
		t.Helper()
		out := map[string]string{"0xa": "0xb", "0xb": "0xa"}[in]
		res, err := s.CalcAmtOut(pool.CalcAmtOutParams{
			TokenAmountIn: pool.TokenAmt{Token: in, Amount: *uint256.NewInt(1e18)}, TokenOut: out})
		require.NoError(t, err)
		assert.Equal(t, want, res.TokenAmountOut.Amount.Dec())
		back, err := s.CalcAmtIn(pool.CalcAmtInParams{
			TokenAmountOut: pool.TokenAmt{Token: out, Amount: res.TokenAmountOut.Amount}, TokenIn: in})
		require.NoError(t, err)
		assert.InDelta(t, 1e18, back.TokenAmountIn.Amount.Float64(), 1e3)
	}

	// pF = lpFee<<24 | oneForZero 1000<<12 | zeroForOne 0; SwapFee is the zeroForOne fee
	asym := sim(`,"pF":50335744000`, 3000, nil)
	assertOut(asym, "0xa", outFee3000)
	assertOut(asym, "0xb", outFee3997)

	// override 3000 (with OVERRIDE_FEE_FLAG) over an lpFee of 500: each direction keeps its protocol fee
	hooked := sim(`,"pF":8392704000`, 500, lpFeeHook{fee: 0x400000 | 3000})
	assertOut(hooked, "0xa", outFee3000)
	assertOut(hooked, "0xb", outFee3997)
}
