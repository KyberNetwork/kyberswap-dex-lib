package ekuboob

import (
	"strings"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/goccy/go-json"
	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/valueobject"
)

var (
	_ = pool.RegisterFactory(DexType, NewPoolSimulator)

	_ pool.IPoolSim               = (*PoolSimulator)(nil)
	_ pool.ICalcAmtOut            = (*PoolSimulator)(nil)
	_ pool.ICalcAmtIn             = (*PoolSimulator)(nil)
	_ pool.IPoolSupportNativeSwap = (*PoolSimulator)(nil)
)

// PoolSimulator simulates Ekubo's on-chain LimitOrders._take to the wei in pure uint256 math.
// Asks and bids slices are immutable for a tracked snapshot; UpdateState advances value-typed
// (askIndex, askSpent, bidIndex, bidSpent, reserves) cursors, making CloneState a shallow copy
// and concurrency-safe without shared mutable integer pointers.
type PoolSimulator struct {
	pool.Pool

	Core        common.Address
	LimitOrders common.Address
	Router      common.Address
	Token0      common.Address
	Token1      common.Address
	Tracked     bool

	asks     []BookLevel
	bids     []BookLevel
	askIndex int
	askSpent uint256.Int
	bidIndex int
	bidSpent uint256.Int
	reserves [2]uint256.Int
}

type sideFillOutcome struct {
	nextIndex        int
	nextSpent        uint256.Int
	startLevel       int32
	limitLevel       int32
	consumed         uint256.Int
	netCost          uint256.Int
	calculated       uint256.Int
	filledLevels     uint32
	clearedWords     uint32
	extraBitmapWords uint32
}

func NewPoolSimulator(params pool.FactoryParams) (*PoolSimulator, error) {
	ep := params.EntityPool
	if len(ep.Tokens) != 2 || ep.Tokens[0] == nil || ep.Tokens[1] == nil || strings.EqualFold(ep.Tokens[0].Address, ep.Tokens[1].Address) {
		return nil, ErrInvalidPool
	}

	staticExtra, token0, token1, err := parseStaticExtra(ep.StaticExtra)
	if err != nil {
		return nil, err
	}
	if staticExtra.MaxAgeSec < 0 {
		return nil, ErrInvalidPool
	}

	if params.ChainID != 0 && !IsSupportedChain(params.ChainID) {
		return nil, ErrUnsupportedChain
	}
	for i, raw := range []string{staticExtra.Token0, staticExtra.Token1} {
		if params.ChainID == 0 && valueobject.IsZero(raw) {
			continue // Only an explicit chain identifies the wrapped native token.
		}
		if !strings.EqualFold(ep.Tokens[i].Address, valueobject.ZeroToWrappedLower(raw, params.ChainID)) {
			return nil, ErrInvalidPool
		}
	}
	if params.Opts.StaleCheck && (ep.Timestamp <= 0 || time.Now().Unix()-ep.Timestamp > maxAgeSeconds(staticExtra.MaxAgeSec)) {
		return nil, ErrStaleState
	}

	var extra Extra
	if ep.Extra != "" {
		if err := json.Unmarshal([]byte(ep.Extra), &extra); err != nil {
			return nil, err
		}
	}

	var (
		asks     []BookLevel
		bids     []BookLevel
		reserves [2]uint256.Int
	)
	if extra.Tracked {
		asks, reserves[0], err = buildBookLevels(extra.Asks, false)
		if err != nil {
			return nil, err
		}
		bids, reserves[1], err = buildBookLevels(extra.Bids, true)
		if err != nil {
			return nil, err
		}
	}

	return &PoolSimulator{
		Pool:        pool.FromEntity(ep),
		Core:        common.HexToAddress(staticExtra.Core),
		LimitOrders: common.HexToAddress(staticExtra.LimitOrders),
		Router:      common.HexToAddress(staticExtra.Router),
		Token0:      token0,
		Token1:      token1,
		Tracked:     extra.Tracked,
		asks:        asks,
		bids:        bids,
		reserves:    reserves,
	}, nil
}

