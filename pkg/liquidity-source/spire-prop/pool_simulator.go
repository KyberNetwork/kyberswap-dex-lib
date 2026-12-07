package spireprop

import (
	"errors"
	"math/big"
	"slices"
	"strings"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/goccy/go-json"
	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/valueobject"
)

type PoolSimulator struct {
	pool.Pool
	pool.Expiry `msgpack:"-"`
	Extra       Extra
	StaticExtra StaticExtra
	StaleCheck  bool

	trackedAt int64
	swapSeq   uint64
	curve     *CurveV2 `msgpack:"-"`
}

var (
	_                             = pool.RegisterFactory(DexType, NewPoolSimulator)
	_                             = pool.RegisterUseSwapLimit(valueobject.ExchangeSpireProp)
	_ pool.IPoolSimulator         = (*PoolSimulator)(nil)
	_ pool.IPoolExactOutSimulator = (*PoolSimulator)(nil)
	_ pool.ISwapLimitMergePolicy  = (*PoolSimulator)(nil)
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
	for _, a := range []string{s.StaticExtra.Vault, p.Tokens[0].Address, p.Tokens[1].Address} {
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
	// The snapshot may contain a paused, unposted or malformed quote. Keep its
	// accounting and return the quote error from CalcAmountOut.
	s.compileCurve()
	if s.StaleCheck {
		s.Expiry = pool.NewExpiry(stateTimestamp(s.Extra.BlockTimestamp, s.trackedAt), maxStateAge)
	}
	return s, nil
}

// stateTimestamp is the snapshot time the stale check measures from: the snapshot block's
// timestamp, else the tracker's clock.
func stateTimestamp(blockTimestamp uint64, trackedAt int64) int64 {
	if blockTimestamp == 0 || blockTimestamp > uint64(1<<62) {
		return trackedAt
	}
	return int64(blockTimestamp)
}

// isStale reports whether a snapshot is older than maxStateAge in wall-clock
// time, preferring the snapshot block's timestamp over the tracker's clock.
func isStale(blockTimestamp uint64, trackedAt int64, now time.Time) bool {
	return now.Sub(time.Unix(stateTimestamp(blockTimestamp, trackedAt), 0)) > maxStateAge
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

func validCumAtoms(x *uint256.Int) bool {
	return !x.Slt(iMinInt128) && x.Slt(i128Limit)
}

func (e *Extra) validate() error {
	if e.RefSqrtX96.BitLen() > 160 || e.Lot.IsZero() || e.Lot.BitLen() > 96 || !validCumAtoms(&e.CumAtoms) ||
		e.BaseBucketAvail.BitLen() > 128 || e.QuoteBucketAvail.BitLen() > 128 ||
		e.CallerSurchargePips > maxCallerSurchargePips || e.ProtocolFeePips > maxProtocolFeePips {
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

// totalFee mirrors PropVaultBase._prepare / _baseFees for the default pricer.
func (e *Extra) totalFee(w QuoteWord, block uint64, buy bool) (uint32, error) {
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
	fee := uint64(sideFee) + uint64(e.CallerSurchargePips) + uint64(e.ProtocolFeePips)
	if age >= cliff {
		fee += uint64(e.AgeStepPips) + uint64(age-cliff)*uint64(e.AgeSlopePipsPerBlock)
	}
	if fee >= maxTotalFeePips {
		return 0, ErrFee
	}
	return uint32(fee), nil
}

// quoteBlock is the block the swap is assumed to land in: the snapshot block plus
// the execution lag. The quote's block age, hence its fee and expiry, is read there.
func (s *PoolSimulator) quoteBlock() (uint64, error) {
	if s.StaleCheck && isStale(s.Extra.BlockTimestamp, s.trackedAt, time.Now()) {
		return 0, ErrStale
	}
	lag := s.Extra.ExecutionLagBlocks
	if lag > uint64(^uint32(0)) || lag > ^uint64(0)-s.Info.BlockNumber {
		return 0, ErrOverflow
	}
	return s.Info.BlockNumber + lag, nil
}

func (s *PoolSimulator) CalcAmountOut(params pool.CalcAmountOutParams) (*pool.CalcAmountOutResult, error) {
	block, err := s.quoteBlock()
	if err != nil {
		return nil, err
	}
	return s.QuoteAt(params, block)
}

// QuoteAt applies the block-based quote rules to this snapshot at the given block,
// holding its balances and already-refilled buckets fixed.
func (s *PoolSimulator) QuoteAt(params pool.CalcAmountOutParams, block uint64) (*pool.CalcAmountOutResult, error) {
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
	buy, curve, start, fee, inventory, err := s.prepareQuote(in, block, params.Limit)
	if err != nil {
		return nil, err
	}
	return s.quotePrepared(buy, out, &amountIn, curve, &start, fee, inventory)
}

func (s *PoolSimulator) prepareQuote(in int, block uint64, limit pool.SwapLimit) (
	buy bool, curve *CurveV2, start uint256.Int, fee uint32, inventory *quoteInventory, err error,
) {
	e := &s.Extra
	buy = in == 1
	word := UnpackWord(&e.Word)
	if fee, err = e.totalFee(word, block, buy); err != nil {
		return
	}
	if curve = s.curve; curve == nil {
		if curve, err = e.newCurve(word); err != nil {
			return
		}
	}
	start = NetAtomsFromAck(&e.CumAtoms, word.AckCumLots, &e.Lot)
	if inventory = s.quoteInventory(limit); inventory == nil {
		err = pool.ErrTokenNotAvailable
	}
	return
}

func (s *PoolSimulator) quotePrepared(
	buy bool, out int, amountIn *uint256.Int, curve *CurveV2, start *uint256.Int, fee uint32, inventory *quoteInventory,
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

	// Mirrors PropVaultBase._fill: outflow bucket, then free balance (the sell side
	// also reserves the protocol fee), then the int128 cumAtoms cast.
	var cum uint256.Int
	if buy {
		// cum + out: out < 2^255, so any int256 wrap lands outside int128 and fails validCumAtoms.
		if trade.Out.BitLen() > 255 {
			return nil, ErrOverflow
		}
		cum.Add(&e.CumAtoms, &trade.Out)
		if trade.Out.Gt(&e.BaseBucketAvail) {
			return nil, ErrOutflowBucket
		}
		if trade.Out.Gt(&e.FreeBaseBalance) {
			return nil, pool.ErrNotEnoughInventory
		}
	} else {
		cum.Sub(&e.CumAtoms, amountIn) // amountIn < 2^128
		if trade.Out.Gt(&inventory.bucket) {
			return nil, ErrOutflowBucket
		}
		var totalDebit uint256.Int
		if _, ov := totalDebit.AddOverflow(&trade.Out, &trade.ProtoFee); ov || totalDebit.Gt(&inventory.free) {
			return nil, pool.ErrNotEnoughInventory
		}
	}
	if !validCumAtoms(&cum) {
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
	block, err := s.quoteBlock()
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
	buy, curve, start, fee, inventory, err := s.prepareQuote(in, block, params.Limit)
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

// maxValidIn binary-searches the greatest input that quotes successfully.
func (s *PoolSimulator) maxValidIn(
	buy bool, out int, curve *CurveV2, start *uint256.Int, fee uint32, inventory *quoteInventory, upperBound *uint256.Int,
) (uint256.Int, *pool.CalcAmountOutResult, error) {
	hi := *uMaxUint128
	if upperBound != nil && upperBound.Lt(&hi) {
		hi = *upperBound
	}
	if buy {
		curveHi, err := curve.maxCurveBuyIn(start, fee)
		if err != nil {
			return uint256.Int{}, nil, err
		}
		hi = uMin(hi, curveHi)
	} else {
		hi = uMin(hi, i256SubToU256(start, &curve.posMin))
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

// quoteInventory is the quote-token outflow capacity. The quote balance and its
// outflow bucket are shared by every pair of a vault; the base side is per pair.
type quoteInventory struct {
	free, bucket uint256.Int
}

func (s *PoolSimulator) quoteLimitKey() string {
	return s.StaticExtra.Vault + ":" + s.Info.Tokens[1]
}

// Without a SwapLimit the exact free balance and bucket apply. With one, a single
// value min(free, bucket) is shared by all pairs of the vault, so it caps both.
func (s *PoolSimulator) quoteInventory(limit pool.SwapLimit) *quoteInventory {
	if limit == nil {
		return &quoteInventory{free: s.Extra.FreeQuoteBalance, bucket: s.Extra.QuoteBucketAvail}
	}
	avail := limit.GetLimit(s.quoteLimitKey())
	if avail == nil || avail.Sign() < 0 {
		return nil
	}
	var inv quoteInventory
	if inv.free.SetFromBig(avail) {
		return nil
	}
	inv.bucket = inv.free
	return &inv
}

func (s *PoolSimulator) CalculateLimit() map[string]*big.Int {
	avail := uMin(s.Extra.FreeQuoteBalance, s.Extra.QuoteBucketAvail)
	return map[string]*big.Int{s.quoteLimitKey(): avail.ToBig()}
}

// GetLimitMergePolicy takes the smaller snapshot: pairs of a vault are tracked at
// different blocks, and a larger value could overspend the shared quote balance.
func (s *PoolSimulator) GetLimitMergePolicy(string) pool.SwapLimitMergePolicy {
	return pool.SwapLimitMergeMin
}

func (s *PoolSimulator) UpdateBalance(params pool.UpdateBalanceParams) {
	swap, ok := params.SwapInfo.(swapInfo)
	e := &s.Extra
	// Every applied swap increments swapSeq, so a result can only be applied
	// to the state it was quoted against, including an untouched clone.
	if !ok || swap.poolAddress != s.Info.Address || swap.swapSeq != s.swapSeq {
		return
	}
	var freeAfter, bucketAfter, debit uint256.Int
	if swap.buy {
		if swap.amountIn.Lt(&swap.protoFee) {
			return
		}
		// The input raises the quote balance, less the protocol fee that becomes owed.
		debit.Sub(&swap.amountIn, &swap.protoFee)
		if _, ov := freeAfter.AddOverflow(&e.FreeQuoteBalance, &debit); ov {
			return
		}
		bucketAfter = e.QuoteBucketAvail
	} else {
		if _, ov := debit.AddOverflow(&swap.amountOut, &swap.protoFee); ov || debit.Gt(&e.FreeQuoteBalance) ||
			swap.amountOut.Gt(&e.QuoteBucketAvail) {
			return
		}
		freeAfter.Sub(&e.FreeQuoteBalance, &debit)
		bucketAfter.Sub(&e.QuoteBucketAvail, &swap.amountOut)
		if params.SwapLimit != nil {
			// Buys leave the shared limit untouched: a larger value could hide that
			// the bucket binds, so only outflow lowers it.
			key := s.quoteLimitKey()
			if _, _, err := params.SwapLimit.UpdateLimit(key, key, debit.ToBig(), new(big.Int)); err != nil {
				return
			}
		}
	}

	if swap.buy {
		e.FreeBaseBalance.Sub(&e.FreeBaseBalance, &swap.amountOut)
		e.BaseBucketAvail.Sub(&e.BaseBucketAvail, &swap.amountOut)
	} else {
		e.FreeBaseBalance.Add(&e.FreeBaseBalance, &swap.amountIn)
	}
	e.FreeQuoteBalance = freeAfter
	e.QuoteBucketAvail = bucketAfter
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
		BlockNumber: s.Info.BlockNumber, Vault: s.StaticExtra.Vault,
		Base: s.Info.Tokens[0], ApprovalAddress: s.StaticExtra.Vault,
	}
}

func (s *PoolSimulator) GetApprovalAddress(_, _ string) string { return s.StaticExtra.Vault }
