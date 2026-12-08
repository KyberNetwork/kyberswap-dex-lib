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

func TestIsStateOverrideSource(t *testing.T) {
	for _, ex := range []Exchange{
		ExchangeFermi,
		ExchangeKipseliProp,
		ExchangeTitanProp,
		ExchangeMetricPropAMM,
	} {
		require.True(t, IsStateOverrideSource(ex), "exchange %s should require state override", ex)
	}

	// Named titan-prop venues keep ExchangeTitanProp as their pool type.
	require.True(t, IsStateOverrideSource("goliath-prop", string(ExchangeTitanProp)))
	require.True(t, IsStateOverrideSource(ExchangeFluxProp, ExchangeTitanProp))
	require.False(t, IsStateOverrideSource(ExchangeFluxProp))
	require.False(t, IsStateOverrideSource(ExchangeUniSwapV3, ExchangeUniSwapV3))
	require.False(t, IsStateOverrideSource(ExchangeLunarBase, ExchangeLunarBase))
}
