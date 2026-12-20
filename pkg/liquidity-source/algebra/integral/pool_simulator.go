package integral

import (
	"errors"
	"fmt"
	"math"
	"math/big"
	"strings"
	"time"

	"github.com/KyberNetwork/logger"
	v3Entities "github.com/KyberNetwork/uniswapv3-sdk-uint256/entities"
	v3Utils "github.com/KyberNetwork/uniswapv3-sdk-uint256/utils"
	"github.com/goccy/go-json"
	"github.com/holiman/uint256"
	"github.com/samber/lo"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/algebra/integral/nami"
	uniswapv3 "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/uniswap/v3"
	tickspkg "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/uniswap/v3/ticks"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/big256"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/bignumber"
)

type PoolSimulator struct {
	pool.Pool

	globalState GlobalState
	liquidity   *uint256.Int

	ticks   *v3Entities.TickListDataProvider
	tickMin int32
	tickMax int32

	timepoints       *TimepointStorage
	volatilityOracle *VolatilityOraclePlugin
	dynamicFee       *DynamicFeeConfig
	slidingFee       *SlidingFeeConfig
	// pending is the timepoint, oracle and last fee the plugin writes at the simulator's first swap,
	// computed when the pool is built, at that time, and shared by its clones. A quote prices with it and
	// never writes: a host quotes its shared base simulator and clones it for other requests, so a quote
	// that wrote would change theirs. The first UpdateBalance stores it and sets pending to nil. It is
	// nil from the start when the swap's plugin path writes no timepoint.
	pending *pendingWrite
	// The timepoints are never written once a simulator holds them: every write goes into a new
	// copy-on-write overlay (TimepointStorage.clone), so clones share them. A host clones a simulator
	// before it calls UpdateBalance, so nothing quotes or clones a simulator while it is updated.

	// swapFeeFactors are the fee factors the next swap takes on a pool priced by its fee factors: the
	// plugin's stored factors, moved by the price change since its last timepoint, whose tick and time
	// are lastTick and lastTimepointTs. Quotes only read them, and UpdateBalance replaces them, so a
	// quote never changes another quote, a clone's or a concurrent one.
	swapFeeFactors  *SlidingFeeConfig
	lastTick        int32
	lastTimepointTs uint32

	useBasePluginV2 bool
	namiFee         *nami.Config
	namiStaleCheck  bool

	// stateBlock is Extra.StateBlock. It stays out of the msgpack encoding (a positional array, so a new
	// encoded field would break snapshots written by another version): a decoded simulator has no
	// StateBlock and its meta falls back to BlockNumber.
	stateBlock tickspkg.TicksBasedStateBlock `msgpack:"-"`
}

var _ = pool.RegisterFactory(DexType, newPoolSimulatorWithParams)

func newPoolSimulatorWithParams(params pool.FactoryParams) (*PoolSimulator, error) {
	p, err := NewPoolSimulator(params.EntityPool)
	if err != nil {
		return nil, err
	}
	p.namiStaleCheck = params.Opts.StaleCheck
	if err = p.checkNamiSnapshot(); err != nil {
		return nil, err
	}
	return p, nil
}

func (p *PoolSimulator) checkNamiSnapshot() error {
	if !p.namiStaleCheck {
		return nil
	}
	if p.namiFee == nil {
		if p.Info.Exchange == "nami-v4" {
			return ErrNamiStaleSnapshot
		}
		return nil
	}
	now, snapshot := uint64(blockTimestamp()), p.namiFee.SnapshotTimestamp
	if snapshot == 0 || snapshot > now || now-snapshot > nami.MaxSnapshotAge {
		return ErrNamiStaleSnapshot
	}
	return nil
}

