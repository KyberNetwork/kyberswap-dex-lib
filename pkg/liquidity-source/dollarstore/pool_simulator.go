package dollarstore

import (
	"math/big"
	"slices"
	"strings"

	"github.com/goccy/go-json"
	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	big256 "github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/big256"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/bignumber"
)

// PoolSimulator swaps 1:1 by value, without a fee, up to what the contract can fill.
type PoolSimulator struct {
	pool.Pool
	Extra
}

var (
	_ pool.IPoolExactOutSimulator = (*PoolSimulator)(nil)
	_                             = pool.RegisterFactory0(DexType, NewPoolSimulator)
)

func NewPoolSimulator(p entity.Pool) (*PoolSimulator, error) {
	var extra Extra
	if err := json.Unmarshal([]byte(p.Extra), &extra); err != nil {
		return nil, err
	}
	n := len(p.Tokens)
	if len(p.Reserves) != n || len(extra.Scales) != n || len(extra.Spokes) != n || len(extra.Limits) != n ||
		slices.Contains(extra.Scales, 0) || !isSquare(extra.Limits, n) || !isSquare(extra.Queues, n) {
		return nil, ErrInvalidState
	}

	tokens := make([]string, n)
	reserves := make([]*big.Int, n)
	for i, t := range p.Tokens {
		tokens[i] = t.Address
		reserves[i] = bignumber.NewBig10(p.Reserves[i])
	}
	return &PoolSimulator{
		Pool: pool.Pool{Info: pool.PoolInfo{
			Address:     strings.ToLower(p.Address),
			Exchange:    p.Exchange,
			Type:        p.Type,
			Tokens:      tokens,
			Reserves:    reserves,
			BlockNumber: p.BlockNumber,
		}},
		Extra: extra,
	}, nil
}

func isSquare(m [][]uint256.Int, n int) bool {
	return len(m) == n && !slices.ContainsFunc(m, func(row []uint256.Int) bool { return len(row) != n })
}

// queuePositions bounds the orders that fill units out of a queue: all but one hold minOrder or more.
func queuePositions(depth, units *uint256.Int) int64 {
	if depth.IsZero() {
		return 0
	}
	filled := depth
	if units.Lt(depth) {
		filled = units
	}
	var n uint256.Int
	return int64(min(n.Div(filled, uMinOrder).Uint64()+1, maxQueuePositions))
}

// gas of a swap of units from i to j: the opposite queue is matched first, then earlier orders in the
// swap's own line settle from reserves.
func (s *PoolSimulator) gas(i, j int, units *uint256.Int) int64 {
	opposite, own := &s.Queues[j][i], &s.Queues[i][j]
	n := queuePositions(opposite, units)
	if units.Gt(opposite) {
		n += min(queuePositions(own, own), maxInlineSettle)
	}
	if s.Spokes[i] != 0 || s.Spokes[j] != 0 {
		return gasSpokeSwap + n*queuePositionGas
	}
	return gasHubSwap + n*queuePositionGas
}

func (s *PoolSimulator) indexes(tokenIn, tokenOut string) (int, int, error) {
	i, j := s.GetTokenIndex(tokenIn), s.GetTokenIndex(tokenOut)
	if i < 0 || j < 0 || i == j {
		return 0, 0, ErrInvalidToken
	}
	return i, j, nil
}

func (s *PoolSimulator) CalcAmountOut(params pool.CalcAmountOutParams) (*pool.CalcAmountOutResult, error) {
	i, j, err := s.indexes(params.TokenAmountIn.Token, params.TokenOut)
	if err != nil {
		return nil, err
	}
	var amountIn, units, scale, x uint256.Int
	if amountIn.SetFromBig(params.TokenAmountIn.Amount) {
		return nil, ErrInsufficientLiquidity
	}
	units.Div(&amountIn, scale.SetUint64(s.Scales[i]))
	if units.IsZero() {
		return nil, ErrZeroAmount
	}
	// swapExactInput is all or nothing
	if units.Gt(&s.Limits[i][j]) {
		return nil, ErrInsufficientLiquidity
	}
	// only whole units are pulled
	dust := amountIn.Sub(&amountIn, x.Mul(&units, &scale))

	return &pool.CalcAmountOutResult{
		TokenAmountOut: &pool.TokenAmount{
			Token:  params.TokenOut,
			Amount: x.Mul(&units, scale.SetUint64(s.Scales[j])).ToBig(),
		},
		RemainingTokenAmountIn: &pool.TokenAmount{Token: params.TokenAmountIn.Token, Amount: dust.ToBig()},
		Fee:                    &pool.TokenAmount{Token: params.TokenAmountIn.Token, Amount: bignumber.ZeroBI},
		Gas:                    s.gas(i, j, &units),
	}, nil
}

