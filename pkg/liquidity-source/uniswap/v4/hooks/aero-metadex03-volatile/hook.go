// Package aerometadex03volatile implements the Base Aerodrome MetaDEX03 Volatile
// aggregator hook adapter for Uniswap v4.
package aerometadex03volatile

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
	poolFeeDenominator    = 10_000
	protocolFeeMultiplier = 25
	refreshInterval       = time.Minute
	// Measured v4 PoolManager swap through AeroMetaDEX03VolatileAggregator
	// (take + sync + pool.swap + settle + mint).
	// The v4 simulator adds DefaultGas.BaseGas on top of BeforeSwapResult.Gas.
	baseGas = 220_000
)

var (
	HookAddress = common.HexToAddress("0x2eA1E1Cdced53281397ED8a7D768B97bBe6b2888")

	ErrInvalidAmount         = errors.New("aero-metadex03-volatile: invalid swap amount")
	ErrInvalidState          = errors.New("aero-metadex03-volatile: invalid or missing pool state")
	ErrInsufficientLiquidity = errors.New("aero-metadex03-volatile: insufficient liquidity")
)

type swapState struct {
	Reserves [2]uint256.Int `json:"r"`
}

type Extra struct {
	Pool        common.Address `json:"p"`
	State       swapState      `json:"s"`
	FeePips     uint32         `json:"f"`
	PoolFeeBps  [2]uint16      `json:"bf"`
	ProtocolFee [2]uint32      `json:"pf,omitempty"`
}

type Hook struct {
	uniswapv4.BaseHook `json:"-"`
	Extra
}

var _ = uniswapv4.RegisterHooksFactory(func(param *uniswapv4.HookParam) uniswapv4.Hook {
	h := &Hook{BaseHook: uniswapv4.BaseHook{Exchange: valueobject.ExchangeUniswapV4AeroMetaDEX03}}
	if param.Cfg != nil && param.Cfg.ChainID == valueobject.ChainIDBase {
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
	// Direct Aerodrome MetaDEX03 swaps change reserves and dynamic fees without logging against the v4 pool.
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
