package baibaiv2

import (
	"errors"
	"math/big"
	"slices"
	"strings"
	"time"

	"github.com/KyberNetwork/int256"
	"github.com/ethereum/go-ethereum/common"
	"github.com/goccy/go-json"
	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/valueobject"
)

type PoolSimulator struct {
	pool.Pool
	Extra       Extra
	StaticExtra StaticExtra
	StaleCheck  bool

	trackedAt int64
	swapSeq   uint64
	curve     *CurveV2 `msgpack:"-"`
}

var (
	_                             = pool.RegisterFactory(DexType, NewPoolSimulator)
	_                             = pool.RegisterUseSwapLimit(valueobject.ExchangeBaiBaiV2)
	_ pool.IPoolSimulator         = (*PoolSimulator)(nil)
	_ pool.IPoolExactOutSimulator = (*PoolSimulator)(nil)

	bigMaxUint128 = uMaxUint128.ToBig()
)

func NewPoolSimulator(params pool.FactoryParams) (*PoolSimulator, error) {
	p := params.EntityPool
	if len(p.Tokens) != 2 || p.Tokens[0] == nil || p.Tokens[1] == nil || p.BlockNumber == 0 {
		return nil, ErrInvalidState
	}
	s := &PoolSimulator{StaleCheck: params.Opts.StaleCheck, trackedAt: p.Timestamp}
	if err := json.Unmarshal([]byte(p.Extra), &s.Extra); err != nil {
		return nil, err
	}
	if err := json.Unmarshal([]byte(p.StaticExtra), &s.StaticExtra); err != nil {
		return nil, err
	}
	if s.StaleCheck && isStale(s.Extra.BlockTimestamp, s.trackedAt, time.Now()) {
		return nil, ErrStale
	}
	for _, a := range []string{s.StaticExtra.Vault, s.Extra.Executor, p.Tokens[0].Address, p.Tokens[1].Address} {
		if !validAddress(a) {
			return nil, ErrInvalidState
		}
	}
	base, quote := strings.ToLower(p.Tokens[0].Address), strings.ToLower(p.Tokens[1].Address)
	if base == quote {
		return nil, ErrInvalidToken
	}
	if err := s.Extra.validate(); err != nil {
		return nil, err
	}

	s.StaticExtra.Vault = strings.ToLower(s.StaticExtra.Vault)
	s.Info = pool.PoolInfo{
		Address: strings.ToLower(p.Address), Exchange: p.Exchange, Type: p.Type, BlockNumber: p.BlockNumber,
		Tokens:   []string{base, quote},
		Reserves: s.Extra.reserves(),
	}
	// The snapshot may contain a paused, unposted or malformed quote. Preserve
	// its valid accounting state and return the quote error from CalcAmountOut.
	s.compileCurve()
	return s, nil
}

// isStale reports whether a snapshot is older than maxStateAge in wall-clock
// time, preferring the snapshot block's timestamp over the tracker's clock.
func isStale(blockTimestamp uint64, trackedAt int64, now time.Time) bool {
	ts := int64(blockTimestamp)
	if blockTimestamp == 0 || blockTimestamp > uint64(1<<62) {
		ts = trackedAt
	}
	return now.Sub(time.Unix(ts, 0)) > maxStateAge
}

func (s *PoolSimulator) compileCurve() {
	s.curve, _ = s.Extra.newCurve(UnpackWord(&s.Extra.Word))
}

func (s *PoolSimulator) AfterMsgpackUnmarshal() error {
	if err := s.Extra.validate(); err != nil {
		return err
	}
	s.compileCurve()
	return nil
}

func validAddress(s string) bool {
	return common.IsHexAddress(s) && common.HexToAddress(s) != (common.Address{})
}

func validCumAtoms(x *int256.Int) bool {
	return !x.Lt(iMinInt128) && x.Lt(i128Limit)
}

func (e *Extra) validate() error {
	if e.RefSqrtX96.BitLen() > 160 || e.Lot.IsZero() || e.Lot.BitLen() > 96 || !validCumAtoms(&e.CumAtoms) ||
		e.BaseBucketAvail.BitLen() > 128 || e.QuoteBucketAvail.BitLen() > 128 || e.ProtocolFeesOwed.BitLen() > 128 ||
		e.CallerSurchargePips > maxCallerSurchargePips || e.ProtocolFeePips > maxProtocolFeePips {
		return ErrInvalidState
	}
	var sum uint256.Int
	if _, ov := sum.AddOverflow(&e.FreeQuoteBalance, &e.ProtocolFeesOwed); ov {
		return ErrInvalidState
	}
	return nil
}

