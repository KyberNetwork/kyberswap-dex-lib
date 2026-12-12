// Package pancakev2 implements the BSC PancakeV2 UniswapV2FeeAggregator hook adapter for Uniswap v4.
package pancakev2

import (
	"context"
	"errors"
	"math/big"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	uniswapv4 "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/uniswap/v4"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/big256"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/valueobject"
)

const (
	pipsDenominator       = 1_000_000
	maxAuthorFeePips      = 500
	pairFeeDenominator    = 10_000
	protocolFeeMultiplier = 25
	refreshInterval       = time.Minute
	// Measured v4 PoolManager swap through UniswapV2FeeAggregator (take + sync + pair.swap + settle + mint).
	// The v4 simulator adds DefaultGas.BaseGas on top of BeforeSwapResult.Gas.
	baseGas = 195_000
)

var (
	HookAddress = common.HexToAddress("0x3F9D7E91F1883058B44287c9c2d3EC0009982888")

	ErrInvalidAmount         = errors.New("pancake-v2: invalid swap amount")
	ErrInvalidState          = errors.New("pancake-v2: invalid or missing pool state")
	ErrInsufficientLiquidity = errors.New("pancake-v2: insufficient liquidity")
)

type swapState struct {
	Reserves [2]uint256.Int `json:"r"`
}

type Extra struct {
	Pair             common.Address `json:"p"`
	State            swapState      `json:"s"`
	FeePips          uint32         `json:"f"`
	PairFeeNumerator uint16         `json:"n"`
	ProtocolFee      [2]uint32      `json:"pf,omitempty"`
}

type Hook struct {
	uniswapv4.BaseHook `json:"-"`
	Extra
}

var _ = uniswapv4.RegisterHooksFactory(func(param *uniswapv4.HookParam) uniswapv4.Hook {
	h := &Hook{BaseHook: uniswapv4.BaseHook{Exchange: valueobject.ExchangeUniswapV4PancakeV2}}
	if param.Cfg != nil && param.Cfg.ChainID == valueobject.ChainIDBSC {
		var extra Extra
		if param.HookExtra.Unmarshal(&extra) == nil {
			h.Extra = extra
		}
	}
	return h
}, HookAddress)

func (h *Hook) AllowEmptyTicks() bool           { return true }
func (h *Hook) TracksActivity()                 {}
func (h *Hook) LivenessInterval() time.Duration { return refreshInterval }

func (h *Hook) NextTrackAt(param *uniswapv4.HookParam) int64 {
	// Direct PancakeV2 pair swaps change reserves without logging against the v4 pool.
	return param.TrackedAt + int64(refreshInterval/time.Second)
}

func (h *Hook) GetReserves(context.Context, *uniswapv4.HookParam) (entity.PoolReserves, error) {
	return entity.PoolReserves{h.State.Reserves[0].Dec(), h.State.Reserves[1].Dec()}, nil
}

func (h *Hook) BeforeSwap(params *uniswapv4.BeforeSwapParams) (*uniswapv4.BeforeSwapResult, error) {
	if params == nil || params.AmountSpecified == nil || params.AmountSpecified.Sign() <= 0 {
		return nil, ErrInvalidAmount
	}
	var amount uint256.Int
	if amount.SetFromBig(params.AmountSpecified) || amount.BitLen() > 112 {
		return nil, ErrInvalidAmount
	}

	gas := baseGas - uniswapv4.DefaultGas.BaseGas

	if params.CalcOut {
		out, state, err := h.quoteExactIn(params.ZeroForOne, amount)
		if err != nil {
			return nil, err
		}
		delta := out.ToBig()
		return &uniswapv4.BeforeSwapResult{
			DeltaSpecified:   amount.ToBig(),
			DeltaUnspecified: delta.Neg(delta),
			Gas:              gas,
			SwapInfo:         state,
		}, nil
	}

	in, state, err := h.quoteExactOut(params.ZeroForOne, amount)
	if err != nil {
		return nil, err
	}
	spec := amount.ToBig()
	return &uniswapv4.BeforeSwapResult{
		DeltaSpecified:   spec.Neg(spec),
		DeltaUnspecified: in.ToBig(),
		Gas:              gas,
		SwapInfo:         state,
	}, nil
}

func (h *Hook) UpdateBalance(info any) {
	if state, ok := info.(swapState); ok {
		h.State = state
	}
}

func (h *Hook) CloneState() uniswapv4.Hook {
	clone := *h
	return &clone
}

func (h *Hook) PoolState() uniswapv4.HookPoolState {
	// The v4 shell is initialized at 1:1 with no native liquidity; its price never moves.
	return uniswapv4.HookPoolState{
		Reserves:     [2]*big.Int{h.State.Reserves[0].ToBig(), h.State.Reserves[1].ToBig()},
		SqrtPriceX96: *big256.U2Pow96,
	}
}
