package monolith

import "github.com/holiman/uint256"

// StaticExtra holds immutable Lender params. Vault is empty when the PSM has no vault.
// Only the sUSDS-style (chi/rho/ssr) PSM vault is supported.
type StaticExtra struct {
	Vault               string       `json:"v,omitempty"`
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
}

type Meta struct {
	BlockNumber uint64 `json:"blockNumber"`
}

// SwapInfo carries what UpdateBalance applies: the PSM asset delta (credited on buy,
// debited on sell) and the PSM vault share delta (zero without vault).
type SwapInfo struct {
	IsBuy  bool         `json:"b"`
	Assets *uint256.Int `json:"a"`
	Shares *uint256.Int `json:"s"`
}
