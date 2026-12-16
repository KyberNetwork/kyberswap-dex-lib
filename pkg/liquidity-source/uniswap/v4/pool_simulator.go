package uniswapv4

import (
	"fmt"
	"maps"
	"math/big"
	"slices"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/goccy/go-json"
	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/pancake/infinity/shared"
	uniswapv3 "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/uniswap/v3"
	few_v1 "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/uniswap/v4/hooks/few/v1"
	few_v2 "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/uniswap/v4/hooks/few/v2"
	sharedv4 "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/uniswap/v4/shared"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/bignumber"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/tokentax"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/valueobject"
)

// tokenWrappers lists few_v2 before few_v1 so, for a token pair with pools in both
// generations (e.g. WBTC/fwWBTC), the current/active generation wins.
var tokenWrappers = []ITokenWrapper{few_v2.NewTokenWrapper(), few_v1.NewTokenWrapper()}

// fewWrapped returns the wrap metadata of token if it is a Few-wrapped token.
func fewWrapped(chainID valueobject.ChainID, token string) (sharedv4.IWrapMetadata, bool) {
	for _, wrapper := range tokenWrappers {
		if metadata, ok := wrapper.IsWrapped(chainID, token); ok {
			return metadata, true
		}
	}
	return nil, false
}

type PoolSimulator struct {
	*uniswapv3.PoolSimulator
	staticExtra   StaticExtra
	hook          Hook
	chainID       valueobject.ChainID
	tokenWrappers []ITokenWrapper
	// fewReserves caps how much of each Few-wrapped pool token can be unwrapped (see
	// Extra.FewReserves); nil for a non-Few token or a pool not yet re-tracked.
	fewReserves [2]*uint256.Int
	// fewWrapperIdx is the Few token's index when this pool is that token's own wrap/unwrap
	// pool (so swapping out of it unwraps it), else -1.
	fewWrapperIdx int

	// tokens and canSwapTo cache GetTokens and CanSwapTo (keyed by each token of GetTokens): both
	// depend only on the pool's tokens and the token wrappers, and the route finder calls them far
	// more often than CalcAmountOut. Not serialized; a decoded simulator computes them per call.
	exchange  string              `msgpack:"-"` // hook exchange with the fork dexID
	tokens    []string            `msgpack:"-"`
	canSwapTo map[string][]string `msgpack:"-"`

	// protocolFee is slot0's packed protocol fee and lpFee the LP fee it applies on top of
	// (slot0.lpFee, or the pool's SwapFee while the protocol fee is off).
	protocolFee uint32
	lpFee       FeeAmount

	// taxHandler applies the transfer tax a pool token charges against the PoolManager (Extra's
	// TaxInfo); its zero value, for an untaxed or untracked pool, applies none.
	taxHandler tokentax.Handler
}

var _ = pool.RegisterFactory(DexType, func(params pool.FactoryParams) (*PoolSimulator, error) {
	return newPoolSimulator(params.EntityPool, params.ChainID, params.Opts.StaleCheck)
})

func NewPoolSimulator(entityPool entity.Pool, chainID valueobject.ChainID) (*PoolSimulator, error) {
	return newPoolSimulator(entityPool, chainID, false)
}

func gasForChain(chainID valueobject.ChainID) uniswapv3.Gas {
	gas := DefaultGas
	if chainID == valueobject.ChainIDPolygon {
		gas.CrossEmptyWordGas = polygonCrossEmptyWordGas
	}
	return gas
}

