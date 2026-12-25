package flooramm

import (
	"math/big"

	floorv2 "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/floor-amm/math/v2"
)

// StaticExtra is what never changes for a launch.
type StaticExtra struct {
	FloorAmm string `json:"floorAmm"`
	LaunchID uint64 `json:"launchId"`
	IsNative bool   `json:"isNative"`
}

// Extra is the tracker's snapshot of a launch: its book, as `launchBook` returns it, in golden/v2's book_json.
type Extra struct {
	Book floorv2.Book `json:"book"`
}

// SwapInfo is the trade's receipt and the book after it (UpdateBalance consumes it, never recomputes).
type SwapInfo struct {
	IsBuy    bool   `json:"isBuy"`
	LaunchID uint64 `json:"launchId"`
	FloorAmm string `json:"floorAmm"`
	// Refund: the part of a buy the book did not take (an ERC-20 quote is never pulled for it).
	Refund string `json:"refund,omitempty"`

	after *floorv2.Book
}

// MetaInfo: what the executor needs.
type MetaInfo struct {
	IsBuy       bool   `json:"isBuy"`
	BlockNumber uint64 `json:"blockNumber"`
	FloorAmm    string `json:"floorAmm"`
	LaunchID    uint64 `json:"launchId"`
	IsNative    bool   `json:"isNative"`
}

// quoteEntry is the registry's QuoteEntry (quoteEntry(token)).
type quoteEntry struct {
	Listed      bool
	Enabled     bool
	Decimals    uint8
	CreateFee   *big.Int
	UsdCentsX64 *big.Int
	Launches    uint64
	UpdatedAt   uint64
}

// quoteEntryOut wraps quoteEntry's one tuple output (go-ethereum copies a single output into a struct's first field).
type quoteEntryOut struct {
	Entry quoteEntry
}

// quoteVetted is the lister's policy: a launch is listed as a pool only when its quote is in the registry. An unlisted
// quote is any ERC-20 its creator priced; nothing has vetted its transfer behaviour, so such a launch is not routed
// unless routeUnlisted is set.
func quoteVetted(entry *quoteEntry, routeUnlisted bool) bool {
	return routeUnlisted || (entry != nil && entry.Listed)
}
