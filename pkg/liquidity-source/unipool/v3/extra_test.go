package unipoolv3

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	sdk "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/unipool/v3/internal/unipoolv3"
)

// Every state of the fixtures (the state before and after each accepted swap) goes document -> state -> document
// unchanged, and its grids and cells come out ascending by tick.
func TestStateDocRoundTrip(t *testing.T) {
	t.Parallel()
	n := 0
	for _, name := range chainFixtures {
		fx := loadChainFixture(t, name)
		for _, v := range fixtureStates(t, fx) {
			st := stateOfJSON(t, v)
			require.Equal(t, canonical(t, v), canonical(t, docOf(&st)), name)
			for side := range 2 {
				for i := 1; i < len(st.Exec[side].Ticks); i++ {
					require.Less(t, st.Exec[side].Ticks[i-1].Tick, st.Exec[side].Ticks[i].Tick)
				}
				for i := 1; i < len(st.Loans[side].Ticks); i++ {
					require.Less(t, st.Loans[side].Ticks[i-1].Tick, st.Loans[side].Ticks[i].Tick)
				}
			}
			for i := 1; i < len(st.Cells); i++ {
				require.Less(t, st.Cells[i-1].Tick, st.Cells[i].Tick)
			}
			n++
		}
	}
	t.Logf("%d states", n)
}

// A value that does not fit its field is refused, never truncated; a missing field is refused, never read as 0.
func TestStateDocRefusesMalformedValues(t *testing.T) {
	t.Parallel()
	fx := loadChainFixture(t, "arbitrum_usdt0_weth_529457618.json")
	for _, c := range []struct{ name, from, to string }{
		{"uint24 past range", `"lpSwapFeePips":"`, `"lpSwapFeePips":"16777216`},
		{"int24 past range", `"lowestTick":"`, `"lowestTick":"8388608`},
		{"negative unsigned", `"pricingReserve":"`, `"pricingReserve":"-`},
		{"word past 2^256", `"priceScale":"`, `"priceScale":"1` + strings.Repeat("0", 78)},
		{"not a number", `"lastUpdateTimestamp":"`, `"lastUpdateTimestamp":"x`},
		{"short address", `"tokenAddress":"0x`, `"tokenAddress":"0x12`},
		{"missing field", `"pausedMask":`, `"pausedMaskX":`},
	} {
		raw := strings.Replace(string(fx.Pre), c.from, c.to, 1)
		require.NotEqual(t, string(fx.Pre), raw, c.name)
		var doc stateDoc
		require.NoError(t, json.Unmarshal([]byte(raw), &doc), c.name)
		_, err := doc.state()
		assert.Error(t, err, c.name)
	}
}

// The simulator quotes only a state the tracker read behind the implementation it ports, with its tokens in the
// pool's order.
func TestNewPoolSimulatorRefuses(t *testing.T) {
	t.Parallel()
	fx := loadChainFixture(t, "ethereum_usdc_usdt_26531378.json")
	p := poolOf(t, fx)
	_, err := NewPoolSimulator(p)
	require.NoError(t, err)

	other := p
	other.Extra = strings.Replace(p.Extra, sdk.ImplementationCodehash, "0x"+strings.Repeat("ab", 32), 1)
	_, err = NewPoolSimulator(other)
	assert.ErrorIs(t, err, ErrUnsupportedImplementation)

	empty := p
	empty.Extra = `{}`
	_, err = NewPoolSimulator(empty)
	assert.ErrorIs(t, err, ErrStateMissing)

	swapped := p
	swapped.Tokens = []*entity.PoolToken{p.Tokens[1], p.Tokens[0]}
	_, err = NewPoolSimulator(swapped)
	assert.ErrorIs(t, err, ErrInvalidToken)
}
