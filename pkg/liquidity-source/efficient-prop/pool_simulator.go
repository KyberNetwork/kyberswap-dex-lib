package efficientprop

import (
	"math/big"
	"strings"
	"time"

	"github.com/goccy/go-json"
	"github.com/holiman/uint256"
	"github.com/samber/lo"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/ladder"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	big256 "github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/big256"
)

// PoolSimulator quotes one listing door from the ladders its tracker sampled at one block (curve).
type PoolSimulator struct {
	pool.Pool

	curves [2]curve
	// custody is the state's reserve of each token: what the listing's pool holds, which pays every listing of that
	// pool, or on a listing with a credit mode what its ladder pays, where that is more.
	custody [2]uint256.Int
	// filled marks a direction that took a fill in this route: it takes no other. The fill moved the side's board by
	// its output, rounded up to a board unit of the output token, which can carry a later fill past a level's end or
	// the side's total where the route's own amounts would not
	filled [2]bool

	staticExtra StaticExtra
	limitKeys   [2]string // of each token, at a swap limit
	tipCapWei   uint64
	// gas is each direction's (0: token0 in, 1: token1 in), as the tracker decided it (Extra.Gas); on a listing with a
	// credit mode, that of the fills its pool's own tokens pay (Credit)
	gas [2]int64
	// credit is whether the listing has a credit mode (Extra.Credit): a fill at or past its ladder's point From is a
	// route through a lender, charged routeGas and paid past the custody, and one in either direction ends both, since it
	// moves the custody and a route the pool's debt, which every later quote of either side reads. Its pool's other
	// listings are out of the route with it: the source takes one swap a route (valueobject.SingleSwapSourceSet)
	credit   bool
	routeGas [2]int64
	// gasLimit is, per direction, the gas limit that every size of the listing carries (SwapInfo)
	gasLimit [2]int64
	// validUntil is the last unix second a fill quoted from the state may land, the end of the sampled window
	// (Extra.ValidUntil); route finding (staleCheck) quotes no fill that lands after it, a fill landing allowance
	// seconds after its quote.
	validUntil uint64
	allowance  uint64
	// validUntilMs and allowanceMs are Extra's ValidUntilMs and AllowanceMs, zero on a front read at the head
	validUntilMs uint64
	allowanceMs  uint64
	staleCheck   bool
	// staleMs is the state's age past staleLeniency as the simulator was built, which cuts every quote; zero without
	// staleCheck and on a front read at the head
	staleMs uint64
	// feeDoor, where set, is the listing's verified PropAMMFeeDoor (lowercase hex); empty routes directly to the front.
	feeDoor string
}

var uStaleCutDiv = uint256.NewInt(staleCutDiv)

var (
	_ = pool.RegisterFactory(DexType, NewPoolSimulator)
	// Listings of one pool pay out of the same custody: share the limit across them, keyed by pool and token.
	_ = pool.RegisterUseSwapLimit(DexType)
)

// SwapInfo is a fill's class when it was quoted, whether it is a size past those that the listing's direct lane or, on a
// side the front routes whole, the pool's own swap pays (Credit.From), and the gas a swap has to be given (GasLimit).
type SwapInfo struct {
	Routed   bool  `json:"routed,omitempty"`
	GasLimit int64 `json:"gasLimit,omitempty"`
}

// GasLimit is the least gas to give one swap of this source, by the SwapInfo its quote carries. A quote's Gas is what
// the swap costs, for comparing routes. A fill has to be given more than it costs: some comes back as a refund, some it
// only holds back, and the front picks how it fills as the fill lands, so a size quoted from the pool's own tokens may
// come to borrow. So this is a floor, for each such swap of a route: under its share of the transaction's gas limit, and
// under what a contract that compares pools on chain gives it. It isn't part of a route's cost. A SwapInfo of this source
// that names no limit gives the largest, and any other value 0: another source's, and the map a SwapInfo is once it went
// through JSON, whose gasLimit field says the same.
func GasLimit(swapInfo any) int64 {
	var limit int64
	switch i := swapInfo.(type) {
	case SwapInfo:
		limit = i.GasLimit
	case *SwapInfo:
		if i != nil {
			limit = i.GasLimit
		}
	default:
		return 0
	}
	if limit <= 0 {
		return gasLimitMax
	}
	return limit
}

