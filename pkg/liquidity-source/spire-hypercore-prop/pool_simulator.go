package spirehypercoreprop

import (
	"math"
	"math/big"
	"time"

	"github.com/goccy/go-json"
	"github.com/holiman/uint256"
	"github.com/samber/lo"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	bignum "github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/bignumber"
)

var (
	pipsU = uint256.NewInt(pips)
	// maxReserve is the pool's uint88 reserve field: a swap leaving more reverts.
	maxReserve = new(uint256.Int).SubUint64(new(uint256.Int).Lsh(uint256.NewInt(1), 88), 1)
)

type PoolSimulator struct {
	pool.Pool
	pxDen          uint256.Int
	bid            uint256.Int
	ask            uint256.Int
	reserves       [2]uint256.Int
	baseHalfSpread uint64
	skewMax        uint64
	impactSlope    uint64
	paused         bool
	spotDeviated   bool
}

var _ = pool.RegisterFactory(DexType, NewPoolSimulator)

func NewPoolSimulator(params pool.FactoryParams) (*PoolSimulator, error) {
	return NewPoolSimulatorWith(params.EntityPool, lo.Ternary(params.Opts.StaleCheck, MaxAge, math.MaxInt64))
}

func NewPoolSimulatorWith(ep entity.Pool, maxAge time.Duration) (*PoolSimulator, error) {
	if time.Since(time.Unix(ep.Timestamp, 0)) > maxAge {
		return nil, ErrStale
	}
	if len(ep.Tokens) != 2 || len(ep.Reserves) != 2 {
		return nil, ErrInvalidState
	}

	var staticExtra StaticExtra
	if err := json.Unmarshal([]byte(ep.StaticExtra), &staticExtra); err != nil {
		return nil, err
	}
	sim := &PoolSimulator{}
	// pxDen <= 2^96 keeps every product in quote() below 2^256.
	if err := sim.pxDen.SetFromDecimal(staticExtra.PxDen); err != nil || sim.pxDen.IsZero() || sim.pxDen.BitLen() > 96 {
		return nil, ErrInvalidState
	}

	var extra Extra
	if err := json.Unmarshal([]byte(ep.Extra), &extra); err != nil {
		return nil, err
	}
	if extra.Bid == 0 || extra.Bid >= extra.Ask {
		return nil, ErrInvalidState
	}

	reserves := make([]*big.Int, 2)
	for i, r := range ep.Reserves {
		if err := sim.reserves[i].SetFromDecimal(r); err != nil || sim.reserves[i].Gt(maxReserve) {
			return nil, ErrInvalidState
		}
		reserves[i] = sim.reserves[i].ToBig()
	}

	sim.Pool = pool.Pool{Info: pool.PoolInfo{
		Address:     ep.Address,
		Exchange:    ep.Exchange,
		Type:        ep.Type,
		Tokens:      lo.Map(ep.Tokens, func(t *entity.PoolToken, _ int) string { return t.Address }),
		Reserves:    reserves,
		BlockNumber: ep.BlockNumber,
	}}
	sim.bid.SetUint64(extra.Bid)
	sim.ask.SetUint64(extra.Ask)
	sim.baseHalfSpread = uint64(extra.BaseHalfSpread)
	sim.skewMax = uint64(extra.SkewMax)
	sim.impactSlope = uint64(extra.ImpactSlope)
	sim.paused = extra.Paused
	sim.spotDeviated = !extra.SkipSpotCheck && spotDeviated(&sim.bid, &sim.ask, extra.SpotPx, extra.MaxDev)
	return sim, nil
}

// spotDeviated mirrors HyperCorePropPool._checkSpot: |mid - spotPx| / spotPx > maxDev (pips).
func spotDeviated(bid, ask *uint256.Int, spotPx uint64, maxDev uint16) bool {
	if spotPx == 0 {
		return true
	}
	var mid2, px2, t uint256.Int
	mid2.Add(bid, ask)
	px2.Lsh(px2.SetUint64(spotPx), 1)
	if mid2.Gt(&px2) {
		mid2.Sub(&mid2, &px2)
	} else {
		mid2.Sub(&px2, &mid2)
	}
	return mid2.Mul(&mid2, pipsU).Gt(t.Mul(&px2, t.SetUint64(uint64(maxDev))))
}

