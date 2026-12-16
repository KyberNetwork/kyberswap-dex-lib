package thogprop

import (
	"math"
	"math/big"
	"slices"
	"time"

	"github.com/goccy/go-json"
	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
)

type PoolSimulator struct {
	pool.Pool
	staticExtra            StaticExtra
	state                  State
	initialBalances        [maxTokens]uint256.Int
	extraFreshOutflow      [maxTokens]uint256.Int
	capturedAtMs           int64
	blockTimeMs            int64
	maxSnapshotAgeMs       int64
	outputBalanceBufferBps int64
	noStaleCheck           bool
}

var _ = pool.RegisterFactory(DexType, NewPoolSimulatorFromParams)

func NewPoolSimulatorFromParams(params pool.FactoryParams) (*PoolSimulator, error) {
	s, err := NewPoolSimulator(params.EntityPool)
	if err == nil {
		s.noStaleCheck = !params.Opts.StaleCheck
		if params.Opts.StaleCheck {
			s.SetExpiresAt(s.snapshotExpiry())
		}
	}
	return s, err
}

// snapshotExpiry is when quoteContext starts to refuse the snapshot under StaleCheck. It is the
// earlier of two deadlines. The first is the age backstop: capturedAtMs plus maxSnapshotAgeMs. The
// second is the on-chain cutoff. The quote block is BlockNumber plus the elapsed blocks, rounded up,
// plus the lookahead. It goes past posted plus maxAge once the age is more than k block times, with
// k = posted + maxAge - BlockNumber - lookahead. The expiry is in whole seconds, so it is the floor
// of the deadline in milliseconds, at most a second early. A snapshot without a capture time is
// always refused and gets no expiry.
func (s *PoolSimulator) snapshotExpiry() time.Time {
	if s.capturedAtMs <= 0 || s.blockTimeMs <= 0 {
		return time.Time{}
	}
	deadlineMs := s.capturedAtMs + s.maxSnapshotAgeMs
	if deadlineMs < s.capturedAtMs {
		deadlineMs = math.MaxInt64
	}
	posted, maxAge := s.state.small(controlBlock), s.state.small(controlMaxAge)
	if posted > 0 && maxAge > 0 {
		limit, start := posted+maxAge, s.state.BlockNumber+executionAgeLookahead
		cutoffMs := deadlineMs
		if start < s.state.BlockNumber || limit < start {
			// Already past the cutoff: every age is refused.
			cutoffMs = s.capturedAtMs - 1
		} else if k := limit - start; k <= uint64(math.MaxInt64-s.capturedAtMs)/uint64(s.blockTimeMs) {
			cutoffMs = s.capturedAtMs + int64(k)*s.blockTimeMs
		}
		if cutoffMs < deadlineMs {
			deadlineMs = cutoffMs
		}
	}
	return time.UnixMilli(deadlineMs)
}

func NewPoolSimulator(ep entity.Pool) (*PoolSimulator, error) {
	var static StaticExtra
	var extra Extra
	if err := json.Unmarshal([]byte(ep.StaticExtra), &static); err != nil {
		return nil, err
	}
	if err := json.Unmarshal([]byte(ep.Extra), &extra); err != nil {
		return nil, err
	}
	if err := extra.State.validate(); err != nil {
		return nil, err
	}
	if extra.CapturedAtMs < 0 || extra.BlockTimeMs < 0 || extra.MaxSnapshotAgeMs < 0 ||
		extra.OutputBalanceBufferBps < 0 || extra.OutputBalanceBufferBps >= bpsDenominator {
		return nil, ErrInvalidState
	}
	if extra.CapturedAtMs == 0 && ep.Timestamp > 0 && ep.Timestamp <= int64(^uint64(0)>>1)/1000 {
		extra.CapturedAtMs = ep.Timestamp * 1000
	}
	// Block timestamps have only second precision. The end of that second is
	// the latest possible capture time: a lagging provider cannot refresh it.
	if extra.BlockTimestamp > uint64((int64(^uint64(0)>>1)-999)/1000) {
		return nil, ErrInvalidState
	}
	if extra.BlockTimestamp > 0 && extra.CapturedAtMs > int64(extra.BlockTimestamp)*1000+999 {
		extra.CapturedAtMs = int64(extra.BlockTimestamp)*1000 + 999
	}
	state := extra.State
	n := len(state.Tokens)
	if len(ep.Tokens) != n || len(ep.Reserves) != n || ep.BlockNumber != state.BlockNumber {
		return nil, ErrInvalidState
	}
	tokens := make([]string, n)
	reserves := make([]*big.Int, n)
	for i, t := range state.Tokens {
		if ep.Tokens[i] == nil || ep.Tokens[i].Address != t.Address {
			return nil, ErrInvalidState
		}
		value, err := uint256.FromDecimal(ep.Reserves[i])
		if err != nil || *value != state.Balances[i] {
			return nil, ErrInvalidState
		}
		tokens[i] = t.Address
		reserves[i] = value.ToBig()
	}
	return &PoolSimulator{Pool: pool.Pool{Info: pool.PoolInfo{Address: ep.Address, Exchange: ep.Exchange, Type: ep.Type, Tokens: tokens, Reserves: reserves, BlockNumber: ep.BlockNumber}}, staticExtra: static, state: state,
		initialBalances: state.Balances, capturedAtMs: extra.CapturedAtMs, blockTimeMs: defaultMs(extra.BlockTimeMs, defaultBlockTimeMs), maxSnapshotAgeMs: defaultMs(extra.MaxSnapshotAgeMs, defaultMaxSnapshotAgeMs),
		outputBalanceBufferBps: defaultMs(extra.OutputBalanceBufferBps, defaultOutputBalanceBufferBps)}, nil
}