func NewPoolSimulator(params pool.FactoryParams) (*PoolSimulator, error) {
	ep := params.EntityPool
	if params.Opts.StaleCheck && time.Since(time.Unix(ep.Timestamp, 0)) > maxAge {
		return nil, ladder.ErrStale
	}
	if len(ep.Tokens) != 2 || len(ep.Reserves) != 2 {
		return nil, ErrInvalidState
	}
	var extra Extra
	if err := json.Unmarshal([]byte(ep.Extra), &extra); err != nil {
		return nil, err
	}
	var staticExtra StaticExtra
	if err := json.Unmarshal([]byte(ep.StaticExtra), &staticExtra); err != nil {
		return nil, err
	}
	// a plain listing's ladder comes with its gas (a credit listing's ladders and theirs are Credit's)
	if g := extra.Gas; g != nil && (g[0] <= 0 || g[1] <= 0) ||
		g == nil && (len(extra.Ladders[0]) > 0 || len(extra.Ladders[1]) > 0) {
		return nil, ErrInvalidState
	}

	ladders := extra.ladders()
	if params.Opts.StaleCheck && (len(ladders[0]) > 0 || len(ladders[1]) > 0) &&
		!extra.validAt(uint64(time.Now().UnixMilli())) {
		return nil, ladder.ErrStale
	}
	// Extra.FeeDoor is the single source of truth for the fee-door route (never fall back to StaticExtra).
	feeDoor := extra.FeeDoor
	if feeDoor != "" && !setAddress(&feeDoor) || extra.LimitOver < 0 {
		return nil, ErrInvalidState
	}

	s := &PoolSimulator{
		Pool: pool.Pool{Info: pool.PoolInfo{
			Address:     ep.Address,
			Exchange:    ep.Exchange,
			Type:        ep.Type,
			Tokens:      lo.Map(ep.Tokens, func(t *entity.PoolToken, _ int) string { return t.Address }),
			Reserves:    make([]*big.Int, 2),
			BlockNumber: ep.BlockNumber,
		}},
		staticExtra:  staticExtra,
		tipCapWei:    extra.TipCapWei,
		validUntil:   extra.ValidUntil,
		allowance:    extra.Allowance,
		validUntilMs: extra.ValidUntilMs,
		allowanceMs:  extra.AllowanceMs,
		staleCheck:   params.Opts.StaleCheck,
		feeDoor:      feeDoor,
		gasLimit:     [2]int64{gasLimitOwn, gasLimitOwn},
	}
	if params.Opts.StaleCheck && extra.ValidUntilMs != 0 {
		age := time.Now().UnixMilli() - int64(extra.ValidUntilMs) - staleLeniency.Milliseconds()
		s.staleMs = uint64(max(age, 0))
		if most := extra.StaleMostMs; most != nil {
			s.staleMs = min(s.staleMs, *most)
		}
	}
	if g := extra.Gas; g != nil {
		s.gas = *g
	}
	var from [2]int
	var stepGas [2][]int64
	var stepGaps [2][]int
	for i := range 2 {
		from[i] = len(ladders[i])
	}
	if c := extra.Credit; c != nil {
		// a listing with a credit mode is quoted with each class at its own figure, its ladders in Credit alone
		if extra.CreditMode == 0 || len(extra.Ladders[0]) > 0 || len(extra.Ladders[1]) > 0 {
			return nil, ErrInvalidState
		}
		for i := range 2 {
			// a side with no route figure holds no routed point
			routes := c.From[i] >= 0 && c.From[i] < len(c.Ladders[i])
			if c.Gas[i][0] <= 0 || c.Gas[i][1] < 0 || c.Gas[i][1] == 0 && routes {
				return nil, ErrInvalidState
			}
		}
		s.credit, from = true, c.From
		s.gas, s.routeGas = [2]int64{c.Gas[0][0], c.Gas[1][0]}, [2]int64{c.Gas[0][1], c.Gas[1][1]}
		if c.StepGas != nil {
			for i := range 2 {
				sg := c.StepGas[i]
				if len(sg) != 0 && len(sg) != len(c.Ladders[i]) {
					return nil, ErrInvalidState
				}
				for _, g := range sg {
					if g <= 0 {
						return nil, ErrInvalidState
					}
					if c.Limit != nil && c.Limit[i] != 0 && c.Limit[i] < g {
						return nil, ErrInvalidState
					}
				}
				stepGas[i] = sg
			}
		}
		if c.StepGaps != nil {
			for i := range 2 {
				for _, k := range c.StepGaps[i] {
					if k <= 0 || k >= len(c.Ladders[i]) {
						return nil, ErrInvalidState
					}
				}
				stepGaps[i] = c.StepGaps[i]
			}
		}
		if c.Limit != nil {
			// a limit covers the gas it is for
			for i := range 2 {
				if c.Limit[i] != 0 && c.Limit[i] < c.Gas[i][1] {
					return nil, ErrInvalidState
				}
			}
		}
		for i := range 2 {
			if s.gasLimit[i] = gasLimitMax; c.Limit != nil && c.Limit[i] != 0 {
				s.gasLimit[i] = c.Limit[i]
			}
		}
	} else if extra.CreditMode != 0 && (len(extra.Ladders[0]) > 0 || len(extra.Ladders[1]) > 0) {
		return nil, ErrInvalidState
	}
	for i := range 2 {
		s.gasLimit[i] += extra.LimitOver
		if feeDoor != "" {
			s.gasLimit[i] += gasLimitFeeDoor
		}
		c, err := newStepCurve(ladders[i], from[i], stepGas[i], stepGaps[i])
		if err != nil {
			return nil, err
		}
		s.curves[i] = c
		if err := s.custody[i].SetFromDecimal(ep.Reserves[i]); err != nil {
			return nil, ErrInvalidState
		}
		s.Info.Reserves[i] = s.custody[i].ToBig()
		s.limitKeys[i] = strings.ToLower(s.staticExtra.Custody) + ":" + s.Info.Tokens[i]
	}
	return s, nil
}

