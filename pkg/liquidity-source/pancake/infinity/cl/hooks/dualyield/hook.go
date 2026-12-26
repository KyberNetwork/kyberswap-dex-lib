// Package dualyield models DualYieldHook: each pool's LP funds sit in a per-pool vault, and beforeSwap adds the
// vault's buckets as CL positions which afterSwap removes. The hook takes no delta and overrides no fee, so a swap
// is a plain CL swap over the buckets that reverts if it ends outside their range.
package dualyield

import (
	"cmp"
	"context"
	"errors"
	"math/big"
	"slices"

	"github.com/KyberNetwork/ethrpc"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/goccy/go-json"
	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/pancake/infinity/cl"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/pancake/infinity/shared"
	uniswapv4 "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/uniswap/v4"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/valueobject"
)

var (
	ErrInflowPaused     = errors.New("dualyield: swaps are paused, the pool is not seeded or a swap would need more gas than GasLimit gives")
	ErrPriceOutsideBand = errors.New("dualyield: swap ends outside the bucket range")
)

var _ = cl.RegisterHooksFactory(func(param *cl.HookParam) cl.Hook {
	h := &Hook{BaseHook: cl.NewBaseHook(valueobject.ExchangePancakeInfinityCLDualYield, param)}
	if len(param.HookExtra) > 0 {
		_ = json.Unmarshal(param.HookExtra, &h.Extra)
	}
	return h
}, common.HexToAddress("0x8BE8c1eE2a0A401e89d681c4Db05DA60e49F2BAC"))

type Hook struct {
	*cl.BaseHook
	Extra
}

type Bucket struct {
	TickLower int      `json:"l"`
	TickUpper int      `json:"u"`
	Liquidity *big.Int `json:"L"`
}

type Extra struct {
	Buckets     []Bucket `json:"b,omitempty"` // only those with liquidity
	Paused      bool     `json:"p,omitempty"`
	ProtocolFee uint32   `json:"pf,omitempty"`
	LpFee       uint32   `json:"lf,omitempty"`
}

type bucketRPC struct {
	TickLower *big.Int
	TickUpper *big.Int
	L         *big.Int
}

func (h *Hook) Track(ctx context.Context, param *cl.HookParam) ([]byte, error) {
	poolID := common.HexToHash(param.Pool.Address)
	hookAddress := hexutil.Encode(param.HookAddress[:])

	var (
		vault        common.Address
		globalPaused bool
		slot0        cl.Slot0Data
	)
	if _, err := param.RpcClient.NewRequest().SetContext(ctx).SetBlockNumber(param.BlockNumber).AddCall(&ethrpc.Call{
		ABI: hookABI, Target: hookAddress, Method: "poolVaultOf", Params: []any{poolID},
	}, []any{&vault}).AddCall(&ethrpc.Call{
		ABI: hookABI, Target: hookAddress, Method: "globalInflowPaused",
	}, []any{&globalPaused}).AddCall(&ethrpc.Call{
		ABI:    shared.CLPoolManagerABI,
		Target: param.Cfg.CLPoolManagerAddress,
		Method: shared.CLPoolManagerMethodGetSlot0,
		Params: []any{poolID},
	}, []any{&slot0}).Aggregate(); err != nil {
		return nil, err
	}

	var (
		buckets     []bucketRPC
		totalShares *big.Int
		paused      bool
		moveGas     uint32
		deferred    *big.Int
		vaultHex    = hexutil.Encode(vault[:])
	)
	if _, err := param.RpcClient.NewRequest().SetContext(ctx).SetBlockNumber(param.BlockNumber).AddCall(&ethrpc.Call{
		ABI: vaultABI, Target: vaultHex, Method: "buckets",
	}, []any{&buckets}).AddCall(&ethrpc.Call{
		ABI: vaultABI, Target: vaultHex, Method: "totalShares",
	}, []any{&totalShares}).AddCall(&ethrpc.Call{
		ABI: vaultABI, Target: vaultHex, Method: "inflowPaused",
	}, []any{&paused}).AddCall(&ethrpc.Call{
		ABI: vaultABI, Target: vaultHex, Method: "yieldMoveGas",
	}, []any{&moveGas}).AddCall(&ethrpc.Call{
		ABI: vaultABI, Target: vaultHex, Method: "deferredMask",
	}, []any{&deferred}).Aggregate(); err != nil {
		return nil, err
	}

	// With positions deferred, the next swap first releases them and runs up to 4 more yield moves, which GasLimit
	// does not cover.
	h.Extra = Extra{
		Paused: globalPaused || paused || totalShares.Sign() == 0 ||
			cmp.Or(moveGas, defaultMoveGas) > maxYieldMoveGas || deferred.Sign() != 0,
		ProtocolFee: slot0.ProtocolFee,
		LpFee:       slot0.LpFee,
	}
	for _, b := range buckets {
		if b.L.Sign() > 0 {
			h.Buckets = append(h.Buckets, Bucket{int(b.TickLower.Int64()), int(b.TickUpper.Int64()), b.L})
		}
	}
	return json.Marshal(h.Extra)
}