// CalcAmountOut advances the execution block with elapsed snapshot time and one
// block of inclusion delay. The stored contract policy supplies all age widening.
// Gas-price/account-warmth penalties require an actual execution context and are
// not assumed by this router interface. State.QuoteExecution exposes them.
func (s *PoolSimulator) CalcAmountOut(params pool.CalcAmountOutParams) (*pool.CalcAmountOutResult, error) {
	return s.calcAmountOut(params, time.Now().UnixMilli())
}

func (s *PoolSimulator) calcAmountOut(params pool.CalcAmountOutParams, nowMs int64) (*pool.CalcAmountOutResult, error) {
	i, o := s.GetTokenIndex(params.TokenAmountIn.Token), s.GetTokenIndex(params.TokenOut)
	if params.TokenAmountIn.Amount == nil || params.TokenAmountIn.Amount.Sign() < 0 {
		return nil, ErrOverflow
	}
	amount, overflow := uint256.FromBig(params.TokenAmountIn.Amount)
	if overflow {
		return nil, ErrOverflow
	}
	quoteBlock, snapshotAge, err := s.quoteContext(nowMs)
	if err != nil {
		return nil, err
	}
	c, err := s.state.prepareWithAgeCheck(i, o, quoteBlock, !s.noStaleCheck)
	if err != nil {
		return nil, err
	}
	q, afterSpread, available, err := s.state.quoteReadOnlyWithAvailable(&c, *amount)
	if err != nil {
		return nil, err
	}
	freshDelta, err := s.checkOutputBalanceHeadroom(&c, q, afterSpread, available, quoteBlock)
	if err != nil {
		return nil, err
	}
	swap, err := s.state.settlement(&c, q.AmountIn, q.AmountOut)
	if err != nil {
		return nil, err
	}
	swap.QuoteBlock, swap.SnapshotAgeMs, swap.freshOutflowDelta = quoteBlock, snapshotAge, freshDelta
	return &pool.CalcAmountOutResult{TokenAmountOut: &pool.TokenAmount{Token: params.TokenOut, Amount: q.AmountOut.ToBig()}, Fee: &pool.TokenAmount{Token: params.TokenOut, Amount: new(big.Int)}, Gas: s.estimateGas(i, o), SwapInfo: swap}, nil
}
func (s *PoolSimulator) UpdateBalance(params pool.UpdateBalanceParams) {
	swap, ok := params.SwapInfo.(SwapInfo)
	if !ok || swap.InputIndex < 0 || swap.OutputIndex < 0 || swap.InputIndex >= len(s.state.Tokens) || swap.OutputIndex >= len(s.state.Tokens) {
		return
	}
	s.state.Balances[swap.InputIndex] = swap.InputBalance
	s.state.Balances[swap.OutputIndex] = swap.OutputBalance
	if !swap.freshOutflowDelta.IsZero() {
		var next uint256.Int
		if _, overflow := next.AddOverflow(&s.extraFreshOutflow[swap.OutputIndex], &swap.freshOutflowDelta); overflow {
			next.SetAllOne()
		}
		s.extraFreshOutflow[swap.OutputIndex] = next
	}
	for _, endpoint := range []struct {
		index int
		units uint256.Int
	}{{swap.InputIndex, swap.InputUnits}, {swap.OutputIndex, swap.OutputUnits}} {
		s.state.setAccountedUnits(endpoint.index, endpoint.units)
		if s.state.shareBased(endpoint.index) {
			s.state.Shares[endpoint.index].Shares = endpoint.units
		}
	}
	s.Info.Reserves[swap.InputIndex] = swap.InputBalance.ToBig()
	s.Info.Reserves[swap.OutputIndex] = swap.OutputBalance.ToBig()
}
func (s *PoolSimulator) CloneState() pool.IPoolSimulator {
	cloned := *s
	cloned.Info.Reserves = slices.Clone(s.Info.Reserves)
	// Integer pointers are never mutated: updates replace them. State balances
	// and shares/words are fixed arrays copied by value; token metadata is immutable.
	return &cloned
}
func (s *PoolSimulator) GetMetaInfo(_, _ string) any {
	block, age, _ := s.quoteContext(time.Now().UnixMilli())
	return MetaInfo{ApprovalAddress: s.Info.Address, BlockNumber: s.Info.BlockNumber, QuoteBlock: block, SnapshotAgeMs: age}
}

