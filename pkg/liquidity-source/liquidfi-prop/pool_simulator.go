package liquidfiprop

import (
	"slices"
	"strings"
	"time"

	"github.com/goccy/go-json"
	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/valueobject"
)

// PoolSimulator models one LiquidFi pair. Token 0 is the lower address, as in the pricing module.
// Not modelled: same-block opposing flow, which only tightens the on-chain price (the simulator
// quotes conservatively), and exact-output swaps.
type PoolSimulator struct {
	pool.Sim
	Extra       Extra
	StaticExtra StaticExtra
	StaleCheck  bool
}

var (
	_ = pool.RegisterFactory(DexType, NewPoolSimulator)
	_ = pool.RegisterUseSwapLimit(valueobject.ExchangeLiquidFiProp)
)

func NewPoolSimulator(params pool.FactoryParams) (*PoolSimulator, error) {
	ep := params.EntityPool
	if len(ep.Tokens) != 2 || len(ep.Reserves) != 2 {
		return nil, ErrInvalidState
	}
	s := &PoolSimulator{StaleCheck: params.Opts.StaleCheck}
	if err := json.Unmarshal([]byte(ep.Extra), &s.Extra); err != nil {
		return nil, err
	}
	if err := json.Unmarshal([]byte(ep.StaticExtra), &s.StaticExtra); err != nil {
		return nil, err
	}
	// The pricing module stores capacities and cumulatives as uint128.
	for d := range 2 {
		if s.Extra.MaxInput[d].BitLen() > 128 || s.Extra.Cum[d].BitLen() > 128 {
			return nil, ErrInvalidState
		}
	}
	sim, err := pool.SimFromEntity(ep)
	if err != nil {
		return nil, err
	}
	sim.Info.Address = strings.ToLower(ep.Address)
	s.Sim = sim
	return s, nil
}

func (s *PoolSimulator) CalcAmtOut(params pool.CalcAmtOutParams) (*pool.CalcAmtOutResult, error) {
	in, out := s.GetTokenIndex(params.TokenAmountIn.Token), s.GetTokenIndex(params.TokenOut)
	if in < 0 || out < 0 || in == out {
		return nil, ErrInvalidToken
	}
	amountIn := &params.TokenAmountIn.Amount
	if amountIn.IsZero() {
		return nil, ErrZeroAmount
	}
	q, err := s.quote(in, out, amountIn)
	if err != nil {
		return nil, err
	}
	if params.Limit != nil {
		if limit := params.Limit.GetLimit(s.limitKey(s.Info.Tokens[out])); limit == nil || q.amountOut.Gt(limit) {
			return nil, pool.ErrNotEnoughInventory
		}
	}

	return &pool.CalcAmtOutResult{
		TokenAmountOut: &pool.TokenAmt{Token: s.Info.Tokens[out], Amount: q.amountOut},
		Gas:            defaultGas,
		SwapInfo:       q.swapInfo,
	}, nil
}

type quoteResult struct {
	amountOut uint256.Int
	swapInfo  SwapInfo
}

// quote runs the pricing curve for amountIn without the inventory limit. in and out are token indices.
func (s *PoolSimulator) quote(in, out int, amountIn *uint256.Int) (*quoteResult, error) {
	if s.Extra.Paused {
		return nil, ErrPaused
	}
	if s.StaleCheck && uint64(time.Now().UnixMilli()) > s.Extra.ExpiredAtMs {
		return nil, ErrStalePrice
	}

	amountOut, err := unpackPrice(&s.Extra.Packed).quote(in == 0, &s.Extra.MaxInput[in], &s.Extra.Cum[in], amountIn)
	if err != nil {
		return nil, err
	}
	if amountOut.IsZero() {
		return nil, ErrZeroOutput
	}
	// Output is paid from the vault, so its balance caps the swap.
	if amountOut.Gt(&s.Info.Reserves[out]) {
		return nil, pool.ErrNotEnoughInventory
	}
	return &quoteResult{
		amountOut: amountOut,
		swapInfo:  SwapInfo{IndexIn: in, AmountIn: *amountIn, AmountOut: amountOut},
	}, nil
}

func (s *PoolSimulator) UpdateState(params pool.UpdateStateParams) {
	swap, ok := params.SwapInfo.(SwapInfo)
	if !ok || swap.IndexIn < 0 || swap.IndexIn > 1 {
		return
	}
	in, out := swap.IndexIn, 1-swap.IndexIn
	amountIn, amountOut := swap.AmountIn, swap.AmountOut
	if params.SwapLimit != nil {
		if _, _, err := params.SwapLimit.UpdateLimit(
			s.limitKey(s.Info.Tokens[out]), s.limitKey(s.Info.Tokens[in]), &amountOut, &amountIn); err != nil {
			return
		}
	}
	s.Info.Reserves[in].Add(&s.Info.Reserves[in], &amountIn)
	// A stale SwapInfo may exceed the reserve: floor at 0, which refuses later quotes as a negative reserve did.
	if _, underflow := s.Info.Reserves[out].SubOverflow(&s.Info.Reserves[out], &amountOut); underflow {
		s.Info.Reserves[out].Clear()
	}
	// quote bounded cum + amountIn by the uint128 capacity, so this cannot overflow.
	s.Extra.Cum[in].Add(&s.Extra.Cum[in], &swap.AmountIn)
}

func (s *PoolSimulator) CloneState() pool.IPoolSim {
	cloned := *s
	cloned.Info.Tokens = slices.Clone(s.Info.Tokens)
	cloned.Info.Reserves = slices.Clone(s.Info.Reserves)
	return &cloned
}

// limitKey scopes the inventory to the vault, which backs every pair of the entry.
func (s *PoolSimulator) limitKey(token string) string {
	return s.StaticExtra.Vault + ":" + token
}

func (s *PoolSimulator) CalcLimit() map[string]*uint256.Int {
	return map[string]*uint256.Int{
		s.limitKey(s.Info.Tokens[0]): s.Info.Reserves[0].Clone(),
		s.limitKey(s.Info.Tokens[1]): s.Info.Reserves[1].Clone(),
	}
}

func (s *PoolSimulator) GetMetaInfo(_, _ string) any {
	return PoolMeta{BlockNumber: s.Info.BlockNumber, Entry: s.StaticExtra.Entry}
}
