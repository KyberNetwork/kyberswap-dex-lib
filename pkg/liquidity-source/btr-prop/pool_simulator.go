package btrprop

import (
	"math/big"
	"slices"
	"strings"
	"time"

	"github.com/goccy/go-json"
	"github.com/holiman/uint256"
	"github.com/samber/lo"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/big256"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/bignumber"
)

// PoolSimulator prices a BTR AIMM leg from the sampled ladder the tracker built.
// It performs no RPC: dex-lib simulators run in the route-finder hot path
// without an RPC client. The ladder is the cached on-chain quote.
type PoolSimulator struct {
	pool.Pool
	extra Extra
	// ladders[from*n+to] holds the pair's samples; nil when the pair has no ladder.
	ladders [][]Point
	// inUsed[i] and outTaken[j] are the totals UpdateBalance has moved in and out
	// of each token, over every pair. The core prices from per-token inventory, so
	// a route that splits one swap across pairs sharing a token (USDC>WMON plus
	// USDC>cbBTC>WMON) must not restart each leg at the first sample. Nil until first use.
	inUsed, outTaken []uint256.Int
	gated            bool
	// staleCheck is the route-finding mode: quotes take their age from the clock and are
	// dropped past MaxAge. Off (indexing), a quote is priced at the sample time.
	staleCheck bool
	// decimals[i] is token i's ERC-20 decimals (sizes the v15 buy-leg volume).
	decimals []uint8
}

// nowUnix is the quote clock.
var nowUnix = func() uint64 { return uint64(time.Now().Unix()) }

var _ = pool.RegisterFactory(DexType, NewPoolSimulator)

func NewPoolSimulator(params pool.FactoryParams) (*PoolSimulator, error) {
	ep := params.EntityPool
	n := len(ep.Tokens)
	if n < 2 {
		return nil, ErrBTRBadState
	}
	if params.Opts.StaleCheck && stale(ep.Timestamp) {
		return nil, ErrBTRBadState
	}

	var extra Extra
	if err := json.Unmarshal([]byte(ep.Extra), &extra); err != nil {
		return nil, err
	}
	if len(extra.Flags) != n {
		return nil, ErrBTRBadState
	}

	// A halted or swap-disabled leg has no route: getSwapQuote ignores both, so a ladder through
	// it would only quote swaps that revert.
	ladders := make([][]Point, n*n)
	for from := 0; from < min(n, len(extra.Ladders)); from++ {
		for to := 0; to < min(n, len(extra.Ladders[from])); to++ {
			if !swappable(extra.Flags[from]) || !swappable(extra.Flags[to]) {
				continue
			}
			if pts := extra.Ladders[from][to].points(); from != to && validPoints(pts) {
				ladders[from*n+to] = pts
			}
		}
	}
	extra.Ladders = nil // the simulator reads the ladders below, hops and haircut inputs only

	reserves := make([]*big.Int, n)
	for k := range reserves {
		if k < len(ep.Reserves) {
			reserves[k] = bignumber.NewBig10(ep.Reserves[k])
		}
		if reserves[k] == nil {
			reserves[k] = new(big.Int)
		}
	}

	return &PoolSimulator{
		Info: pool.PoolInfo{
			Address:     ep.Address,
			Exchange:    ep.Exchange,
			Type:        ep.Type,
			Tokens:      lo.Map(ep.Tokens, func(t *entity.PoolToken, _ int) string { return t.Address }),
			Reserves:    reserves,
			BlockNumber: ep.BlockNumber,
		},
		extra:      extra,
		ladders:    ladders,
		gated:      lo.SomeBy(extra.Flags, func(f uint16) bool { return gate(f, extra.callerOK()) != nil }),
		staleCheck: params.Opts.StaleCheck,
		decimals:   tokenDecimals(ep.Tokens),
	}, nil
}

func tokenDecimals(tokens []*entity.PoolToken) []uint8 {
	res := make([]uint8, len(tokens))
	for i, t := range tokens {
		if t != nil {
			res[i] = t.Decimals
		}
	}
	return res
}

// validPoints requires a non-empty ladder with In > 0 and strictly increasing
// In and Out. The tracker guarantees this; a violation means corrupt state.
func validPoints(pts []Point) bool {
	if len(pts) == 0 || pts[0].In.IsZero() || pts[0].Out.IsZero() {
		return false
	}
	for k := 1; k < len(pts); k++ {
		if !pts[k].In.Gt(&pts[k-1].In) || !pts[k].Out.Gt(&pts[k-1].Out) {
			return false
		}
	}
	return true
}