func NewPoolSimulator(entityPool entity.Pool) (*PoolSimulator, error) {
	var extra Extra
	if err := json.Unmarshal([]byte(entityPool.Extra), &extra); err != nil {
		return nil, err
	}

	var staticExtra StaticExtra
	if err := json.Unmarshal([]byte(entityPool.StaticExtra), &staticExtra); err != nil {
		return nil, err
	}

	tokens := make([]string, 2)
	reserves := make([]*big.Int, 2)
	if len(entityPool.Reserves) == 2 && len(entityPool.Tokens) == 2 {
		tokens[0] = entityPool.Tokens[0].Address
		reserves[0] = bignumber.NewBig10(entityPool.Reserves[0])
		tokens[1] = entityPool.Tokens[1].Address
		reserves[1] = bignumber.NewBig10(entityPool.Reserves[1])
	} else {
		return nil, ErrInvalidToken
	}

	// if the tick list is empty, the pool should be ignored
	if len(extra.Ticks) == 0 {
		return nil, ErrTicksEmpty
	}

	ticks, err := v3Entities.NewTickListDataProvider(extra.Ticks, 1)
	if err != nil {
		return nil, err
	}

	tickMin := extra.Ticks[0].Index
	tickMax := extra.Ticks[len(extra.Ticks)-1].Index

	p := &PoolSimulator{
		Info: pool.PoolInfo{
			Address:     strings.ToLower(entityPool.Address),
			Exchange:    entityPool.Exchange,
			Type:        entityPool.Type,
			Tokens:      tokens,
			Reserves:    reserves,
			BlockNumber: entityPool.BlockNumber,
		},
		globalState:      extra.GlobalState,
		liquidity:        extra.Liquidity,
		ticks:            ticks,
		tickMin:          int32(tickMin),
		tickMax:          int32(tickMax),
		timepoints:       NewTimepointStorage(extra.Timepoints),
		volatilityOracle: extra.VolatilityOracle,
		dynamicFee:       extra.DynamicFee,
		slidingFee:       extra.SlidingFee,
		useBasePluginV2:  staticExtra.UseBasePluginV2,
		namiFee:          extra.NamiFee,
		stateBlock:       extra.TicksBasedStateBlock,
	}
	if p.usesFeeFactors() && p.volatilityOracle != nil {
		p.lastTick = p.getLastTick()
		p.lastTimepointTs = p.volatilityOracle.LastTimepointTimestamp
		if p.swapFeeFactors, err = p.nextFeeFactors(p.slidingFee, p.globalState.Tick); err != nil {
			return nil, err
		}
	}
	p.pending = newPendingWrite(p, blockTimestamp())
	return p, nil
}

func (p *PoolSimulator) CalcAmountOut(param pool.CalcAmountOutParams) (*pool.CalcAmountOutResult, error) {
	tokenAmtIn, tokenOut := param.TokenAmountIn, param.TokenOut
	tokenIn := tokenAmtIn.Token
	var amtRequired uint256.Int
	if amtRequired.SetFromBig(tokenAmtIn.Amount) {
		return nil, ErrInvalidAmountRequired
	}

	b := &calcAmountOutBacking{}
	if err := p.swap(tokenIn, tokenOut, &amtRequired, &b.o); err != nil {
		return nil, err
	} else if b.o.calculated.IsZero() {
		return nil, ErrZeroAmountCalculated
	}

	b.o.calculated.Neg(&b.o.calculated)
	b.out = pool.TokenAmount{Token: tokenOut, Amount: big256.ToBigBacked(&b.outBI, &b.outWords, &b.o.calculated)}
	b.remaining = pool.TokenAmount{Token: tokenIn,
		Amount: big256.ToBigBacked(&b.remainingBI, &b.remainingWords, &b.o.remaining)}
	b.fee = pool.TokenAmount{Token: tokenIn, Amount: big256.ToBigBacked(&b.feeBI, &b.feeWords, &b.o.fee)}
	b.res = pool.CalcAmountOutResult{
		TokenAmountOut:         &b.out,
		RemainingTokenAmountIn: &b.remaining,
		Fee:                    &b.fee,
		Gas:                    b.o.gas,
		SwapInfo:               b.o.stateUpdate(),
	}
	return &b.res, nil
}

// calcAmtOut quotes as CalcAmountOut does, through its IPoolSim adapter, with uint256 amounts and the
// swap's steps made by q.
func (p *PoolSimulator) calcAmtOut(param pool.CalcAmtOutParams, q *SwapCheckpoints) (*pool.CalcAmtOutResult,
	error) {
	tokenIn, tokenOut := param.TokenAmountIn.Token, param.TokenOut
	amtRequired := param.TokenAmountIn.Amount
	o := &swapOutcome{}
	if err := p.swapWith(tokenIn, tokenOut, &amtRequired, o, q); err != nil {
		return nil, err
	} else if o.calculated.IsZero() {
		return nil, ErrZeroAmountCalculated
	}
	return &pool.CalcAmtOutResult{
		TokenAmountOut:         &pool.TokenAmt{Token: tokenOut, Amount: *o.calculated.Neg(&o.calculated)},
		RemainingTokenAmountIn: &pool.TokenAmt{Token: tokenIn, Amount: o.remaining},
		Gas:                    o.gas,
		SwapInfo:               o.stateUpdate(),
	}, nil
}

func (p *PoolSimulator) CalcAmountIn(param pool.CalcAmountInParams) (*pool.CalcAmountInResult, error) {
	tokenIn, tokenAmtOut := param.TokenIn, param.TokenAmountOut
	tokenOut := tokenAmtOut.Token
	var amtRequired uint256.Int
	if amtRequired.SetFromBig(tokenAmtOut.Amount) {
		return nil, ErrInvalidAmountRequired
	}

	b := &calcAmountInBacking{}
	if err := p.swap(tokenIn, tokenOut, amtRequired.Neg(&amtRequired), &b.o); err != nil {
		return nil, err
	} else if b.o.calculated.IsZero() {
		return nil, ErrZeroAmountCalculated
	}

	b.o.remaining.Neg(&b.o.remaining)
	b.in = pool.TokenAmount{Token: tokenIn, Amount: big256.ToBigBacked(&b.inBI, &b.inWords, &b.o.calculated)}
	b.remaining = pool.TokenAmount{Token: tokenOut,
		Amount: big256.ToBigBacked(&b.remainingBI, &b.remainingWords, &b.o.remaining)}
	b.fee = pool.TokenAmount{Token: tokenIn, Amount: big256.ToBigBacked(&b.feeBI, &b.feeWords, &b.o.fee)}
	b.res = pool.CalcAmountInResult{
		TokenAmountIn:           &b.in,
		RemainingTokenAmountOut: &b.remaining,
		Fee:                     &b.fee,
		Gas:                     b.o.gas,
		SwapInfo:                b.o.stateUpdate(),
	}
	return &b.res, nil
}

