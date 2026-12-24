package uniswapv3

import (
	"slices"
	"strings"

	"github.com/KyberNetwork/logger"
	"github.com/goccy/go-json"
	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	tickspkg "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/uniswap/v3/ticks"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/valueobject"
)

type PoolSimulator struct {
	V3Pool *Pool
	pool.Sim
	swapFee           int64
	Gas               Gas
	tickMin           int
	tickMax           int
	sqrtPriceLimitMin uint256.Int // GetSqrtRatioAtTick(tickMin) + 1 for zeroForOne swaps
	sqrtPriceLimitMax uint256.Int // GetSqrtRatioAtTick(tickMax) - 1 for oneForZero swaps
	allowEmptyTicks   bool

	buyRestrictedToken string // pons-fun

	// odys-fun launch guard: the launched token's current per-tx cap, set only while its
	// restriction window is active (see forks/odys-fun.Guard)
	maxTxToken  string
	maxTxAmount *uint256.Int

	// stateBlock is Extra.StateBlock. It stays out of the msgpack encoding (a positional array, so a new
	// encoded field would break snapshots written by another version): a decoded simulator has no
	// StateBlock and its meta falls back to BlockNumber.
	stateBlock tickspkg.TicksBasedStateBlock `msgpack:"-"`
}

// NewPoolSimulator reads entityPool.Type/Exchange straight through, so the same constructor
// is registered for every uniswap-v3 fork merged into this package - it needs no per-fork
// wrapper, unlike the factory/tracker/lister which must stamp a DexType onto pools that don't
// carry one yet.
var (
	_ = pool.RegisterFactory1(DexTypeUniswapV3, NewPoolSimulator)
	_ = pool.RegisterFactory1(DexTypePancakeV3, NewPoolSimulator)
	_ = pool.RegisterFactory1(DexTypeRamsesV2, NewPoolSimulator)
	_ = pool.RegisterFactory1(DexTypeSolidlyV3, NewPoolSimulator)
	_ = pool.RegisterFactory1(DexTypeSlipstream, NewPoolSimulator)
	_ = pool.RegisterFactory1(DexTypeNuriV2, NewPoolSimulator)
)

func NewPoolSimulator(entityPool entity.Pool, _ valueobject.ChainID) (*PoolSimulator, error) {
	var extra ExtraTickU256
	if err := json.Unmarshal([]byte(entityPool.Extra), &extra); err != nil {
		return nil, err
	}

	return NewPoolSimulatorWithExtra(entityPool, &extra, SimulatorConfig{})
}

