package clearv2

import (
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

// PoolSimulator quotes rebalanceSwap, the permissionless swap that opens when one reserve asset
// is over-weight. Only one direction of a reserve is open at a time. swap() (depeg/baseline
// route, mints IOUs to the trader) is not modelled.
type PoolSimulator struct {
	pool.Pool
	staleCheck bool
	b          *baseReserve // set on a base reserve
	m          *metaReserve // set on a meta reserve, whose bLP is the base reserve `basePool`
	basePool   *PoolSimulator
	basePoolID string
}

var (
	_                         = pool.RegisterFactory(DexType, NewPoolSimulator)
	_ pool.IMetaPoolSimulator = (*PoolSimulator)(nil)
)

func u256s(xs []*uint256.Int, n int) ([]uint256.Int, error) {
	if len(xs) != n {
		return nil, ErrInvalidState
	}
	out := make([]uint256.Int, n)
	for i, x := range xs {
		if x != nil {
			if x.BitLen() > maxBits {
				return nil, ErrInvalidState
			}
			out[i] = *x
		}
	}
	return out, nil
}

func NewPoolSimulator(params pool.FactoryParams) (*PoolSimulator, error) {
	ep := params.EntityPool
	var extra Extra
	var static StaticExtra
	if err := json.Unmarshal([]byte(ep.Extra), &extra); err != nil {
		return nil, err
	} else if err = json.Unmarshal([]byte(ep.StaticExtra), &static); ep.StaticExtra != "" && err != nil {
		return nil, err
	}
	n := len(ep.Tokens)
	p := &PoolSimulator{staleCheck: params.Opts.StaleCheck, basePoolID: static.BasePool}
	p.Info = pool.PoolInfo{
		Address:     ep.Address,
		Exchange:    ep.Exchange,
		Type:        ep.Type,
		Tokens:      lo.Map(ep.Tokens, func(t *entity.PoolToken, _ int) string { return t.Address }),
		Reserves:    lo.Map(ep.Reserves, func(r string, _ int) *big.Int { return bignumber.NewBig(r) }),
		BlockNumber: ep.BlockNumber,
	}
	acc, err := u256s(extra.Accounted, n)
	if err != nil {
		return nil, err
	}
	iou, err := u256s(extra.IOUSupply, n)
	if err != nil {
		return nil, err
	}
	scale, err := u256s(static.Scales, n)
	if err != nil {
		return nil, err
	}
	price, err := u256s(extra.Price, n)
	if err != nil {
		return nil, err
	}
	red, err := u256s(extra.Redemption, n)
	if err != nil {
		return nil, err
	}

	if static.BasePool == "" {
		b := &baseReserve{paused: extra.Paused, exp: extra.Expiry, swapMin: extra.SwapSpreadMinBps,
			trigger: extra.TriggerBps, scale: scale, accounted: acc, iou: iou, price: price, red: red}
		if extra.TotalSupply != nil {
			if extra.TotalSupply.BitLen() > maxBits {
				return nil, ErrInvalidState
			}
			b.supply = *extra.TotalSupply
		}
		p.b = b
		return p, nil
	}
	if n != 2 {
		return nil, ErrInvalidState
	}
	m := &metaReserve{paused: extra.Paused, exp: extra.Expiry, swapMin: extra.SwapSpreadMinBps,
		target: extra.TargetBaseLpBps, dev: extra.DeviationBps,
		scaleN: scale[1], priceN: price[1], redN: red[1]}
	copy(m.accounted[:], acc)
	copy(m.iou[:], iou)
	p.m = m
	base, ok := params.BasePoolMap[static.BasePool].(*PoolSimulator)
	if !ok || base.b == nil {
		return nil, ErrInvalidBase
	}
	p.SetBasePool(base)
	return p, nil
}

func (p *PoolSimulator) GetBasePools() []pool.IPoolSim {
	if p.basePool == nil { // a base reserve
		return nil
	}
	return []pool.IPoolSim{p.basePool}
}

func (p *PoolSimulator) SetBasePool(basePool pool.IPoolSim) {
	if base, ok := basePool.(*PoolSimulator); ok && base.b != nil && p.m != nil {
		p.basePool, p.m.base = base, base.b
	}
}

// calc is the shared exact-in path. It fails wherever rebalanceSwap would revert.
func (p *PoolSimulator) calc(in, out int, amtIn *uint256.Int) (amtOut, maxIn uint256.Int, err error) {
	if amtIn.IsZero() || amtIn.BitLen() > maxBits {
		return amtOut, maxIn, ErrInvalidAmount
	} else if p.staleCheck && time.Now().Unix() > p.engine().expiry() {
		return amtOut, maxIn, ErrStaleOracle
	} else if p.m != nil && p.m.base == nil {
		return amtOut, maxIn, ErrInvalidBase
	} else if !p.engine().open(in, out) {
		return amtOut, maxIn, ErrNotTriggered
	}
	if err = p.engine().quote(in, out, amtIn, &amtOut); err != nil {
		return
	} else if amtOut.IsZero() {
		return amtOut, maxIn, ErrZeroOut
	}
	if over, err := p.engine().overshoots(in, out, amtIn, &amtOut); err != nil {
		return amtOut, maxIn, err
	} else if over {
		return amtOut, maxIn, ErrOvershoot
	}
	if err = p.engine().maxIn(in, out, &maxIn); err != nil {
		return
	} else if amtIn.Gt(&maxIn) {
		return amtOut, maxIn, ErrExceedsMax
	}
	acc, iou := p.engine().held(out)
	if acc.Lt(&amtOut) {
		return amtOut, maxIn, ErrInsufficient
	}
	var left uint256.Int
	if left.Sub(acc, &amtOut); left.Lt(iou) {
		return amtOut, maxIn, ErrIouUndercollat
	}
	return
}

func (p *PoolSimulator) CalcAmtOut(param pool.CalcAmtOutParams) (*pool.CalcAmtOutResult, error) {
	in, out := p.GetTokenIndex(param.TokenAmountIn.Token), p.GetTokenIndex(param.TokenOut)
	if in < 0 || out < 0 || in == out {
		return nil, ErrInvalidToken
	}
	amtOut, _, err := p.calc(in, out, &param.TokenAmountIn.Amount)
	if err != nil {
		return nil, err
	}
	return &pool.CalcAmtOutResult{
		TokenAmountOut: &pool.TokenAmt{Token: param.TokenOut, Amount: amtOut},
		Gas:            p.gas(),
	}, nil
}

// CalcAmountIn finds the smallest amountIn paying the wanted amountOut by bisecting the monotone
// exact-in path. Above maxRebalanceAmountIn it fills up to the cap and reports the rest.
func (p *PoolSimulator) CalcAmtIn(param pool.CalcAmtInParams) (*pool.CalcAmtInResult, error) {
	in, out := p.GetTokenIndex(param.TokenIn), p.GetTokenIndex(param.TokenAmountOut.Token)
	want := &param.TokenAmountOut.Amount
	if in < 0 || out < 0 || in == out {
		return nil, ErrInvalidToken
	} else if want.IsZero() {
		return nil, ErrInvalidAmount
	}
	var hi uint256.Int
	if !p.engine().open(in, out) {
		return nil, ErrNotTriggered
	} else if err := p.engine().maxIn(in, out, &hi); err != nil {
		return nil, err
	} else if hi.IsZero() {
		return nil, ErrExceedsMax
	}
	got, _, err := p.calc(in, out, &hi)
	if err != nil {
		return nil, err
	}
	var remaining *uint256.Int
	if got.Lt(want) {
		remaining = new(uint256.Int).Sub(want, &got)
	} else {
		var l, mid uint256.Int
		l.SetUint64(1)
		for l.Lt(&hi) { // smallest amount with out >= want; errors count as too small
			mid.Add(&l, &hi)
			mid.Rsh(&mid, 1)
			if o, _, err := p.calc(in, out, &mid); err == nil && !o.Lt(want) {
				hi.Set(&mid)
			} else {
				l.AddUint64(&mid, 1)
			}
		}
	}
	res := &pool.CalcAmtInResult{
		TokenAmountIn: &pool.TokenAmt{Token: param.TokenIn, Amount: hi},
		Gas:           p.gas(),
	}
	if remaining != nil {
		res.RemainingTokenAmountOut = &pool.TokenAmt{Token: param.TokenAmountOut.Token, Amount: *remaining}
	}
	return res, nil
}

// CanSwapTo lists the tokens that can currently be sold for `address`: one direction at most per
// reserve, since only an over-weight asset can be bought.
func (p *PoolSimulator) CanSwapTo(address string) []string {
	out := p.GetTokenIndex(address)
	if out < 0 || (p.m != nil && p.m.base == nil) {
		return nil
	}
	return lo.Filter(p.Info.Tokens, func(t string, i int) bool { return i != out && p.engine().open(i, out) })
}

func (p *PoolSimulator) CanSwapFrom(address string) []string {
	in := p.GetTokenIndex(address)
	if in < 0 || (p.m != nil && p.m.base == nil) {
		return nil
	}
	return lo.Filter(p.Info.Tokens, func(t string, i int) bool { return i != in && p.engine().open(in, i) })
}

func (p *PoolSimulator) CloneState() pool.IPoolSim {
	c := *p
	if p.b != nil {
		b := *p.b
		b.accounted = slices.Clone(b.accounted)
		c.b = &b
		return &c
	}
	m := *p.m
	if p.basePool != nil {
		c.basePool = p.basePool.CloneState().(*PoolSimulator)
		m.base = c.basePool.b
	}
	c.m = &m
	return &c
}

func (p *PoolSimulator) UpdateState(params pool.UpdateStateParams) {
	in, out := p.GetTokenIndex(params.TokenAmountIn.Token), p.GetTokenIndex(params.TokenAmountOut.Token)
	amtIn, amtOut := &params.TokenAmountIn.Amount, &params.TokenAmountOut.Amount
	accIn, _ := p.engine().held(in)
	accOut, _ := p.engine().held(out)
	accIn.Add(accIn, amtIn)
	accOut.Sub(accOut, amtOut)
	p.Info.Reserves = slices.Clone(p.Info.Reserves)
	p.Info.Reserves[in] = new(big.Int).Add(p.Info.Reserves[in], amtIn.ToBig())
	p.Info.Reserves[out] = new(big.Int).Sub(p.Info.Reserves[out], amtOut.ToBig())
}

// GetReserves returns the reserves as uint256, in token order. A negative or oversized reserve is zero.
func (p *PoolSimulator) GetReserves() []uint256.Int {
	out := make([]uint256.Int, len(p.Info.Reserves))
	for i, r := range p.Info.Reserves {
		if r != nil && r.Sign() >= 0 {
			out[i].SetFromBig(r)
		}
	}
	return out
}

// CalcLimit returns nil: the pool has no shared inventory limit.
func (p *PoolSimulator) CalcLimit() map[string]*uint256.Int { return nil }

func (p *PoolSimulator) GetMetaInfo(_, _ string) any {
	return PoolMeta{BlockNumber: p.Info.BlockNumber}
}

func (p *PoolSimulator) engine() engine {
	if p.b != nil {
		return p.b
	}
	return p.m
}

func (p *PoolSimulator) gas() int64 {
	if p.m != nil {
		return metaGas
	}
	return baseGas
}