// swapOutcome is what a swap leaves: amounts, fees, gas and the pool state after it.
type swapOutcome struct {
	remaining     uint256.Int // amountRequired left unswapped, signed like the request
	calculated    uint256.Int // signed: negative output for exact-in, positive input for exact-out
	fee           uint256.Int // community plus plugin fee
	price         uint256.Int
	liquidity     uint256.Int
	tick          int32
	gas           int64
	namiTimepoint *NamiTimepointUpdate
	write         *pendingWrite // the pending write the quote priced with, for UpdateBalance to store
	writeFee      uint16
}

func (o *swapOutcome) stateUpdate() StateUpdate {
	return StateUpdate{Liquidity: &o.liquidity, Price: &o.price, Tick: o.tick, NamiTimepoint: o.namiTimepoint,
		write: o.write, writeFee: o.writeFee}
}

// calcAmountOutBacking holds everything a CalcAmountOut result points to, so a quote costs one
// allocation for it plus the SwapInfo interface box.
type calcAmountOutBacking struct {
	res                                pool.CalcAmountOutResult
	out, remaining, fee                pool.TokenAmount
	o                                  swapOutcome
	outBI, remainingBI, feeBI          big.Int
	outWords, remainingWords, feeWords [4]big.Word
}

// calcAmountInBacking is calcAmountOutBacking for CalcAmountIn.
type calcAmountInBacking struct {
	res                               pool.CalcAmountInResult
	in, remaining, fee                pool.TokenAmount
	o                                 swapOutcome
	inBI, remainingBI, feeBI          big.Int
	inWords, remainingWords, feeWords [4]big.Word
}

// swap quotes amtRequired (positive exact-in, negative exact-out) into o, consuming amtRequired.
func (p *PoolSimulator) swap(tokenIn, tokenOut string, amtRequired *uint256.Int, o *swapOutcome) error {
	return p.swapWith(tokenIn, tokenOut, amtRequired, o, nil)
}

// swapWith is swap with its steps made by q, or by calculateSwap when q is nil. Both are called directly, not
// through a func value, so that escape analysis keeps the plain path's amounts and outcome on the caller's stack.
func (p *PoolSimulator) swapWith(tokenIn, tokenOut string, amtRequired *uint256.Int, o *swapOutcome,
	q *SwapCheckpoints) error {
	if !p.globalState.Unlocked {
		return ErrPoolLocked
	}

	tokenInIndex, tokenOutIndex := p.GetTokenIndex(tokenIn), p.GetTokenIndex(tokenOut)
	if tokenInIndex < 0 || tokenOutIndex < 0 {
		return ErrInvalidToken
	}

	zeroForOne := tokenInIndex == 0
	v := quoteView{oracle: p.volatilityOracle, timepoints: p.timepoints, lastFee: p.globalState.LastFee,
		pending: p.pending}
	if v.pending != nil {
		v.oracle, v.timepoints = v.pending.oracle, v.pending.timepoints
	}
	var overrideFee, pluginFee uint32
	var err error
	if p.hasUnknownFeeModel() {
		return ErrUnknownPluginFee
	}
	if p.namiFee != nil {
		// A Nami swap writes its own timepoint (namiTimepoint), never the pending one.
		v.pending = nil
		overrideFee, o.namiTimepoint, err = p.beforeNamiSwap(zeroForOne)
	} else if p.slidingFee != nil && p.slidingFee.SlidingFeeEnabled {
		overrideFee, pluginFee, err = p.beforeSwapSliding(&v, zeroForOne)
	} else if p.useBasePluginV2 && p.slidingFee != nil && p.slidingFee.FeeType {
		overrideFee, pluginFee, err = p.beforeSwapV2(&v, zeroForOne)
	} else {
		overrideFee, pluginFee, err = p.beforeSwapV1(&v, zeroForOne)
	}
	if err != nil {
		return err
	}

	var priceLimit uint256.Int
	if err = p.sqrtPriceLimit(zeroForOne, &priceLimit); err != nil {
		return err
	}
	o.write, o.writeFee = v.pending, v.lastFee
	if q != nil {
		return q.calculateSwap(overrideFee, pluginFee, v.lastFee, zeroForOne, amtRequired, &priceLimit, o)
	}
	return p.calculateSwap(overrideFee, pluginFee, v.lastFee, zeroForOne, amtRequired, &priceLimit, o)
}