func buildBookLevels(levels []Level, isToken1 bool) ([]BookLevel, uint256.Int, error) {
	var total uint256.Int
	if len(levels) == 0 {
		return nil, total, nil
	}
	out := make([]BookLevel, 0, len(levels))
	for _, item := range levels {
		if item.Depth == nil || item.Depth.IsZero() {
			continue
		}
		if item.Depth.Gt(maxLevelDepth) {
			return nil, uint256.Int{}, ErrAmountOverflow
		}
		if len(out) > 0 {
			prev := out[len(out)-1].Level
			if (isToken1 && item.Level >= prev) || (!isToken1 && item.Level <= prev) {
				return nil, uint256.Int{}, ErrDuplicateLevel
			}
		}
		priceLevel := item.Level
		if isToken1 {
			priceLevel = -item.Level
		}
		priceX128, err := LevelToPriceX128(priceLevel)
		if err != nil {
			return nil, uint256.Int{}, err
		}
		out = append(out, BookLevel{
			Level:     item.Level,
			PriceX128: priceX128,
			Depth:     *item.Depth,
		})
		if _, overflow := total.AddOverflow(&total, item.Depth); overflow {
			return nil, uint256.Int{}, ErrAmountOverflow
		}
	}
	return out, total, nil
}

func (p *PoolSimulator) CalcAmtOut(params pool.CalcAmtOutParams) (*pool.CalcAmtOutResult, error) {
	if !p.Tracked {
		return nil, ErrUntrackedState
	}
	idxIn, idxOut := p.resolveIndices(params.TokenAmountIn.Token, params.TokenOut)
	if idxIn < 0 || idxOut < 0 || idxIn == idxOut {
		return nil, ErrInvalidToken
	}

	amountIn := &params.TokenAmountIn.Amount
	if amountIn.IsZero() {
		return nil, ErrZeroAmount
	}
	if amountIn.Gt(maxInt128) {
		return nil, ErrAmountOverflow
	}

	isToken1 := idxIn == 1
	// Exact-in: increasing = (false != isToken1) = isToken1.
	// Swapping token1 -> token0 fills asks (increasing = true, bookSideIsToken1 = false).
	// Swapping token0 -> token1 fills bids (increasing = false, bookSideIsToken1 = true).
	bookSideIsToken1 := !isToken1

	outcome, err := p.fillSide(bookSideIsToken1, amountIn, false)
	if err != nil {
		return nil, err
	}

	if params.Limit != nil {
		if limit := params.Limit.GetLimit(p.Info.Tokens[idxOut]); limit != nil && outcome.calculated.Gt(limit) {
			return nil, ErrSwapLimitExceeded
		}
	}

	var remainingIn *pool.TokenAmt
	if outcome.consumed.Lt(amountIn) {
		var rem uint256.Int
		rem.Sub(amountIn, &outcome.consumed)
		remainingIn = &pool.TokenAmt{
			Token:  params.TokenAmountIn.Token,
			Amount: rem,
		}
	}

	return &pool.CalcAmtOutResult{
		TokenAmountOut: &pool.TokenAmt{
			Token:  params.TokenOut,
			Amount: outcome.calculated,
		},
		RemainingTokenAmountIn: remainingIn,
		Gas:                    EstimateTakeGas(outcome.filledLevels, outcome.clearedWords, outcome.extraBitmapWords),
		SwapInfo: SwapInfo{
			Forwardee:  p.LimitOrders,
			Token0:     p.Token0,
			Token1:     p.Token1,
			IsToken1:   isToken1,
			IsExactOut: false,
			StartLevel: outcome.startLevel,
			LimitLevel: bufferedLimitLevel(bookSideIsToken1, outcome.limitLevel),
			// Kyber splits the remainder off-chain. Execute only the allocated
			// input and reject short fills, including in a multi-hop route.
			AllowPartial:     false,
			ConsumeAll:       true,
			ConsumedAmount:   outcome.consumed.Clone(),
			NetCostAmount:    outcome.netCost.Clone(),
			bookSideIsToken1: bookSideIsToken1,
			nextIndex:        outcome.nextIndex,
			nextSpent:        outcome.nextSpent,
			filledOut:        outcome.calculated,
		},
	}, nil
}