func (s *PoolSimulator) CalcAmountIn(params pool.CalcAmountInParams) (*pool.CalcAmountInResult, error) {
	i, j, err := s.indexes(params.TokenIn, params.TokenAmountOut.Token)
	if err != nil {
		return nil, err
	}
	var amountOut, units, scale, x uint256.Int
	if amountOut.SetFromBig(params.TokenAmountOut.Amount) || amountOut.IsZero() {
		return nil, ErrZeroAmount
	}
	big256.MulDivUp(&units, &amountOut, big256.U1, scale.SetUint64(s.Scales[j]))
	remaining := new(uint256.Int)
	if limit := &s.Limits[i][j]; units.Gt(limit) {
		if limit.IsZero() {
			return nil, ErrInsufficientLiquidity
		}
		units.Set(limit)
		remaining.Sub(&amountOut, x.Mul(&units, &scale))
	}

	return &pool.CalcAmountInResult{
		TokenAmountIn: &pool.TokenAmount{
			Token:  params.TokenIn,
			Amount: x.Mul(&units, scale.SetUint64(s.Scales[i])).ToBig(),
		},
		RemainingTokenAmountOut: &pool.TokenAmount{Token: params.TokenAmountOut.Token, Amount: remaining.ToBig()},
		Fee:                     &pool.TokenAmount{Token: params.TokenIn, Amount: bignumber.ZeroBI},
		Gas:                     s.gas(i, j, &units),
	}, nil
}

func (s *PoolSimulator) CloneState() pool.IPoolSimulator {
	cloned := *s
	cloned.Limits, cloned.Queues = make([][]uint256.Int, len(s.Limits)), make([][]uint256.Int, len(s.Queues))
	for i := range s.Limits {
		cloned.Limits[i], cloned.Queues[i] = slices.Clone(s.Limits[i]), slices.Clone(s.Queues[i])
	}
	return &cloned
}

// UpdateBalance takes the fill off every direction that shares its liquidity: the same output
// reserve, or the same spoke's DLRS side. Liquidity a swap adds is left for the next refresh.
func (s *PoolSimulator) UpdateBalance(params pool.UpdateBalanceParams) {
	i, j, err := s.indexes(params.TokenAmountIn.Token, params.TokenAmountOut.Token)
	if err != nil {
		return
	}
	var units, scale uint256.Int
	units.SetFromBig(params.TokenAmountOut.Amount)
	units.Div(&units, scale.SetUint64(s.Scales[j]))
	if queue := &s.Queues[j][i]; queue.Gt(&units) {
		queue.Sub(queue, &units)
	} else {
		queue.Clear()
	}
	for a := range s.Limits {
		for b := range s.Limits[a] {
			if b == j || (a == i && s.Spokes[i] != 0) {
				if limit := &s.Limits[a][b]; limit.Gt(&units) {
					limit.Sub(limit, &units)
				} else {
					limit.Clear()
				}
			}
		}
	}
}

// CanSwapTo lists the tokens with a single-leg route to token: any pair but spoke to spoke.
func (s *PoolSimulator) CanSwapTo(token string) []string {
	i := s.GetTokenIndex(token)
	if i < 0 {
		return nil
	}
	tokens := make([]string, 0, len(s.Info.Tokens)-1)
	for j, t := range s.Info.Tokens {
		if j != i && (s.Spokes[i] == 0 || s.Spokes[j] == 0) {
			tokens = append(tokens, t)
		}
	}
	return tokens
}

func (s *PoolSimulator) CanSwapFrom(token string) []string {
	return s.CanSwapTo(token)
}

func (s *PoolSimulator) GetMetaInfo(_, _ string) any {
	return pool.MetaInfo{ApprovalAddress: s.Info.Address, BlockNumber: s.Info.BlockNumber}
}