func (p *PoolSimulator) CloneState() pool.IPoolSimulator {
	cloned := *p
	cloned.liquidity = p.liquidity.Clone()
	cloned.globalState.Price = p.globalState.Price.Clone()
	return &cloned
}

func (p *PoolSimulator) UpdateBalance(params pool.UpdateBalanceParams) {
	si, ok := params.SwapInfo.(StateUpdate)
	if !ok {
		logger.Warnf("failed to UpdateBalance for Algebra %v %v pool, wrong swapInfo type",
			p.Info.Address, p.Info.Exchange)
		return
	}
	if p.swapFeeFactors != nil {
		// The swap stored the factors it took, and wrote a timepoint at the tick it started from,
		// unless the plugin had written one in that second already. The swap's time is the one its
		// timepoint write took, once per simulator: a route's swaps share one block, as on-chain,
		// however the wall clock moves between them.
		p.applyWrite(si.write, si.writeFee)
		if o := p.volatilityOracle; o != nil && o.LastTimepointTimestamp != p.lastTimepointTs {
			p.lastTick, p.lastTimepointTs = p.globalState.Tick, o.LastTimepointTimestamp
		}
		next, err := p.nextFeeFactors(p.swapFeeFactors, si.Tick)
		if err != nil {
			logger.Warnf("failed to update the fee factors of Algebra %v %v pool: %v",
				p.Info.Address, p.Info.Exchange, err)
		}
		p.swapFeeFactors = next
	}
	if p.swapFeeFactors == nil {
		p.applyWrite(si.write, si.writeFee)
	}
	p.liquidity = si.Liquidity.Clone()
	p.globalState.Price = si.Price.Clone()
	p.globalState.Tick = si.Tick
	if si.NamiTimepoint != nil {
		oracle := *p.volatilityOracle
		oracle.TimepointIndex = si.NamiTimepoint.Index
		oracle.LastTimepointTimestamp = si.NamiTimepoint.Timestamp
		timepoints := p.timepoints.clone()
		point := si.NamiTimepoint.Timepoint
		if point.VolatilityCumulative != nil {
			point.VolatilityCumulative = point.VolatilityCumulative.Clone()
		}
		timepoints.set(si.NamiTimepoint.Index, point)
		p.volatilityOracle, p.timepoints = &oracle, timepoints
	}
}

func (p *PoolSimulator) GetMetaInfo(tokenIn string, _ string) any {
	zeroForOne := strings.EqualFold(tokenIn, p.Info.Tokens[0])
	priceLimit, _ := p.getSqrtPriceLimit(zeroForOne)
	return PoolMeta{
		BlockNumber: p.Info.BlockNumber,
		PriceLimit:  priceLimit,

		TicksBasedStateBlock: p.stateBlock.ForMeta(p.Info.BlockNumber),
	}
}

/**
 * getSqrtPriceLimit get the price limit of pool based on the initialized ticks that this pool has
 */
func (p *PoolSimulator) getSqrtPriceLimit(zeroForOne bool) (*uint256.Int, error) {
	var sqrtPriceX96Limit uint256.Int
	if err := p.sqrtPriceLimit(zeroForOne, &sqrtPriceX96Limit); err != nil {
		return nil, err
	}
	return &sqrtPriceX96Limit, nil
}

func (p *PoolSimulator) sqrtPriceLimit(zeroForOne bool, sqrtPriceX96Limit *uint256.Int) error {
	tickLimit := lo.Ternary(zeroForOne, p.tickMin, p.tickMax)
	if err := uniswapv3.GetSqrtRatioAtTick(int(tickLimit), sqrtPriceX96Limit); err != nil {
		return err
	}
	if tickLimit == v3Utils.MinTick || tickLimit == v3Utils.MaxTick {
		if zeroForOne {
			sqrtPriceX96Limit.AddUint64(sqrtPriceX96Limit, 1)
		} else {
			sqrtPriceX96Limit.SubUint64(sqrtPriceX96Limit, 1)
		}
	}
	return nil
}

var blockTimestamp = func() uint32 { return uint32(time.Now().Unix()) }

// pendingWrite is what the plugin's beforeSwap writes at a simulator's first swap, at time ts: the
// oracle and an overlay of the timepoints holding the new timepoint, and, for the dynamic fee of
// beforeSwapV1, the last fee of each direction. It depends only on the state the pool was built with,
// so a simulator computes it once and its clones share it until they swap.
type pendingWrite struct {
	oracle     *VolatilityOraclePlugin
	timepoints *TimepointStorage
	err        error     // the timepoint write's
	fee        [2]uint16 // the last fee after beforeSwapV1, zeroForOne first
	feeErr     [2]error
}

