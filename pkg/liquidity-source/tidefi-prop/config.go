package tidefiprop

import (
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/valueobject"
)

// Config is the per-dex-id configuration. TideFi is a single fixed contract
// backing every pair (not a per-pair router/lens); the supported token set
// is discovered from the Taker API's tidefi_markets message rather than
// on-chain -- see pools_list_updater.go.
type Config struct {
	DexID   string              `json:"dexId"`
	ChainID valueobject.ChainID `json:"chainId"`

	// Address is the TideFi swapper contract: both the source of quote()
	// and the swap entrypoint the executor calls.
	Address string `json:"address"`

	// Vault is the TideFi interface contract Address forwards to. Despite the
	// name it holds no funds: reserves are the token balances of the engine
	// its getEngine() returns, which TideFi can repoint at any time.
	Vault string `json:"vault"`

	// TakerAPIURL is the Taker API websocket endpoint; AuthToken is its
	// bearer token. Both are provisioned per-integrator by TideFi at
	// onboarding (see docs.ulmomarkets.com/tidefi_propamm.html#taker-api),
	// not derivable or public.
	TakerAPIURL string `json:"takerApiUrl"`
	AuthToken   string `json:"authToken"`

	// Tokens, when set, replaces Taker API discovery with a static token
	// list, for chains where the Taker API isn't reachable from our cluster.
	Tokens []string `json:"tokens"`

	Buffer int64 `json:"buffer"`
}
