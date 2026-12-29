package nativeob

import (
	"math"
	"math/big"
	"slices"
	"time"

	"github.com/goccy/go-json"
	"github.com/holiman/uint256"
	"github.com/samber/lo"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/bignumber"
)

type PoolSimulator struct {
	pool.Pool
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

	return &PoolSimulator{
		Info: pool.PoolInfo{
			Address:     p.Address,
			Exchange:    p.Exchange,
			Type:        p.Type,
			Tokens:      lo.Map(p.Tokens, func(t *entity.PoolToken, _ int) string { return t.Address }),
			Reserves:    lo.Map(p.Reserves, func(r string, _ int) *big.Int { return bignumber.NewBig(r) }),
			BlockNumber: p.BlockNumber,
		},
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

func (s *PoolSimulator) CalcAmountOut(params pool.CalcAmountOutParams) (*pool.CalcAmountOutResult, error) {
	in, out := s.GetTokenIndex(params.TokenAmountIn.Token), s.GetTokenIndex(params.TokenOut)
	if in < 0 || out < 0 || in == out {
		return nil, ErrInvalidToken
	}
	var amount uint256.Int
	if params.TokenAmountIn.Amount.Sign() < 0 || amount.SetFromBig(params.TokenAmountIn.Amount) {
		return nil, ErrAmountTooBig
	}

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
	return &pool.CalcAmountOutResult{
		TokenAmountOut:         &pool.TokenAmount{Token: s.Info.Tokens[out], Amount: res.out.ToBig()},
		RemainingTokenAmountIn: &pool.TokenAmount{Token: s.Info.Tokens[in], Amount: amount.Sub(&amount, &res.in).ToBig()},
		// the fee is in the quote token and already in the amounts
		Fee:      &pool.TokenAmount{Token: s.Info.Tokens[1], Amount: bignumber.ZeroBI},
		Gas:      gas(res.fills, info.Flips),
		SwapInfo: info,
	}, nil
}

// CalcAmountIn searches for the least amount in whose CalcAmountOut covers the amount out.
func (s *PoolSimulator) CalcAmountIn(params pool.CalcAmountInParams) (*pool.CalcAmountInResult, error) {
	in, out := s.GetTokenIndex(params.TokenIn), s.GetTokenIndex(params.TokenAmountOut.Token)
	if in < 0 || out < 0 || in == out {
		return nil, ErrInvalidToken
	}
	var want uint256.Int
	if params.TokenAmountOut.Amount.Sign() <= 0 || want.SetFromBig(params.TokenAmountOut.Amount) {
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
	return &pool.CalcAmountInResult{
		TokenAmountIn:           &pool.TokenAmount{Token: params.TokenIn, Amount: hi.ToBig()},
		RemainingTokenAmountOut: &pool.TokenAmount{Token: s.Info.Tokens[out], Amount: remaining.ToBig()},
		Fee:                     &pool.TokenAmount{Token: s.Info.Tokens[1], Amount: bignumber.ZeroBI},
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

func (s *PoolSimulator) UpdateBalance(params pool.UpdateBalanceParams) {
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

func (s *PoolSimulator) CloneState() pool.IPoolSimulator {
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
