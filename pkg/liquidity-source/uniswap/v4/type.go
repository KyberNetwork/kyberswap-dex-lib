package uniswapv4

import (
	"github.com/KyberNetwork/int256"
	"github.com/ethereum/go-ethereum/common"
	"github.com/goccy/go-json"
	"github.com/holiman/uint256"
	"github.com/samber/lo"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	uniswapv3 "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/uniswap/v3"
	tickspkg "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/uniswap/v3/ticks"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/tokentax"
)

type PoolSwapInfo = uniswapv3.SwapInfo

type SwapInfo struct {
	PoolSwapInfo
	HookSwapInfo any
	// FewReserve is the underlying balance left in the unwrapped Few token's contract after this
	// swap, nil when the swap unwraps nothing; FewIdx is that Few token's pool index.
	FewReserve *uint256.Int `json:"-"`
	FewIdx     int          `json:"-"`
	// Taxed is the PoolManager-side amounts of a swap that a token's transfer tax makes differ from
	// the swapper's (see TaxInfo): what settle credited, net of sell tax, and what take paid out,
	// before buy tax. nil when no tax applies.
	tokentax.Taxed `json:"-"`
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
	TickSpacing        string        `json:"tickSpacing"`
	Hooks              string        `json:"hooks"`
	CreatedAtTimestamp string        `json:"createdAtTimestamp"`
}

type StaticExtra struct {
	IsNative               [2]bool        `json:"0x0"`
	Fee                    uint32         `json:"fee"`
	TickSpacing            int32          `json:"tS"`
	HooksAddress           common.Address `json:"hooks"`
	UniversalRouterAddress common.Address `json:"uR"`
	Permit2Address         common.Address `json:"pm2"`
	Multicall3Address      common.Address `json:"mc3"`
	// PoolManager is set only for forks with their own PoolManager; nil means PoolManager[chainID].
	PoolManager *common.Address `json:"pM,omitempty"`
}

type Extra struct {
	*uniswapv3.Extra
	HookExtra json.RawMessage `json:"hX,omitempty"`
	// TrackedAt (lv) is the unix time the tracker last confirmed the pool's state, kept outside hX
	// so hX stays pure chain state. Only HookWithLiveness hooks carry it.
	TrackedAt int64 `json:"lv,omitempty"`
	// FewReserves (fwR), aligned with token order, is the underlying balance held by each
	// Few-wrapped pool token's contract: FewWrappedToken.unwrapTo pays out of that balance alone,
	// so it caps how much of the token can be unwrapped. Set only for pools holding a Few token.
	FewReserves []*uint256.Int `json:"fwR,omitempty"`
	// Fees (pF) is slot0 bits 184..231 as packed on-chain: lpFee<<24 | protocolFee, where protocolFee
	// holds the zeroForOne fee in its low 12 bits and the oneForZero fee in the next 12. Set only
	// while the protocol fee is on. entity.Pool.SwapFee stays the zeroForOne-combined fee, so a
	// reader unaware of pF still quotes the zeroForOne direction exactly.
	Fees uint64 `json:"pF,omitempty"`
	// TaxInfo (tT) is the transfer tax a token of the pool charges against the PoolManager, as the
	// tracker's probe measured it, with when to probe it again; nil when not tracked
	// (Config.TokenTax off) or never probed.
	TaxInfo *tokentax.TaxInfo `json:"tT,omitempty"`
}

type ExtraU256 struct {
	*uniswapv3.ExtraTickU256
	HookExtra   json.RawMessage   `json:"hX,omitempty"`
	TrackedAt   int64             `json:"lv,omitempty"`
	FewReserves []*uint256.Int    `json:"fwR,omitempty"`
	Fees        uint64            `json:"pF,omitempty"`
	TaxInfo     *tokentax.TaxInfo `json:"tT,omitempty"`
}

type Slot0Data struct {
	SqrtPriceX96 *uint256.Int `json:"sqrtPriceX96"`
	Tick         *int32       `json:"tick"`
	ProtocolFee  uint32       `json:"protocolFee"`
	LpFee        uint32       `json:"lpFee"`
}

