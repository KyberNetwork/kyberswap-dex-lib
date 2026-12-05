// Package aquaspace implements the Avalanche AquaSpace V3 aggregator hook for Uniswap v4.
package aquaspace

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
	authorFeePips         = 300
	protocolFeeMultiplier = 25
	maxCrosses            = 16
	refreshInterval       = time.Minute
	// At Avalanche block 101766438, the deployed hook used 352,646 gas through
	// the swap runner for USDC inputs up to 5,000 USDC and 457,806 gas with one
	// initialized tick crossing. The v4 simulator adds its own base gas.
	baseGas      = 355_000
	crossTickGas = 105_000
)

var (
	HookAddress = common.HexToAddress("0x39de8ff9e31e3df654870c14526e7d250ee82888")

	ErrExactOutput       = errors.New("aquaspace: exact-output quotes are unsupported")
	ErrInvalidAmount     = errors.New("aquaspace: invalid swap amount")
	ErrInvalidState      = errors.New("aquaspace: invalid or missing pool state")
	ErrInsufficientDepth = errors.New("aquaspace: insufficient liquidity within the tracked ticks")
	ErrUnreconciled      = errors.New("aquaspace: backing pool input balance differs from reserves")
)

type tick struct {
	Previous  int         `json:"p"`
	Next      int         `json:"n"`
	Liquidity uint256.Int `json:"l"`
}

type swapState struct {
	Price     uint256.Int    `json:"p"`
	Liquidity uint256.Int    `json:"l"`
	Nearest   int            `json:"n"`
	Reserves  [2]uint256.Int `json:"r"`
	Balances  [2]uint256.Int `json:"b"`
}

type Extra struct {
	Venue       common.Address `json:"v"`
	State       swapState      `json:"s"`
	Fee         uint32         `json:"f"`
	TickSpacing int            `json:"ts"`
	Ticks       map[int]*tick  `json:"t"`
	ProtocolFee [2]uint32      `json:"pf,omitempty"`
}

type Hook struct {
	uniswapv4.BaseHook `json:"-"`
	Extra
}

var _ = uniswapv4.RegisterHooksFactory(func(param *uniswapv4.HookParam) uniswapv4.Hook {
	h := &Hook{BaseHook: uniswapv4.BaseHook{Exchange: valueobject.ExchangeUniswapV4AquaSpace}}
	if param.Cfg != nil && param.Cfg.ChainID == valueobject.ChainIDAvalancheCChain {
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
	// Direct AquaSpace swaps change backing state without logging against the v4 pool.
	return param.TrackedAt + int64(refreshInterval/time.Second)
}

func (h *Hook) GetReserves(context.Context, *uniswapv4.HookParam) (entity.PoolReserves, error) {
	return entity.PoolReserves{h.State.Reserves[0].Dec(), h.State.Reserves[1].Dec()}, nil
}

func (h *Hook) BeforeSwap(params *uniswapv4.BeforeSwapParams) (*uniswapv4.BeforeSwapResult, error) {
	if !params.CalcOut {
		return nil, ErrExactOutput
	}
	var amountIn uint256.Int
	if params.AmountSpecified == nil || params.AmountSpecified.Sign() <= 0 ||
		amountIn.SetFromBig(params.AmountSpecified) || amountIn.BitLen() > 127 {
		return nil, ErrInvalidAmount
	}

	out, state, crosses, err := h.quote(params.ZeroForOne, amountIn)
	if err != nil {
		return nil, err
	}

	// AmountSpecified is positive in the Go exact-input API. The positive specified
	// delta consumes it all before v4 core, and subtracting the negative delta pays output.
	delta := out.ToBig()
	return &uniswapv4.BeforeSwapResult{
		DeltaSpecified:   amountIn.ToBig(),
		DeltaUnspecified: delta.Neg(delta),
		Gas:              baseGas - uniswapv4.DefaultGas.BaseGas + crossTickGas*int64(crosses),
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
	// Swap state is copied by value. Quotes and balance updates only read the tick map.
	return &clone
}

func (h *Hook) PoolState() uniswapv4.HookPoolState {
	// The v4 shell is initialized at 1:1 with no native liquidity. Its price never
	// moves. The backing pool pays gross output, including both hook fees.
	return uniswapv4.HookPoolState{
		Reserves:     [2]*big.Int{h.State.Reserves[0].ToBig(), h.State.Reserves[1].ToBig()},
		SqrtPriceX96: *big256.U2Pow96,
	}
}