// CloneState is a value copy: UpdateBalance writes the reserves array and replaces Info.Reserves wholesale.
func (s *PoolSimulator) CloneState() pool.IPoolSimulator {
	cloned := *s
	return &cloned
}

// spread returns the pre-impact half spread in pips, mirroring HyperCorePropPool._skew
// (signed division truncates toward zero, so the magnitude is divided first).
func (s *PoolSimulator) spread(inIdx int) (uint64, error) {
	var mid2, den2, v0, diff, tot uint256.Int
	mid2.Add(&s.bid, &s.ask)
	v0.Mul(&s.reserves[0], &mid2) // uint88 * uint65
	v0.Div(&v0, den2.Lsh(&s.pxDen, 1))
	if tot.Add(&v0, &s.reserves[1]).IsZero() {
		return 0, ErrInsufficientLiquidity
	}
	long0 := !v0.Lt(&s.reserves[1])
	if long0 {
		diff.Sub(&v0, &s.reserves[1])
	} else {
		diff.Sub(&s.reserves[1], &v0)
	}
	skew := diff.Div(diff.Mul(&diff, v0.SetUint64(s.skewMax)), &tot).Uint64()
	// long token0 widens the bid and tightens the ask
	if long0 == (inIdx == 0) {
		return s.baseHalfSpread + skew, nil
	}
	return s.baseHalfSpread - min(skew, s.baseHalfSpread), nil
}

// quote sets out to the exact-input output, mirroring HyperCorePropPool._quote.
// h is spread(inIdx). Products stay below 2^256: amtIn <= uint88, bid/ask <= uint64, pxDen <= 2^96.
func (s *PoolSimulator) quote(out, amtIn *uint256.Int, inIdx int, h uint64) error {
	rIn, rOut := &s.reserves[inIdx], &s.reserves[1-inIdx]
	var t, gross, den uint256.Int
	if amtIn.Gt(t.Sub(maxReserve, rIn)) {
		return ErrAmountInTooLarge
	}
	if inIdx == 0 {
		// pool buys token0 at bid * (1 - h)
		gross.Div(t.Mul(amtIn, &s.bid), &s.pxDen)
	} else {
		// pool sells token0 at ask * (1 + h)
		gross.Div(t.Mul(amtIn, &s.pxDen), &s.ask)
	}
	if !gross.Lt(rOut) {
		return ErrInsufficientLiquidity
	}
	h += gross.Div(gross.Mul(&gross, den.SetUint64(s.impactSlope)), rOut).Uint64()
	if inIdx == 0 {
		if h >= pips {
			return ErrNoQuote
		}
		out.Mul(&t, den.SetUint64(pips-h))
		out.Div(out, den.Mul(&s.pxDen, pipsU))
	} else {
		out.Mul(&t, pipsU)
		out.Div(out, den.Mul(&s.ask, den.SetUint64(pips+h)))
	}
	if out.IsZero() {
		return ErrNoQuote
	}
	return nil
}

func (s *PoolSimulator) CalcAmountOut(params pool.CalcAmountOutParams) (*pool.CalcAmountOutResult, error) {
	if s.paused {
		return nil, ErrPaused
	}
	if s.spotDeviated {
		return nil, ErrSpotDeviation
	}
	inIdx := s.GetTokenIndex(params.TokenAmountIn.Token)
	outIdx := s.GetTokenIndex(params.TokenOut)
	if inIdx < 0 || outIdx < 0 || inIdx == outIdx {
		return nil, ErrInvalidToken
	}
	if params.TokenAmountIn.Amount == nil || params.TokenAmountIn.Amount.Sign() <= 0 {
		return nil, ErrZeroAmountIn
	}
	var amtIn, amtOut uint256.Int
	if amtIn.SetFromBig(params.TokenAmountIn.Amount) {
		return nil, ErrAmountInTooLarge
	}

	h, err := s.spread(inIdx)
	if err != nil {
		return nil, err
	}
	if err := s.quote(&amtOut, &amtIn, inIdx, h); err != nil {
		return nil, err
	}

	return &pool.CalcAmountOutResult{
		TokenAmountOut: &pool.TokenAmount{Token: params.TokenOut, Amount: amtOut.ToBig()},
		Fee:            &pool.TokenAmount{Token: params.TokenAmountIn.Token, Amount: bignum.ZeroBI},
		Gas:            defaultGas,
	}, nil
}

