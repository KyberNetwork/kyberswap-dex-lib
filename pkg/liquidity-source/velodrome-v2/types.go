package velodromev2

import (
	"math/big"

	"github.com/ethereum/go-ethereum/common"
	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/tokentax"
)

type PoolStaticExtra struct {
	FeePrecision uint64       `json:"feePrecision"`
	Decimal0     *uint256.Int `json:"decimal0"`
	Decimal1     *uint256.Int `json:"decimal1"`
	Stable       bool         `json:"stable"`
}

type PoolExtra struct {
	IsPaused bool   `json:"isPaused"`
	Fee      uint64 `json:"fee"`
	// TaxInfo (tT) is the transfer tax a token charges against the pool, as tokentax.Track measured
	// it; nil when not tracked (Config.TokenTax off) or never probed.
	TaxInfo *tokentax.TaxInfo `json:"tT,omitempty"`
}

// SwapInfo is a taxed swap's pool-side amounts (tokentax.Taxed): the reserves move by them, not by
// the swapper's. An untaxed swap has none.
type SwapInfo struct {
	Fee               *pool.TokenAmount `json:"-"`
	EffectiveAmountIn *uint256.Int      `json:"-"`
	GrossAmountOut    *uint256.Int      `json:"-"`
}

type PoolMeta struct {
	Fee          uint64 `json:"fee"`
	FeePrecision uint64 `json:"feePrecision"`
	BlockNumber  uint64 `json:"blockNumber"`
	// BuyTaxed marks a swap whose output token takes a transfer tax on leaving the pool: the quote
	// is the output net of it, while the pool pays out the gross. An encoder must not read the
	// difference as positive slippage.
	BuyTaxed bool `json:"buyTaxed,omitempty"`
}

type PoolMetadata struct {
	Dec0 *big.Int
	Dec1 *big.Int
	R0   *big.Int
	R1   *big.Int
	St   bool
	T0   common.Address
	T1   common.Address
}

type ReserveData struct {
	Reserve0 *big.Int
	Reserve1 *big.Int
}

func (d ReserveData) IsZero() bool {
	return d.Reserve0 == nil && d.Reserve1 == nil
}

type GetReservesResult struct {
	Reserve0           *big.Int
	Reserve1           *big.Int
	BlockTimestampLast *big.Int
}

type PoolFactoryData struct {
	AllPairsLength *big.Int
	IsPaused       bool
}
