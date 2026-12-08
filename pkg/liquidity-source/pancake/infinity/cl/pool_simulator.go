package cl

import (
	"fmt"
	"math/big"
	"slices"

	"github.com/ethereum/go-ethereum/common"
	"github.com/goccy/go-json"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/pancake/infinity/shared"
	uniswapv3 "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/uniswap/v3"
	uniswapv4 "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/uniswap/v4"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/valueobject"
)

var (
	defaultGas = uniswapv3.Gas{BaseGas: 75000, CrossInitTickGas: 21000, CrossEmptyWordGas: uniswapv3.CrossEmptyWordGas}
)

type PoolSimulator struct {
	*uniswapv3.PoolSimulator
	staticExtra StaticExtra
	hook        Hook
	chainID     valueobject.ChainID
}

var _ = pool.RegisterFactory1(DexType, NewPoolSimulator)

func NewPoolSimulator(entityPool entity.Pool, chainID valueobject.ChainID) (*PoolSimulator, error) {
	var extra ExtraU256
	if err := json.Unmarshal([]byte(entityPool.Extra), &extra); err != nil {
		return nil, err
	}
	var staticExtra StaticExtra
	if err := json.Unmarshal([]byte(entityPool.StaticExtra), &staticExtra); err != nil {
		return nil, fmt.Errorf("unmarshal static extra: %w", err)
	}

	hook, ok := GetHook(staticExtra.HooksAddress, &HookParam{
		Cfg:       &Config{ChainID: int(chainID), DexID: entityPool.Exchange},
		Pool:      &entityPool,
		HookExtra: extra.HookExtra,
	})
	if !ok && staticExtra.HasSwapPermissions {
		return nil, shared.ErrUnsupportedHook
	}

	allowEmptyTicks := false
	if hook != nil {
		allowEmptyTicks = hook.AllowEmptyTicks()
	}

	// V3Pool's tick/liquidity math -- and the reserve-based insufficient-balance check inside
	// it -- always operates in each currency's real on-chain decimals. entityPool.Reserves
	// stores a native-flagged index at the wrapped-native address's decimals instead (only
	// differs from native's own decimals on Arc); convert it back before building the v3
	// simulator, matching the Unwrap/WrapNativeAmount pair CalcAmountOut applies below.
	entityPool.Reserves = slices.Clone(entityPool.Reserves)
	for i, isNative := range staticExtra.IsNative {
		if isNative && i < len(entityPool.Reserves) {
			if amount, ok := new(big.Int).SetString(entityPool.Reserves[i], 10); ok {
				entityPool.Reserves[i] = valueobject.UnwrapNativeAmount(chainID, amount).String()
			}
		}
	}

	v3PoolSimulator, err := uniswapv3.NewPoolSimulatorWithExtra(entityPool, extra.ExtraTickU256,
		uniswapv3.SimulatorConfig{AllowEmptyTicks: allowEmptyTicks})
	if err != nil {
		return nil, err
	}
	v3PoolSimulator.Gas = defaultGas

	return &PoolSimulator{
		PoolSimulator: v3PoolSimulator,
		staticExtra:   staticExtra,
		hook:          hook,
		chainID:       chainID,
	}, nil
}

