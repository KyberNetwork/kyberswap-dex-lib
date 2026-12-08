package valueobject

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestExchangeAmmalgamDLEXIsNotPropAMM(t *testing.T) {
	require.Equal(t, "ammalgam-dlex", ExchangeAmmalgamDLEX)
	require.False(t, IsPropAMMSource(ExchangeAmmalgamDLEX))
}

// clear-rfq is not a pmm-N slot, so the prefix rule does not cover it: it needs its RFQSourceSet entry.
func TestExchangeClearRFQIsRFQSource(t *testing.T) {
	require.Equal(t, "clear-rfq", ExchangeClearRFQ)
	require.True(t, IsRFQSource(ExchangeClearRFQ))
	require.True(t, NeedsFallbackSource(ExchangeClearRFQ))
	require.False(t, IsRFQSource(ExchangeClear), "on-chain clear must not become an RFQ source")
}

func TestIsTitanStateOverrideSource(t *testing.T) {
	for _, ex := range []Exchange{
		ExchangeFermi,
		ExchangeKipseliProp,
		ExchangeTitanProp,
		ExchangeMetricPropAMM,
	} {
		require.True(t, IsTitanStateOverrideSource(ex), "exchange %s should require Titan state override", ex)
	}

	// Named titan-prop venues keep ExchangeTitanProp as their pool type.
	require.True(t, IsTitanStateOverrideSource("goliath-prop", string(ExchangeTitanProp)))
	require.True(t, IsTitanStateOverrideSource(ExchangeFluxProp, ExchangeTitanProp))
	require.False(t, IsTitanStateOverrideSource(ExchangeFluxProp))
	require.False(t, IsTitanStateOverrideSource(ExchangeUniSwapV3, ExchangeUniSwapV3))
	require.False(t, IsTitanStateOverrideSource(ExchangeLunarBase, ExchangeLunarBase))
}
