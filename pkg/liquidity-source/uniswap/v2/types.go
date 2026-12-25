package uniswapv2

import (
	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/tokentax"
)

// SwapInfo is a taxed swap's pair-side amounts: what the pair receives after the sell tax and sends
// out before the buy tax. The reserves move by them, not by the swapper's amounts.
type SwapInfo = tokentax.Taxed

type ReserveData struct {
	Reserve0           *uint256.Int
	Reserve1           *uint256.Int
	BlockTimestampLast uint32
}

func (d ReserveData) IsZero() bool {
	return d.Reserve0 == nil && d.Reserve1 == nil
}

type Extra struct {
	Fee          uint64 `json:"fee"`
	FeePrecision uint64 `json:"feePrecision"`

	TaxInfo *tokentax.TaxInfo `json:"taxInfo,omitempty"`
}

type StaticExtra struct {
	Router   string `json:"r,omitempty"`
	Selector uint32 `json:"s,omitempty"`
	Gas      int64  `json:"g,omitempty"`
}

type PoolMeta struct {
	Extra
	PoolMetaGeneric
}

type PoolMetaGeneric struct {
	ApprovalAddress string `json:"approvalAddress,omitempty"`
	RouterSelector  uint32 `json:"sel,omitempty"`
	NoFOT           bool   `json:"noFOT,omitempty"`
	BlockNumber     uint64 `json:"blockNumber"`
	// BuyTaxed marks a swap whose output token takes a transfer tax on leaving the pool: the quote
	// is the output net of it, while the pool pays out the gross. An encoder must not read the
	// difference as positive slippage.
	BuyTaxed bool `json:"buyTaxed,omitempty"`
}
