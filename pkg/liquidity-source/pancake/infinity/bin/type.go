package bin

import (
	"github.com/KyberNetwork/int256"
	"github.com/ethereum/go-ethereum/common"
	"github.com/holiman/uint256"
)

type SubgraphToken struct {
	ID       string `json:"id"`
	Decimals string `json:"decimals"`
}

type SubgraphPool struct {
	ID         string        `json:"id"`
	TokenX     SubgraphToken `json:"tokenX"`
	TokenY     SubgraphToken `json:"tokenY"`
	Hooks      string        `json:"hooks"`
	Parameters string        `json:"parameters"`
	Timestamp  string        `json:"timestamp"`
	BaseFeePct string        `json:"baseFeePct"`
}

type StaticExtra struct {
	HasSwapPermissions bool           `json:"hsp"`
	Fee                uint32         `json:"fee"`
	IsNative           [2]bool        `json:"0x0"`
	Parameters         string         `json:"params"`
	BinStep            uint16         `json:"bs"`
	PoolManagerAddress common.Address `json:"pm"`
	HooksAddress       common.Address `json:"hooks"`
	Permit2Address     common.Address `json:"p2"`
	VaultAddress       common.Address `json:"vault"`
	Multicall3Address  common.Address `json:"m3"`
}

type Slot0Data struct {
	ActiveId    uint32 `json:"activeId"`
	ProtocolFee uint32 `json:"protocolFee"`
	LpFee       uint32 `json:"lpFee"`
}

type FetchRPCResult struct {
	Slot0       Slot0Data `json:"slot0"`
	SwapFee     uint64    `json:"swapFee"`
	HookSwapFee uint32    `json:"-"`
	BlockNumber uint64    `json:"-"`
}

type BinResp struct {
	BinReserveX  *uint256.Int
	BinReserveY  *uint256.Int
	BinLiquidity *uint256.Int
	TotalShares  *uint256.Int
}

type Extra struct {
	ProtocolFee uint32 `json:"protocolFee"`
	ActiveBinID uint32 `json:"activeBinId"`
	Bins        []Bin  `json:"bins"`
	HookSwapFee uint32 `json:"hsf,omitempty"` // SwapFeeHook fee in pips
}

type PoolMetaInfo struct {
	Vault       common.Address `json:"vault"`
	PoolManager common.Address `json:"poolManager"`
	Permit2Addr common.Address `json:"permit2Addr"`
	TokenIn     common.Address `json:"tokenIn"`
	TokenOut    common.Address `json:"tokenOut"`
	Fee         uint32         `json:"fee"`
	Parameters  string         `json:"parameters"`
	HookAddress common.Address `json:"hookAddress"`
	HookData    []byte         `json:"hookData"`
	SwapFee     uint64         `json:"swapFee"`
	BlockNumber uint64         `json:"blockNumber"`
}

type SwapInfo struct {
	NewActiveID        uint32              `json:"-"`
	BinsReserveChanges []binReserveChanges `json:"-"`
}

type Reserve struct {
	ReserveX *uint256.Int
	ReserveY *uint256.Int
}

type SubgraphBin struct {
	BinID    int32  `json:"binId"`
	ReserveX string `json:"reserveX"`
	ReserveY string `json:"reserveY"`
}

type LBPair struct {
	ID       string        `json:"id"`
	TokenX   SubgraphToken `json:"tokenX"`
	TokenY   SubgraphToken `json:"tokenY"`
	ReserveX string        `json:"reserveX"`
	ReserveY string        `json:"reserveY"`
	Bins     []SubgraphBin `json:"bins"`
}

type swapResult struct {
	Amount             *uint256.Int
	Fee                *uint256.Int
	NewActiveID        uint32
	BinsReserveChanges []binReserveChanges
}

type initializeEvent struct {
	Id                          [32]byte
	Currency0, Currency1, Hooks common.Address
	Fee                         uint32
	Parameters                  [32]byte
	ActiveId                    uint32
}

type swapEvent struct {
	Id               [32]byte
	Sender           common.Address
	Amount0, Amount1 int256.Int
	ActiveId, Fee    uint32
	ProtocolFee      uint16
}

// mintBurnEvent is the pool manager's Mint or Burn; only Mint has the two fee words.
type mintBurnEvent struct {
	Id, Salt             [32]byte
	Sender               common.Address
	Ids                  []uint256.Int
	Amounts              [][32]byte
	CompositionFeeAmount [32]byte
	FeeAmountToProtocol  [32]byte
}
