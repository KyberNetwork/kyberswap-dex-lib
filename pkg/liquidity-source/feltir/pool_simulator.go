package feltir

import (
	"slices"
	"sort"
	"strings"

	"github.com/goccy/go-json"
	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/valueobject"
)

type PoolSimulator struct {
	pool.Sim
	Extra
	StaticExtra
	remainingIn [2]*uint256.Int
}

var (
	_ = pool.RegisterFactory0(DexType, NewPoolSimulator)
	_ = pool.RegisterUseSwapLimit(valueobject.ExchangeFeltir)
)

func NewPoolSimulator(p entity.Pool) (*PoolSimulator, error) {
	var extra Extra
	if err := json.Unmarshal([]byte(p.Extra), &extra); err != nil {
		return nil, err
	}

	var staticExtra StaticExtra
	if err := json.Unmarshal([]byte(p.StaticExtra), &staticExtra); err != nil {
		return nil, err
	}

	base, err := pool.SimFromEntity(p)
	if err != nil {
		return nil, err
	}

	sim := &PoolSimulator{
		Sim:         base,
		Extra:       extra,
		StaticExtra: staticExtra,
	}

	for dir := range 2 {
		if dir < len(sim.Samples) && len(sim.Samples[dir]) > 0 {
			sim.remainingIn[dir] = sim.Samples[dir][len(sim.Samples[dir])-1][0].Clone()
		}
	}

	return sim, nil
}

func (s *PoolSimulator) CalcAmtOut(params pool.CalcAmtOutParams) (*pool.CalcAmtOutResult, error) {
	tokenOut := strings.ToLower(params.TokenOut)
	amountOut, err := s.quote(params.TokenAmountIn.Token, tokenOut, &params.TokenAmountIn.Amount)
	if err != nil {
		return nil, err
	}

	if limit := params.Limit; limit != nil {
		inventoryLimit := limit.GetLimit(tokenOut)
		if inventoryLimit == nil || amountOut.Gt(inventoryLimit) {
			return nil, pool.ErrNotEnoughInventory
		}
	}

	return &pool.CalcAmtOutResult{
		TokenAmountOut: &pool.TokenAmt{Token: tokenOut, Amount: *amountOut},
		Gas:            defaultGas,
	}, nil
}

// quote returns the amount out for amountIn before any inventory limit. Token addresses are lowercase.
func (s *PoolSimulator) quote(tokenIn, tokenOut string, amountIn *uint256.Int) (*uint256.Int, error) {
	tokenIn = strings.ToLower(tokenIn)
	indexIn := s.GetTokenIndex(tokenIn)
	indexOut := s.GetTokenIndex(tokenOut)
	if indexIn < 0 || indexOut < 0 {
		return nil, ErrInvalidToken
	}

	if len(s.Samples[indexIn]) == 0 {
		return nil, ErrInsufficientLiquidity
	}

	samples := s.Samples[indexIn]

	if rem := s.remainingIn[indexIn]; rem != nil {
		if amountIn.Gt(rem) {
			return nil, ErrInsufficientLiquidity
		}
	}

	idx := sort.Search(len(samples), func(i int) bool {
		return samples[i][0].Gt(amountIn)
	})
	sampleIndex := max(idx-1, 0)

	amountOut := new(uint256.Int)
	_, overflow := amountOut.MulDivOverflow(amountIn, samples[sampleIndex][1], samples[sampleIndex][0])
	if overflow || amountOut.IsZero() {
		return nil, ErrInsufficientLiquidity
	}
	return amountOut, nil
}

func (s *PoolSimulator) UpdateState(params pool.UpdateStateParams) {
	indexIn := s.GetTokenIndex(params.TokenAmountIn.Token)
	indexOut := s.GetTokenIndex(params.TokenAmountOut.Token)
	if indexIn < 0 || indexOut < 0 {
		return
	}
	amtIn, amtOut := params.TokenAmountIn.Amount, params.TokenAmountOut.Amount
	rIn, rOut := &s.Info.Reserves[indexIn], &s.Info.Reserves[indexOut]
	rIn.Add(rIn, &amtIn)
	// A quote without a limit may exceed the reserve: floor at 0, which refuses every later limited quote.
	if _, underflow := rOut.SubOverflow(rOut, &amtOut); underflow {
		rOut.Clear()
	}

	if rem := s.remainingIn[indexIn]; rem != nil {
		next := new(uint256.Int)
		if rem.Gt(&amtIn) {
			next.Sub(rem, &amtIn) // no wrap: rem > amtIn
		}
		s.remainingIn[indexIn] = next
	}

	if limit := params.SwapLimit; limit != nil {
		_, _, _ = limit.UpdateLimit(
			params.TokenAmountOut.Token,
			params.TokenAmountIn.Token,
			&amtOut,
			&amtIn,
		)
	}
}

func (s *PoolSimulator) CalcLimit() map[string]*uint256.Int {
	tokens, reserves := s.GetTokens(), s.GetReserves()
	inventory := make(map[string]*uint256.Int, len(tokens))
	for i, token := range tokens {
		inventory[token] = reserves[i].Clone()
	}
	return inventory
}

func (s *PoolSimulator) CloneState() pool.IPoolSim {
	cloned := *s
	cloned.Info.Reserves = slices.Clone(s.Info.Reserves)
	return &cloned
}

func (s *PoolSimulator) GetMetaInfo(_, _ string) any {
	return pool.MetaInfo{ApprovalAddress: s.FeltirAddress, BlockNumber: s.Info.BlockNumber}
}
