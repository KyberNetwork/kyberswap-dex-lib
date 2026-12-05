// Package woofiavax implements the Avalanche WOOFi WooPPV2 aggregator hook adapter for Uniswap v4.
package woofiavax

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
	wooFeeDenominator     = 100_000
	maxAuthorFeePips      = 500
	protocolFeeMultiplier = 25
	refreshInterval       = 30 * time.Second

	// Measured cold settle-first empty-PM v4 hop gas for WooPPV2Aggregator:
	// ~265k-273k (quote<->base) and ~312k-331k (base<->base).
	// The v4 simulator adds DefaultGas.BaseGas.
	baseGasQuoteBase  = 280_000
	baseGasBaseToBase = 335_000
)

var (
	HookAddress = common.HexToAddress("0x2725ffb0695A5AEbaF7330E8BC9442f8eED52888")

	ErrInvalidAmount            = errors.New("woofi-avax: invalid swap amount")
	ErrInvalidState             = errors.New("woofi-avax: invalid or missing pool state")
	ErrNativeCurrencyNotAllowed = errors.New("woofi-avax: native currency not supported")
	ErrPoolPaused               = errors.New("woofi-avax: pool is paused")
	ErrOraclePaused             = errors.New("woofi-avax: wooracle is paused")
	ErrOracleNotFeasible        = errors.New("woofi-avax: oracle not feasible")
	ErrOraclePriceNotPositive   = errors.New("woofi-avax: oracle price not positive")
	ErrCapBalanceExceeded       = errors.New("woofi-avax: cap balance exceeded")
	ErrGammaExceedsLimit        = errors.New("woofi-avax: gamma exceeds limit")
	ErrNotionalExceedsLimit     = errors.New("woofi-avax: max notional swap exceeded")
	ErrInsufficientInputReserve = errors.New("woofi-avax: insufficient input reserve")
	ErrInsufficientReserve      = errors.New("woofi-avax: insufficient output reserve")
	ErrAmountOutZero            = errors.New("woofi-avax: output amount is zero")
	ErrArithmeticOverflow       = errors.New("woofi-avax: arithmetic overflow or underflow")
)

type tokenState struct {
	Reserve         uint256.Int `json:"r"`
	Balance         uint256.Int `json:"b"`
	FeeRate         uint16      `json:"f,omitempty"`
	MaxGamma        uint256.Int `json:"mg"`
	MaxNotionalSwap uint256.Int `json:"mn"`
	CapBal          uint256.Int `json:"cb"`
	Decimals        uint8       `json:"d"`
}

type oracleState struct {
	Price        uint256.Int `json:"p"`
	Spread       uint64      `json:"s"`
	Coeff        uint64      `json:"c"`
	WoFeasible   bool        `json:"f,omitempty"`
	PriceDec     uint8       `json:"pd"`
	HasClo       bool        `json:"hc,omitempty"`
	CloAnswer    uint256.Int `json:"ca"`
	CloPreferred bool        `json:"cp,omitempty"`
}

// swapState holds mutable WooPPV2 pool and Wooracle price state for the pair and (when base-to-base) quote asset.
// Indices: 0 = currency0, 1 = currency1, 2 = quoteAsset (used when QuoteIdx == 2).
type swapState struct {
	Tokens [3]tokenState  `json:"t"`
	Oracle [3]oracleState `json:"o"`
}

type Extra struct {
	WooPP         common.Address `json:"wp"`
	QuoteIdx      uint8          `json:"qi"`
	FeePips       uint32         `json:"af"`
	ProtocolFee   [2]uint32      `json:"pf,omitempty"`
	Paused        bool           `json:"ps,omitempty"`
	OraclePaused  bool           `json:"op,omitempty"`
	Timestamp     int64          `json:"ts"`
	StaleDuration int64          `json:"sd"`
	Bound         uint64         `json:"bd"`
	State         swapState      `json:"s"`
}

type Hook struct {
	uniswapv4.BaseHook `json:"-"`
	Extra
	// QuoteAt is the indexing clock (snapshot time); 0 means wall clock.
	// Kept outside Extra so Extra holds only chain state (TracksActivity), while exported for msgpack round-trips.
	QuoteAt int64 `json:"-"`
}

var _ = uniswapv4.RegisterHooksFactory(func(param *uniswapv4.HookParam) uniswapv4.Hook {
	h := &Hook{BaseHook: uniswapv4.BaseHook{Exchange: valueobject.ExchangeUniswapV4WooFiAvax}}
	if param != nil && param.Cfg != nil && param.Cfg.ChainID == valueobject.ChainIDAvalancheCChain {
		var extra Extra
		if param.HookExtra.Unmarshal(&extra) == nil {
			h.Extra = extra
		}
		h.QuoteAt = param.QuoteAt
	}
	return h
}, HookAddress)

func (h *Hook) now() int64 {
	if h.QuoteAt > 0 {
		return h.QuoteAt
	}
	return time.Now().Unix()
}

func (h *Hook) AllowEmptyTicks() bool           { return true }
func (h *Hook) TracksActivity()                 {}
func (h *Hook) LivenessInterval() time.Duration { return refreshInterval }

func (h *Hook) NextTrackAt(param *uniswapv4.HookParam) int64 {
	if param == nil {
		return 0
	}
	// Direct WOOFi swaps and Wooracle updates change backing state without logging against the v4 pool.
	return param.TrackedAt + int64(refreshInterval/time.Second)
}

func (h *Hook) availableReserves() [2]uint256.Int {
	if h.Paused || h.OraclePaused {
		return [2]uint256.Int{}
	}
	var out [2]uint256.Int
	for i := range 2 {
		if h.State.Tokens[i].Reserve.Lt(&h.State.Tokens[i].Balance) {
			out[i] = h.State.Tokens[i].Reserve
		} else {
			out[i] = h.State.Tokens[i].Balance
		}
	}
	return out
}

func (h *Hook) GetReserves(context.Context, *uniswapv4.HookParam) (entity.PoolReserves, error) {
	res := h.availableReserves()
	return entity.PoolReserves{res[0].Dec(), res[1].Dec()}, nil
}

func (h *Hook) swapGas() int64 {
	if h.QuoteIdx == 2 {
		return baseGasBaseToBase - uniswapv4.DefaultGas.BaseGas
	}
	return baseGasQuoteBase - uniswapv4.DefaultGas.BaseGas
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
		out, state, err := h.quoteExactIn(params.ZeroForOne, amount)
		if err != nil {
			return nil, err
		}
		delta := out.ToBig()
		return &uniswapv4.BeforeSwapResult{
			DeltaSpecified:   amount.ToBig(),
			DeltaUnspecified: delta.Neg(delta),
			Gas:              h.swapGas(),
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
		Gas:              h.swapGas(),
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
	// swapState is a fixed-size value struct with no pointers or maps, so value copy is fully isolated.
	return &clone
}

func (h *Hook) PoolState() uniswapv4.HookPoolState {
	res := h.availableReserves()
	return uniswapv4.HookPoolState{
		Reserves:     [2]*big.Int{res[0].ToBig(), res[1].ToBig()},
		SqrtPriceX96: *big256.U2Pow96,
	}
}
