package unipoolv3

import (
	"cmp"
	"fmt"
	"math/big"
	"time"

	"github.com/goccy/go-json"
	"github.com/holiman/uint256"
	"github.com/samber/lo"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	sdk "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/unipool/v3/internal/unipoolv3"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	u256 "github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/big256"
)

// PoolSimulator quotes a UniPool V3 pair's swapWithHint to the wei: the output, or the pair's own revert, at the block
// time the swap runs at. It holds the pair's whole swap state as the tracker read it.
type PoolSimulator struct {
	pool.Pool

	// state is never written: a swap replaces it.
	state *sdk.State

	// quoteAt is the block time the swaps run at: the pool's snapshot time when indexing, the time of the swaps already
	// applied once a route swapped here. 0 is now.
	quoteAt uint64

	// tx is what the swaps applied by UpdateBalance did in their transaction, for the gas of the next ones.
	tx txSeen

	// gasSkew is the gas skew of the pair's two tokens, nil for none (Config.TokenGasSkew).
	gasSkew *[2][2]int64
}

var _ = pool.RegisterFactory(DexType, func(params pool.FactoryParams) (*PoolSimulator, error) {
	sim, err := NewPoolSimulator(params.EntityPool)
	if err != nil {
		return nil, err
	}
	if t := pool.QuoteTime(params.Opts.StaleCheck, params.EntityPool.Timestamp); !t.IsZero() {
		sim.quoteAt = uint64(t.Unix())
	}
	return sim, nil
})

func NewPoolSimulator(entityPool entity.Pool) (*PoolSimulator, error) {
	var extra Extra
	if err := json.Unmarshal([]byte(entityPool.Extra), &extra); err != nil {
		return nil, err
	}
	if extra.State == nil {
		return nil, ErrStateMissing
	}
	if extra.Codehash != sdk.ImplementationCodehash {
		return nil, fmt.Errorf("%w: code hash %q", ErrUnsupportedImplementation, extra.Codehash)
	}
	if len(entityPool.Tokens) != 2 {
		return nil, ErrInvalidToken
	}
	return &PoolSimulator{
		Pool: pool.Pool{Info: pool.PoolInfo{
			Address:     entityPool.Address,
			Exchange:    entityPool.Exchange,
			Type:        entityPool.Type,
			Tokens:      lo.Map(entityPool.Tokens, func(t *entity.PoolToken, _ int) string { return t.Address }),
			Reserves:    balances(extra.State),
			BlockNumber: entityPool.BlockNumber,
		}},
		state:   extra.State,
		gasSkew: extra.TokenGasSkew,
	}, nil
}

// balances are the pair's two token balances: the most a swap can ever deliver of each token.
func balances(st *sdk.State) []*big.Int {
	return []*big.Int{st.Token[0].BalanceOf.ToBig(), st.Token[1].BalanceOf.ToBig()}
}

// blockTime is the block time of the swap, never before the block the state was read at.
func (s *PoolSimulator) blockTime() uint64 {
	return max(cmp.Or(s.quoteAt, uint64(time.Now().Unix())), s.state.ReadAt.Timestamp)
}

// CalcAmountOut quotes the pair's swap of TokenAmountIn. Every swap the pair reverts is an error, the pair's own
// (*revert.Error).
func (s *PoolSimulator) CalcAmountOut(params pool.CalcAmountOutParams) (*pool.CalcAmountOutResult, error) {
	tokenAmountIn, tokenOut := params.TokenAmountIn, params.TokenOut
	indexIn, indexOut := s.GetTokenIndex(tokenAmountIn.Token), s.GetTokenIndex(tokenOut)
	if indexIn < 0 || indexOut < 0 || indexIn == indexOut {
		return nil, ErrInvalidToken
	}
	if tokenAmountIn.Amount == nil || tokenAmountIn.Amount.Sign() <= 0 || tokenAmountIn.Amount.BitLen() > 128 {
		return nil, ErrInvalidAmountIn
	}
	amountIn := uint256.MustFromBig(tokenAmountIn.Amount)

	now := s.blockTime()
	res, err := sdk.SwapExactInCounted(s.state, indexOut == 0, amountIn, now, minHint)
	if err != nil {
		return nil, err
	}
	gas, kStar := swapGas(s.state, &s.tx, s.gasSkew, uint8(indexOut), res)
	return &pool.CalcAmountOutResult{
		TokenAmountOut: &pool.TokenAmount{Token: s.Info.Tokens[indexOut], Amount: res.AmountOut.ToBig()},
		Fee:            &pool.TokenAmount{Token: tokenAmountIn.Token, Amount: res.Fee.ToBig()},
		Gas:            gas,
		SwapInfo: &SwapInfo{KStar: kStar, IsToken0Out: indexOut == 0, post: &res.Post, now: now, out: uint8(indexOut),
			walls: res.Work.Walls},
	}, nil
}