// newPendingWrite is p's pendingWrite at ts, or nil when p's swaps write no timepoint: beforeSwapV1
// writes only with the before-swap flag and a dynamic fee, the sliding and V2 plugins always. A Nami
// pool's swap writes its own timepoint (beforeNamiSwap), so it has none here either.
func newPendingWrite(p *PoolSimulator, ts uint32) *pendingWrite {
	if p.namiFee != nil {
		return nil
	}
	v1Fee := p.globalState.PluginConfig&BEFORE_SWAP_FLAG != 0 && p.dynamicFee != nil
	sliding := p.slidingFee != nil && p.slidingFee.SlidingFeeEnabled
	v2 := !sliding && p.useBasePluginV2 && p.slidingFee != nil && p.slidingFee.FeeType
	if !sliding && !v2 && !v1Fee {
		return nil
	}
	w := &pendingWrite{oracle: p.volatilityOracle, timepoints: p.timepoints}
	if o := p.volatilityOracle; o != nil { // the plugin keeps an oracle
		if !o.IsInitialized {
			w.err = ErrNotInitialized
			return w
		}
		oracle := *o
		w.oracle, w.timepoints = &oracle, p.timepoints.clone()
		oracle.LastTimepointTimestamp = ts
		if oracle.TimepointIndex, _, w.err = w.timepoints.write(o.TimepointIndex, ts, p.globalState.Tick); w.err != nil {
			return w
		}
	}
	w.fee = [2]uint16{p.globalState.LastFee, p.globalState.LastFee}
	if !v1Fee || v2 {
		return w
	}
	for d, zeroForOne := range [2]bool{true, false} {
		var newFee uint16
		if p.dynamicFee.ZeroToOne != 0 || p.dynamicFee.OneToZero != 0 {
			// https://berascan.com/address/0x2393BcDBB298A4905f9885109B19834c50c8038F#code
			newFee = lo.Ternary(zeroForOne, p.dynamicFee.ZeroToOne, p.dynamicFee.OneToZero)
		} else if p.dynamicFee.Alpha1 == 0 && p.dynamicFee.Alpha2 == 0 {
			newFee = p.dynamicFee.BaseFee
		} else {
			volatilityLast, err := p.getAverageVolatilityLast(w.oracle, w.timepoints)
			if err != nil {
				w.feeErr[d] = err
				continue
			}
			newFee = getFee(volatilityLast, p.dynamicFee)
		}
		if newFee != 0 {
			w.fee[d] = newFee
		}
	}
	return w
}

// quoteView is what a swap prices with: the simulator's oracle, timepoints and last fee, or, before its
// first swap, those of its pending write.
type quoteView struct {
	oracle     *VolatilityOraclePlugin
	timepoints *TimepointStorage
	lastFee    uint16
	pending    *pendingWrite
}

// applyWrite stores w, the pending write a swap priced with, and fee, the last fee it took. w's
// timepoints are an overlay over the ones the simulator was built with, and nothing writes into it
// once it is built, so the simulator and its clones take it as their own.
func (p *PoolSimulator) applyWrite(w *pendingWrite, fee uint16) {
	if p.pending == nil || w == nil || w.err != nil {
		return
	}
	if w.oracle != nil {
		oracle := *w.oracle
		p.volatilityOracle, p.timepoints = &oracle, w.timepoints
	}
	p.globalState.LastFee = fee
	p.pending = nil
}

func (p *PoolSimulator) beforeSwapV1(v *quoteView, zeroForOne bool) (uint32, uint32, error) {
	if p.globalState.PluginConfig&BEFORE_SWAP_FLAG == 0 || p.dynamicFee == nil || v.pending == nil {
		return 0, 0, nil
	}
	if v.pending.err != nil {
		return 0, 0, v.pending.err
	}
	d := lo.Ternary(zeroForOne, 0, 1)
	if err := v.pending.feeErr[d]; err != nil {
		return 0, 0, err
	}
	v.lastFee = v.pending.fee[d]
	return 0, 0, nil
}

// beforeSwapSliding prices a swap as the base plugins of Camelot, Cypher and Sheriff do: the dynamic
// fee when that is on, else s_baseFee, scaled by the fee factor of the swap's direction.
func (p *PoolSimulator) beforeSwapSliding(v *quoteView, zeroToOne bool) (uint32, uint32, error) {
	if p.swapFeeFactors == nil {
		return 0, 0, ErrNotInitialized
	}
	baseFee := p.slidingFee.BaseFee
	if p.slidingFee.DynamicFeeEnabled {
		if _, _, err := p.beforeSwapV1(v, zeroToOne); err != nil {
			return 0, 0, err
		}
		baseFee = v.lastFee
	}
	if v.pending != nil && v.pending.err != nil {
		return 0, 0, v.pending.err
	}
	return uint32(scaleFee(zeroToOne, p.swapFeeFactors, baseFee)), 0, nil
}

func (p *PoolSimulator) beforeSwapV2(v *quoteView, zeroToOne bool) (uint32, uint32, error) {
	if p.swapFeeFactors == nil {
		return 0, 0, ErrNotInitialized
	}
	if v.pending != nil && v.pending.err != nil {
		return 0, 0, v.pending.err
	}
	return uint32(scaleFee(zeroToOne, p.swapFeeFactors, p.slidingFee.BaseFee)), 0, nil
}