// swappable reports whether a leg's flags let a public swap through it: not halted, swap enabled.
func swappable(flags uint16) bool { return flags&(HaltMask|SwapEnabledBit) == SwapEnabledBit }

// gate mirrors swap_qe's checks (SwapKernel._gates): a halted or swap-disabled leg reverts, and
// while the pool's swap gate is closed every swap reverts unless the executor is a member
// (callerOK: gate open, or the executor in it).
func gate(flags uint16, callerOK bool) error {
	if !swappable(flags) {
		return ErrBTRGated
	}
	if !callerOK {
		return ErrBTRGatedCaller
	}
	return nil
}

// interpolate writes the ladder output for x into res: piecewise linear between
// samples, ErrBTRAmountTooLarge above the last. Below the first sample it takes
// the lower of two lines: the first segment extended backwards (zero once it
// crosses the axis) and the proportional line from the origin. The live curve is
// concave, so the extension sits above it by up to ~145 bps at dust, while the
// chord from the origin sits below it.
func interpolate(pts []Point, x, res *uint256.Int) error {
	if x.Gt(&pts[len(pts)-1].In) {
		return ErrBTRAmountTooLarge
	}
	if !x.Gt(&pts[0].In) {
		big256.MulDivDown(res, &pts[0].Out, x, &pts[0].In)
		if len(pts) == 1 {
			return nil
		}
		// out = p0.Out - (p0.In-x) * (p1.Out-p0.Out) / (p1.In-p0.In), rounded down
		var dy, dx, dn, ext uint256.Int
		big256.MulDivUp(&ext, dx.Sub(&pts[0].In, x), dy.Sub(&pts[1].Out, &pts[0].Out), dn.Sub(&pts[1].In, &pts[0].In))
		if ext.Gt(&pts[0].Out) {
			res.Clear()
			return nil
		}
		if ext.Sub(&pts[0].Out, &ext); ext.Lt(res) {
			res.Set(&ext)
		}
		return nil
	}
	for k := 1; k < len(pts); k++ {
		hi := &pts[k]
		if x.Gt(&hi.In) {
			continue
		}
		// out = lo.Out + (hi.Out-lo.Out) * (x-lo.In) / (hi.In-lo.In)
		lo := &pts[k-1]
		var dy, dx, dn uint256.Int
		big256.MulDivDown(res, dy.Sub(&hi.Out, &lo.Out), dx.Sub(x, &lo.In), dn.Sub(&hi.In, &lo.In))
		res.Add(res, &lo.Out)
		return nil
	}
	return ErrBTRAmountTooLarge
}

// startPoint writes into res how far along the pair's curve earlier swaps have
// already pushed: the larger of the input already sold of tokenIn and the input
// that would have yielded the output already taken of tokenOut. The output taken
// was paid at num/den of the sampled ladder, so it is scaled back up (rounded up).
func (s *PoolSimulator) startPoint(pts []Point, i, j int, num, den uint64, res *uint256.Int) {
	if s.inUsed == nil {
		res.Clear()
		return
	}
	res.Set(&s.inUsed[i])
	if !s.outTaken[j].IsZero() {
		var x, y uint256.Int
		big256.MulDivUp(&y, &s.outTaken[j], uint256.NewInt(den), uint256.NewInt(num))
		if invert(pts, &y, &x); x.Gt(res) {
			res.Set(&x)
		}
	}
}

// quoteAge is the seconds since the ladders were sampled, ErrBTRStale past MaxAge. Indexing
// (no stale check) prices at the sample time.
func (s *PoolSimulator) quoteAge() (uint64, error) {
	if !s.staleCheck || s.extra.Time == 0 {
		return 0, nil
	}
	var age uint64
	if now := nowUnix(); now > s.extra.Time {
		age = now - s.extra.Time
	}
	if age > uint64(MaxAge/time.Second) {
		return 0, ErrBTRStale
	}
	return age, nil
}