func (e *Extra) newCurve(w QuoteWord) (*CurveV2, error) {
	return NewCurveV2(&e.RefSqrtX96, e.BandPpm, e.OffsetStepPpb, w)
}

func (e *Extra) reserves() []*big.Int {
	r0 := uMin(e.FreeBaseBalance, e.BaseBucketAvail)
	r1 := uMin(e.FreeQuoteBalance, e.QuoteBucketAvail)
	return []*big.Int{r0.ToBig(), r1.ToBig()}
}

func (e *Extra) totalFee(w QuoteWord, block uint64, buy bool, priorityPips uint32) (uint32, error) {
	if e.Paused {
		return 0, ErrPaused
	}
	if e.B20Paused {
		return 0, ErrB20Paused
	}
	if e.Word.IsZero() {
		return 0, ErrNoQuote
	}
	if w.Reserved != 0 || w.Flags & ^uint8(askPausedFlag|bidPausedFlag) != 0 {
		return 0, ErrInvalidQuote
	}
	if w.RefEpoch != e.RefEpoch {
		return 0, ErrRefEpoch
	}
	sideFee, pausedFlag := w.BidFeePips, uint8(bidPausedFlag)
	if buy {
		sideFee, pausedFlag = w.AskFeePips, askPausedFlag
	}
	if w.Flags&pausedFlag != 0 {
		return 0, ErrPaused
	}
	age := uint32(block) - w.BlockStamp
	if age > e.MaxAgeBlocks {
		return 0, ErrExpired
	}
	cliff := uint32(max(w.CliffBlocks, e.MinCliffBlocks))
	fee := uint64(sideFee) + uint64(e.CallerSurchargePips) + uint64(e.ProtocolFeePips) + uint64(priorityPips)
	if age >= cliff {
		fee += uint64(e.AgeStepPips) + uint64(age-cliff)*uint64(e.AgeSlopePipsPerBlock)
	}
	if fee >= maxTotalFeePips {
		return 0, ErrFee
	}
	return uint32(fee), nil
}

func (e *Extra) priorityFee(tipWei uint64) uint32 {
	if tipWei <= e.PriorityTipFloorWei || e.PrioritySlopePipsPerMwei == 0 {
		return 0
	}
	excess := tipWei - e.PriorityTipFloorWei
	capNumerator := uint64(e.PriorityCapPips) * 1_000_000
	rate := uint64(e.PrioritySlopePipsPerMwei)
	if excess > capNumerator/rate {
		return e.PriorityCapPips
	}
	return uint32(excess * rate / 1_000_000)
}

func (s *PoolSimulator) effectiveQuoteParams() (uint64, uint32, error) {
	if s.StaleCheck && isStale(s.Extra.BlockTimestamp, s.trackedAt, time.Now()) {
		return 0, 0, ErrStale
	}
	lag := uint64(defaultExecutionLagBlocks)
	if s.Extra.ExecutionLagBlocks != nil {
		lag = *s.Extra.ExecutionLagBlocks
	}
	if lag > uint64(^uint32(0)) || lag > ^uint64(0)-s.Info.BlockNumber {
		return 0, 0, ErrOverflow
	}
	e := &s.Extra
	priorityPips := e.PriorityCapPips
	if e.PriorityTipWei != 0 && e.PriorityTipWei <= e.PriorityTipFloorWei {
		priorityPips = 0
	}
	return s.Info.BlockNumber + lag, priorityPips, nil
}

func (s *PoolSimulator) CalcAmountOut(params pool.CalcAmountOutParams) (*pool.CalcAmountOutResult, error) {
	block, priorityPips, err := s.effectiveQuoteParams()
	if err != nil {
		return nil, err
	}
	return s.quoteWithPriority(params, block, priorityPips)
}

// QuoteAt applies the block-based quote rules to this snapshot, holding its
// balances and already-refilled buckets fixed. tipWei equals the intended
// transaction's max(gasprice - basefee, 0).
func (s *PoolSimulator) QuoteAt(params pool.CalcAmountOutParams, block uint64, tipWei uint64) (*pool.CalcAmountOutResult, error) {
	return s.quoteWithPriority(params, block, s.Extra.priorityFee(tipWei))
}