func (p *PoolSimulator) CalcAmountOut(param pool.CalcAmountOutParams) (swapResult *pool.CalcAmountOutResult,
	err error) {
	originalTokenIn, originalTokenOut := param.TokenAmountIn.Token, param.TokenOut
	var wrapAdditionalGas int64
	var beforeSwapResult *BeforeSwapResult
	var afterSwapResult *AfterSwapResult

	// A native-flagged side trades at native's own decimals on-chain, not the wrapped-native
	// address's used in p.Tokens; only Arc's differ (18 vs 6). Rescale around the v3 math below.
	if idx := p.GetTokenIndex(originalTokenIn); idx >= 0 && p.staticExtra.IsNative[idx] {
		param.TokenAmountIn.Amount = valueobject.UnwrapNativeAmount(p.chainID, param.TokenAmountIn.Amount)
	}

	defer func() { // modify result before return
		if swapResult == nil {
			return
		}
		v4SwapInfo := SwapInfo{
			PoolSwapInfo: swapResult.SwapInfo.(PoolSwapInfo),
		}

		if swapResult.TokenAmountOut != nil {
			swapResult.TokenAmountOut.Token = originalTokenOut

			if beforeSwapResult != nil {
				swapResult.TokenAmountOut.Amount.Sub(swapResult.TokenAmountOut.Amount,
					beforeSwapResult.DeltaUnspecified)
				swapResult.Gas += beforeSwapResult.Gas
				v4SwapInfo.HookSwapInfo = beforeSwapResult.SwapInfo
			}

			if afterSwapResult != nil {
				swapResult.TokenAmountOut.Amount.Sub(swapResult.TokenAmountOut.Amount, afterSwapResult.HookFee)
				swapResult.Gas += afterSwapResult.Gas
			}

			// Amounts the swapper settles, still in on-chain units (the native wrap below rescales).
			if err = uniswapv4.CheckInt128(param.TokenAmountIn.Amount, swapResult.TokenAmountOut.Amount); err != nil {
				swapResult = nil
				return
			}

			if idx := p.GetTokenIndex(originalTokenOut); idx >= 0 && p.staticExtra.IsNative[idx] {
				swapResult.TokenAmountOut.Amount = valueobject.WrapNativeAmount(p.chainID, swapResult.TokenAmountOut.Amount)
			}
		}
		swapResult.SwapInfo = v4SwapInfo

		if swapResult.RemainingTokenAmountIn != nil {
			swapResult.RemainingTokenAmountIn.Token = originalTokenIn
		}

		swapResult.Gas += wrapAdditionalGas

		if swapResult.TokenAmountOut.Amount.Sign() < 0 {
			swapResult = nil
			err = ErrInvalidAmountOut
		}
	}()

	// If no hooks, just do swap
	poolSim := p.PoolSimulator
	if p.hook == nil {
		return p.PoolSimulator.CalcAmountOut(param)
	}

	tokenIn := param.TokenAmountIn.Token
	zeroForOne := p.GetTokenIndex(tokenIn) == 0
	amountIn := new(big.Int).Set(param.TokenAmountIn.Amount)

	if beforeSwapResult, err = p.hook.BeforeSwap(&BeforeSwapParams{
		CalcOut:         true,
		ZeroForOne:      zeroForOne,
		AmountSpecified: amountIn,
		SqrtPriceX96:    &p.V3Pool.SqrtRatioX96,
		Tick:            p.V3Pool.TickCurrent,
	}); err != nil {
		return nil, fmt.Errorf("[BeforeSwap] %w", err)
	} else if err = ValidateBeforeSwapResult(beforeSwapResult); err != nil {
		return nil, fmt.Errorf("[BeforeSwap] validation failed: %w", err)
	}

	if amountIn.Sub(amountIn, beforeSwapResult.DeltaSpecified).Sign() < 0 {
		return nil, ErrInvalidAmountIn
	}

	if beforeSwapResult.SwapFee >= FeeMax {
		return nil, ErrInvalidFee
	} else if beforeSwapResult.SwapFee > 0 && beforeSwapResult.SwapFee != p.V3Pool.Fee {
		cloned := *poolSim
		clonedV3Pool := *poolSim.V3Pool
		cloned.V3Pool = &clonedV3Pool
		cloned.V3Pool.Fee = beforeSwapResult.SwapFee
		poolSim = &cloned
	}

	if amountIn.Sign() == 0 {
		// Hook consumed the full input — math is fully overridden by the
		// hook's BeforeSwap delta. Skip the v3 tick simulator (which would
		// error on amountIn=0 for pools with no real CL liquidity, e.g.
		// curve-style stable hooks). The deferred handler subtracts
		// DeltaUnspecified (negative for full overrides) from the zero
		// output to produce the hook-provided amountOut.
		//
		// PoolSwapInfo carries nil tick fields so UpdateBalance can detect
		// "v3 was skipped" and avoid touching v3 tick state.
		swapResult = &pool.CalcAmountOutResult{
			TokenAmountOut: &pool.TokenAmount{Token: param.TokenOut, Amount: new(big.Int)},
			Fee:            &pool.TokenAmount{Token: param.TokenOut, Amount: new(big.Int)},
			Gas:            0,
			SwapInfo:       PoolSwapInfo{}, // all-nil → UpdateBalance skips v3
		}
	} else if swapResult, err = poolSim.CalcAmountOut(pool.CalcAmountOutParams{
		TokenAmountIn: pool.TokenAmount{
			Token:  tokenIn,
			Amount: amountIn,
		},
		TokenOut: param.TokenOut,
	}); err != nil {
		return nil, err
	}

	var remainingAmountIn *big.Int
	if swapResult.RemainingTokenAmountIn != nil {
		remainingAmountIn = swapResult.RemainingTokenAmountIn.Amount
	}
	afterSwapResult, err = p.hook.AfterSwap(&AfterSwapParams{
		BeforeSwapParams: &BeforeSwapParams{
			CalcOut:         true,
			ZeroForOne:      zeroForOne,
			AmountSpecified: amountIn,
			SqrtPriceX96:    &p.V3Pool.SqrtRatioX96,
			Tick:            p.V3Pool.TickCurrent,
		},
		AmountIn:          amountIn,
		AmountOut:         swapResult.TokenAmountOut.Amount,
		RemainingAmountIn: remainingAmountIn,
		Tick:              p.V3Pool.TickCurrent,
		NextTick:          swapResult.SwapInfo.(PoolSwapInfo).NextStateTickCurrent,
		TickSpacing:       int(p.staticExtra.TickSpacing),
	})
	if err != nil {
		return nil, fmt.Errorf("[AfterSwap] %w", err)
	} else if err = ValidateAfterSwapResult(afterSwapResult); err != nil {
		return nil, fmt.Errorf("[AfterSwap] validation failed: %w", err)
	}

	return
}

