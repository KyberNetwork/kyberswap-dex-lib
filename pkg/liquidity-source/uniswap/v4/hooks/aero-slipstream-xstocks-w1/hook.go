// Package aeroslipstreamxstocksw1 implements the Base Aerodrome Slipstream
// tokenized equities (xStocks) aggregator hook adapter for Uniswap v4.
package aeroslipstreamxstocksw1

import (
	"context"
	"errors"
	"math/big"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	uniswapv3 "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/uniswap/v3"
	uniswapv4 "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/uniswap/v4"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/big256"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/valueobject"
)

const (
	pipsDenominator       = 1_000_000
	maxAuthorFeePips      = 2500
	protocolFeeMultiplier = 25
	refreshInterval       = time.Minute
	bitmapBatchSize       = 512
	ticksBatchSize        = 128

	// Measured/estimated v4 PoolManager swap through AeroSlipstreamAggregator
	// (take + sync + CLPool.swap + settle + mint). The v4 simulator adds DefaultGas.BaseGas.
	baseGas           = 280_000
	crossTickGas      = 32_000
	crossEmptyWordGas = 10_000
)

var (
	HookAddress = common.HexToAddress("0x146745D9Bb065a93A5428DEF98da247e942d2888")

	ErrInvalidAmount         = errors.New("aero-slipstream-xstocks-w1: invalid swap amount")
	ErrInvalidState          = errors.New("aero-slipstream-xstocks-w1: invalid or missing pool state")
	ErrInsufficientLiquidity = errors.New("aero-slipstream-xstocks-w1: insufficient liquidity")
)

type swapState struct {
	SqrtPriceX96 uint256.Int    `json:"p"`
	Liquidity    uint256.Int    `json:"l"`
	Tick         int            `json:"tk"`
	Reserves     [2]uint256.Int `json:"r"`
}

type Extra struct {
	Pool        common.Address       `json:"p"`
	State       swapState            `json:"s"`
	Fee         uint32               `json:"f"`
	FeePips     uint32               `json:"af"`
	TickSpacing int                  `json:"ts"`
	Ticks       []uniswapv3.TickU256 `json:"t"`
	ProtocolFee [2]uint32            `json:"pf,omitempty"`
}

type Hook struct {
	uniswapv4.BaseHook `json:"-"`
	Extra
	tickSqrtPrices []uint256.Int `json:"-"`
}

var _ = uniswapv4.RegisterHooksFactory(func(param *uniswapv4.HookParam) uniswapv4.Hook {
	h := &Hook{BaseHook: uniswapv4.BaseHook{Exchange: valueobject.ExchangeUniswapV4AeroSlipstreamW1}}
	if param != nil && param.Cfg != nil && param.Cfg.ChainID == valueobject.ChainIDBase {
		var extra Extra
		if param.HookExtra.Unmarshal(&extra) == nil {
			h.Extra = extra
			h.precomputeTickSqrtPrices()
		}
	}
	return h
}, HookAddress)

func (h *Hook) precomputeTickSqrtPrices() {
	if len(h.Ticks) == 0 {
		h.tickSqrtPrices = nil
		return
	}
	prices := make([]uint256.Int, len(h.Ticks))
	for i, t := range h.Ticks {
		if err := uniswapv3.GetSqrtRatioAtTick(t.Index, &prices[i]); err != nil {
			h.tickSqrtPrices = nil
			return
		}
	}
	h.tickSqrtPrices = prices
}

func (h *Hook) AllowEmptyTicks() bool           { return true }
func (h *Hook) TracksActivity()                 {}
func (h *Hook) LivenessInterval() time.Duration { return refreshInterval }

func (h *Hook) NextTrackAt(param *uniswapv4.HookParam) int64 {
	if param == nil {
		return 0
	}
	// Direct Aerodrome Slipstream swaps change backing pool state without logging against the v4 pool.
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
	if amount.SetFromBig(params.AmountSpecified) || amount.BitLen() > 127 {
		return nil, ErrInvalidAmount
	}

	if params.CalcOut {
		out, state, crosses, emptyWords, err := h.quoteExactIn(params.ZeroForOne, amount)
		if err != nil {
			return nil, err
		}
		delta := out.ToBig()
		return &uniswapv4.BeforeSwapResult{
			DeltaSpecified:   amount.ToBig(),
			DeltaUnspecified: delta.Neg(delta),
			Gas: baseGas - uniswapv4.DefaultGas.BaseGas +
				crossTickGas*int64(crosses) + crossEmptyWordGas*int64(emptyWords),
			SwapInfo: state,
		}, nil
	}

	in, state, crosses, emptyWords, err := h.quoteExactOut(params.ZeroForOne, amount)
	if err != nil {
		return nil, err
	}
	spec := amount.ToBig()
	return &uniswapv4.BeforeSwapResult{
		DeltaSpecified:   spec.Neg(spec),
		DeltaUnspecified: in.ToBig(),
		Gas: baseGas - uniswapv4.DefaultGas.BaseGas +
			crossTickGas*int64(crosses) + crossEmptyWordGas*int64(emptyWords),
		SwapInfo: state,
	}, nil
}

func (h *Hook) UpdateBalance(info any) {
	if state, ok := info.(swapState); ok {
		h.State = state
	}
}

func (h *Hook) CloneState() uniswapv4.Hook {
	clone := *h
	// Swap state is copied by value. Quotes and balance updates only read Ticks and tickSqrtPrices.
	return &clone
}

func (h *Hook) PoolState() uniswapv4.HookPoolState {
	// The v4 shell is initialized at 1:1 with no native liquidity; its price never moves.
	return uniswapv4.HookPoolState{
		Reserves:     [2]*big.Int{h.State.Reserves[0].ToBig(), h.State.Reserves[1].ToBig()},
		SqrtPriceX96: *big256.U2Pow96,
	}
}