// invert writes into res the input that interpolate maps to output y, rounded
// up (the worse price). At or above the last sample it returns the last input.
func invert(pts []Point, y, res *uint256.Int) {
	if !y.Lt(&pts[len(pts)-1].Out) {
		res.Set(&pts[len(pts)-1].In)
		return
	}
	k := 0
	for y.Gt(&pts[k].Out) {
		k++
	}
	var dy, dx, dn uint256.Int
	switch {
	case k > 0: // x = lo.In + (y-lo.Out) * (hi.In-lo.In) / (hi.Out-lo.Out)
		lo, hi := &pts[k-1], &pts[k]
		big256.MulDivUp(res, dy.Sub(y, &lo.Out), dx.Sub(&hi.In, &lo.In), dn.Sub(&hi.Out, &lo.Out))
		res.Add(res, &lo.In)
	case len(pts) == 1:
		big256.MulDivUp(res, y, &pts[0].In, &pts[0].Out)
	default:
		// Below the first sample interpolate takes the lower of the extended first
		// segment (floored at 0) and the line from the origin, so the input is the
		// larger of the two inverses.
		big256.MulDivDown(res, dy.Sub(&pts[0].Out, y), dx.Sub(&pts[1].In, &pts[0].In), dn.Sub(&pts[1].Out, &pts[0].Out))
		if res.Gt(&pts[0].In) {
			res.Clear()
		} else {
			res.Sub(&pts[0].In, res)
		}
		big256.MulDivUp(&dy, y, &pts[0].In, &pts[0].Out)
		if dy.Gt(res) {
			res.Set(&dy)
		}
	}
}

// CalcAmountOut returns the BTR output for an exact-in amount, from the sampled
// ladder. It refuses a leg the executor cannot swap: halted or disabled, or any leg while the
// pool's swap gate is closed and the executor is outside it.
func (s *PoolSimulator) CalcAmountOut(params pool.CalcAmountOutParams) (*pool.CalcAmountOutResult, error) {
	tokenIn, tokenOut := params.TokenAmountIn.Token, params.TokenOut
	i, j := s.GetTokenIndex(tokenIn), s.GetTokenIndex(tokenOut)
	if i < 0 || j < 0 || i == j {
		return nil, ErrBTRBadState
	}
	var amountIn uint256.Int
	if amt := params.TokenAmountIn.Amount; amt == nil || amt.Sign() <= 0 || amountIn.SetFromBig(amt) {
		return nil, ErrBTRInvalidAmount
	}
	if err := gate(s.extra.Flags[i], s.extra.callerOK()); err != nil {
		return nil, err
	}
	if err := gate(s.extra.Flags[j], s.extra.callerOK()); err != nil {
		return nil, err
	}

	// The tracker zeroes the reserve of an output leg the swap would revert on and keeps its ladder.
	if s.Info.Reserves[j].Sign() == 0 {
		return nil, ErrBTRGated
	}

	n := len(s.Info.Tokens)
	ladder := s.ladders[i*n+j]
	if ladder == nil {
		return nil, ErrBTRNoRoute
	}

	// The pool's staleness premium grows from the sample until the swap lands: the ladder is
	// scaled by num/den, sized from this quote's age plus the landing allowance.
	age, err := s.quoteAge()
	if err != nil {
		return nil, err
	}
	num, den, ok := s.extra.factor(i, j, age)
	if !ok {
		return nil, ErrBTRNoRoute
	}

	// Output for this swap = (f(x0+in) - f(x0)) * num/den, where x0 is the point on the
	// pair's curve already consumed by earlier swaps.
	var amountOut, x0 uint256.Int
	s.startPoint(ladder, i, j, num, den, &x0)
	if x0.IsZero() {
		if err := interpolate(ladder, &amountIn, &amountOut); err != nil {
			return nil, err
		}
	} else {
		var base, x uint256.Int
		if _, overflow := x.AddOverflow(&amountIn, &x0); overflow {
			return nil, ErrBTRAmountTooLarge
		}
		if err := interpolate(ladder, &x, &amountOut); err != nil {
			return nil, err
		}
		if err := interpolate(ladder, &x0, &base); err != nil {
			return nil, err
		}
		amountOut.Sub(&amountOut, &base)
	}
	// The recall decision is on what the pool pays (the sampled output), before the haircut.
	sampled := amountOut
	if s.extra.Version >= ImpactFloorVersion {
		if fn, fd, active := s.floorFactor(i, j, &amountIn, 2_000_000-num, age); active {
			if fn.IsZero() {
				amountOut.Clear()
			} else if fn.Cmp(&fd) != 0 {
				big256.MulDivDown(&amountOut, &amountOut, &fn, &fd)
			}
		}
	}
	if num != den {
		big256.MulDivDown(&amountOut, &amountOut, uint256.NewInt(num), uint256.NewInt(den))
	}
	if amountOut.IsZero() {
		return nil, ErrBTRNoFill
	}

	return &pool.CalcAmountOutResult{
		TokenAmountOut: &pool.TokenAmount{Token: tokenOut, Amount: amountOut.ToBig()},
		Fee:            &pool.TokenAmount{Token: tokenIn, Amount: bignumber.ZeroBI},
		Gas:            s.extra.swapGas(i, j, s.taken(j), &sampled),
	}, nil
}