func (s *PoolSimulator) prepareQuote(in, out int, block uint64, priorityPips uint32, limit pool.SwapLimit) (
	buy bool, curve *CurveV2, start int256.Int, fee uint32, inventory *quoteInventory, err error,
) {
	e := &s.Extra
	buy = in == 1
	word := UnpackWord(&e.Word)
	fee, err = e.totalFee(word, block, buy, priorityPips)
	if err != nil {
		return
	}
	curve = s.curve
	if curve == nil {
		curve, err = e.newCurve(word)
		if err != nil {
			return
		}
	}
	start = NetAtomsFromAck(&e.CumAtoms, word.AckCumLots, &e.Lot)
	inventory = s.quoteInventory(limit)
	if inventory == nil {
		err = pool.ErrTokenNotAvailable
	}
	return
}

func (s *PoolSimulator) quoteWithPriority(params pool.CalcAmountOutParams, block uint64, priorityPips uint32) (*pool.CalcAmountOutResult, error) {
	in := s.GetTokenIndex(strings.ToLower(params.TokenAmountIn.Token))
	out := s.GetTokenIndex(strings.ToLower(params.TokenOut))
	if in < 0 || out < 0 || in == out {
		return nil, ErrInvalidToken
	}
	if params.TokenAmountIn.Amount == nil || params.TokenAmountIn.Amount.Sign() <= 0 {
		return nil, ErrInvalidAmount
	}
	var amountIn uint256.Int
	if amountIn.SetFromBig(params.TokenAmountIn.Amount) || amountIn.BitLen() > 128 {
		return nil, ErrInvalidAmount
	}
	buy, curve, start, fee, inventory, err := s.prepareQuote(in, out, block, priorityPips, params.Limit)
	if err != nil {
		return nil, err
	}
	return s.quotePrepared(buy, out, &amountIn, curve, &start, fee, inventory)
}

func (s *PoolSimulator) quotePrepared(
	buy bool, out int, amountIn *uint256.Int, curve *CurveV2, start *int256.Int, fee uint32, inventory *quoteInventory,
) (*pool.CalcAmountOutResult, error) {
	e := &s.Extra
	quote := curve.SellBase
	if buy {
		quote = curve.BuyBase
	}
	trade, err := quote(start, amountIn, fee, e.ProtocolFeePips)
	if err != nil {
		return nil, err
	}
	if trade.Out.IsZero() {
		return nil, ErrZeroOutput
	}

	// Quote liquidity is shared by all pairs in a vault. Keep its free
	// balance and gross outflow allowance as independent limits.
	var cum int256.Int
	if buy {
		var outI int256.Int
		if trade.Out.BitLen() > 255 {
			return nil, ErrOverflow
		}
		outI = int256.Int(trade.Out)
		if _, ov := cum.AddOverflow(&e.CumAtoms, &outI); ov {
			return nil, ErrOverflow
		}
		if trade.Out.Gt(&e.BaseBucketAvail) {
			return nil, ErrOutflowBucket
		}
		if trade.Out.Gt(&e.FreeBaseBalance) {
			return nil, pool.ErrNotEnoughInventory
		}
		var quoteBalance uint256.Int
		if _, ov := quoteBalance.AddOverflow(&inventory.free, &inventory.owed); ov {
			return nil, ErrOverflow
		}
		if _, ov := quoteBalance.AddOverflow(&quoteBalance, amountIn); ov {
			return nil, ErrOverflow
		}
	} else {
		var inI int256.Int
		inI = int256.Int(*amountIn) // amountIn < 2^128
		if _, ov := cum.SubOverflow(&e.CumAtoms, &inI); ov {
			return nil, ErrOverflow
		}
		if trade.Out.Gt(&inventory.bucket) {
			return nil, ErrOutflowBucket
		}
		var totalDebit uint256.Int
		if _, ov := totalDebit.AddOverflow(&trade.Out, &trade.ProtoFee); ov || totalDebit.Gt(&inventory.free) {
			return nil, pool.ErrNotEnoughInventory
		}
		var baseBalance uint256.Int
		if _, ov := baseBalance.AddOverflow(&e.FreeBaseBalance, amountIn); ov {
			return nil, ErrOverflow
		}
	}
	var owedAfter uint256.Int
	if !validCumAtoms(&cum) || owedAfter.Add(&inventory.owed, &trade.ProtoFee).BitLen() > 128 {
		return nil, ErrOverflow
	}
	return &pool.CalcAmountOutResult{
		TokenAmountOut: &pool.TokenAmount{Token: s.Info.Tokens[out], Amount: trade.Out.ToBig()},
		Fee:            &pool.TokenAmount{Token: s.Info.Tokens[1], Amount: trade.TotalFee.ToBig()},
		Gas:            defaultGas,
		SwapInfo: swapInfo{
			poolAddress: s.Info.Address, swapSeq: s.swapSeq, cumAtoms: cum, buy: buy,
			amountIn: *amountIn, amountOut: trade.Out, protoFee: trade.ProtoFee,
		},
	}, nil
}