func (p *PoolSimulator) CalcAmountIn(param pool.CalcAmountInParams) (swapResult *pool.CalcAmountInResult, err error) {
	originalTokenOut, originalTokenIn := param.TokenAmountOut.Token, param.TokenIn
	var wrapAdditionalGas int64
	var beforeSwapResult *BeforeSwapResult
	var afterSwapResult *AfterSwapResult

	// A native-flagged side trades at native's own decimals on-chain, not the wrapped-native
	// address's used in p.Tokens; only Arc's differ (18 vs 6). Rescale around the v3 math below.
	if idx := p.GetTokenIndex(originalTokenOut); idx >= 0 && p.staticExtra.IsNative[idx] {
		param.TokenAmountOut.Amount = valueobject.UnwrapNativeAmount(p.chainID, param.TokenAmountOut.Amount)
	}

	defer func() { // modify result before return
		if swapResult == nil {
			return
		}
		v4SwapInfo := SwapInfo{
			PoolSwapInfo: swapResult.SwapInfo.(PoolSwapInfo),
		}

		if swapResult.TokenAmountIn != nil {
			swapResult.TokenAmountIn.Token = originalTokenIn

			if beforeSwapResult != nil {
				swapResult.TokenAmountIn.Amount.Add(swapResult.TokenAmountIn.Amount, beforeSwapResult.DeltaUnspecified)
				swapResult.Gas += beforeSwapResult.Gas
				v4SwapInfo.HookSwapInfo = beforeSwapResult.SwapInfo
			}

			if afterSwapResult != nil {
				swapResult.TokenAmountIn.Amount.Add(swapResult.TokenAmountIn.Amount, afterSwapResult.HookFee)
				swapResult.Gas += afterSwapResult.Gas
			}

			// Amounts the swapper settles, still in on-chain units (the native wrap below rescales).
			if err = uniswapv4.CheckInt128(param.TokenAmountOut.Amount, swapResult.TokenAmountIn.Amount); err != nil {
				swapResult = nil
				return
			}

			if idx := p.GetTokenIndex(originalTokenIn); idx >= 0 && p.staticExtra.IsNative[idx] {
				swapResult.TokenAmountIn.Amount = valueobject.WrapNativeAmount(p.chainID, swapResult.TokenAmountIn.Amount)
			}
		}
		swapResult.SwapInfo = v4SwapInfo

		if swapResult.RemainingTokenAmountOut != nil {
			swapResult.RemainingTokenAmountOut.Token = originalTokenOut
		}

		swapResult.Gas += wrapAdditionalGas

		if swapResult.TokenAmountIn.Amount.Sign() < 0 {
			swapResult = nil
			err = ErrInvalidAmountIn
		}
	}()

	poolSim := p.PoolSimulator
	if p.hook == nil {
		swapResult, err = poolSim.CalcAmountIn(param)
		return
	}

	tokenOut := param.TokenAmountOut.Token
	zeroForOne := p.GetTokenIndex(tokenOut) == 1
	amountOut := new(big.Int).Set(param.TokenAmountOut.Amount)

	if beforeSwapResult, err = p.hook.BeforeSwap(&BeforeSwapParams{
		CalcOut:         false,
		ZeroForOne:      zeroForOne,
		AmountSpecified: amountOut,
		SqrtPriceX96:    &p.V3Pool.SqrtRatioX96,
		Tick:            p.V3Pool.TickCurrent,
	}); err != nil {
		return nil, fmt.Errorf("[BeforeSwap] %w", err)
	} else if err = ValidateBeforeSwapResult(beforeSwapResult); err != nil {
		return nil, fmt.Errorf("[BeforeSwap] validation failed: %w", err)
	}

	if amountOut.Add(amountOut, beforeSwapResult.DeltaSpecified).Sign() < 0 {
		return nil, ErrInvalidAmountOut
	}

	if beforeSwapResult.SwapFee >= FeeMax {
		return nil, ErrInvalidFee
	} else if beforeSwapResult.SwapFee > 0 && beforeSwapResult.SwapFee != p.V3Pool.Fee {
		cloned := *poolSim
		clonedV3Pool := *poolSim.V3Pool
		cloned.V3Pool = &clonedV3Pool
		cloned.V3Pool.Fee = beforeSwapResult.SwapFee
		poolSim = &cloned
	}

	if amountOut.Sign() == 0 {
		// Hook fully provides the output (full math override). See the matching
		// short-circuit in CalcAmountOut above for the rationale. The deferred
		// handler adds DeltaUnspecified (positive for full overrides) to the
		// zero input to produce the hook-provided amountIn.
		swapResult = &pool.CalcAmountInResult{
			TokenAmountIn: &pool.TokenAmount{Token: param.TokenIn, Amount: new(big.Int)},
			Fee:           &pool.TokenAmount{Token: param.TokenIn, Amount: new(big.Int)},
			Gas:           0,
			SwapInfo:      PoolSwapInfo{},
		}
	} else if swapResult, err = poolSim.CalcAmountIn(pool.CalcAmountInParams{
		TokenAmountOut: pool.TokenAmount{
			Token:  tokenOut,
			Amount: amountOut,
		},
		TokenIn: param.TokenIn,
	}); err != nil {
		return nil, err
	}

	if afterSwapResult, err = p.hook.AfterSwap(&AfterSwapParams{
		BeforeSwapParams: &BeforeSwapParams{
			CalcOut:         false,
			ZeroForOne:      zeroForOne,
			AmountSpecified: amountOut,
			SqrtPriceX96:    &p.V3Pool.SqrtRatioX96,
			Tick:            p.V3Pool.TickCurrent,
		},
		AmountIn:    swapResult.TokenAmountIn.Amount,
		AmountOut:   amountOut,
		Tick:        p.V3Pool.TickCurrent,
		NextTick:    swapResult.SwapInfo.(PoolSwapInfo).NextStateTickCurrent,
		TickSpacing: int(p.staticExtra.TickSpacing),
	}); err != nil {
		return nil, fmt.Errorf("[AfterSwap] %w", err)
	} else if err = ValidateAfterSwapResult(afterSwapResult); err != nil {
		return nil, fmt.Errorf("[AfterSwap] validation failed: %w", err)
	}

	return
}