func newPoolSimulator(entityPool entity.Pool, chainID valueobject.ChainID, staleCheck bool) (*PoolSimulator, error) {
	var extra ExtraU256
	if err := json.Unmarshal([]byte(entityPool.Extra), &extra); err != nil {
		return nil, err
	}
	var staticExtra StaticExtra
	if err := json.Unmarshal([]byte(entityPool.StaticExtra), &staticExtra); err != nil {
		return nil, fmt.Errorf("unmarshal static extra: %w", err)
	}

	// Indexing prices at the snapshot time; route finding keeps the wall clock (QuoteAt 0).
	var quoteAt int64
	if t := pool.QuoteTime(staleCheck, entityPool.Timestamp); !t.IsZero() {
		quoteAt = t.Unix()
	}

	hook, ok := GetHook(staticExtra.HooksAddress, &HookParam{
		Cfg:        &Config{ChainID: chainID},
		Pool:       &entityPool,
		HookExtra:  HookExtra(extra.HookExtra),
		TrackedAt:  extra.TrackedAt,
		StaleCheck: staleCheck,
		QuoteAt:    quoteAt,
	})
	if !ok && HasSwapPermissions(staticExtra.HooksAddress) {
		return nil, shared.ErrUnsupportedHook
	}

	allowEmptyTicks := hook.AllowEmptyTicks()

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
	v3PoolSimulator.Gas = gasForChain(chainID)

	var fewReserves [2]*uint256.Int
	copy(fewReserves[:], extra.FewReserves)
	fewWrapperIdx := -1
	for i, reserve := range fewReserves {
		if reserve == nil {
			continue
		}
		for _, wrapper := range tokenWrappers {
			if metadata, ok := wrapper.IsWrapped(chainID, entityPool.Tokens[i].Address); ok &&
				metadata.GetPool() == entityPool.Address {
				fewWrapperIdx = i
			}
		}
	}

	// Without pF (protocol fee off, or an Extra written before pF existed) SwapFee is the fee for
	// both directions, as before.
	lpFee, protocolFee := v3PoolSimulator.V3Pool.Fee, uint32(0)
	if extra.Fees != 0 {
		lpFee, protocolFee = FeeAmount(extra.Fees>>24), uint32(extra.Fees&0xffffff)
	}

	p := &PoolSimulator{
		PoolSimulator: v3PoolSimulator,
		staticExtra:   staticExtra,
		hook:          hook,
		exchange:      ExchangeOf(hook, "", entityPool.Exchange),
		chainID:       chainID,
		tokenWrappers: tokenWrappers,
		fewReserves:   fewReserves,
		fewWrapperIdx: fewWrapperIdx,
		protocolFee:   protocolFee,
		lpFee:         lpFee,
		taxHandler:    tokentax.NewHandler(extra.TaxInfo),
	}
	p.initTokenLists()
	return p, nil
}

// initTokenLists populates p.tokens and p.canSwapTo. canSwapTo is built into a
// local map and published only at the end because computeCanSwapTo calls
// CanSwapTo for wrap tokens, which must still compute rather than read a
// half-built map while the cache is being populated.
func (p *PoolSimulator) initTokenLists() {
	p.tokens = p.computeTokens()
	p.canSwapTo = nil
	canSwapTo := make(map[string][]string, len(p.tokens))
	for _, token := range p.tokens {
		canSwapTo[token] = p.computeCanSwapTo(token)
	}
	p.canSwapTo = canSwapTo
}

// unwrapFew returns the underlying balance left in the contract of the Few token at pool index
// idx after unwrapping amount of it, or ErrFewUnwrapExceeded when the balance can't cover it
// (FewWrappedToken.unwrapTo would revert). nil, nil when idx is not a tracked Few token.
func (p *PoolSimulator) unwrapFew(idx int, amount *big.Int) (*uint256.Int, error) {
	if idx < 0 || p.fewReserves[idx] == nil {
		return nil, nil
	}
	amt, overflow := uint256.FromBig(amount)
	if overflow || amt.Gt(p.fewReserves[idx]) {
		return nil, ErrFewUnwrapExceeded
	}
	return amt.Sub(p.fewReserves[idx], amt), nil
}