// CalcAmountIn returns the minimal TokenAmountIn whose CalcAmountOut covers
// TokenAmountOut. When curve liquidity, outflow buckets, free balances, or a
// shared SwapLimit caps the fill, it returns the minimal input for the maximum
// fillable output and reports the unfilled shortfall in RemainingTokenAmountOut.
func (s *PoolSimulator) CalcAmountIn(params pool.CalcAmountInParams) (*pool.CalcAmountInResult, error) {
	block, priorityPips, err := s.effectiveQuoteParams()
	if err != nil {
		return nil, err
	}
	in := s.GetTokenIndex(strings.ToLower(params.TokenIn))
	out := s.GetTokenIndex(strings.ToLower(params.TokenAmountOut.Token))
	if in < 0 || out < 0 || in == out {
		return nil, ErrInvalidToken
	}
	if params.TokenAmountOut.Amount == nil || params.TokenAmountOut.Amount.Sign() <= 0 {
		return nil, ErrInvalidAmount
	}
	buy, curve, start, fee, inventory, err := s.prepareQuote(in, out, block, priorityPips, params.Limit)
	if err != nil {
		return nil, err
	}
	var zero uint256.Int
	if err := curve.validateTrade(&start, &zero, fee, s.Extra.ProtocolFeePips); err != nil {
		return nil, err
	}

	targetBig := params.TokenAmountOut.Amount
	var targetU256 uint256.Int
	targetFitsU256 := !targetU256.SetFromBig(targetBig)

	var firstErr error
	var upperBound *uint256.Int
	if targetFitsU256 {
		candIn, reachable, err := curve.MinInForOut(&start, &targetU256, buy, fee, s.Extra.ProtocolFeePips)
		if err != nil {
			return nil, err
		}
		if reachable {
			res, err := s.quotePrepared(buy, out, &candIn, curve, &start, fee, inventory)
			if err == nil {
				return &pool.CalcAmountInResult{
					TokenAmountIn:           &pool.TokenAmount{Token: s.Info.Tokens[in], Amount: candIn.ToBig()},
					RemainingTokenAmountOut: &pool.TokenAmount{Token: s.Info.Tokens[out], Amount: new(big.Int)},
					Fee:                     res.Fee,
					Gas:                     res.Gas,
					SwapInfo:                res.SwapInfo,
				}, nil
			}
			firstErr = err
			if candIn.Gt(uOne) {
				var ub uint256.Int
				ub.SubUint64(&candIn, 1)
				upperBound = &ub
			} else {
				return nil, firstErr
			}
		}
	}

	// Requested output exceeds curve liquidity or vault/limit caps: find the
	// greatest valid input and shrink it to the minimal input for that output.
	bestIn, bestRes, err := s.maxValidIn(buy, out, curve, &start, fee, inventory, upperBound)
	if err != nil {
		return nil, err
	}
	if bestRes == nil {
		if firstErr != nil {
			return nil, firstErr
		}
		if buy {
			if s.Extra.BaseBucketAvail.IsZero() {
				return nil, ErrOutflowBucket
			}
			if s.Extra.FreeBaseBalance.IsZero() {
				return nil, pool.ErrNotEnoughInventory
			}
		} else {
			if inventory.bucket.IsZero() {
				return nil, ErrOutflowBucket
			}
			if inventory.free.IsZero() {
				return nil, pool.ErrNotEnoughInventory
			}
		}
		return nil, ErrInsufficientLiquidity
	}

	maxOut := bestRes.SwapInfo.(swapInfo).amountOut
	if minIn, ok, err := curve.MinInForOut(&start, &maxOut, buy, fee, s.Extra.ProtocolFeePips); err == nil && ok && !minIn.IsZero() && minIn.Lt(&bestIn) {
		if minRes, err := s.quotePrepared(buy, out, &minIn, curve, &start, fee, inventory); err == nil {
			bestIn = minIn
			bestRes = minRes
		}
	}

	remaining := new(big.Int).Sub(targetBig, bestRes.TokenAmountOut.Amount)
	if remaining.Sign() < 0 {
		remaining.SetInt64(0)
	}
	return &pool.CalcAmountInResult{
		TokenAmountIn:           &pool.TokenAmount{Token: s.Info.Tokens[in], Amount: bestIn.ToBig()},
		RemainingTokenAmountOut: &pool.TokenAmount{Token: s.Info.Tokens[out], Amount: remaining},
		Fee:                     bestRes.Fee,
		Gas:                     bestRes.Gas,
		SwapInfo:                bestRes.SwapInfo,
	}, nil
}