func (p *PoolSimulator) GetExchange() string {
	return p.hook.GetExchange()
}

func (p *PoolSimulator) CloneState() pool.IPoolSimulator {
	cloned := *p
	cloned.PoolSimulator = p.PoolSimulator.CloneState().(*uniswapv3.PoolSimulator)
	if cloned.hook != nil {
		cloned.hook = p.hook.CloneState()
		if _, ok := cloned.hook.(*BaseHook); ok {
			if _, ok = p.hook.(*BaseHook); !ok {
				cloned.hook = p.hook
			}
		}
	}
	return &cloned
}

func (p *PoolSimulator) UpdateBalance(params pool.UpdateBalanceParams) {
	if params.SwapInfo == nil {
		return
	}
	v4SwapInfo, ok := params.SwapInfo.(SwapInfo)
	if !ok {
		return
	}
	if p.hook != nil {
		p.hook.UpdateBalance(v4SwapInfo.HookSwapInfo)
	}
	if v4SwapInfo.NextStateSqrtRatioX96 == nil {
		return
	}
	params.SwapInfo = v4SwapInfo.PoolSwapInfo

	// p.PoolSimulator tracks reserves at each currency's real on-chain decimals (see
	// NewPoolSimulator); TokenAmountIn/Out here are in the wrapped-native address's decimals
	// for a native-flagged leg, so rescale before applying, mirroring the Unwrap/WrapNativeAmount
	// pair CalcAmountOut applies around the same v3 math.
	if idx := p.GetTokenIndex(params.TokenAmountIn.Token); idx >= 0 && p.staticExtra.IsNative[idx] {
		params.TokenAmountIn.Amount = valueobject.UnwrapNativeAmount(p.chainID, params.TokenAmountIn.Amount)
	}
	if idx := p.GetTokenIndex(params.TokenAmountOut.Token); idx >= 0 && p.staticExtra.IsNative[idx] {
		params.TokenAmountOut.Amount = valueobject.UnwrapNativeAmount(p.chainID, params.TokenAmountOut.Amount)
	}

	p.PoolSimulator.UpdateBalance(params)
}