func NewPoolSimulatorWithExtra(entityPool entity.Pool,
	extra *ExtraTickU256, cfg SimulatorConfig) (*PoolSimulator, error) {
	if extra.Tick == nil {
		return nil, ErrTickNil
	}
	// A pool reset for the lens keeps its tick but not its liquidity, until its next read: a hook
	// that allows empty ticks would otherwise build it on a nil liquidity.
	if extra.Liquidity == nil || extra.SqrtPriceX96 == nil {
		return nil, ErrNoState
	}

	v3Ticks := make([]TickU256, 0, len(extra.Ticks))

	// Ticks are sorted from the pool service, so we don't have to do it again here.
	for _, t := range extra.Ticks {
		// LiquidityGross = 0 means the tick is uninitialized.
		if t.LiquidityGross.IsZero() {
			continue
		}
		v3Ticks = append(v3Ticks, t)
	}

	// if the tick list is empty, the pool should be ignored
	// for some uniswap-v4 hooks, we want to bypass this check due to some hooks has no ticks
	if !cfg.AllowEmptyTicks && len(v3Ticks) == 0 {
		return nil, ErrV3TicksEmpty
	}

	// TickSpacing is always populated by the tracker before this pool has any ticks (the
	// AllowEmptyTicks check above already gates construction on that), so an untracked
	// pool fails there first - no feeTier-based fallback mapping is needed.
	tickSpacing := int(extra.TickSpacing)
	if tickSpacing == 0 {
		return nil, ErrInvalidFeeTier
	}
	v3Pool, err := NewPool(
		FeeAmount(entityPool.SwapFee),
		*extra.SqrtPriceX96,
		*extra.Liquidity,
		*extra.Tick,
		v3Ticks,
		tickSpacing,
	)
	if err != nil {
		return nil, err
	}

	tickMin, tickMax := MinTick, MaxTick
	if len(v3Ticks) > 0 {
		tickMin = v3Ticks[0].Index
		tickMax = v3Ticks[len(v3Ticks)-1].Index
	}

	base, err := pool.SimFromEntity(entityPool)
	if err != nil {
		return nil, err
	}
	// token addresses as given, not lowercased
	base.Info.Tokens = []string{"", ""}
	if len(entityPool.Reserves) == 2 && len(entityPool.Tokens) == 2 {
		base.Info.Tokens = []string{entityPool.Tokens[0].Address, entityPool.Tokens[1].Address}
	} else {
		base.Info.Reserves = make([]uint256.Int, 2)
	}

	sim := &PoolSimulator{
		Sim:                base,
		swapFee:            int64(entityPool.SwapFee),
		V3Pool:             v3Pool,
		Gas:                gasForExchange(entityPool.Exchange),
		tickMin:            tickMin,
		tickMax:            tickMax,
		allowEmptyTicks:    cfg.AllowEmptyTicks,
		buyRestrictedToken: extra.BuyRestrictedToken,
		maxTxToken:         extra.MaxTxToken,
		maxTxAmount:        extra.MaxTxAmount,
		stateBlock:         extra.TicksBasedStateBlock,
	}
	if err := GetSqrtRatioAtTick(tickMin, &sim.sqrtPriceLimitMin); err != nil {
		return nil, err
	}
	sim.sqrtPriceLimitMin.AddUint64(&sim.sqrtPriceLimitMin, 1)
	if err := GetSqrtRatioAtTick(tickMax, &sim.sqrtPriceLimitMax); err != nil {
		return nil, err
	}
	sim.sqrtPriceLimitMax.SubUint64(&sim.sqrtPriceLimitMax, 1)
	return sim, nil
}

// GetSqrtPriceLimit get the price limit of pool based on the initialized ticks that this pool has
func (p *PoolSimulator) GetSqrtPriceLimit(zeroForOne bool) *uint256.Int {
	if zeroForOne {
		return &p.sqrtPriceLimitMin
	} else {
		return &p.sqrtPriceLimitMax
	}
}

// CalcAmtIn is CalcAmtInWithPriceLimit with no price limit.
func (p *PoolSimulator) CalcAmtIn(params pool.CalcAmtInParams) (*pool.CalcAmtInResult, error) {
	return p.CalcAmtInWithPriceLimit(params, uint256.Int{})
}