func (s *PoolSimulator) maxValidIn(
	buy bool, out int, curve *CurveV2, start *int256.Int, fee uint32, inventory *quoteInventory, upperBound *uint256.Int,
) (uint256.Int, *pool.CalcAmountOutResult, error) {
	e := &s.Extra
	hi := *uMaxUint128
	if upperBound != nil && upperBound.Lt(&hi) {
		hi = *upperBound
	}
	if buy {
		var totalQuote, room uint256.Int
		if _, ov := totalQuote.AddOverflow(&inventory.free, &inventory.owed); ov {
			return uint256.Int{}, nil, nil
		}
		room.Sub(uMaxUint256, &totalQuote)
		hi = uMin(hi, room)
		curveHi, err := curve.maxCurveBuyIn(start, fee)
		if err != nil {
			return uint256.Int{}, nil, err
		}
		hi = uMin(hi, curveHi)
	} else {
		hi = uMin(hi, i256SubToU256(start, &curve.posMin))
		var roomBase uint256.Int
		roomBase.Sub(uMaxUint256, &e.FreeBaseBalance)
		hi = uMin(hi, roomBase)
		hi = uMin(hi, i256SubToU256(&e.CumAtoms, iMinInt128))
	}

	var lo, mid, bestIn uint256.Int
	var bestRes *pool.CalcAmountOutResult
	for lo.Lt(&hi) {
		mid.Add(&lo, &hi)
		mid.AddUint64(&mid, 1)
		mid.Rsh(&mid, 1)
		res, err := s.quotePrepared(buy, out, &mid, curve, start, fee, inventory)
		if err == nil {
			lo = mid
			bestIn = mid
			bestRes = res
		} else if errors.Is(err, ErrZeroOutput) {
			lo = mid
		} else {
			hi.SubUint64(&mid, 1)
		}
	}
	return bestIn, bestRes, nil
}

func (s *PoolSimulator) quoteLimitKeys() (string, string) {
	return s.StaticExtra.Vault + ":quoteAccounting", s.StaticExtra.Vault + ":quoteBucket"
}

type quoteInventory struct {
	free, owed, bucket uint256.Int
}

// Pack fee debt with the free balance so a route can update both accounting
// fields and the bucket in a single SwapLimit.UpdateLimit call. Its delta is
// (signed free delta << 128) + fee delta. The fee debt is checked before the
// update, so it cannot carry into the free balance.
func packQuoteAccounting(free, owed *big.Int) *big.Int {
	return new(big.Int).Add(new(big.Int).Lsh(free, 128), owed)
}

func unpackQuoteAccounting(accounting, bucket *big.Int) *quoteInventory {
	var inv quoteInventory
	if inv.free.SetFromBig(new(big.Int).Rsh(accounting, 128)) ||
		inv.owed.SetFromBig(new(big.Int).And(accounting, bigMaxUint128)) ||
		inv.bucket.SetFromBig(bucket) {
		return nil
	}
	return &inv
}

func (s *PoolSimulator) quoteInventory(limit pool.SwapLimit) *quoteInventory {
	if limit == nil {
		return &quoteInventory{
			free:   s.Extra.FreeQuoteBalance,
			owed:   s.Extra.ProtocolFeesOwed,
			bucket: s.Extra.QuoteBucketAvail,
		}
	}
	accountingKey, bucketKey := s.quoteLimitKeys()
	accounting, bucket := limit.GetLimit(accountingKey), limit.GetLimit(bucketKey)
	if accounting == nil || bucket == nil || accounting.Sign() < 0 || bucket.Sign() < 0 {
		return nil
	}
	return unpackQuoteAccounting(accounting, bucket)
}