// CanSwapTo lists the tokens with a sampled ladder from the given token.
func (s *PoolSimulator) CanSwapTo(address string) []string {
	return s.linked(address, true)
}

// CanSwapFrom lists the tokens with a sampled ladder into the given token.
func (s *PoolSimulator) CanSwapFrom(address string) []string {
	return s.linked(address, false)
}

func (s *PoolSimulator) linked(address string, to bool) []string {
	k, n := s.GetTokenIndex(address), len(s.Info.Tokens)
	if k < 0 {
		return nil
	}
	var res []string
	for o := 0; o < n; o++ {
		l := s.ladders[o*n+k]
		if to {
			l = s.ladders[k*n+o]
		}
		if o != k && l != nil {
			res = append(res, s.Info.Tokens[o])
		}
	}
	return res
}

// CloneState deep-copies inUsed and outTaken, the slices UpdateBalance writes in
// place. Ladders and flags are immutable.
func (s *PoolSimulator) CloneState() pool.IPoolSimulator {
	cloned := *s
	cloned.inUsed = slices.Clone(s.inUsed)
	cloned.outTaken = slices.Clone(s.outTaken)
	return &cloned
}

// UpdateBalance records the swapped amounts per token so the next quote on any
// pair sharing a token continues along its curve. The opposite direction is not
// credited, which only under-quotes it.
func (s *PoolSimulator) UpdateBalance(params pool.UpdateBalanceParams) {
	i, j := s.GetTokenIndex(params.TokenAmountIn.Token), s.GetTokenIndex(params.TokenAmountOut.Token)
	if i < 0 || j < 0 || i == j {
		return
	}
	if s.inUsed == nil {
		n := len(s.Info.Tokens)
		s.inUsed, s.outTaken = make([]uint256.Int, n), make([]uint256.Int, n)
	}
	var in, out uint256.Int
	in.SetFromBig(params.TokenAmountIn.Amount)
	out.SetFromBig(params.TokenAmountOut.Amount)
	s.inUsed[i].Add(&s.inUsed[i], &in)
	s.outTaken[j].Add(&s.outTaken[j], &out)

	s.Info.Reserves = slices.Clone(s.Info.Reserves)
	s.Info.Reserves[i] = new(big.Int).Add(s.Info.Reserves[i], params.TokenAmountIn.Amount)
	s.Info.Reserves[j] = new(big.Int).Sub(s.Info.Reserves[j], params.TokenAmountOut.Amount)
}

// GetMetaInfo returns the approval target (the core pool) and whether any
// cached leg is off the open path.
func (s *PoolSimulator) GetMetaInfo(_, _ string) any {
	return PoolMeta{ApprovalAddress: s.Info.Address, BlockNumber: s.Info.BlockNumber, Gated: s.gated}
}

// GetApprovalAddress is the core pool: swap_qe pulls amountIn from msg.sender
// via transferFrom, so the executor must approve this address.
func (s *PoolSimulator) GetApprovalAddress(_, _ string) string { return s.Info.Address }

// stale reports whether the tracker snapshot is older than MaxAge.
func stale(timestamp int64) bool {
	return timestamp > 0 && time.Since(time.Unix(timestamp, 0)) > MaxAge
}

// isBase reports whether token index i is the pool's base token.
func (s *PoolSimulator) isBase(i int) bool {
	return s.extra.Base != "" && i < len(s.Info.Tokens) && strings.EqualFold(s.Info.Tokens[i], s.extra.Base)
}

