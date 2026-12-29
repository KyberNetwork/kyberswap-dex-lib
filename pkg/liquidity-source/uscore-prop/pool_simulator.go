package uscoreprop

import (
	"math"
	"slices"
	"time"

	"github.com/goccy/go-json"
	"github.com/holiman/uint256"
	"github.com/samber/lo"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/ladder"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
)

type PoolSimulator struct {
	pool.Sim
	ladders  [2][]Point
	slopes   [2][][2]uint256.Int
	reserves [2]uint256.Int
	// consumedIn/Out accumulate swaps per direction so a split route walks the same curve.
	consumedIn, consumedOut [2]uint256.Int
}

var _ = pool.RegisterFactory(DexType, NewPoolSimulator)

func NewPoolSimulator(params pool.FactoryParams) (*PoolSimulator, error) {
	return NewPoolSimulatorWith(params.EntityPool, lo.Ternary(params.Opts.StaleCheck, MaxAge, math.MaxInt64))
}

func NewPoolSimulatorWith(ep entity.Pool, maxAge time.Duration) (*PoolSimulator, error) {
	if time.Since(time.Unix(ep.Timestamp, 0)) > maxAge {
		return nil, ladder.ErrStale
	}
	if len(ep.Tokens) != 2 || len(ep.Reserves) != 2 {
		return nil, ErrInvalidState
	}
	sim, err := pool.SimFromEntity(ep)
	if err != nil {
		return nil, err
	}
	s := &PoolSimulator{Sim: sim}
	var extra Extra
	if err := json.Unmarshal([]byte(ep.Extra), &extra); err != nil {
		return nil, err
	}
	s.ladders = extra.Ladders
	for i, r := range ep.Reserves {
		if err := s.reserves[i].SetFromDecimal(r); err != nil {
			return nil, err
		}
	}
	for dir, points := range s.ladders {
		for i := range points {
			if p := &points[i]; p[0].IsZero() || p[1].IsZero() || p[0].Gt(maxPoint) || p[1].Gt(maxPoint) ||
				i > 0 && (!p[0].Gt(&points[i-1][0]) || p[1].Lt(&points[i-1][1])) {
				return nil, ErrInvalidState
			}
		}
		s.slopes[dir] = segmentSlopes(points)
	}
	return s, nil
}

func (s *PoolSimulator) CloneState() pool.IPoolSim {
	cloned := *s
	cloned.Info.Reserves = slices.Clone(s.Info.Reserves)
	return &cloned
}

func (s *PoolSimulator) CalcAmtOut(params pool.CalcAmtOutParams) (*pool.CalcAmtOutResult, error) {
	in, out := s.GetTokenIndex(params.TokenAmountIn.Token), s.GetTokenIndex(params.TokenOut)
	if in < 0 || out < 0 || in == out {
		return nil, ladder.ErrInvalidToken
	}
	if params.TokenAmountIn.Amount.IsZero() {
		return nil, ladder.ErrZeroAmountIn
	}
	var total, amountOut uint256.Int
	if _, overflow := total.AddOverflow(&params.TokenAmountIn.Amount, &s.consumedIn[in]); overflow {
		return nil, ladder.ErrAmountInTooLarge
	}
	if err := interpolate(s.ladders[in], s.slopes[in], &total, &amountOut); err != nil {
		return nil, err
	}
	if !amountOut.Gt(&s.consumedOut[in]) {
		return nil, ladder.ErrNoQuote
	}
	// no wrap: amountOut > consumedOut, checked above
	if amountOut.Sub(&amountOut, &s.consumedOut[in]).Gt(&s.reserves[out]) {
		return nil, ladder.ErrInsufficientLiquidity
	}
	return &pool.CalcAmtOutResult{
		TokenAmountOut: &pool.TokenAmt{Token: params.TokenOut, Amount: amountOut},
		Gas:            defaultGas,
	}, nil
}

func (s *PoolSimulator) UpdateState(params pool.UpdateStateParams) {
	in, out := s.GetTokenIndex(params.TokenAmountIn.Token), s.GetTokenIndex(params.TokenAmountOut.Token)
	amountIn, amountOut := params.TokenAmountIn.Amount, params.TokenAmountOut.Amount
	if in < 0 || out < 0 || in == out || amountIn.IsZero() || amountOut.IsZero() || amountOut.Gt(&s.reserves[out]) {
		return
	}
	var reserveIn, consumedIn uint256.Int
	if _, overflow := reserveIn.AddOverflow(&s.reserves[in], &amountIn); overflow {
		return
	}
	if _, overflow := consumedIn.AddOverflow(&s.consumedIn[in], &amountIn); overflow {
		return
	}
	s.consumedIn[in] = consumedIn
	s.consumedOut[in].Add(&s.consumedOut[in], &amountOut)
	s.reserves[in] = reserveIn
	s.reserves[out].Sub(&s.reserves[out], &amountOut) // no wrap: amountOut <= reserve, checked above
	s.Info.Reserves[in], s.Info.Reserves[out] = s.reserves[in], s.reserves[out]
}

func (s *PoolSimulator) GetMetaInfo(_, _ string) any {
	return ladder.PoolMeta{BlockNumber: s.Info.BlockNumber}
}
