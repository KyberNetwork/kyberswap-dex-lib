package plain

import (
	"testing"

	"github.com/goccy/go-json"
	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
)

// A pool whose static extra lacks APrecision (or sets it to 0) is rejected at construction instead of panicking on
// the first quote.
func TestNewPoolSimulatorRejectsMissingAPrecision(t *testing.T) {
	t.Parallel()
	const base = `{"address":"0xe7a3b38c39f97e977723bd1239c3470702568e7b","exchange":"curve-stable-plain","type":"curve-stable-plain","reserves":["103902458912250371998101","96026429950922739854657","90684626303","289489289998600589912023"],"tokens":[{"address":"0xee586e7eaad39207f0549bc65f19e336942c992f","decimals":18,"swappable":true},{"address":"0x1a7e4e63778b4f12a199c062f3efdd288afcbce8","decimals":18,"swappable":true},{"address":"0x1abaea1f7c830bd89acc67ec4af516284b1bc33c","decimals":6,"swappable":true}],"extra":"{\"InitialA\":\"1000\",\"FutureA\":\"1000\",\"InitialATime\":0,\"FutureATime\":0,\"SwapFee\":\"4000000\",\"AdminFee\":\"5000000000\"}"}`
	for name, tc := range map[string]struct {
		staticExtra string
		wantErr     error
	}{
		"missing": {`{"LpToken":"0xe7A3b38c39F97E977723bd1239C3470702568e7B"}`, ErrInvalidAPrecision},
		"zero":    {`{"APrecision":"0","LpToken":"0xe7A3b38c39F97E977723bd1239C3470702568e7B"}`, ErrInvalidAPrecision},
		"set":     {`{"APrecision":"100","LpToken":"0xe7A3b38c39F97E977723bd1239C3470702568e7B"}`, nil},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			var ep entity.Pool
			require.NoError(t, json.Unmarshal([]byte(base), &ep))
			ep.StaticExtra = tc.staticExtra
			sim, err := NewPoolSimulator(ep)
			if tc.wantErr != nil {
				require.ErrorIs(t, err, tc.wantErr)
				return
			}
			require.NoError(t, err)
			_, _, err = sim.GetVirtualPrice()
			require.NoError(t, err)
		})
	}
}