// CalcAmtIn computes the minimal TokenAmountIn whose exact-in CalcAmtOut covers TokenAmountOut.
// Because LimitOrders._take prices every level at cost = ceil(filled * priceX128 / 2^128) and caps
// exact-in at floor(remaining * 2^128 / priceX128), minimal exact-in input and on-chain exact-out
// cost are mathematically identical to the wei across any number of levels.
func (p *PoolSimulator) CalcAmtIn(params pool.CalcAmtInParams) (*pool.CalcAmtInResult, error) {
	if !p.Tracked {
		return nil, ErrUntrackedState
	}
	idxIn, idxOut := p.resolveIndices(params.TokenIn, params.TokenAmountOut.Token)
	if idxIn < 0 || idxOut < 0 || idxIn == idxOut {
		return nil, ErrInvalidToken
	}

	wantOut := &params.TokenAmountOut.Amount
	if wantOut.IsZero() {
		return nil, ErrZeroAmount
	}
	if wantOut.Gt(maxInt128) {
		return nil, ErrAmountOverflow
	}

	// Swapping tokenIn -> tokenOut means wanting tokenOut:
	// idxOut == 0 (want token0) -> fills asks (bookSideIsToken1 = false).
	// idxOut == 1 (want token1) -> fills bids (bookSideIsToken1 = true).
	bookSideIsToken1 := idxOut == 1

	var target uint256.Int
	target.Set(wantOut)
	var limitRemaining uint256.Int
	if params.Limit != nil {
		if limit := params.Limit.GetLimit(p.Info.Tokens[idxOut]); limit != nil {
			if limit.IsZero() {
				return nil, ErrSwapLimitExceeded
			}
			if target.Gt(limit) {
				limitRemaining.Sub(&target, limit)
				target.Set(limit)
			}
		}
	}

	outcome, err := p.fillSide(bookSideIsToken1, &target, true)
	if err != nil {
		return nil, err
	}

	var totalRemaining uint256.Int
	if outcome.consumed.Lt(&target) {
		totalRemaining.Sub(&target, &outcome.consumed)
	}
	totalRemaining.Add(&totalRemaining, &limitRemaining)

	var remainingOut *pool.TokenAmt
	if !totalRemaining.IsZero() {
		remainingOut = &pool.TokenAmt{Token: params.TokenAmountOut.Token, Amount: totalRemaining}
	}

	// Kyber executes exact-in. At prices below one, a single input unit may
	// buy more than requested. Use the executed amount for inventory, limits
	// and gas so subsequent splits cannot spend the same liquidity twice.
	input := &pool.TokenAmt{Token: params.TokenIn, Amount: outcome.calculated}
	execution, err := p.CalcAmtOut(pool.CalcAmtOutParams{
		TokenAmountIn: *input, TokenOut: params.TokenAmountOut.Token, Limit: params.Limit,
	})
	if err != nil {
		return nil, err
	}
	return &pool.CalcAmtInResult{
		TokenAmountIn:           input,
		RemainingTokenAmountOut: remainingOut,
		Gas:                     execution.Gas,
		SwapInfo:                execution.SwapInfo,
	}, nil
}

