package cl

import (
	"github.com/KyberNetwork/int256"
	"github.com/ethereum/go-ethereum/common"
	"github.com/goccy/go-json"
	"github.com/holiman/uint256"
	"github.com/samber/lo"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	uniswapv3 "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/uniswap/v3"
	tickspkg "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/uniswap/v3/ticks"
	uniswapv4 "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/uniswap/v4"
)

type PoolSwapInfo = uniswapv4.PoolSwapInfo
type SwapInfo = uniswapv4.SwapInfo
type ExtraU256 struct {
	*uniswapv3.ExtraTickU256
	HookExtra json.RawMessage `json:"hX,omitempty"`
	Fees      uint64          `json:"pF,omitempty"`
}

type SubgraphToken struct {
	ID       string `json:"id"`
	Decimals string `json:"decimals"`
}

type SubgraphPool struct {
	ID                 string        `json:"id"`
	Token0             SubgraphToken `json:"token0"`
	Token1             SubgraphToken `json:"token1"`
	Fee                string        `json:"feeTier"`
	Hooks              string        `json:"hooks"`
	Parameters         string        `json:"parameters"`
	CreatedAtTimestamp string        `json:"createdAtTimestamp"`
}

type StaticExtra struct {
	HasSwapPermissions bool           `json:"hsp"`
	IsNative           [2]bool        `json:"0x0"`
	Fee                uint32         `json:"fee"`
	Parameters         string         `json:"params"`
	TickSpacing        uint64         `json:"tS"`
	PoolManagerAddress common.Address `json:"pm"`
	HooksAddress       common.Address `json:"hooks"`
	Permit2Address     common.Address `json:"p2"`
	VaultAddress       common.Address `json:"vault"`
	Multicall3Address  common.Address `json:"m3"`
}

type Extra struct {
	*uniswapv3.Extra
	HookExtra json.RawMessage `json:"hX,omitempty"`
	// Fees (pF) is lpFee<<24 | slot0's packed protocolFee (zeroForOne in its low 12 bits, oneForZero in
	// the next 12), as in uniswap-v4. Set only while the protocol fee is on.
	Fees uint64 `json:"pF,omitempty"`
}

type Slot0Data struct {
	SqrtPriceX96 *uint256.Int `json:"sqrtPriceX96"`
	Tick         int32        `json:"tick"`
	ProtocolFee  uint32       `json:"protocolFee"`
	LpFee        uint32       `json:"lpFee"`
}

type FetchRPCResult struct {
	Liquidity   *uint256.Int        `json:"liquidity"`
	Slot0       Slot0Data           `json:"slot0"`
	TickSpacing uint64              `json:"tickSpacing"`
	Reserves    entity.PoolReserves `json:"reserves,omitempty"`
	SwapFee     uint32              `json:"swapFee"`
	HookExtra   json.RawMessage     `json:"hX,omitempty"`

	// StateBlock is the block R of the multicall that read the slot0 and liquidity, 0 if unknown. The hook
	// reads are pinned at it. The tracker copies it to the Extra.
	tickspkg.TicksBasedStateBlock
}

// toExtra builds the pool's Extra from this fetch and the given ticks. Every writer of the tracked
// Extra goes through it.
func (r *FetchRPCResult) toExtra(ticks []Tick, lensBlock uint64) Extra {
	extra := Extra{
		Extra: &uniswapv3.Extra{
			Liquidity:            r.Liquidity,
			TickSpacing:          r.TickSpacing,
			SqrtPriceX96:         r.Slot0.SqrtPriceX96,
			Tick:                 lo.ToPtr(int(r.Slot0.Tick)),
			Ticks:                ticks,
			LensBlock:            lensBlock,
			TicksBasedStateBlock: r.TicksBasedStateBlock,
		},
		HookExtra: r.HookExtra,
	}
	if r.Slot0.ProtocolFee != 0 {
		extra.Fees = uint64(r.Slot0.LpFee)<<24 | uint64(r.Slot0.ProtocolFee)
	}
	return extra
}

type Tick = uniswapv3.Tick

type PoolMetaInfo struct {
	BlockNumber uint64         `json:"blockNumber"`
	Vault       common.Address `json:"vault"`
	PoolManager common.Address `json:"poolManager"`
	Permit2Addr common.Address `json:"permit2Addr"`
	TokenIn     common.Address `json:"tokenIn"`
	TokenOut    common.Address `json:"tokenOut"`
	Fee         uint32         `json:"fee"`
	Parameters  string         `json:"parameters"`
	HookAddress common.Address `json:"hookAddress"`
	HookData    []byte         `json:"hookData"`
	PriceLimit  *uint256.Int   `json:"priceLimit"`
	SwapFee     uint64         `json:"swapFee"`

	tickspkg.TicksBasedStateBlock
}

type initializeEvent struct {
	Id                          [32]byte
	Currency0, Currency1, Hooks common.Address
	Fee                         uint32
	Parameters                  [32]byte
	SqrtPriceX96                *uint256.Int
	Tick                        int32
}

type modifyLiquidityEvent struct {
	Id, Salt             [32]byte
	Sender               common.Address
	TickLower, TickUpper int32
	LiquidityDelta       int256.Int
}