// CalcAmountIn quotes an input whose swap delivers at least TokenAmountOut, found on the exact-in swap (see exactOut).
// When the pair's liquidity caps the fill, the input is the one that delivers most among those the search tries (see
// mostOut), and the part left unfilled is in RemainingTokenAmountOut. It returns ErrInsufficientLiquidity only when the
// pair refuses every input the search tries first (see accepted). An ask of 2^128 or more is refused: the pair's
// amounts are uint128.
func (s *PoolSimulator) CalcAmountIn(params pool.CalcAmountInParams) (*pool.CalcAmountInResult, error) {
	tokenAmountOut, tokenIn := params.TokenAmountOut, params.TokenIn
	indexIn, indexOut := s.GetTokenIndex(tokenIn), s.GetTokenIndex(tokenAmountOut.Token)
	if indexIn < 0 || indexOut < 0 || indexIn == indexOut {
		return nil, ErrInvalidToken
	}
	if tokenAmountOut.Amount == nil || tokenAmountOut.Amount.Sign() <= 0 || tokenAmountOut.Amount.BitLen() > 128 {
		return nil, ErrInvalidAmountOut
	}
	want := uint256.MustFromBig(tokenAmountOut.Amount)

	now := s.blockTime()
	found := exactOut(want, s.inputAtSpot(indexIn, want), func(in *uint256.Int) *sdk.SwapResult {
		res, err := sdk.SwapExactIn(s.state, indexOut == 0, in, now)
		if err != nil {
			return nil
		}
		return res
	})
	if found.res == nil {
		return nil, ErrInsufficientLiquidity
	}
	// the search runs the plain swap; the input found is run again counting the hinted path's work, for its gas
	if found.res.KStar >= minHint {
		if res, err := sdk.SwapExactInCounted(s.state, indexOut == 0, &found.in, now, minHint); err == nil {
			found.res = res
		}
	}
	gas, kStar := swapGas(s.state, &s.tx, s.gasSkew, uint8(indexOut), found.res)
	result := &pool.CalcAmountInResult{
		TokenAmountIn: &pool.TokenAmount{Token: s.Info.Tokens[indexIn], Amount: found.in.ToBig()},
		Fee:           &pool.TokenAmount{Token: tokenIn, Amount: found.res.Fee.ToBig()},
		Gas:           gas,
		SwapInfo: &SwapInfo{KStar: kStar, IsToken0Out: indexOut == 0, post: &found.res.Post, now: now, out: uint8(indexOut),
			walls: found.res.Work.Walls},
	}
	if found.res.AmountOut.Lt(want) {
		result.RemainingTokenAmountOut = &pool.TokenAmount{Token: s.Info.Tokens[indexOut],
			Amount: want.Sub(want, &found.res.AmountOut).ToBig()}
	}
	return result, nil
}

// inputAtSpot is the input that buys want at the pair's last spot price, within [1, 2^128).
func (s *PoolSimulator) inputAtSpot(indexIn int, want *uint256.Int) *uint256.Int {
	p := &s.state.Pair
	in, precisionIn, precisionOut := new(uint256.Int), uint256.NewInt(p.Precision1), uint256.NewInt(p.Precision0)
	num, den := u256.BONE, &p.LastPrices // token1 in token0, 18 decimals
	if indexIn == 0 {
		precisionIn, precisionOut, num, den = precisionOut, precisionIn, den, num
	}
	in.MulDivOverflow(in.Mul(want, precisionOut), num, den)
	in.Div(in, precisionIn)
	if in.IsZero() {
		return in.SetOne()
	} else if in.BitLen() > 128 {
		return in.Set(u256.UMaxU128)
	}
	return in
}

// CloneState is shallow: UpdateBalance replaces the state, the reserves and the walls the transaction wrote, it never
// writes them in place.
func (s *PoolSimulator) CloneState() pool.IPoolSimulator {
	cloned := *s
	return &cloned
}

// UpdateBalance applies the state the swap left, its transaction's transient storage included, so the route's next
// swaps on the pair are quoted in the same transaction.
func (s *PoolSimulator) UpdateBalance(params pool.UpdateBalanceParams) {
	info, ok := params.SwapInfo.(*SwapInfo)
	if !ok || info == nil || info.post == nil {
		return
	}
	s.state, s.quoteAt = info.post, info.now
	s.Info.Reserves = balances(s.state)
	s.tx.add(info)
}

func (s *PoolSimulator) GetMetaInfo(_, _ string) any {
	return pool.MetaInfo{BlockNumber: s.Info.BlockNumber}
}