// usesFeeFactors tells whether swaps on the pool take a fee scaled by the plugin's fee factors.
func (p *PoolSimulator) usesFeeFactors() bool {
	return p.slidingFee != nil && (p.slidingFee.SlidingFeeEnabled || p.useBasePluginV2 && p.slidingFee.FeeType)
}

// nextFeeFactors are the factors a swap at currentTick takes and stores, from the stored factors, as
// the plugin's _getFeeAndUpdateFactors moves them against the last timepoint's tick.
func (p *PoolSimulator) nextFeeFactors(factors *SlidingFeeConfig, currentTick int32) (*SlidingFeeConfig, error) {
	if currentTick == p.lastTick {
		return factors, nil
	}
	return calculateFeeFactors(factors, currentTick, p.lastTick)
}

// scaleFee is the fee of _getFeeAndUpdateFactors: baseFee scaled by the factor of the swap's direction.
func scaleFee(zeroToOne bool, factors *SlidingFeeConfig, baseFee uint16) uint16 {
	adjustedFee := uint256.NewInt(uint64(baseFee))
	adjustedFee = adjustedFee.Rsh(
		adjustedFee.Mul(adjustedFee, lo.Ternary(zeroToOne, factors.ZeroToOneFeeFactor, factors.OneToZeroFeeFactor)),
		FEE_FACTOR_SHIFT,
	)

	if adjustedFee.BitLen() > 16 {
		return math.MaxUint16
	} else if adjustedFee.IsZero() {
		return 1
	}
	return uint16(adjustedFee.Uint64())
}

func (p *PoolSimulator) getLastTick() int32 {
	lastTimepointIndex := p.volatilityOracle.TimepointIndex
	lastTimepoint := p.timepoints.Get(lastTimepointIndex)
	return lastTimepoint.Tick
}

func (p *PoolSimulator) getAverageVolatilityLast(oracle *VolatilityOraclePlugin, timepoints *TimepointStorage) (*uint256.Int, error) {
	if oracle == nil {
		return nil, ErrNotInitialized
	}
	currentTimestamp := oracle.LastTimepointTimestamp
	tick := p.globalState.Tick
	lastTimepointIndex := oracle.TimepointIndex
	oldestIndex := timepoints.getOldestIndex(lastTimepointIndex)

	volatilityAverage, err := timepoints.getAverageVolatility(currentTimestamp, tick, lastTimepointIndex, oldestIndex)
	if err != nil {
		return nil, err
	}

	return volatilityAverage, nil
}

func (p *PoolSimulator) calculateSwap(overrideFee, pluginFee uint32, lastFee uint16, zeroToOne bool, amountRequired,
	limitSqrtPrice *uint256.Int, o *swapOutcome) error {
	st, c, err := p.calculateSwapStart(overrideFee, pluginFee, lastFee, zeroToOne, amountRequired, limitSqrtPrice)
	if err != nil {
		return err
	}
	if _, err = p.calculateSwapFrom(&st, &c, zeroToOne, limitSqrtPrice, o, nil); err != nil {
		return err
	}
	amountRequired.Set(&st.amountRequired)
	return nil
}

// swapConsts are what a swap's steps take that its loop does not change.
type swapConsts struct {
	exactInput                     bool
	fee                            uint64
	pluginFee                      uint32
	pluginFeeU, feeU, communityFee uint256.Int
}

// swapState is where a swap stands at the top of its loop: what is left to swap, the price,
// liquidity and ticks it is at, what it calculated, crossed and took in fees, and the loops it made.
type swapState struct {
	amountRequired                      uint256.Int
	liquidity, price, calculated        uint256.Int
	currentTick, initializedTick        int32
	ticksCrossed                        int64
	communityFeeAmount, pluginFeeAmount uint256.Int
	loops                               int
}

// calculateSwapStart is the state a swap of amountRequired starts at and its constants, or why it
// cannot start.
func (p *PoolSimulator) calculateSwapStart(overrideFee, pluginFee uint32, lastFee uint16, zeroToOne bool,
	amountRequired, limitSqrtPrice *uint256.Int) (st swapState, c swapConsts, err error) {
	if amountRequired.IsZero() {
		return st, c, ErrZeroAmountRequired
	}
	c.exactInput = amountRequired.Sign() > 0
	st.amountRequired.Set(amountRequired)

	st.liquidity.Set(p.liquidity)
	st.price.Set(p.globalState.Price)
	if st.price.IsZero() {
		return st, c, ErrNotInitialized
	}
	st.currentTick = p.globalState.Tick

	c.fee = uint64(lo.Ternary(overrideFee != 0, overrideFee, uint32(lastFee)) + pluginFee)
	if c.fee >= 1e6 {
		return st, c, ErrIncorrectPluginFee
	}
	c.pluginFee = pluginFee
	c.pluginFeeU.SetUint64(uint64(pluginFee))
	c.feeU.SetUint64(c.fee)
	c.communityFee.SetUint64(uint64(p.globalState.CommunityFee))

	currentPrice := &st.price
	if zeroToOne && !limitSqrtPrice.Lt(currentPrice) || !limitSqrtPrice.Gt(MIN_SQRT_RATIO) ||
		!zeroToOne && !limitSqrtPrice.Gt(currentPrice) || !limitSqrtPrice.Lt(MAX_SQRT_RATIO) {
		return st, c, ErrInvalidLimitSqrtPrice
	}
	st.initializedTick = st.currentTick
	return st, c, nil
}