// CalcAmountIn inverts the exact-input quote by bisection (at most 88 steps): the size impact is taken on the
// pre-fee output, so the pool's own exact-output formula would not round-trip.
func (s *PoolSimulator) CalcAmountIn(params pool.CalcAmountInParams) (*pool.CalcAmountInResult, error) {
	if s.paused {
		return nil, ErrPaused
	}
	if s.spotDeviated {
		return nil, ErrSpotDeviation
	}
	inIdx := s.GetTokenIndex(params.TokenIn)
	outIdx := s.GetTokenIndex(params.TokenAmountOut.Token)
	if inIdx < 0 || outIdx < 0 || inIdx == outIdx {
		return nil, ErrInvalidToken
	}
	var want, lo, hi, mid, out, t uint256.Int
	if params.TokenAmountOut.Amount == nil || params.TokenAmountOut.Amount.Sign() <= 0 ||
		want.SetFromBig(params.TokenAmountOut.Amount) {
		return nil, ErrInvalidAmountOut
	}
	h, err := s.spread(inIdx)
	if err != nil {
		return nil, err
	}

	// hi = the largest input the pool fills: pre-fee output below the reserve, input reserve within uint88.
	num, den := &s.pxDen, &s.bid
	if inIdx == 1 {
		num, den = &s.ask, &s.pxDen
	}
	if s.reserves[outIdx].IsZero() {
		return nil, ErrInsufficientLiquidity
	}
	hi.Mul(&s.reserves[outIdx], num) // uint88 * uint96
	hi.Div(hi.SubUint64(&hi, 1), den)
	if t.Sub(maxReserve, &s.reserves[inIdx]).Lt(&hi) {
		hi.Set(&t)
	}
	if err := s.quote(&out, &hi, inIdx, h); err != nil {
		return nil, err
	}

	var remaining *pool.TokenAmount
	if out.Lt(&want) {
		remaining = &pool.TokenAmount{Token: params.TokenAmountOut.Token, Amount: want.Sub(&want, &out).ToBig()}
	} else {
		// invariant: quote(hi) >= want, quote(lo) < want
		for t.Sub(&hi, &lo).GtUint64(1) {
			mid.Add(&lo, t.Rsh(&t, 1))
			if s.quote(&out, &mid, inIdx, h) != nil || out.Lt(&want) {
				lo.Set(&mid)
			} else {
				hi.Set(&mid)
			}
		}
	}

	return &pool.CalcAmountInResult{
		TokenAmountIn:           &pool.TokenAmount{Token: params.TokenIn, Amount: hi.ToBig()},
		RemainingTokenAmountOut: remaining,
		Fee:                     &pool.TokenAmount{Token: params.TokenIn, Amount: bignum.ZeroBI},
		Gas:                     defaultGas,
	}, nil
}

func (s *PoolSimulator) UpdateBalance(params pool.UpdateBalanceParams) {
	inIdx := s.GetTokenIndex(params.TokenAmountIn.Token)
	outIdx := s.GetTokenIndex(params.TokenAmountOut.Token)
	if inIdx < 0 || outIdx < 0 || inIdx == outIdx {
		return
	}
	var amtIn, amtOut uint256.Int
	if amtIn.SetFromBig(params.TokenAmountIn.Amount) || amtOut.SetFromBig(params.TokenAmountOut.Amount) ||
		amtOut.Gt(&s.reserves[outIdx]) {
		return
	}
	s.reserves[inIdx].Add(&s.reserves[inIdx], &amtIn)
	s.reserves[outIdx].Sub(&s.reserves[outIdx], &amtOut)
	// a fresh slice: clones share the old one
	s.Info.Reserves = []*big.Int{s.reserves[0].ToBig(), s.reserves[1].ToBig()}
}

func (s *PoolSimulator) GetMetaInfo(_, _ string) any {
	return PoolMeta{BlockNumber: s.Info.BlockNumber}
}
