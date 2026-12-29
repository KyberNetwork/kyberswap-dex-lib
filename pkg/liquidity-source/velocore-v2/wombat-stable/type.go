package wombatstable

import (
	"github.com/holiman/uint256"

	"github.com/ethereum/go-ethereum/common"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
)

type Metadata struct {
	Offset int `json:"offset"`
}

type Meta struct {
	Vault       string            `json:"vault"`
	Wrappers    map[string]string `json:"wrappers"`
	BlockNumber uint64            `json:"blockNumber"`
}

// SwapInfo.PaidOut is what leaves the pool: the amount out plus the fee.
type SwapInfo struct {
	PaidOut *uint256.Int `json:"paidOut"`
}

type Gas struct {
	SwapNoConvert  int64
	SwapConvertIn  int64
	SwapConvertOut int64
}

type Extra struct {
	Amp             *uint256.Int            `json:"amp"`
	Fee1e18         *uint256.Int            `json:"fee1e18"`
	LpTokenBalances map[string]*uint256.Int `json:"lpTokenBalances"`
	TokenInfo       map[string]tokenInfo    `json:"tokenInfo"`
}

type StaticExtra struct {
	Vault    string            `json:"vault"`
	Wrappers map[string]string `json:"wrappers"`
}

type tokenInfo struct {
	IndexPlus1 uint8          `json:"indexPlus1"`
	Scale      uint8          `json:"scale"`
	Gauge      common.Address `json:"-"`
}

type poolData struct {
	Tokens          []*entity.PoolToken
	PoolReserves    entity.PoolReserves
	Amp             *uint256.Int
	Fee1e18         *uint256.Int
	LpTokenBalances map[string]*uint256.Int
}

// rpc

type poolDataResp struct {
	Data struct {
		Pool           common.Address
		PoolType       string
		LpTokens       []common.Hash
		MintedLPTokens []*uint256.Int
		ListedTokens   []common.Hash
		Reserves       []*uint256.Int
		PoolParams     []byte
	}
}