// calculateSwapFrom goes on with the swap at st into o. When rec is set, its atTop is called at the top
// of each loop after the first with the state, and stops the swap, answering false, when it does. rec is a
// concrete type, not a func value, so that escape analysis keeps the plain path's st on the caller's stack.
func (p *PoolSimulator) calculateSwapFrom(st *swapState, c *swapConsts, zeroToOne bool,
	limitSqrtPrice *uint256.Int, o *swapOutcome, rec *walkRecorder) (bool, error) {
	exactInput, fee, pluginFee := c.exactInput, c.fee, c.pluginFee
	pluginFeeU, feeU, communityFee := &c.pluginFeeU, &c.feeU, &c.communityFee
	amountRequired := &st.amountRequired
	currentLiquidity, currentPrice := &st.liquidity, &st.price

	var step PriceMovementCache
	var delta uint256.Int
	// swap until there is remaining input or output tokens, or we reach the price limit.
	// limit by maxSwapLoop to make sure we won't loop infinitely because of a bug somewhere
	for st.loops < maxSwapLoop {
		if st.loops > 0 && rec != nil && !rec.atTop(st) {
			return false, nil
		}
		st.loops++
		// Algebra crosses straight to the next tick in the list; the SDK's word-by-word search reached the
		// same tick, with the same errors past either end of the list. Every list tick counts as
		// initialized, as it did there.
		nextTick, _, err := p.ticks.NextInitializedTickIndex(int(st.initializedTick), zeroToOne)
		if err != nil {
			return false, err
		}
		step.nextTick = int32(nextTick)
		st.ticksCrossed++

		step.stepSqrtPrice.Set(currentPrice)
		if err = uniswapv3.GetSqrtRatioAtTick(nextTick, &step.nextTickPrice); err != nil {
			return false, err
		}

		targetPrice := &step.nextTickPrice
		if zeroToOne == step.nextTickPrice.Lt(limitSqrtPrice) {
			targetPrice = limitSqrtPrice
		}

		if err = movePriceTowardsTarget(zeroToOne, currentPrice, targetPrice, currentLiquidity, amountRequired, fee,
			&step.resultPrice, &step.input, &step.output, &step.feeAmount); err != nil {
			return false, err
		}
		currentPrice.Set(&step.resultPrice)

		if exactInput {
			amountRequired.Sub(amountRequired, &step.input).Sub(amountRequired, &step.feeAmount)
			st.calculated.Sub(&st.calculated, &step.output)
		} else {
			amountRequired.Add(amountRequired, &step.output)
			st.calculated.Add(&st.calculated, &step.input).Add(&st.calculated, &step.feeAmount)
		}

		if pluginFee > 0 && fee > 0 {
			if err = uniswapv3.MulDivV2(&step.feeAmount, pluginFeeU, feeU, &delta, nil); err != nil {
				return false, err
			}
			step.feeAmount.Sub(&step.feeAmount, &delta)
			st.pluginFeeAmount.Add(&st.pluginFeeAmount, &delta)
		}

		if communityFee.Sign() > 0 {
			if err = uniswapv3.MulDivV2(&step.feeAmount, communityFee, COMMUNITY_FEE_DENOMINATOR, &delta,
				nil); err != nil {
				return false, err
			}
			step.feeAmount.Sub(&step.feeAmount, &delta)
			st.communityFeeAmount.Add(&st.communityFeeAmount, &delta)
		}

		if currentPrice.Eq(&step.nextTickPrice) {
			tickData, err := p.ticks.GetTick(nextTick)
			if err != nil {
				return false, err
			}

			if zeroToOne {
				st.currentTick = step.nextTick - 1
				st.initializedTick = step.nextTick - 1
			} else {
				st.currentTick = step.nextTick
				st.initializedTick = step.nextTick
			}
			if err = addDelta(currentLiquidity, tickData.LiquidityNet, zeroToOne); err != nil {
				return false, err
			}
		} else if !currentPrice.Eq(&step.stepSqrtPrice) {
			currentTickInt, err := uniswapv3.GetTickAtSqrtRatio(currentPrice)
			if err != nil {
				return false, err
			}
			st.currentTick = int32(currentTickInt)

			break
		}

		if amountRequired.IsZero() || currentPrice.Eq(limitSqrtPrice) {
			break
		}
	}

	o.liquidity.Set(currentLiquidity)
	o.price.Set(currentPrice)
	o.calculated.Set(&st.calculated)
	o.remaining.Set(amountRequired)
	o.fee.Add(&st.communityFeeAmount, &st.pluginFeeAmount)
	o.tick = st.currentTick
	o.gas = BaseGas + st.ticksCrossed*CrossInitTickGas
	if p.namiFee != nil && p.namiFee.MEVXGas != 0 && p.globalState.PluginConfig&AFTER_SWAP_FLAG != 0 {
		// Also normalize snapshots written before gas-budget/usage were separated.
		o.gas += int64(p.namiFee.HookGas())
	}
	return true, nil
}

