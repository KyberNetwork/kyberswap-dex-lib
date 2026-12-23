package firstintentprop

import (
	"time"

	"github.com/goccy/go-json"
	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/big256"
)

// PoolSimulator reproduces a pair's getAmountOut on the tracked state, to the wei.
type PoolSimulator struct {
	pool.Pool
	Extra
	Vault string
	// QuoteTime is the time to price at, unix seconds; 0 is the time of the call.
	QuoteTime int64
}

var (
	_ = pool.RegisterFactory(DexType, NewPoolSimulator)
	// One vault pays for every pair.
	_ = pool.RegisterUseSwapLimit(DexType)

	_ pool.IPoolSim              = (*PoolSimulator)(nil)
	_ pool.ICalcAmtIn            = (*PoolSimulator)(nil)
	_ pool.ISwapLimitMergePolicy = (*PoolSimulator)(nil)
)

func NewPoolSimulator(params pool.FactoryParams) (*PoolSimulator, error) {
	p := params.EntityPool
	if len(p.Tokens) != 2 || p.Tokens[0] == nil || p.Tokens[1] == nil {
		return nil, ErrInvalidPool
	}
	var staticExtra StaticExtra
	if err := json.Unmarshal([]byte(p.StaticExtra), &staticExtra); err != nil {
		return nil, err
	}
	s := &PoolSimulator{Pool: pool.FromEntity(p), Vault: staticExtra.Vault}
	if err := json.Unmarshal([]byte(p.Extra), &s.Extra); err != nil {
		return nil, err
	}
	if !params.Opts.StaleCheck {
		s.QuoteTime = p.Timestamp
	}
	return s, nil
}

// age is the price's age, in seconds, to quote at: that at which a swap sent now would land. An
// indexed snapshot is quoted as of its own block and never refused for its age.
func (s *PoolSimulator) age() (int64, error) {
	if s.QuoteTime != 0 {
		return min(max(s.QuoteTime-s.WrittenAt, 0), s.TTL), nil
	}
	age := max(time.Now().Add(landingDelay).Unix()-s.WrittenAt, 0)
	if age > s.TTL {
		return 0, ErrPriceExpired
	}
	return age, nil
}

// prepare is the direction and the age to quote at, or why the pair would revert.
func (s *PoolSimulator) prepare(tokenIn, tokenOut string) (in int, age int64, err error) {
	in = s.GetTokenIndex(tokenIn)
	if in < 0 || s.GetTokenIndex(tokenOut) != 1-in {
		return 0, 0, ErrInvalidToken
	}
	if !s.Callable {
		return 0, 0, ErrCallerNotAllowed
	}
	if !s.Live {
		return 0, 0, ErrPairNotLive
	}
	age, err = s.age()
	return in, age, err
}

// room is the most the pair can pay of token out: what it may pay now, within what a route has left
// of the vault.
func (s *PoolSimulator) room(out int, limit pool.SwapLimit) (uint256.Int, error) {
	if limit == nil {
		return s.Room[out], nil
	}
	left := limit.GetLimit(s.limitKey(out))
	if left == nil {
		return uint256.Int{}, pool.ErrTokenNotAvailable
	}
	return *big256.Min(&s.Room[out], left), nil
}

func (s *PoolSimulator) CalcAmtOut(params pool.CalcAmtOutParams) (*pool.CalcAmtOutResult, error) {
	in, age, err := s.prepare(params.TokenAmountIn.Token, params.TokenOut)
	if err != nil {
		return nil, err
	}
	if params.TokenAmountIn.Amount.IsZero() {
		return nil, ErrZeroAmount
	}
	amountOut, err := s.quote(in, &params.TokenAmountIn.Amount, age)
	if err != nil {
		return nil, err
	}
	if amountOut.IsZero() {
		return nil, ErrZeroAmountOut
	}
	room, err := s.room(1-in, params.Limit)
	if err != nil {
		return nil, err
	}
	if amountOut.Gt(&room) {
		return nil, ErrAbovePayoutRoom
	}
	return &pool.CalcAmtOutResult{
		TokenAmountOut: &pool.TokenAmt{Token: s.Info.Tokens[1-in], Amount: amountOut},
		Gas:            defaultGas,
		SwapInfo:       SwapInfo{In: in},
	}, nil
}