func (s *PoolSimulator) quoteContext(nowMs int64) (block uint64, ageMs int64, err error) {
	ageMs = -1
	if s.capturedAtMs > 0 && nowMs >= s.capturedAtMs {
		ageMs = nowMs - s.capturedAtMs
	} else if s.capturedAtMs > 0 && nowMs >= 0 && s.capturedAtMs-nowMs <= clockSkewAllowanceMs {
		// Tolerate a small cross-host clock offset only for future captures.
		// Positive ages, the backstop, and the on-chain cutoff are unaffected.
		ageMs = 0
	}
	var elapsed uint64
	if !s.noStaleCheck {
		if ageMs < 0 {
			return 0, ageMs, ErrStaleSnapshot
		}
		elapsed = uint64(ageMs / s.blockTimeMs)
		if ageMs%s.blockTimeMs != 0 {
			elapsed++
		}
	}
	if elapsed == ^uint64(0) || s.state.BlockNumber > ^uint64(0)-elapsed-executionAgeLookahead {
		return 0, ageMs, ErrOverflow
	}
	block = s.state.BlockNumber + elapsed + executionAgeLookahead
	if !s.noStaleCheck {
		posted, maxAge := s.state.small(controlBlock), s.state.small(controlMaxAge)
		if ageMs > s.maxSnapshotAgeMs || (posted > 0 && posted <= block && maxAge > 0 && block-posted > maxAge) {
			err = ErrStaleSnapshot
		}
	}
	return block, ageMs, err
}

func (s *PoolSimulator) estimateGas(input, output int) int64 {
	if s.state.Tokens[input].Category == s.state.Tokens[output].Category {
		return sameCategoryGas
	}
	return crossCategoryGas
}

var halfExitSlopeScale = func() (z uint256.Int) { z.Div(&powers[54], uint256.NewInt(2)); return }()

func ceilMulDivUint64(m *arithmetic, a uint256.Int, num, den uint64) uint256.Int {
	var prod, q, rem uint256.Int
	n := u(num)
	d := u(den)
	if _, overflow := prod.MulOverflow(&a, &n); !overflow {
		q.DivMod(&prod, &d, &rem)
		if !rem.IsZero() {
			return m.add(q, u(1))
		}
		return q
	}
	return m.md(a, n, d, true)
}