// buyVolume upper-bounds the contract's buy-leg walk volume for a pair from token i to j:
// estChild = amountInBase / midBuy, and the sell leg's output is at most amountIn * midSell
// (its walk starts at the mid). Mid points are from the token's direct base pairs; a 1% margin
// covers the mid reconstruction. nil = unknown (the floor takes a full-book size).
func (s *PoolSimulator) buyVolume(i, j int, amountIn *uint256.Int) *uint256.Int {
	n := len(s.Info.Tokens)
	if len(s.extra.Floors) != n || len(s.decimals) != n || i >= n || j >= n {
		return nil
	}
	ms, mb := s.extra.Floors[i].MidSell, s.extra.Floors[j].MidBuy
	if ms == nil || mb == nil || mb.IsZero() {
		return nil
	}
	dFrom, dTo := int(s.decimals[i]), int(s.decimals[j])
	var num, den, scaled uint256.Int
	scaled.Set(amountIn)
	if dTo >= dFrom {
		if d := dTo - dFrom; d > 0 {
			var p uint256.Int
			p.Exp(uint256.NewInt(10), uint256.NewInt(uint64(d)))
			scaled.Mul(&scaled, &p)
		}
		den.Set(mb)
	} else {
		var p uint256.Int
		p.Exp(uint256.NewInt(10), uint256.NewInt(uint64(dFrom-dTo)))
		den.Mul(mb, &p)
	}
	num.Mul(&scaled, ms)
	var vv uint256.Int
	big256.MulDivUp(&vv, &num, one, &den)
	// 1% upper margin, rounded up.
	big256.MulDivUp(&vv, &vv, uint256.NewInt(1001), uint256.NewInt(1000))
	return &vv
}

// floorFactor is the v15 impact floor's worst-case share of a sampled pair output over the quote
// window (from sample to age + InclusionAllowance), from the per-leg floor inputs and the pair's
// sampled price bounds:
//   - sell leg (tokenIn != base): pre-floor price is at most mark and at least Px; ignoring the
//     sample's floor credit, future/sample >= 1 - a/Px.
//   - buy leg (tokenOut != base): pre-floor price is at least mark; future/sample >= 1/(1+a).
//
// a = floorAdjRatio, which bounds adj/mark over the window, including what earlier swaps of this
// route add to it. spread is the pair's spread in PBPS at tExec. active is false when no leg of
// the pair carries a floor.
func (s *PoolSimulator) floorFactor(i, j int, amountIn *uint256.Int, spread, age uint64) (num, den uint256.Int, active bool) {
	num.SetUint64(1)
	den.SetUint64(1)
	if len(s.extra.Floors) != len(s.Info.Tokens) {
		return num, den, false
	}
	tExec := s.extra.Time + age + uint64(InclusionAllowance/time.Second)
	var cut PairCut
	if i < len(s.extra.Cuts) && j < len(s.extra.Cuts[i]) {
		cut = s.extra.Cuts[i][j]
	}
	if !s.isBase(i) && s.extra.Floors[i].A != 0 {
		fl := &s.extra.Floors[i]
		r := uint64(cut.Px)
		if r == 0 {
			r = 100_000 // the contract's price floor: 10% of mark
		}
		an, ad := floorAdjRatio(fl, amountIn, s.used(i), spread, tExec)
		if !an.IsZero() {
			var rU, adScaled, anScaled, fnum uint256.Int
			rU.SetUint64(r)
			adScaled.Mul(&rU, &ad)
			anScaled.Mul(&an, uint256.NewInt(1_000_000))
			if anScaled.Cmp(&adScaled) >= 0 {
				num.Clear()
				den.Set(&adScaled)
			} else {
				fnum.Sub(&adScaled, &anScaled)
				den.Mul(&den, &adScaled)
				num.Mul(&num, &fnum)
			}
			active = true
		}
	}
	if !num.IsZero() && !s.isBase(j) && s.extra.Floors[j].A != 0 {
		fl := &s.extra.Floors[j]
		vol := s.buyVolume(i, j, amountIn)
		an, ad := floorAdjRatio(fl, vol, s.used(j), spread, tExec)
		if !an.IsZero() {
			var sum uint256.Int
			sum.Add(&ad, &an)
			num.Mul(&num, &ad)
			den.Mul(&den, &sum)
			active = true
		}
	}
	return num, den, active
}

// used is what earlier UpdateBalance calls moved through token k's leg, either way.
func (s *PoolSimulator) used(k int) *uint256.Int {
	var res uint256.Int
	if k < len(s.inUsed) {
		res.Add(&s.inUsed[k], &s.outTaken[k])
	}
	return &res
}

// taken is the output of token j that earlier UpdateBalance calls moved, zero before any.
func (s *PoolSimulator) taken(j int) *uint256.Int {
	if j < len(s.outTaken) {
		return &s.outTaken[j]
	}
	return new(uint256.Int)
}