func (p *PoolSimulator) GetMetaInfo(tokenIn string, tokenOut string) any {
	tokenInAddress, tokenOutAddress := valueobject.AddrZero, valueobject.AddrZero
	if !p.staticExtra.IsNative[p.GetTokenIndex(tokenIn)] {
		tokenInAddress = common.HexToAddress(tokenIn)
	}
	if !p.staticExtra.IsNative[p.GetTokenIndex(tokenOut)] {
		tokenOutAddress = common.HexToAddress(tokenOut)
	}

	return PoolMetaInfo{
		BlockNumber: p.Info.BlockNumber,
		Vault:       p.staticExtra.VaultAddress,
		PoolManager: p.staticExtra.PoolManagerAddress,
		Permit2Addr: p.staticExtra.Permit2Address,
		TokenIn:     tokenInAddress,
		TokenOut:    tokenOutAddress,
		Fee:         p.staticExtra.Fee,
		Parameters:  p.staticExtra.Parameters,
		HookAddress: p.staticExtra.HooksAddress,
		HookData:    []byte{},
		PriceLimit:  p.GetSqrtPriceLimit(tokenIn == p.GetTokens()[0]),
		SwapFee:     p.Info.SwapFee.Uint64(),

		TicksBasedStateBlock: p.StateBlockMeta(),
	}
}

func (s *PoolSimulator) SwapReceiveNativeIn(tokenIn, tokenOut string, _ valueobject.ChainID) bool {
	meta := s.GetMetaInfo(tokenIn, tokenOut).(PoolMetaInfo)
	return meta.TokenIn == valueobject.AddrZero
}

func (s *PoolSimulator) SwapReturnNativeOut(tokenIn, tokenOut string, _ valueobject.ChainID) bool {
	meta := s.GetMetaInfo(tokenIn, tokenOut).(PoolMetaInfo)
	return meta.TokenOut == valueobject.AddrZero
}
