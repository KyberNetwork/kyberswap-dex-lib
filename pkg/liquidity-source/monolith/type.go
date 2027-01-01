package monolith

import "github.com/holiman/uint256"

// StaticExtra holds immutable Lender params. Vault is empty when the PSM has no vault.
// Supported PSM vaults: sUSDS itself (chi/rho/ssr), or a Spark UsdcVault (sUSDC), which holds
// sUSDS and converts USDC through the Sky Lite PSM. Spark vaults set the fields below.
type StaticExtra struct {
	Vault               string       `json:"v,omitempty"`
	SUsds               string       `json:"su,omitempty"`  // Spark: the sUSDS the vault holds
	LitePsm             string       `json:"lp,omitempty"`  // Spark: Sky Lite PSM behind the vault
	Dai                 string       `json:"dai,omitempty"` // Spark: legacy DAI the Lite PSM pays out
	Pocket              string       `json:"pk,omitempty"`  // Spark: Lite PSM USDC pocket
	AssetDecimals       uint8        `json:"d"`
	VaultMinTotalSupply *uint256.Int `json:"min,omitempty"`
	DeployTimestamp     uint64       `json:"t"`
}

type Extra struct {
	FreePsmAssets *uint256.Int `json:"free"`
	Deadline      uint64       `json:"deadline"`

	// PSM vault state, set only when StaticExtra.Vault is set.
	Chi              *uint256.Int `json:"chi,omitempty"`
	Rho              uint64       `json:"rho,omitempty"`
	Ssr              *uint256.Int `json:"ssr,omitempty"`
	VaultTotalSupply *uint256.Int `json:"vts,omitempty"`
	LenderShares     *uint256.Int `json:"shares,omitempty"`

	// Spark vault only: Lite PSM fees (max uint256 = halted), the DAI the Lite PSM can pay for a
	// buy and the USDC in its pocket available for a sell.
	Tin       *uint256.Int `json:"tin,omitempty"`
	Tout      *uint256.Int `json:"tout,omitempty"`
	PsmDai    *uint256.Int `json:"psmDai,omitempty"`
	PsmPocket *uint256.Int `json:"pocket,omitempty"`
}

type Meta struct {
	BlockNumber uint64 `json:"blockNumber"`
}

// SwapInfo carries what UpdateBalance applies: the PSM asset delta (credited on buy,
// debited on sell), the PSM vault share delta (zero without vault) and, for Spark vaults,
// the Lite PSM USDS moved and the USDC moved through its pocket.
type SwapInfo struct {
	IsBuy     bool         `json:"b"`
	Assets    *uint256.Int `json:"a"`
	Shares    *uint256.Int `json:"s"`
	PsmUsds   *uint256.Int `json:"u,omitempty"`
	PsmAssets *uint256.Int `json:"p,omitempty"`
}