func (p *PoolSimulator) fillSide(
	bookSideIsToken1 bool,
	specified *uint256.Int,
	isExactOut bool,
) (sideFillOutcome, error) {
	var (
		levels []BookLevel
		idx    int
		spent  uint256.Int
	)
	if bookSideIsToken1 {
		levels = p.bids
		idx = p.bidIndex
		spent = p.bidSpent
	} else {
		levels = p.asks
		idx = p.askIndex
		spent = p.askSpent
	}

	if idx >= len(levels) {
		return sideFillOutcome{}, ErrEmptyBook
	}

	startLevel := levels[idx].Level
	limitLevel := startLevel

	var (
		specifiedRemaining uint256.Int
		calculated         uint256.Int
		netCost            uint256.Int
		filledLevels       uint32
		clearedWords       uint32
		clearedWord        int32 = -1
	)
	specifiedRemaining.Set(specified)

	for !specifiedRemaining.IsZero() && idx < len(levels) {
		entry := &levels[idx]
		if !entry.Depth.Gt(&spent) {
			return sideFillOutcome{}, ErrBookStateDrift
		}
		limitLevel = entry.Level

		// A level is exhausted when what remains covers all it has left. For an exact input that is
		// floor(remaining * 2^128 / price) >= filled, the same as remaining >= ceil(filled * price / 2^128),
		// so only the level a take ends in needs the division.
		var filled uint256.Int
		filled.Sub(&entry.Depth, &spent)
		cost := MulPriceX128Up(&filled, &entry.PriceX128)
		needed := &cost
		if isExactOut {
			needed = &filled
		}
		exhausted := !specifiedRemaining.Lt(needed)
		if !exhausted {
			if isExactOut {
				filled = specifiedRemaining
			} else {
				filled = DivPriceX128Down(&specifiedRemaining, &entry.PriceX128)
			}
			cost = MulPriceX128Up(&filled, &entry.PriceX128)
		}

		if !filled.IsZero() {
			filledLevels++

			if isExactOut {
				specifiedRemaining.Sub(&specifiedRemaining, &filled)
				if _, overflow := calculated.AddOverflow(&calculated, &cost); overflow {
					return sideFillOutcome{}, ErrAmountOverflow
				}
			} else {
				// cost <= specifiedRemaining, as filled is at most floor(specifiedRemaining * 2^128 / priceX128).
				specifiedRemaining.Sub(&specifiedRemaining, &cost)
				netCost.Add(&netCost, &cost)
				calculated.Add(&calculated, &filled)
			}

			if exhausted {
				idx++
				spent.Clear()
				if word := bitmapWord(entry.Level); word != clearedWord {
					clearedWord = word
					clearedWords++
				}
			} else {
				spent.Add(&spent, &filled)
			}
		}

		// Mirror LimitOrders.sol#_take line 192: prices only worsen past this level, so an exact input
		// that cannot buy 1 more unit here ends the take. With consumeAll=true (standard non-partial hop),
		// the book keeps that sub-1-output-unit remainder so the hop consumes its exact input.
		if !isExactOut {
			minOne := MinCostForOne(&entry.PriceX128)
			if specifiedRemaining.Lt(&minOne) {
				specifiedRemaining.Clear()
			}
		}
	}

	if calculated.Gt(maxInt128) {
		return sideFillOutcome{}, ErrAmountOverflow
	}
	if !isExactOut && calculated.IsZero() {
		return sideFillOutcome{}, ErrAmountInTooSmall
	}

	var consumed uint256.Int
	consumed.Sub(specified, &specifiedRemaining)
	if isExactOut && consumed.IsZero() {
		return sideFillOutcome{}, ErrEmptyBook
	}

	return sideFillOutcome{
		nextIndex:        idx,
		nextSpent:        spent,
		startLevel:       startLevel,
		limitLevel:       limitLevel,
		consumed:         consumed,
		netCost:          netCost,
		calculated:       calculated,
		filledLevels:     filledLevels,
		clearedWords:     clearedWords,
		extraBitmapWords: BitmapWordsSpanned(startLevel, limitLevel),
	}, nil
}

// bufferedLimitLevel moves the last level a quote fills LimitLevelBuffer levels further from the best price.
func bufferedLimitLevel(bookSideIsToken1 bool, level int32) int32 {
	if bookSideIsToken1 {
		return max(level-LimitLevelBuffer, MinLevel)
	}
	return min(level+LimitLevelBuffer, MaxLevel)
}

func (p *PoolSimulator) CloneState() pool.IPoolSim {
	cloned := *p
	return &cloned
}