func (s *PoolSimulator) CalcAmtOut(params pool.CalcAmtOutParams) (*pool.CalcAmtOutResult, error) {
	in, err := s.side(params.TokenAmountIn.Token, params.TokenOut)
	if err != nil {
		return nil, err
	}
	if params.TokenAmountIn.Amount.IsZero() {
		return nil, ladder.ErrZeroAmountIn
	}
	f, err := s.fill(in, &params.TokenAmountIn.Amount, s.room(params.Limit, 1-in))
	if err != nil {
		return nil, err
	}
	return &pool.CalcAmtOutResult{
		TokenAmountOut: &pool.TokenAmt{Token: params.TokenOut, Amount: f.out},
		Gas:            f.gas,
		SwapInfo:       SwapInfo{Routed: f.routed, GasLimit: s.gasLimit[in]},
	}, nil
}

// side is the index of tokenIn where the state still quotes swaps of it for tokenOut.
func (s *PoolSimulator) side(tokenIn, tokenOut string) (in int, err error) {
	in = s.GetTokenIndex(tokenIn)
	switch out := s.GetTokenIndex(tokenOut); {
	case in < 0 || out < 0 || in == out:
		return 0, ladder.ErrInvalidToken
	case s.staleCheck && !s.validAtMs(uint64(time.Now().UnixMilli())):
		return 0, ladder.ErrStale
	case s.filled[in]:
		return 0, ErrSecondFill
	}
	return in, nil
}

// swapFill is a swap of in for out as the door pays it now, whether it is a routed one, and its gas.
type swapFill struct {
	in, out uint256.Int
	routed  bool
	gas     int64
}

// room is the most of token out that limit leaves the pool to pay; nil where it names none for the token, as a one-swap
// limiter does until its swap is done.
func (s *PoolSimulator) room(limit pool.SwapLimit, out int) *uint256.Int {
	if limit == nil {
		return nil
	}
	return limit.GetLimit(s.limitKeys[out])
}

// fill is the fill of amount of token in, on a side that is quoted and that no fill of the route has touched.
func (s *PoolSimulator) fill(in int, amount, room *uint256.Int) (f swapFill, err error) {
	c := &s.curves[in]
	if err = c.quote(amount, &f.out); err != nil {
		return swapFill{}, err
	}
	if f.out.IsZero() {
		return swapFill{}, ladder.ErrNoQuote
	}
	// a route pays past the custody (it may borrow the token it pays): its reach is its ladder's, sampled on the
	// custody as the refresh found it, so it is quoted only on a pool no fill of the route has touched
	f.in, f.routed = *amount, c.routes(amount)
	// the pool pays f.out (from custody when !routed, or via its credit route when routed); on a fee-door route the
	// door keeps fee and forwards net
	if !f.routed {
		if f.out.Gt(&s.custody[1-in]) {
			return swapFill{}, ladder.ErrInsufficientLiquidity
		}
		if room != nil && f.out.Gt(room) {
			return swapFill{}, pool.ErrNotEnoughInventory
		}
	}

	// cut after the custody and limit checks: the chain still pays the door's full answer
	if s.staleMs != 0 {
		var cut, age uint256.Int
		f.out.Sub(&f.out, big256.MulDivUp(&cut, &f.out, age.SetUint64(s.staleMs*staleCutNum), uStaleCutDiv))
		if f.out.IsZero() {
			return swapFill{}, ladder.ErrNoQuote
		}
	}

	// On a fee-door route the partner quotes GROSS output (identical to the front route); the router applies its own
	// per-swap extraFeePpm to the gross output and writes word 3 (0-indexed; 4th word, bytes 96..127) of the executor calldata.
	//
	// The front picks the custody or the route when the fill lands: where another fill took the custody first, a size
	// quoted inside it is routed. So each size of the listing carries one limit, and its own gas.
	f.gas = s.gas[in]
	if g, ok := c.gasAt(amount); ok {
		f.gas = g
	} else if f.routed {
		f.gas = s.routeGas[in]
	}
	if s.feeDoor != "" {
		f.gas += gasFeeDoor
	}
	return f, nil
}