// movePriceTowardsTarget prices one swap step into resultPrice, input, output and feeAmount, which
// must not alias the inputs.
func movePriceTowardsTarget(zeroToOne bool, currentPrice, targetPrice, liquidity, amountAvailable *uint256.Int,
	fee uint64, resultPrice, input, output, feeAmount *uint256.Int) error {
	var feeDenoMinusFee uint256.Int
	feeDenoMinusFee.SubUint64(FEE_DENOMINATOR, fee)
	if amountAvailable.Sign() >= 0 {
		var amountAvailableAfterFee uint256.Int
		if _, overflow := amountAvailableAfterFee.MulDivOverflow(amountAvailable, &feeDenoMinusFee,
			FEE_DENOMINATOR); overflow {
			return ErrOverflow
		}

		if err := inputTokenDelta(zeroToOne, input, targetPrice, currentPrice, liquidity); err != nil {
			return err
		}

		if !amountAvailableAfterFee.Lt(input) {
			resultPrice.Set(targetPrice)
			if err := v3Utils.MulDivRoundingUpV2(input, feeAmount.SetUint64(fee), &feeDenoMinusFee,
				feeAmount); err != nil {
				return err
			}
		} else {
			if err := getNewPriceAfterInput(resultPrice, currentPrice, liquidity, &amountAvailableAfterFee,
				zeroToOne); err != nil {
				return err
			}

			if targetPrice.Eq(resultPrice) {
				return fmt.Errorf("target price should not equal result price")
			}

			if err := inputTokenDelta(zeroToOne, input, resultPrice, currentPrice, liquidity); err != nil {
				return err
			}

			feeAmount.Sub(amountAvailable, input)
		}

		return outputTokenDelta(zeroToOne, output, resultPrice, currentPrice, liquidity)
	}

	if err := outputTokenDelta(zeroToOne, output, targetPrice, currentPrice, liquidity); err != nil {
		return err
	}

	var available uint256.Int
	if available.Neg(amountAvailable).Sign() < 0 {
		return ErrInvalidAmountRequired
	}

	if !available.Lt(output) {
		resultPrice.Set(targetPrice)
	} else {
		if err := getNewPriceAfterOutput(resultPrice, currentPrice, liquidity, &available, zeroToOne); err != nil {
			return err
		}

		if !targetPrice.Eq(resultPrice) {
			if err := outputTokenDelta(zeroToOne, output, resultPrice, currentPrice, liquidity); err != nil {
				return err
			}
		}

		if output.Gt(&available) {
			output.Set(&available)
		}
	}

	if err := inputTokenDelta(zeroToOne, input, resultPrice, currentPrice, liquidity); err != nil {
		return err
	}

	return v3Utils.MulDivRoundingUpV2(input, feeAmount.SetUint64(fee), &feeDenoMinusFee, feeAmount)
}

func (p *PoolSimulator) beforeNamiSwap(zeroToOne bool) (uint32, *NamiTimepointUpdate, error) {
	if err := p.checkNamiSnapshot(); err != nil {
		return 0, nil, err
	}
	if p.namiFee.Unsupported != "" {
		return 0, nil, errors.New(p.namiFee.Unsupported)
	}
	if p.globalState.PluginConfig&BEFORE_SWAP_FLAG == 0 {
		return 0, nil, nil
	}
	if p.volatilityOracle == nil || !p.volatilityOracle.IsInitialized || p.dynamicFee == nil {
		return 0, nil, ErrNotInitialized
	}
	now := blockTimestamp()
	tmp := p.timepoints.clone()
	idx, _, err := tmp.write(p.volatilityOracle.TimepointIndex, now, p.globalState.Tick)
	if err != nil {
		return 0, nil, err
	}
	point := tmp.Get(idx)
	if point.VolatilityCumulative != nil {
		point.VolatilityCumulative = point.VolatilityCumulative.Clone()
	}
	update := &NamiTimepointUpdate{Index: idx, Timestamp: now, Timepoint: point}
	base := p.dynamicFee.BaseFee
	if p.dynamicFee.Alpha1 != 0 || p.dynamicFee.Alpha2 != 0 {
		volatility, err := tmp.getAverageVolatility(now, p.globalState.Tick, idx, tmp.getOldestIndex(idx))
		if err != nil {
			return 0, nil, err
		}
		base = getFee(volatility, p.dynamicFee)
	}
	return uint32(p.namiFee.Fee(base, zeroToOne, uint64(now))), update, nil
}