// CalcAmtInWithPriceLimit is CalcAmtIn with an explicit sqrtPriceLimitX96. A zero limit means "no limit".
// It runs the same checks in the same order as CalcAmountInWithPriceLimit.
func (p *PoolSimulator) CalcAmtInWithPriceLimit(params pool.CalcAmtInParams,
	sqrtPriceLimitX96 uint256.Int) (*pool.CalcAmtInResult, error) {
	tokenIn, tokenAmountOut := params.TokenIn, params.TokenAmountOut
	tokenOut := tokenAmountOut.Token
	tokenInIndex, tokenOutIndex := p.GetTokenIndex(tokenIn), p.GetTokenIndex(tokenOut)
	if tokenInIndex < 0 || tokenOutIndex < 0 {
		return nil, ErrInvalidToken
	} else if p.isBuyRestricted(tokenOut) {
		return nil, ErrBuyRestricted
	} else if tokenAmountOut.Amount.Gt(&p.Info.Reserves[tokenOutIndex]) {
		return nil, ErrInsufficientBalance
	} else if p.exceedsMaxTx(tokenOut, &tokenAmountOut.Amount) {
		return nil, ErrMaxTxExceeded
	}

	// A swap is executed exact in, so the pool ends where the exact-in swap of this input leaves it:
	// UpdateState takes that state, see GetInputAmountExactInEnd.
	result, next, err := p.V3Pool.GetInputAmountExactInEnd(tokenInIndex == 0, tokenAmountOut.Amount,
		sqrtPriceLimitX96)
	if err != nil {
		return nil, err
	} else if !p.allowEmptyTicks && result.AmountCalculated.Sign() <= 0 {
		return nil, ErrZeroAmount
	} else if p.exceedsMaxTx(tokenIn, &result.AmountCalculated) {
		return nil, ErrMaxTxExceeded
	}

	b := &calcAmtInBacking{sqrtPrice: next.SqrtRatioX96}
	b.in = pool.TokenAmt{Token: tokenIn, Amount: result.AmountCalculated}
	// The walk can stop at the price limit with output still owed: the quote fills partly and reports it.
	b.remaining = pool.TokenAmt{Token: tokenOut}
	b.remaining.Amount.Neg(&result.RemainingAmountIn)
	b.res = pool.CalcAmtInResult{
		TokenAmountIn:           &b.in,
		RemainingTokenAmountOut: &b.remaining,
		Gas: p.Gas.BaseGas + p.Gas.CrossInitTickGas*int64(result.CrossInitTickLoops) +
			p.Gas.CrossEmptyWordGas*int64(result.CrossEmptyWordLoops),
		SwapInfo: SwapInfo{
			NextStateSqrtRatioX96: &b.sqrtPrice,
			NextStateLiquidity:    next.Liquidity,
			NextStateTickCurrent:  next.CurrentTick,
		},
	}
	return &b.res, nil
}

// calcAmtInBacking holds everything a CalcAmtIn result points to, with uint256 amounts held by value.
type calcAmtInBacking struct {
	res           pool.CalcAmtInResult
	in, remaining pool.TokenAmt
	sqrtPrice     uint256.Int // SwapInfo points here
}

// CalcAmtOut is CalcAmtOutWithPriceLimit with no price limit.
func (p *PoolSimulator) CalcAmtOut(params pool.CalcAmtOutParams) (*pool.CalcAmtOutResult, error) {
	return p.CalcAmtOutWithPriceLimit(params, uint256.Int{})
}

// CalcAmtOutWithPriceLimit is CalcAmtOut with an explicit sqrtPriceLimitX96. A zero limit means
// "no limit". It runs the same checks in the same order as CalcAmountOutWithPriceLimit.
func (p *PoolSimulator) CalcAmtOutWithPriceLimit(params pool.CalcAmtOutParams,
	sqrtPriceLimitX96 uint256.Int) (*pool.CalcAmtOutResult, error) {
	tokenAmountIn, tokenOut := params.TokenAmountIn, params.TokenOut
	tokenIn := tokenAmountIn.Token
	tokenInIndex, tokenOutIndex := p.GetTokenIndex(tokenIn), p.GetTokenIndex(tokenOut)
	if tokenInIndex < 0 || tokenOutIndex < 0 {
		return nil, ErrInvalidToken
	} else if p.isBuyRestricted(tokenOut) {
		return nil, ErrBuyRestricted
	} else if p.exceedsMaxTx(tokenIn, &tokenAmountIn.Amount) {
		return nil, ErrMaxTxExceeded
	}

	zeroForOne := tokenInIndex == 0
	result, err := p.V3Pool.GetOutputAmountV2(zeroForOne, tokenAmountIn.Amount, sqrtPriceLimitX96)
	if err != nil {
		return nil, err
	} else if !p.allowEmptyTicks && result.AmountCalculated.Sign() <= 0 {
		return nil, ErrZeroAmount
	}
	if result.AmountCalculated.Gt(&p.Info.Reserves[tokenOutIndex]) {
		return nil, ErrInsufficientBalance
	} else if p.exceedsMaxTx(tokenOut, &result.AmountCalculated) {
		return nil, ErrMaxTxExceeded
	}

	b := &calcAmtOutBacking{remainingIn: result.RemainingAmountIn, sqrtPrice: result.SqrtRatioX96}
	b.out = pool.TokenAmt{Token: tokenOut, Amount: result.AmountCalculated}
	b.remaining = pool.TokenAmt{Token: tokenIn, Amount: b.remainingIn}
	b.fee = pool.TokenAmt{Token: tokenIn}
	b.res = pool.CalcAmtOutResult{
		TokenAmountOut:         &b.out,
		RemainingTokenAmountIn: &b.remaining,
		Gas: p.Gas.BaseGas + p.Gas.CrossInitTickGas*int64(result.CrossInitTickLoops) +
			p.Gas.CrossEmptyWordGas*int64(result.CrossEmptyWordLoops),
		SwapInfo: SwapInfo{
			RemainingAmountIn:     &b.remainingIn,
			NextStateSqrtRatioX96: &b.sqrtPrice,
			NextStateLiquidity:    result.Liquidity,
			NextStateTickCurrent:  result.CurrentTick,
		},
	}
	return &b.res, nil
}