func (s *PoolSimulator) UpdateBalance(params pool.UpdateBalanceParams) {
	in, out := s.GetTokenIndex(params.TokenAmountIn.Token), s.GetTokenIndex(params.TokenAmountOut.Token)
	if in < 0 || out < 0 || in == out {
		return
	}
	amountIn, inOverflow := uint256.FromBig(params.TokenAmountIn.Amount)
	amountOut, outOverflow := uint256.FromBig(params.TokenAmountOut.Amount)
	if inOverflow || outOverflow {
		return
	}
	s.filled[in] = true
	if s.credit {
		s.filled[out] = true
	}
	if _, overflow := s.custody[in].AddOverflow(&s.custody[in], amountIn); overflow {
		s.custody[in].SetAllOne()
	}
	if amountOut.Gt(&s.custody[out]) {
		s.custody[out].Clear()
	} else {
		s.custody[out].Sub(&s.custody[out], amountOut)
	}
	s.Info.Reserves = []*big.Int{s.custody[0].ToBig(), s.custody[1].ToBig()}

	if limit := params.SwapLimitBig; limit != nil {
		// the input adds nothing to the pool's room for it: time alone refills an outflow bucket
		_, _, _ = limit.UpdateLimit(s.limitKeys[out], s.limitKeys[in], params.TokenAmountOut.Amount, new(big.Int))
	}
}

// validAtMs reports whether route finding quotes the state at unix millisecond now (Extra.validAt).
func (s *PoolSimulator) validAtMs(now uint64) bool {
	return Extra{ValidUntil: s.validUntil, Allowance: s.allowance, ValidUntilMs: s.validUntilMs,
		AllowanceMs: s.allowanceMs}.validAt(now)
}

// CloneState copies what UpdateBalance writes: the custody and filled arrays are values, and Info.Reserves is replaced
// whole. The curves never change after construction, so clones share them.
func (s *PoolSimulator) CloneState() pool.IPoolSimulator {
	cloned := *s
	cloned.Info.Reserves = []*big.Int{new(big.Int).Set(s.Info.Reserves[0]), new(big.Int).Set(s.Info.Reserves[1])}
	return &cloned
}

// CalculateLimit is, for each token, what the ladder paying it out proves its pool pays at the refresh from its
// custody: its last point's output inside the custody (a credit listing's last custody point), no more than the pool
// holds (none where no ladder pays it). It is keyed by pool and token, so the listings of one pool share it, the larger
// of theirs standing (the default merge): a pool's room for a token (its balance less any fee owed, its outflow
// bucket, its cap) is shared by its listings and may be under its balance, and each ladder's top is under a fill the
// room took at the refresh. A route's reach past the custody is its own listing's (CalcAmountOut).
func (s *PoolSimulator) CalculateLimit() map[string]*big.Int {
	limits := make(map[string]*big.Int, 2)
	for out := range 2 {
		var l uint256.Int
		if c := &s.curves[1-out]; c.from > 0 {
			l.Set(&c.y[c.from-1])
		}
		if l.Gt(&s.custody[out]) {
			l.Set(&s.custody[out])
		}
		limits[s.limitKeys[out]] = l.ToBig()
	}
	return limits
}

// GetMetaInfo names what the executor data is built from and the contract the adapter may approve:
// the fee door when this listing routes through one, else the front. On a door route, word 3 (0-indexed; 4th word, bytes 96..127) of the
// executor data (extraFeePpm) is written by the router's encoder per swap and is never carried here.
func (s *PoolSimulator) GetMetaInfo(_, _ string) any {
	front := strings.ToLower(s.staticExtra.Front)
	approval := front
	if s.feeDoor != "" {
		approval = s.feeDoor
	}
	return PoolMeta{
		BlockNumber:     s.Info.BlockNumber,
		Front:           front,
		Listing:         s.staticExtra.Listing,
		ApprovalAddress: approval,
		TipCapWei:       s.tipCapWei,
		FeeDoor:         s.feeDoor,
	}
}
