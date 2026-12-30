package upshiftvaultv2

import "github.com/holiman/uint256"

// Extra is the state deposit() checks. Valuation is whitelist.getTotalAssetsValuation(externalAssets)
// called by the vault: the denominator of previewDeposit. TotalAssets is vault.getTotalAssets(), the
// total compared with DepositCap; it equals Valuation on HLPe and is net of collectable fees on earnAUSD.
type Extra struct {
	DepositsPaused bool         `json:"p,omitempty"`
	SenderGated    bool         `json:"g,omitempty"`
	Supply         *uint256.Int `json:"s"`
	Valuation      *uint256.Int `json:"v"`
	TotalAssets    *uint256.Int `json:"ta"`
	MaxDeposit     *uint256.Int `json:"md"`
	DepositCap     *uint256.Int `json:"dc"`
	// Redeem is set only when the pool also quotes instantRedeem.
	Redeem *Redeem `json:"r,omitempty"`
}

// Redeem is the state instantRedeem() checks. Idle is the vault's balance of the reference asset.
type Redeem struct {
	Paused    bool         `json:"p,omitempty"`
	KeepFee   bool         `json:"k,omitempty"`
	FeeBps    *uint256.Int `json:"f"`
	MaxAmount *uint256.Int `json:"m"`
	Idle      *uint256.Int `json:"i"`
}

// SwapInfo holds the shares minted (deposit) or burned (redemption). Assets (before the fee) and
// AssetsOut are set on redemption only.
type SwapInfo struct {
	Shares    *uint256.Int `json:"-"`
	Assets    *uint256.Int `json:"-"`
	AssetsOut *uint256.Int `json:"-"`
}

type PoolMeta struct {
	BlockNumber uint64 `json:"blockNumber"`
	IsRedeem    bool   `json:"isRedeem,omitempty"`
}