type FetchRPCResult struct {
	Liquidity   *uint256.Int        `json:"l"`
	Slot0       Slot0Data           `json:"s0"`
	TickSpacing int32               `json:"tS"`
	Reserves    entity.PoolReserves `json:"rs"`
	SwapFee     uint32              `json:"swapFee"`
	HookExtra   json.RawMessage     `json:"hX,omitempty"`
	TrackedAt   int64               `json:"lv,omitempty"`
	FewReserves []*uint256.Int      `json:"fwR,omitempty"`
	TaxInfo     *tokentax.TaxInfo   `json:"tT,omitempty"`
	// LensBlock is the block the ticks were last read whole at through the lens, 0 if never.
	LensBlock uint64 `json:"-"`
	// staticExtra is the pool's StaticExtra the fetch read, for the tax probe.
	staticExtra StaticExtra
	// StateBlock is the block R the slot0/liquidity read ran at, 0 under eth_call overrides. Hook
	// state is read at R only by hooks that pass HookParam.BlockNumber to their calls. ToExtra copies
	// it to the Extra.
	tickspkg.TicksBasedStateBlock
}

// ToExtra builds the pool's Extra from this fetch and the given ticks. Every
// writer of the tracked Extra goes through it, so a field added here reaches
// all of them.
func (r *FetchRPCResult) ToExtra(ticks []Tick) Extra {
	extra := Extra{
		Extra: &uniswapv3.Extra{
			TickSpacing:          uint64(r.TickSpacing),
			Ticks:                ticks,
			LensBlock:            r.LensBlock,
			TicksBasedStateBlock: r.TicksBasedStateBlock,
		},
		HookExtra:   r.HookExtra,
		TrackedAt:   r.TrackedAt,
		FewReserves: r.FewReserves,
		TaxInfo:     r.TaxInfo,
	}
	extra.Liquidity = r.Liquidity
	extra.SqrtPriceX96 = r.Slot0.SqrtPriceX96
	if r.Slot0.Tick != nil {
		extra.Tick = lo.ToPtr(int(*r.Slot0.Tick))
	}
	if r.Slot0.ProtocolFee != 0 {
		extra.Fees = uint64(r.Slot0.LpFee)<<24 | uint64(r.Slot0.ProtocolFee)
	}
	return extra
}

type TicksResp struct {
	LiquidityGross *uint256.Int
	LiquidityNet   *int256.Int
}

type Tick = uniswapv3.Tick

type PoolMetaInfo struct {
	BlockNumber uint64         `json:"blockNumber"`
	Router      common.Address `json:"router"`
	Permit2Addr common.Address `json:"permit2Addr"`
	TokenIn     common.Address `json:"tokenIn"`
	TokenOut    common.Address `json:"tokenOut"`
	Fee         uint32         `json:"fee"`
	TickSpacing int32          `json:"tickSpacing"`
	HookAddress common.Address `json:"hookAddress"`
	HookData    []byte         `json:"hookData"`
	PriceLimit  *uint256.Int   `json:"priceLimit"`
	// PoolManager is the pool's manager (own, else PoolManager[chainID]); omitted when unknown.
	PoolManager *common.Address `json:"manager,omitempty"`

	TokenWrapMetadata *TokenWrapMetadata `json:"tokenWrapMetadata,omitempty"`

	// BuyTaxed marks a swap whose output token takes a transfer tax on leaving the pool: the quote
	// is the output net of it, while the pool pays out the gross. An encoder must not read the
	// difference as positive slippage.
	BuyTaxed bool `json:"buyTaxed,omitempty"`

	tickspkg.TicksBasedStateBlock
}

type TokenWrapMetadata struct {
	WrapInfo   *WrapInfo `json:"wrapInfo,omitempty"`
	UnwrapInfo *WrapInfo `json:"unwrapInfo,omitempty"`
}

func (t *TokenWrapMetadata) ShouldWrap() bool {
	return t != nil && t.WrapInfo != nil
}

func (t *TokenWrapMetadata) ShouldUnwrap() bool {
	return t != nil && t.UnwrapInfo != nil
}

type WrapInfo struct {
	TokenIn     string `json:"tokenIn,omitempty"`
	TokenOut    string `json:"tokenOut,omitempty"`
	HookAddress string `json:"hookAddress,omitempty"`
	PoolAddress string `json:"poolAddress,omitempty"`
	TickSpacing int32  `json:"tickSpacing,omitempty"`
	Fee         uint32 `json:"fee,omitempty"`
	HookData    []byte `json:"hookData,omitempty"`
}

type PoolKey struct {
	Currency0   common.Address
	Currency1   common.Address
	Fee         uint32 // uint24
	TickSpacing int32  // int24
	Hooks       common.Address
}

type initializeEvent struct {
	Id                          [32]byte
	Currency0, Currency1, Hooks common.Address
	Fee                         uint32
	TickSpacing, Tick           int32
	SqrtPriceX96                *uint256.Int
}

type modifyLiquidityEvent struct {
	Id, Salt             [32]byte
	Sender               common.Address
	TickLower, TickUpper int32
	LiquidityDelta       int256.Int
}