// swapFee is the fee PoolManager.swap charges in the given direction: the LP fee (a dynamic-fee
// pool's BeforeSwap override when the hook returns one, else slot0.lpFee) combined with that
// direction's protocol fee via ProtocolFeeLibrary.calculateSwapFee.
func (p *PoolSimulator) swapFee(zeroForOne bool, beforeSwapResult *BeforeSwapResult) (FeeAmount, error) {
	lpFee := p.lpFee
	if beforeSwapResult != nil && shared.IsDynamicFee(p.staticExtra.Fee) { // ignore if not dynamic fee
		if fee, ok := lpFeeOverride(beforeSwapResult.SwapFee); fee >= FeeMax {
			return 0, ErrInvalidFee
		} else if ok {
			lpFee = fee
		}
	}
	if protocolFee := directionalProtocolFee(p.protocolFee, zeroForOne); protocolFee != 0 {
		return CalculateSwapFee(protocolFee, lpFee), nil
	}
	return lpFee, nil
}

// withSwapFee returns the v3 simulator to quote with, a shallow clone when fee differs from the
// pool's stored fee.
func (p *PoolSimulator) withSwapFee(fee FeeAmount) *uniswapv3.PoolSimulator {
	if fee == p.V3Pool.Fee {
		return p.PoolSimulator
	}
	cloned := *p.PoolSimulator
	clonedV3Pool := *p.V3Pool
	clonedV3Pool.Fee = fee
	cloned.V3Pool = &clonedV3Pool
	return &cloned
}

// CheckInt128 mirrors the toInt128 casts of PoolManager.swap (Pool.swap's delta, then the
// hook-adjusted BalanceDelta): a swap amount above 2^127-1 reverts with SafeCastOverflow.
func CheckInt128(amounts ...*big.Int) error {
	for _, amount := range amounts {
		if amount.CmpAbs(bignumber.MaxInt128) > 0 {
			return ErrAmountExceedsInt128
		}
	}
	return nil
}

func (p *PoolSimulator) calcAmountOut(param pool.CalcAmountOutParams) (swapResult *pool.CalcAmountOutResult, err error) {
	originalTokenIn, originalTokenOut := param.TokenAmountIn.Token, param.TokenOut
	var wrapAdditionalGas int64
	var beforeSwapResult *BeforeSwapResult
	var afterSwapResult *AfterSwapResult
	unwrapIdx := -1 // pool index of the Few token this swap unwraps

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
				swapResult.TokenAmountOut.Amount.Sub(swapResult.TokenAmountOut.Amount, beforeSwapResult.DeltaUnspecified)
				swapResult.Gas += beforeSwapResult.Gas
				v4SwapInfo.HookSwapInfo = beforeSwapResult.SwapInfo
			}

			if afterSwapResult != nil {
				swapResult.TokenAmountOut.Amount.Sub(swapResult.TokenAmountOut.Amount, afterSwapResult.HookFee)
				swapResult.Gas += afterSwapResult.Gas
			}

			// Amounts the swapper settles, still in on-chain units (the native wrap below rescales).
			if err = CheckInt128(param.TokenAmountIn.Amount, swapResult.TokenAmountOut.Amount); err != nil {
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
		} else if v4SwapInfo.FewReserve, err = p.unwrapFew(unwrapIdx,
			swapResult.TokenAmountOut.Amount); err != nil {
			swapResult = nil
		} else if v4SwapInfo.FewReserve != nil {
			v4SwapInfo.FewIdx = unwrapIdx
			swapResult.SwapInfo = v4SwapInfo
		}
	}()

	// Wrap/unwrap tokens if needed and calculate wrap gas
	if p.GetTokenIndex(param.TokenAmountIn.Token) == -1 {
		for _, wrapper := range p.tokenWrappers {
			metadata, canWrap := wrapper.CanWrap(p.chainID, param.TokenAmountIn.Token)
			if canWrap {
				param.TokenAmountIn.Token = metadata.GetWrapToken()
				wrapAdditionalGas += p.Gas.BaseGas
				break
			}
		}
	}
	if p.GetTokenIndex(param.TokenOut) == -1 {
		for _, wrapper := range p.tokenWrappers {
			metadata, canUnwrap := wrapper.CanWrap(p.chainID, param.TokenOut)
			if canUnwrap {
				param.TokenOut = metadata.GetWrapToken()
				unwrapIdx = p.GetTokenIndex(param.TokenOut)
				wrapAdditionalGas += p.Gas.BaseGas
				break
			}
		}
	} else if p.fewWrapperIdx >= 0 && p.GetTokenIndex(param.TokenAmountIn.Token) == p.fewWrapperIdx {
		unwrapIdx = p.fewWrapperIdx
	}

	tokenIn := param.TokenAmountIn.Token
	zeroForOne := p.GetTokenIndex(tokenIn) == 0

	// If no hooks, just do swap
	if p.hook == nil {
		swapFee, _ := p.swapFee(zeroForOne, nil)
		return p.withSwapFee(swapFee).CalcAmountOut(param)
	}

	amountIn := new(big.Int).Set(param.TokenAmountIn.Amount)

	if p.hook.CanBeforeSwap(p.staticExtra.HooksAddress) {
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
	}

	swapFee, err := p.swapFee(zeroForOne, beforeSwapResult)
	if err != nil {
		return nil, err
	}

	if swapResult, err = p.withSwapFee(swapFee).CalcAmountOut(pool.CalcAmountOutParams{
		TokenAmountIn: pool.TokenAmount{
			Token:  tokenIn,
			Amount: amountIn,
		},
		TokenOut: param.TokenOut,
	}); err != nil {
		return nil, err
	}

	if p.hook.CanAfterSwap(p.staticExtra.HooksAddress) {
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
			BeforeSwapResult:  beforeSwapResult,
		})
		if err != nil {
			return nil, fmt.Errorf("[AfterSwap] %w", err)
		} else if err = ValidateAfterSwapResult(afterSwapResult); err != nil {
			return nil, fmt.Errorf("[AfterSwap] validation failed: %w", err)
		}
	}

	return
}

