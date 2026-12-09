package litepsm

import (
	"github.com/ethereum/go-ethereum/common"
	"github.com/holiman/uint256"
)

type PSMConfig struct {
	DaiSelector uint32 `json:"daiSelector"`
	IsMint      bool   `json:"isMint"`
	// IsUsddPsm: the psm is a vat-based UsddPsm (bsc), whose swaps are bounded by the Vat that the tracker reads.
	IsUsddPsm bool `json:"isUsddPsm"`
}

type StaticExtra struct {
	IsMint   bool            `json:"mint,omitempty"`
	Pocket   *common.Address `json:"poc,omitempty"` // gem holder, if exist
	GemJoin  *common.Address `json:"gJ,omitempty"`  // gemJoin, if different from the (inner) psm
	InnerPsm *common.Address `json:"iP,omitempty"`  // wrapped lite psm, which holds the dai
	Dai      *common.Address `json:"dai,omitempty"` // inner psm's dai, if different from this dai
}

type Extra struct {
	TIn  *uint256.Int `json:"tIn,omitempty"`
	TOut *uint256.Int `json:"tOut,omitempty"`
	Vat  *VatState    `json:"vat,omitempty"`
}

// VatState is what UsddPsm.sellGem/buyGem check in the Vat. The dai sits in the Vat, not as an ERC20 balance:
// buyGem joins it into the vat and is bounded by vat.usdd(usddJoin) and the psm urn; sellGem mints it and is bounded
// by the debt ceilings. Balances are [rad], urn and ilk amounts [wad], rate and spot [ray].
type VatState struct {
	JoinBal *uint256.Int `json:"jb"`   // vat.usdd(usddJoin)
	PsmBal  *uint256.Int `json:"pb"`   // vat.usdd(psm)
	UrnInk  *uint256.Int `json:"ink"`  // vat.urns(ilk, psm).ink
	UrnArt  *uint256.Int `json:"art"`  // vat.urns(ilk, psm).art
	IlkArt  *uint256.Int `json:"iArt"` // vat.ilks(ilk).Art
	Rate    *uint256.Int `json:"rate"`
	Spot    *uint256.Int `json:"spot"`
	IlkLine *uint256.Int `json:"line"` // vat.ilks(ilk).line
	Dust    *uint256.Int `json:"dust"`
	Debt    *uint256.Int `json:"debt"`  // vat.debt
	VatLine *uint256.Int `json:"vLine"` // vat.Line

	SellEnabled bool `json:"sell"`  // psm.sellEnabled == 1
	BuyEnabled  bool `json:"buy"`   // psm.buyEnabled == 1
	GemLive     bool `json:"gLive"` // gemJoin.live == 1
	UsddLive    bool `json:"uLive"` // usddJoin.live == 1
	VatLive     bool `json:"vLive"` // vat.live == 1
}

type MetaInfo struct {
	IsBuyGem         bool   `json:"bG,omitempty"`
	TokenDecimalDiff int8   `json:"tDD,omitempty"`
	PrecisionDecimal uint8  `json:"pD,omitempty"`
	ApprovalAddress  string `json:"approvalAddress,omitempty"`
	BlockNumber      uint64 `json:"blockNumber"`
}