func (s *PoolSimulator) CalculateLimit() map[string]*big.Int {
	accounting, bucket := s.quoteLimitKeys()
	return map[string]*big.Int{
		accounting: packQuoteAccounting(s.Extra.FreeQuoteBalance.ToBig(), s.Extra.ProtocolFeesOwed.ToBig()),
		bucket:     s.Extra.QuoteBucketAvail.ToBig(),
	}
}

func (s *PoolSimulator) UpdateBalance(params pool.UpdateBalanceParams) {
	swap, ok := params.SwapInfo.(swapInfo)
	e := &s.Extra
	// Every applied swap increments swapSeq, so a result can only be applied
	// to the state it was quoted against, including an untouched clone.
	if !ok || swap.poolAddress != s.Info.Address || swap.swapSeq != s.swapSeq {
		return
	}
	inventory := s.quoteInventory(params.SwapLimit)
	if inventory == nil {
		return
	}
	var owedAfter uint256.Int
	if owedAfter.Add(&inventory.owed, &swap.protoFee).BitLen() > 128 {
		return
	}
	var freeAfter, bucketAfter uint256.Int
	var freeDeltaBig, bucketDebitBig *big.Int
	if swap.buy {
		var quoteBalance uint256.Int
		if _, ov := quoteBalance.AddOverflow(&inventory.free, &inventory.owed); ov {
			return
		}
		if _, ov := quoteBalance.AddOverflow(&quoteBalance, &swap.amountIn); ov {
			return
		}
		var netIn uint256.Int
		if swap.amountIn.Lt(&swap.protoFee) {
			return
		}
		netIn.Sub(&swap.amountIn, &swap.protoFee)
		if _, ov := freeAfter.AddOverflow(&inventory.free, &netIn); ov {
			return
		}
		bucketAfter = inventory.bucket
		freeDeltaBig = netIn.ToBig()
		bucketDebitBig = new(big.Int)
	} else {
		var totalDebit uint256.Int
		if _, ov := totalDebit.AddOverflow(&swap.amountOut, &swap.protoFee); ov || totalDebit.Gt(&inventory.free) {
			return
		}
		if swap.amountOut.Gt(&inventory.bucket) {
			return
		}
		freeAfter.Sub(&inventory.free, &totalDebit)
		bucketAfter.Sub(&inventory.bucket, &swap.amountOut)
		freeDeltaBig = new(big.Int).Neg(totalDebit.ToBig())
		bucketDebitBig = swap.amountOut.ToBig()
	}
	if params.SwapLimit != nil {
		accountingKey, bucketKey := s.quoteLimitKeys()
		bucketRemaining, accounting, err := params.SwapLimit.UpdateLimit(
			bucketKey, accountingKey, bucketDebitBig, packQuoteAccounting(freeDeltaBig, swap.protoFee.ToBig()),
		)
		if err != nil {
			return
		}
		updated := unpackQuoteAccounting(accounting, bucketRemaining)
		if updated == nil {
			return
		}
		freeAfter, owedAfter, bucketAfter = updated.free, updated.owed, updated.bucket
	}

	if swap.buy {
		e.FreeBaseBalance.Sub(&e.FreeBaseBalance, &swap.amountOut)
		e.BaseBucketAvail.Sub(&e.BaseBucketAvail, &swap.amountOut)
	} else {
		e.FreeBaseBalance.Add(&e.FreeBaseBalance, &swap.amountIn)
	}
	e.FreeQuoteBalance = freeAfter
	e.QuoteBucketAvail = bucketAfter
	e.ProtocolFeesOwed = owedAfter
	e.CumAtoms = swap.cumAtoms
	s.swapSeq++
	s.Info.Reserves = e.reserves()
}

func (s *PoolSimulator) CloneState() pool.IPoolSimulator {
	// All accounting fields in Extra are value types. Quote configuration,
	// token addresses and the compiled curve are immutable.
	cloned := *s
	cloned.Info.Tokens = slices.Clone(s.Info.Tokens)
	cloned.Info.Reserves = s.Extra.reserves()
	return &cloned
}

func (s *PoolSimulator) GetMetaInfo(_, _ string) any {
	return PoolMeta{
		BlockNumber: s.Info.BlockNumber, Vault: s.StaticExtra.Vault, Base: s.Info.Tokens[0],
		ApprovalAddress: s.StaticExtra.Vault, Executor: s.Extra.Executor, PriorityTipWei: s.Extra.PriorityTipWei,
	}
}

func (s *PoolSimulator) GetApprovalAddress(_, _ string) string { return s.StaticExtra.Vault }
