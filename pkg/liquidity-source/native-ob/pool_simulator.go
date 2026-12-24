package nativeob

import (
	"math"
	"slices"
	"time"

	"github.com/goccy/go-json"
	"github.com/holiman/uint256"
	"github.com/samber/lo"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
)

type PoolSimulator struct {
	pool.Sim
	extra  Extra
	router string
	feePpm uint64
}

var _ = pool.RegisterFactory(DexType, NewPoolSimulator)

func NewPoolSimulator(params pool.FactoryParams) (*PoolSimulator, error) {
	p := params.EntityPool
	if maxAge := lo.Ternary[time.Duration](params.Opts.StaleCheck, maxAge, math.MaxInt64); time.Since(
		time.Unix(p.Timestamp, 0)) > maxAge {
		return nil, ErrStale
	}
	var extra Extra
	if err := json.Unmarshal([]byte(p.Extra), &extra); err != nil {
		return nil, err
	}
	var staticExtra StaticExtra
	if err := json.Unmarshal([]byte(p.StaticExtra), &staticExtra); err != nil {
		return nil, err
	}
	if extra.Config == nil {
		return nil, ErrNoLiquidity
	}

	extra.Synced, extra.Idle = 0, nil // the tracker's bookkeeping
	extra.Orders, extra.Flips = withFlips(extra.Orders, extra.Flips), [2][]Order{}

	sim, err := pool.SimFromEntity(p)
	if err != nil {
		return nil, err
	}
	return &PoolSimulator{
		Sim:    sim,
		extra:  extra,
		router: staticExtra.Router,
		feePpm: feePpm(extra.Config),
	}, nil
}

// feePpm is bits 188-207 of the config word.
func feePpm(c *uint256.Int) uint64 {
	var t uint256.Int
	return t.Rsh(c, 188).Uint64() & 0xfffff
}

func (s *PoolSimulator) CalcAmtOut(params pool.CalcAmtOutParams) (*pool.CalcAmtOutResult, error) {
	in, out := s.GetTokenIndex(params.TokenAmountIn.Token), s.GetTokenIndex(params.TokenOut)
	if in < 0 || out < 0 || in == out {
		return nil, ErrInvalidToken
	}
	amount := params.TokenAmountIn.Amount

	orders, buy := s.extra.Orders[in], in == 1
	res, err := take(orders, buy, &amount, s.feePpm)
	if err != nil {
		return nil, err
	}
	// beyond the book the router would take only what fills and leave the rest stranded in the executor
	if res.exhausted && res.in.Lt(&amount) {
		return nil, ErrNoLiquidity
	}

	info := s.swapInfo(orders, buy, res.fills)
	// no underflow check: a sell takes at most amount, and a buy's quote budget keeps in + fee within it.
	amount.Sub(&amount, &res.in)
	return &pool.CalcAmtOutResult{
		TokenAmountOut:         &pool.TokenAmt{Token: s.Info.Tokens[out], Amount: res.out},
		RemainingTokenAmountIn: &pool.TokenAmt{Token: s.Info.Tokens[in], Amount: amount},
		// the fee is in the quote token and already in the amounts
		Gas:      gas(res.fills, info.Flips),
		SwapInfo: info,
	}, nil
}

// CalcAmtIn searches for the least amount in whose CalcAmtOut covers the amount out.
func (s *PoolSimulator) CalcAmtIn(params pool.CalcAmtInParams) (*pool.CalcAmtInResult, error) {
	in, out := s.GetTokenIndex(params.TokenIn), s.GetTokenIndex(params.TokenAmountOut.Token)
	if in < 0 || out < 0 || in == out {
		return nil, ErrInvalidToken
	}
	want := params.TokenAmountOut.Amount
	if want.IsZero() {
		return nil, ErrAmountTooBig
	}

	orders, buy := s.extra.Orders[in], in == 1
	// the input that takes the whole side
	var lo, mid, hi uint256.Int
	hi.SubUint64(mid.Lsh(uint256.NewInt(1), amountBits), 1)
	all, err := take(orders, buy, &hi, s.feePpm)
	if err != nil {
		return nil, err
	}
	hi.Set(&all.in)
	best, err := take(orders, buy, &hi, s.feePpm)
	if err != nil {
		return nil, err
	}

	var remaining uint256.Int
	if best.out.Lt(&want) {
		remaining.Sub(&want, &best.out)
	} else {
		for lo.AddUint64(&lo, 1); lo.Lt(&hi); {
			mid.Rsh(mid.Add(&lo, &hi), 1)
			if res, err := take(orders, buy, &mid, s.feePpm); err == nil && !res.out.Lt(&want) {
				hi.Set(&mid)
				best = res
			} else {
				lo.AddUint64(&mid, 1)
			}
		}
	}

	info := s.swapInfo(orders, buy, best.fills)
	return &pool.CalcAmtInResult{
		TokenAmountIn:           &pool.TokenAmt{Token: params.TokenIn, Amount: hi},
		RemainingTokenAmountOut: &pool.TokenAmt{Token: s.Info.Tokens[out], Amount: remaining},
		Gas:                     gas(best.fills, info.Flips),
		SwapInfo:                info,
	}, nil
}

func (s *PoolSimulator) swapInfo(orders []Order, buy bool, fills []fill) SwapInfo {
	list, flips := takeList(orders, fills)
	return SwapInfo{Router: s.router, Config: s.extra.Config, Buy: buy, List: list, Flips: flips, fills: fills}
}

func gas(fills []fill, flips []FlipStep) int64 {
	total := defaultGas.Base + int64(len(fills))*defaultGas.Level
	if len(flips) > 0 {
		total += flipRouteGas + int64(len(flips))*flipGas
	}
	return total
}

func (s *PoolSimulator) UpdateState(params pool.UpdateStateParams) {
	info, ok := params.SwapInfo.(SwapInfo)
	if !ok {
		return
	}
	orders := s.extra.Orders[lo.Ternary(info.Buy, 1, 0)]
	for _, f := range info.fills {
		orders[f.idx].Units -= f.units
		orders[f.idx].Flip = nil // flipped by this swap
	}
}

func (s *PoolSimulator) CloneState() pool.IPoolSim {
	cloned := *s
	cloned.extra.Orders = [2][]Order{slices.Clone(s.extra.Orders[0]), slices.Clone(s.extra.Orders[1])}
	return &cloned
}

func (s *PoolSimulator) GetMetaInfo(_, _ string) any {
	return pool.MetaInfo{BlockNumber: s.Info.BlockNumber}
}

func (s *PoolSimulator) GetApprovalAddress(_, _ string) string {
	return s.router
}