// calcAmtOutBacking holds everything a CalcAmtOut result points to, with uint256 amounts held by value.
type calcAmtOutBacking struct {
	res                    pool.CalcAmtOutResult
	out, remaining, fee    pool.TokenAmt
	remainingIn, sqrtPrice uint256.Int // SwapInfo points here
}

func (p *PoolSimulator) CloneState() pool.IPoolSim {
	cloned := *p
	v3Pool := *p.V3Pool
	cloned.V3Pool = &v3Pool
	return &cloned
}

func (p *PoolSimulator) UpdateState(params pool.UpdateStateParams) {
	si, ok := params.SwapInfo.(SwapInfo)
	if !ok {
		logger.Warn("failed to UpdateState for UniV3 pool, wrong swapInfo type")
		return
	}
	p.V3Pool.SqrtRatioX96.Set(si.NextStateSqrtRatioX96)
	p.V3Pool.Liquidity.Set(&si.NextStateLiquidity)
	p.V3Pool.TickCurrent = si.NextStateTickCurrent
	inIdx, outIdx := 1, 0
	if p.GetTokenIndex(params.TokenAmountIn.Token) == 0 {
		inIdx, outIdx = 0, 1
	}
	// Copy on write: simulators embedding this one copy it shallowly in CloneState.
	p.Info.Reserves = slices.Clone(p.Info.Reserves)
	in, out := &p.Info.Reserves[inIdx], &p.Info.Reserves[outIdx]
	in.Add(in, &params.TokenAmountIn.Amount)
	if _, underflow := out.SubOverflow(out, &params.TokenAmountOut.Amount); underflow {
		out.Clear()
	}
}

func (p *PoolSimulator) GetMetaInfo(tokenIn string, _ string) any {
	return PoolMeta{
		SwapFee:     uint32(p.swapFee),
		PriceLimit:  p.GetSqrtPriceLimit(tokenIn == p.Info.Tokens[0]),
		BlockNumber: p.Info.BlockNumber,

		TicksBasedStateBlock: p.StateBlockMeta(),
	}
}

// StateBlockMeta is the TicksBasedStateBlock for the meta of this pool and of the pools that embed it.
func (p *PoolSimulator) StateBlockMeta() tickspkg.TicksBasedStateBlock {
	return p.stateBlock.ForMeta(p.Info.BlockNumber)
}

func (p *PoolSimulator) isBuyRestricted(tokenOut string) bool {
	return p.buyRestrictedToken != "" && strings.EqualFold(tokenOut, p.buyRestrictedToken)
}

// exceedsMaxTx reports whether amount, moved on the launched token's leg of the swap
// (whichever side that is - see the CalcAmtOut/In call sites), would revert against
// OdysToken's maxTx() launch guard.
func (p *PoolSimulator) exceedsMaxTx(token string, amount *uint256.Int) bool {
	return p.maxTxAmount != nil && strings.EqualFold(token, p.maxTxToken) && amount.Gt(p.maxTxAmount)
}

func (p *PoolSimulator) CanSwapTo(address string) []string {
	out := p.Sim.CanSwapTo(address)
	if p.buyRestrictedToken == "" {
		return out
	}

	return slices.DeleteFunc(out, p.isBuyRestricted)
}