// Ticks turns the buckets, which may overlap, into the CL ticks and active liquidity they make.
func (h *Hook) Ticks(tick int) (*big.Int, []cl.Tick) {
	liquidity := new(big.Int)
	byIndex := make(map[int]cl.Tick, 2*len(h.Buckets))
	add := func(index int, gross *big.Int, upper bool) {
		t, ok := byIndex[index]
		if !ok {
			t = cl.Tick{Index: index, LiquidityGross: new(big.Int), LiquidityNet: new(big.Int)}
			byIndex[index] = t
		}
		t.LiquidityGross.Add(t.LiquidityGross, gross)
		if upper {
			t.LiquidityNet.Sub(t.LiquidityNet, gross)
		} else {
			t.LiquidityNet.Add(t.LiquidityNet, gross)
		}
	}
	for _, b := range h.Buckets {
		add(b.TickLower, b.Liquidity, false)
		add(b.TickUpper, b.Liquidity, true)
		if b.TickLower <= tick && tick < b.TickUpper {
			liquidity.Add(liquidity, b.Liquidity)
		}
	}
	ticks := make([]cl.Tick, 0, len(byIndex))
	for _, t := range byIndex {
		ticks = append(ticks, t)
	}
	slices.SortFunc(ticks, func(a, b cl.Tick) int { return a.Index - b.Index })
	return liquidity, ticks
}

func (h *Hook) BeforeSwap(params *cl.BeforeSwapParams) (*cl.BeforeSwapResult, error) {
	if h.Paused {
		return nil, ErrInflowPaused
	}

	protocolFee := h.ProtocolFee >> 12
	if params.ZeroForOne {
		protocolFee = h.ProtocolFee & 0xfff
	}

	// The router's price limit is the far edge of the range, so the hook adds every bucket not yet behind the price.
	var reached int64
	for _, b := range h.Buckets {
		if params.ZeroForOne && b.TickLower <= params.Tick || !params.ZeroForOne && b.TickUpper > params.Tick {
			reached++
		}
	}

	return &cl.BeforeSwapResult{
		DeltaSpecified:   new(uint256.Int),
		DeltaUnspecified: new(uint256.Int),
		SwapFee:          uniswapv4.CalculateSwapFee(uniswapv4.FeeAmount(protocolFee), uniswapv4.FeeAmount(h.LpFee)),
		Gas:              baseGas + reached*bucketGas,
	}, nil
}

// AfterSwap mirrors the hook's PriceOutsideTable revert: input left over means the price reached the range edge.
func (h *Hook) AfterSwap(params *cl.AfterSwapParams) (*cl.AfterSwapResult, error) {
	if params.RemainingAmountIn != nil && !params.RemainingAmountIn.IsZero() {
		return nil, ErrPriceOutsideBand
	}
	return &cl.AfterSwapResult{HookFee: new(uint256.Int)}, nil
}