// checkOutputBalanceHeadroom keeps routing quotes below 100% of the pool's
// physical output token balance. Aged quotes add per-block spread widening that
// reduces simulated output; if a fresh price push lands before execution, or if
// the output token price ticks down between quote and settlement, on-chain gross
// output increases and exceeds the pool's balance (reverting with TRANSFER_FAILED
// in swapWithExtraFees / makerSwapExactInput). Checking the zero-age output
// against the snapshot balance minus the configured buffer and any carried
// zero-age outflow delta from earlier route legs prevents single- and multi-leg
// routes from exhausting physical inventory.
func (s *PoolSimulator) checkOutputBalanceHeadroom(c *curve, q Quote, agedAfterSpread, available uint256.Int, quoteBlock uint64) (freshDelta uint256.Int, err error) {
	m := arithmetic{}
	baseBalance := s.initialBalances[c.output]
	if c.balances[c.output].Gt(&baseBalance) {
		baseBalance = c.balances[c.output]
	}
	floor := ceilMulDivUint64(&m, baseBalance, uint64(s.outputBalanceBufferBps), uint64(bpsDenominator))
	reserved := m.add(floor, s.extraFreshOutflow[c.output])
	outflow := m.add(q.AmountOut, c.outputDust)
	if m.err != nil {
		return freshDelta, m.err
	}
	if c.balances[c.output].Lt(&reserved) {
		return freshDelta, ErrBalance
	}
	maxOutflow := m.sub(c.balances[c.output], reserved)
	if outflow.Gt(&maxOutflow) {
		return freshDelta, ErrBalance
	}
	widen := s.state.small(controlWiden)
	if widen == 0 || quoteBlock <= c.posted {
		return freshDelta, m.err
	}
	ageWiden := m.mul(u(quoteBlock-c.posted), u(widen))
	if m.err != nil {
		return freshDelta, m.err
	}
	if ageWiden.IsZero() || ageWiden.Gt(&c.spread) {
		return freshDelta, nil
	}
	// Spread-independent charges (Notional, Penalty, VolumeCost, entryCost)
	// are identical at zero age; only the spread deduction changes.
	freshSpread := m.sub(c.spread, ageWiden)
	factor := m.sub(u(1000000), freshSpread)
	var freshAfterSpread, prod uint256.Int
	if _, overflow := prod.MulOverflow(&q.Notional, &factor); !overflow {
		d := u(1000000)
		freshAfterSpread.Div(&prod, &d)
	} else {
		freshAfterSpread = m.md(q.Notional, factor, u(1000000), false)
	}
	deltaBudget := m.sub(freshAfterSpread, agedAfterSpread)
	if m.err != nil {
		return freshDelta, m.err
	}
	if deltaBudget.IsZero() {
		return freshDelta, nil
	}
	// Fast upper bound for slope-based wrapper refunds (exitSlope > 0) so
	// ordinary trades far from the balance limit skip sqrtDiscriminantCeil.
	if !c.exitSlope.IsZero() {
		kInv := m.mul(c.exitSlope, c.exitInventory)
		if m.err == nil && kInv.Lt(&powers[54]) {
			b := m.sub(powers[54], kInv)
			if b.Cmp(&halfExitSlopeScale) >= 0 {
				// Since d(budget)/d(output) >= b/1e54 >= 1/2 everywhere on [0, inf),
				// output_fresh - output_aged <= 2*(deltaBudget + 1) + 1 = 2*deltaBudget + 3,
				// and ceil(maxDeltaUsd * scale / price) <= floor(...) + 1.
				maxDeltaUsd := m.add(m.mul(deltaBudget, u(2)), u(3))
				maxDeltaTokens := m.add(m.md(maxDeltaUsd, c.outputScale, c.priceOut, false), u(1))
				if m.err == nil {
					boundOutflow := m.add(outflow, maxDeltaTokens)
					if m.err == nil && boundOutflow.Cmp(&maxOutflow) <= 0 {
						return maxDeltaTokens, nil
					}
				}
			}
		}
		m.err = nil
	}
	// Exact zero-age output from available + deltaBudget (zero sqrt when exitSlope == 0).
	freshAvailable := m.add(available, deltaBudget)
	freshOutputUsd := c.outputForBudget(&m, freshAvailable)
	freshOut := saturatingSub(m.md(freshOutputUsd, c.outputScale, c.priceOut, false), c.outputDust)
	if m.err != nil {
		return freshDelta, m.err
	}
	if freshOut.Gt(&q.AmountOut) {
		freshDelta = m.sub(freshOut, q.AmountOut)
		freshOutflow := m.add(freshOut, c.outputDust)
		if m.err != nil {
			return freshDelta, m.err
		}
		if freshOutflow.Gt(&maxOutflow) {
			return freshDelta, ErrBalance
		}
	}
	return freshDelta, m.err
}