// calcAmountIn reverses exact-in: hooks get CalcOut=false and must invert their exact-in fees,
// not simulate on-chain exact-out, since the swap is always executed exact-in.
func (p *PoolSimulator) calcAmountIn(param pool.CalcAmountInParams) (swapResult *pool.CalcAmountInResult, err error) {
	originalTokenOut, originalTokenIn := param.TokenAmountOut.Token, param.TokenIn
	var wrapAdditionalGas int64
	var beforeSwapResult *BeforeSwapResult
	var afterSwapResult *AfterSwapResult
	unwrapIdx := -1 // pool index of the Few token this swap unwraps
	var fewReserve *uint256.Int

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
			FewReserve:   fewReserve,
			FewIdx:       unwrapIdx,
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
			if err = CheckInt128(param.TokenAmountOut.Amount, swapResult.TokenAmountIn.Amount); err != nil {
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

	// Wrap/unwrap tokens if needed and calculate wrap gas
	if p.GetTokenIndex(param.TokenAmountOut.Token) == -1 {
		for _, wrapper := range p.tokenWrappers {
			metadata, canWrap := wrapper.CanWrap(p.chainID, param.TokenAmountOut.Token)
			if canWrap {
				param.TokenAmountOut.Token = metadata.GetWrapToken()
				unwrapIdx = p.GetTokenIndex(param.TokenAmountOut.Token)
				wrapAdditionalGas += p.Gas.BaseGas
				break
			}
		}
	} else if p.fewWrapperIdx >= 0 && p.GetTokenIndex(param.TokenIn) == p.fewWrapperIdx {
		unwrapIdx = p.fewWrapperIdx
	}
	if fewReserve, err = p.unwrapFew(unwrapIdx, param.TokenAmountOut.Amount); err != nil {
		return nil, err
	}
	if p.GetTokenIndex(param.TokenIn) == -1 {
		for _, wrapper := range p.tokenWrappers {
			metadata, canUnwrap := wrapper.CanWrap(p.chainID, param.TokenIn)
			if canUnwrap {
				param.TokenIn = metadata.GetWrapToken()
				wrapAdditionalGas += p.Gas.BaseGas
				break
			}
		}
	}

	tokenOut := param.TokenAmountOut.Token
	zeroForOne := p.GetTokenIndex(tokenOut) == 1

	if p.hook == nil {
		swapFee, _ := p.swapFee(zeroForOne, nil)
		swapResult, err = p.withSwapFee(swapFee).CalcAmountIn(param)
		return
	}

	amountOut := new(big.Int).Set(param.TokenAmountOut.Amount)

	if p.hook.CanBeforeSwap(p.staticExtra.HooksAddress) {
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
	}

	swapFee, err := p.swapFee(zeroForOne, beforeSwapResult)
	if err != nil {
		return nil, err
	}

	if swapResult, err = p.withSwapFee(swapFee).CalcAmountIn(pool.CalcAmountInParams{
		TokenAmountOut: pool.TokenAmount{
			Token:  tokenOut,
			Amount: amountOut,
		},
		TokenIn: param.TokenIn,
	}); err != nil {
		return nil, err
	}

	if p.hook.CanAfterSwap(p.staticExtra.HooksAddress) {
		if afterSwapResult, err = p.hook.AfterSwap(&AfterSwapParams{
			BeforeSwapParams: &BeforeSwapParams{
				CalcOut:         false,
				ZeroForOne:      zeroForOne,
				AmountSpecified: amountOut,
				SqrtPriceX96:    &p.V3Pool.SqrtRatioX96,
				Tick:            p.V3Pool.TickCurrent,
			},
			AmountIn:         swapResult.TokenAmountIn.Amount,
			AmountOut:        amountOut,
			BeforeSwapResult: beforeSwapResult,
		}); err != nil {
			return nil, fmt.Errorf("[AfterSwap] %w", err)
		} else if err = ValidateAfterSwapResult(afterSwapResult); err != nil {
			return nil, fmt.Errorf("[AfterSwap] validation failed: %w", err)
		}
	}

	return
}

func (p *PoolSimulator) CanSwapFrom(address string) []string {
	return p.CanSwapTo(address)
}

// CanSwapTo returns a slice shared with the simulator and its clones: callers must not modify it.
//
// canSwapTo holds every token in p.tokens, so a miss when the map is populated
// means address is neither a pool token nor an unwrap token of one (for which
// computeCanSwapTo returns nil, guarded by TestCanSwapToMapIsComplete). A nil
// map (e.g. a msgpack-decoded simulator) falls back to computing per call.
func (p *PoolSimulator) CanSwapTo(address string) []string {
	if p.canSwapTo != nil {
		return p.canSwapTo[address]
	}
	return p.computeCanSwapTo(address)
}

func (p *PoolSimulator) computeCanSwapTo(address string) []string {
	tokenIndex := p.GetTokenIndex(address)

	result := map[string]struct{}{}
	if tokenIndex == -1 {
		for _, wrapper := range p.tokenWrappers {
			metadata, canWrap := wrapper.CanWrap(p.chainID, address)
			if !canWrap {
				continue
			}

			wrapTokenIndex := p.GetTokenIndex(metadata.GetWrapToken())
			if wrapTokenIndex == -1 {
				continue
			}

			res := p.CanSwapTo(metadata.GetWrapToken())
			for _, token := range res {
				result[token] = struct{}{}
			}
		}
	} else { // tokenIndex >= 0
		for _, token := range p.Info.Tokens {
			if token != address {
				result[token] = struct{}{}

				for _, wrapper := range p.tokenWrappers {
					metadata, canUnwrap := wrapper.IsWrapped(p.chainID, token)
					if canUnwrap && metadata.GetUnwrapToken() != address {
						result[metadata.GetUnwrapToken()] = struct{}{}
					}
				}
			}
		}
	}

	return slices.Collect(maps.Keys(result))
}

func (p *PoolSimulator) GetExchange() string {
	if p.exchange != "" {
		return p.exchange
	}
	// Unexported fields are empty after a msgpack decode; Info.Exchange keeps the fork name.
	return ExchangeOf(p.hook, "", p.Info.Exchange)
}

// GetTokens returns a slice shared with the simulator and its clones: callers must not modify it.
func (p *PoolSimulator) GetTokens() []string {
	if p.tokens != nil {
		return p.tokens
	}
	return p.computeTokens()
}

func (p *PoolSimulator) computeTokens() []string {
	seen := make(map[string]struct{})
	tokens := make([]string, 0, len(p.Info.Tokens))

	for _, token := range p.Info.Tokens {
		if _, exists := seen[token]; !exists {
			seen[token] = struct{}{}
			tokens = append(tokens, token)
		}

		for _, wrapper := range p.tokenWrappers {
			if metadata, isWrapped := wrapper.IsWrapped(p.chainID, token); isWrapped {
				unwrappedToken := metadata.GetUnwrapToken()
				if _, exists := seen[unwrappedToken]; !exists {
					seen[unwrappedToken] = struct{}{}
					tokens = append(tokens, unwrappedToken)
				}
			}
		}
	}

	return tokens
}

// ExpiresAt is the hook's expiry when the hook implements HookWithExpiry. A pool without such a hook
// never expires.
func (p *PoolSimulator) ExpiresAt() time.Time {
	if h, ok := p.hook.(HookWithExpiry); ok {
		return h.ExpiresAt()
	}
	return time.Time{}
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
	if v4SwapInfo.FewReserve != nil {
		p.fewReserves[v4SwapInfo.FewIdx] = new(uint256.Int).Set(v4SwapInfo.FewReserve)
	}
	params.SwapInfo = v4SwapInfo.PoolSwapInfo
	// A taxed swap moves the pool by its PoolManager-side amounts, not the swapper's.
	if v4SwapInfo.EffectiveAmountIn != nil {
		params.TokenAmountIn.Amount = v4SwapInfo.EffectiveAmountIn
	}
	if v4SwapInfo.GrossAmountOut != nil {
		params.TokenAmountOut.Amount = v4SwapInfo.GrossAmountOut
	}

	// p.PoolSimulator tracks reserves at each currency's real on-chain decimals (see
	// NewPoolSimulator); TokenAmountIn/Out here are in the wrapped-native address's decimals
	// for a native-flagged leg, so rescale before applying, mirroring the Unwrap/WrapNativeAmount
	// pair CalcAmountOut/CalcAmountIn apply around the same v3 math.
	if idx := p.GetTokenIndex(params.TokenAmountIn.Token); idx >= 0 && p.staticExtra.IsNative[idx] {
		params.TokenAmountIn.Amount = valueobject.UnwrapNativeAmount(p.chainID, params.TokenAmountIn.Amount)
	}
	if idx := p.GetTokenIndex(params.TokenAmountOut.Token); idx >= 0 && p.staticExtra.IsNative[idx] {
		params.TokenAmountOut.Amount = valueobject.UnwrapNativeAmount(p.chainID, params.TokenAmountOut.Amount)
	}

	p.PoolSimulator.UpdateBalance(params)
	if provider, ok := p.hook.(HookPoolStateProvider); ok {
		state := provider.PoolState()
		p.Info.Reserves = []*big.Int{new(big.Int).Set(state.Reserves[0]), new(big.Int).Set(state.Reserves[1])}
		p.V3Pool.SqrtRatioX96.Set(&state.SqrtPriceX96)
		p.V3Pool.Liquidity.Set(&state.Liquidity)
		p.V3Pool.TickCurrent = state.Tick
	}
}

// GetMetaInfo
// adapt from https://github.com/KyberNetwork/kyberswap-dex-lib-private/blob/c1877a8c19759faeb7d82b6902ed335f0657ce3e/pkg/liquidity-source/uniswap-v4/pool_simulator.go#L201
func (p *PoolSimulator) GetMetaInfo(tokenIn string, tokenOut string) any {
	tokenInAfterWrap, tokenOutBeforeUnwrap := tokenIn, tokenOut
	var wrapMetadata *TokenWrapMetadata

	if p.GetTokenIndex(tokenIn) == -1 {
		for _, wrapper := range p.tokenWrappers {
			if metadata, canWrap := wrapper.CanWrap(p.chainID, tokenIn); canWrap {
				tokenInAfterWrap = metadata.GetWrapToken()
				if metadata.IsUnwrapNative() {
					tokenIn = NativeTokenAddress.Hex()
				}

				wrapMetadata = &TokenWrapMetadata{WrapInfo: &WrapInfo{
					TokenIn:     tokenIn,
					TokenOut:    metadata.GetWrapToken(),
					HookAddress: metadata.GetHook(),
					PoolAddress: metadata.GetPool(),
					TickSpacing: metadata.GetTickSpacing(),
					Fee:         metadata.GetFee(),
					HookData:    metadata.GetHookData(),
				}}
				break
			}
		}
	}

	if p.GetTokenIndex(tokenOut) == -1 {
		for _, wrapper := range p.tokenWrappers {
			if metadata, canUnwrap := wrapper.CanWrap(p.chainID, tokenOut); canUnwrap {
				tokenOutBeforeUnwrap = metadata.GetWrapToken()
				if metadata.IsUnwrapNative() {
					tokenOut = NativeTokenAddress.Hex()
				}

				if wrapMetadata == nil {
					wrapMetadata = &TokenWrapMetadata{}
				}
				wrapMetadata.UnwrapInfo = &WrapInfo{
					TokenIn:     tokenOutBeforeUnwrap,
					TokenOut:    tokenOut,
					HookAddress: metadata.GetHook(),
					PoolAddress: metadata.GetPool(),
					TickSpacing: metadata.GetTickSpacing(),
					Fee:         metadata.GetFee(),
					HookData:    metadata.GetHookData(),
				}
			}
		}
	}

	tokenInAddress, tokenOutAddress := NativeTokenAddress, NativeTokenAddress
	if !p.staticExtra.IsNative[p.GetTokenIndex(tokenInAfterWrap)] {
		tokenInAddress = common.HexToAddress(tokenInAfterWrap)
	}
	if !p.staticExtra.IsNative[p.GetTokenIndex(tokenOutBeforeUnwrap)] {
		tokenOutAddress = common.HexToAddress(tokenOutBeforeUnwrap)
	}

	zeroForOne := tokenInAfterWrap == p.Info.Tokens[0]
	priceLimit := p.GetSqrtPriceLimit(zeroForOne)
	if provider, ok := p.hook.(HookPriceLimitProvider); ok {
		if hookLimit := provider.SqrtPriceLimit(zeroForOne); hookLimit != nil {
			priceLimit = hookLimit
		}
	}

	return PoolMetaInfo{
		BlockNumber:       p.Info.BlockNumber,
		Router:            p.staticExtra.UniversalRouterAddress,
		Permit2Addr:       p.staticExtra.Permit2Address,
		TokenIn:           tokenInAddress,
		TokenOut:          tokenOutAddress,
		Fee:               p.staticExtra.Fee,
		TickSpacing:       p.staticExtra.TickSpacing,
		HookAddress:       p.staticExtra.HooksAddress,
		HookData:          p.hook.GetHookData(),
		PriceLimit:        priceLimit,
		PoolManager:       poolManagerOf(p.staticExtra, p.chainID),
		TokenWrapMetadata: wrapMetadata,
		BuyTaxed:          p.taxHandler.HasBuyTax(tokenOut), // the token CalcAmountOut taxes

		TicksBasedStateBlock: p.StateBlockMeta(),
	}
}

func (s *PoolSimulator) SwapReceiveNativeIn(tokenIn, tokenOut string, _ valueobject.ChainID) bool {
	meta := s.GetMetaInfo(tokenIn, tokenOut).(PoolMetaInfo)
	return meta.TokenIn == NativeTokenAddress
}

func (s *PoolSimulator) SwapReturnNativeOut(tokenIn, tokenOut string, _ valueobject.ChainID) bool {
	meta := s.GetMetaInfo(tokenIn, tokenOut).(PoolMetaInfo)
	return meta.TokenOut == NativeTokenAddress
}