func (p *PoolSimulator) UpdateState(params pool.UpdateStateParams) {
	info, ok := params.SwapInfo.(SwapInfo)
	if !ok {
		if ptr, okPtr := params.SwapInfo.(*SwapInfo); okPtr && ptr != nil {
			info = *ptr
		} else {
			return
		}
	}

	if info.bookSideIsToken1 {
		p.bidIndex = info.nextIndex
		p.bidSpent = info.nextSpent
		if p.reserves[1].Gt(&info.filledOut) {
			p.reserves[1].Sub(&p.reserves[1], &info.filledOut)
		} else {
			p.reserves[1].Clear()
		}
	} else {
		p.askIndex = info.nextIndex
		p.askSpent = info.nextSpent
		if p.reserves[0].Gt(&info.filledOut) {
			p.reserves[0].Sub(&p.reserves[0], &info.filledOut)
		} else {
			p.reserves[0].Clear()
		}
	}

	if params.SwapLimit != nil {
		idxOut := 0
		if info.bookSideIsToken1 {
			idxOut = 1
		}
		_, _, _ = params.SwapLimit.UpdateLimit(
			p.Info.Tokens[idxOut],
			p.Info.Tokens[1-idxOut],
			&info.filledOut,
			info.ConsumedAmount,
		)
	}
}

func (p *PoolSimulator) GetReserves() []uint256.Int {
	return []uint256.Int{p.reserves[0], p.reserves[1]}
}

func (p *PoolSimulator) CalcLimit() map[string]*uint256.Int {
	return nil
}

// CanSwapFrom advertises only directions that currently have resting book liquidity:
// swapping from Tokens[1] to Tokens[0] requires asks; swapping from Tokens[0] to Tokens[1] requires bids.
func (p *PoolSimulator) CanSwapFrom(address string) []string {
	if !p.Tracked {
		return nil
	}
	switch p.resolveTokenIndex(address) {
	case 0:
		if p.bidIndex < len(p.bids) {
			return []string{p.Info.Tokens[1]}
		}
	case 1:
		if p.askIndex < len(p.asks) {
			return []string{p.Info.Tokens[0]}
		}
	}
	return nil
}

func (p *PoolSimulator) CanSwapTo(address string) []string {
	if !p.Tracked {
		return nil
	}
	switch p.resolveTokenIndex(address) {
	case 0:
		if p.askIndex < len(p.asks) {
			return []string{p.Info.Tokens[1]}
		}
	case 1:
		if p.bidIndex < len(p.bids) {
			return []string{p.Info.Tokens[0]}
		}
	}
	return nil
}

func (p *PoolSimulator) GetMetaInfo(tokenIn, _ string) any {
	return PoolMeta{
		ApprovalInfo: pool.ApprovalInfo{ApprovalAddress: hexutil.Encode(p.Router[:])},
		Core:         p.Core,
		LimitOrders:  p.LimitOrders,
		Router:       p.Router,
		Token0:       p.Token0,
		Token1:       p.Token1,
		IsToken1:     p.resolveTokenIndex(tokenIn) == 1,
		BlockNumber:  p.Info.BlockNumber,
	}
}

func (p *PoolSimulator) SwapReceiveNativeIn(tokenIn, _ string, _ valueobject.ChainID) bool {
	switch p.resolveTokenIndex(tokenIn) {
	case 0:
		return valueobject.IsZeroAddress(p.Token0)
	case 1:
		return valueobject.IsZeroAddress(p.Token1)
	default:
		return false
	}
}

func (p *PoolSimulator) SwapReturnNativeOut(_, tokenOut string, _ valueobject.ChainID) bool {
	switch p.resolveTokenIndex(tokenOut) {
	case 0:
		return valueobject.IsZeroAddress(p.Token0)
	case 1:
		return valueobject.IsZeroAddress(p.Token1)
	default:
		return false
	}
}

func (p *PoolSimulator) resolveTokenIndex(token string) int {
	for i, t := range p.Info.Tokens {
		if t == token || strings.EqualFold(t, token) {
			return i
		}
	}
	return -1
}

func (p *PoolSimulator) resolveIndices(tokenA, tokenB string) (int, int) {
	return p.resolveTokenIndex(tokenA), p.resolveTokenIndex(tokenB)
}