// CalcAmtIn returns the smallest input whose quote covers the amount out. When the levels or the
// room give less, it returns the input for the most they give, and the rest as remaining.
func (s *PoolSimulator) CalcAmtIn(params pool.CalcAmtInParams) (*pool.CalcAmtInResult, error) {
	in, age, err := s.prepare(params.TokenIn, params.TokenAmountOut.Token)
	if err != nil {
		return nil, err
	}
	want := &params.TokenAmountOut.Amount
	if want.IsZero() {
		return nil, ErrZeroAmount
	}
	room, err := s.room(1-in, params.Limit)
	if err != nil {
		return nil, err
	}
	amountIn := s.quoteIn(in, big256.Min(want, &room), age)
	amountOut, err := s.quote(in, &amountIn, age)
	if err != nil {
		return nil, err
	}
	if amountOut.Gt(&room) {
		// One unit in can be worth many out, so the smallest input that covers the room may pass it.
		amountIn.SubUint64(&amountIn, 1)
		if amountOut, err = s.quote(in, &amountIn, age); err != nil {
			return nil, err
		}
	}
	if amountOut.IsZero() {
		return nil, ErrAboveTakeable
	}
	var remaining *pool.TokenAmt
	if want.Gt(&amountOut) {
		remaining = &pool.TokenAmt{Token: s.Info.Tokens[1-in]}
		remaining.Amount.Sub(want, &amountOut)
	}
	return &pool.CalcAmtInResult{
		TokenAmountIn:           &pool.TokenAmt{Token: s.Info.Tokens[in], Amount: amountIn},
		RemainingTokenAmountOut: remaining,
		Gas:                     defaultGas,
		SwapInfo:                SwapInfo{In: in},
	}, nil
}

// UpdateState takes a swap out of the side it filled. The room left is a lower bound: a limit on one
// swap alone does not fall with it.
func (s *PoolSimulator) UpdateState(params pool.UpdateStateParams) {
	info, ok := params.SwapInfo.(SwapInfo)
	if !ok {
		return
	}
	in, out := info.In, 1-info.In
	amountIn, amountOut := &params.TokenAmountIn.Amount, &params.TokenAmountOut.Amount
	if in == 0 {
		s.take(in, amountIn)
	} else {
		s.take(in, amountOut)
	}
	subFloor(&s.Room[out], amountOut)
	subFloor(&s.Inventory[out], amountOut)
	s.Inventory[in].Add(&s.Inventory[in], amountIn)
	if params.SwapLimit != nil {
		_, _, _ = params.SwapLimit.UpdateLimit(s.limitKey(out), s.limitKey(in), amountOut, amountIn)
	}
}

// CloneState copies the struct: everything UpdateState writes is held by value.
func (s *PoolSimulator) CloneState() pool.IPoolSim {
	cloned := *s
	return &cloned
}

func (s *PoolSimulator) GetReserves() []uint256.Int {
	reserves := s.reserves()
	return reserves[:]
}

func (s *PoolSimulator) limitKey(token int) string {
	return s.Vault + ":" + s.Info.Tokens[token]
}

func (s *PoolSimulator) CalcLimit() map[string]*uint256.Int {
	return map[string]*uint256.Int{
		s.limitKey(0): s.Inventory[0].Clone(),
		s.limitKey(1): s.Inventory[1].Clone(),
	}
}

// GetLimitMergePolicy takes the smaller snapshot: the pairs of a vault are tracked at different
// blocks, and the larger value could overspend it.
func (s *PoolSimulator) GetLimitMergePolicy(string) pool.SwapLimitMergePolicy {
	return pool.SwapLimitMergeMin
}

// GetApprovalAddress is the pair, which pulls the input from its caller.
func (s *PoolSimulator) GetApprovalAddress(_, _ string) string { return s.Info.Address }

func (s *PoolSimulator) GetMetaInfo(tokenIn, _ string) any {
	return PoolMeta{
		BlockNumber:     s.Info.BlockNumber,
		ApprovalAddress: s.Info.Address,
		ZeroForOne:      s.GetTokenIndex(tokenIn) == 0,
	}
}

func subFloor(x, y *uint256.Int) {
	if _, underflow := x.SubOverflow(x, y); underflow {
		x.Clear()
	}
}
