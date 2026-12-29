package wasabiprop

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
	_ = pool.RegisterUseSwapLimit(valueobject.ExchangeWasabiProp)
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

	// Runtime cumulative cap is sample-based for wasabi (no on-chain MaxIn metadata).
	for dir := range 2 {
		if dir < len(sim.Samples) && len(sim.Samples[dir]) > 0 {
			lastIn := sim.Samples[dir][len(sim.Samples[dir])-1][0]
			if lastIn != nil {
				sim.remainingIn[dir] = lastIn.Clone()
			}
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

// quote returns the amount out for amountIn before any inventory limit. tokenIn and tokenOut are lowercase.
func (s *PoolSimulator) quote(tokenIn, tokenOut string, amountIn *uint256.Int) (*uint256.Int, error) {
	tokenIn = strings.ToLower(tokenIn)
	indexIn, indexOut := s.GetTokenIndex(tokenIn), s.GetTokenIndex(tokenOut)
	if indexIn < 0 || indexOut < 0 || len(s.Info.Tokens) != 2 {
		return nil, ErrInvalidToken
	}

	if len(s.Samples[indexIn]) == 0 {
		return nil, ErrInsufficientLiquidity
	}
	if rem := s.remainingIn[indexIn]; rem != nil {
		if amountIn.Gt(rem) {
			return nil, ErrInsufficientLiquidity
		}
	}

	samples := s.Samples[indexIn]
	idx := sort.Search(len(samples), func(i int) bool {
		return samples[i][0].Gt(amountIn)
	})
	sampleIndex := max(idx-1, 0)

	if samples[sampleIndex][0].IsZero() {
		return nil, ErrInsufficientLiquidity
	}
	amountOut := new(uint256.Int)
	if _, overflow := amountOut.MulDivOverflow(amountIn, samples[sampleIndex][1], samples[sampleIndex][0]); overflow {
		return nil, ErrOverflow
	}
	return amountOut, nil
}

func (s *PoolSimulator) UpdateState(params pool.UpdateStateParams) {
	tokenIn, tokenOut := params.TokenAmountIn.Token, params.TokenAmountOut.Token
	indexIn, indexOut := s.GetTokenIndex(tokenIn), s.GetTokenIndex(tokenOut)
	if indexIn < 0 || indexOut < 0 {
		return
	}
	amountIn, amountOut := &params.TokenAmountIn.Amount, &params.TokenAmountOut.Amount
	s.Info.Reserves[indexIn].Add(&s.Info.Reserves[indexIn], amountIn)
	// A quote without a limit may exceed the reserve: floor at 0, which the old negative reserve also reported.
	rOut := &s.Info.Reserves[indexOut]
	if _, underflow := rOut.SubOverflow(rOut, amountOut); underflow {
		rOut.Clear()
	}
	if rem := s.remainingIn[indexIn]; rem != nil {
		next := new(uint256.Int)
		if rem.Gt(amountIn) {
			next.Sub(rem, amountIn) // no wrap: rem > amountIn
		}
		s.remainingIn[indexIn] = next
	}

	if limit := params.SwapLimit; limit != nil {
		_, _, _ = limit.UpdateLimit(tokenOut, tokenIn, &params.TokenAmountOut.Amount, &params.TokenAmountIn.Amount)
	}
}

func (s *PoolSimulator) CloneState() pool.IPoolSim {
	cloned := *s
	cloned.Info.Reserves = slices.Clone(s.Info.Reserves)
	cloned.Samples = make([][][2]*uint256.Int, len(s.Samples))
	for i, dir := range s.Samples {
		cloned.Samples[i] = make([][2]*uint256.Int, len(dir))
		for j, pair := range dir {
			cloned.Samples[i][j] = [2]*uint256.Int{pair[0].Clone(), pair[1].Clone()}
		}
	}
	return &cloned
}

func (s *PoolSimulator) GetMetaInfo(_, _ string) any {
	return pool.MetaInfo{ApprovalAddress: s.RouterAddress, BlockNumber: s.Info.BlockNumber}
}

func (s *PoolSimulator) CalcLimit() map[string]*uint256.Int {
	tokens, reserves := s.GetTokens(), s.GetReserves()
	inventory := make(map[string]*uint256.Int, len(tokens))
	for i, token := range tokens {
		inventory[token] = reserves[i].Clone()
	}
	return inventory
}
