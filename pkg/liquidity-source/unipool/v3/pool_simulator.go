package unipoolv3

import (
	"errors"
	"fmt"
	"math/big"
	"strings"
	"time"

	"github.com/goccy/go-json"
	"github.com/holiman/uint256"
	"github.com/samber/lo"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	sdk "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/unipool/v3/internal/unipoolv3"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/unipool/v3/internal/unipoolv3/revert"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
)

// nowUnix is the wall clock route finding quotes at: the earliest block.timestamp the swap can execute at. It is a
// package var so tests can pin it to a block's timestamp.
var nowUnix = func() int64 { return time.Now().Unix() }

// PoolSimulator holds a UniPool V3 pair's state: the pair's whole swap-reachable storage, both token balances of the
// pair and the transaction's transient storage, as the tracker read them at one block.
//
// What it does today: it loads that state, clones it (CloneState) and applies the state a swap left (UpdateBalance).
// It does not quote yet: the swap's commit (fees and residual, shares, repeg, anchor walk) is not vendored, so
// CalcAmountOut and CalcAmountIn refuse every swap with ErrSwapNotYetSupported once they have checked their inputs,
// never with an estimated amount. Once it is vendored, a quote is the pair's swapWithHint to the wei (the entry
// accrual and the liquidations due, the whole-input fee, the walls collected from the grid edge, the curve residual
// and the commit) or the pair's own revert, and the state UpdateBalance applies, transient storage included, keeps the
// second swap of a route split over the same pair exact.
type PoolSimulator struct {
	pool.Pool

	state sdk.State

	// routeTime is the block time of the swaps UpdateBalance applied: the next swaps of the route run in the same
	// transaction. 0 until a swap is applied.
	routeTime uint64
	// quoteAt is the snapshot time indexing quotes at (pool.QuoteTime); 0 for route finding, which quotes at the
	// wall clock.
	quoteAt uint64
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
	state, err := extra.State.state()
	if err != nil {
		return nil, err
	}
	if len(entityPool.Tokens) != 2 {
		return nil, ErrInvalidToken
	}
	tokens := lo.Map(entityPool.Tokens, func(t *entity.PoolToken, _ int) string { return strings.ToLower(t.Address) })
	for i := range 2 {
		if addrStr(state.Token[i].TokenAddress) != tokens[i] {
			return nil, fmt.Errorf("%w: token%d is %s, the pool lists %s", ErrInvalidToken, i,
				addrStr(state.Token[i].TokenAddress), tokens[i])
		}
	}
	return &PoolSimulator{
		Pool: pool.Pool{Info: pool.PoolInfo{
			Address:     entityPool.Address,
			Exchange:    entityPool.Exchange,
			Type:        entityPool.Type,
			Tokens:      tokens,
			Reserves:    balances(&state),
			BlockNumber: entityPool.BlockNumber,
		}},
		state: state,
	}, nil
}

// balances are the pair's two token balances: the most a swap can ever deliver of each token.
func balances(st *sdk.State) []*big.Int {
	return []*big.Int{st.Token[0].BalanceOf.ToBig(), st.Token[1].BalanceOf.ToBig()}
}

// now is the block time of the swap: the time the route's swaps run at once UpdateBalance applied one, else the
// snapshot time when indexing or the wall clock when routing, never before the block the state was read at or the
// pair's last update (the chain never runs a block earlier than one it already ran).
func (s *PoolSimulator) now() uint64 {
	if s.routeTime != 0 {
		return s.routeTime
	}
	now := s.quoteAt
	if now == 0 {
		now = uint64(max(nowUnix(), 0))
	}
	return max(now, s.state.ReadAt.Timestamp, s.state.Pair.LastUpdateTimestamp)
}

// request is the swapWithHint call a quote simulates: the unhinted search (the hint moves where the boundary search
// starts, never what the swap books) and no output floor beyond the pair's own nonzero-output check.
func (s *PoolSimulator) request(isToken0Out bool, amountIn *uint256.Int, now uint64) sdk.SwapRequest {
	number := s.state.ReadAt.Number
	if now > s.state.ReadAt.Timestamp {
		number++ // a label only: the pair never reads block.number
	}
	return sdk.SwapRequest{IsToken0Out: isToken0Out, AmountIn: *amountIn, Entry: sdk.EntrySwapWithHint,
		Timestamp: now, BlockNumber: number}
}

// swap runs the vendored simulator and maps what it returns: a pair revert comes back as the pair's own error
// (*revert.Error, comparable by selector with errors.Is), an input SwapParams cannot encode as ErrInvalidAmountIn,
// and the swap path the vendored code does not reach yet as ErrSwapNotYetSupported. A defect of the port is never
// turned into a quote.
func (s *PoolSimulator) swap(req sdk.SwapRequest) (sdk.SwapResult, error) {
	res, err := sdk.SwapExactIn(&s.state, req)
	switch {
	case err == nil:
		return res, nil
	case errors.Is(err, sdk.ErrAmountTooLarge):
		return res, ErrInvalidAmountIn
	case isNotPorted(err):
		return res, ErrSwapNotYetSupported
	}
	var re *revert.Error
	if errors.As(err, &re) {
		return res, re
	}
	return res, err
}

// isNotPorted reports the vendored simulator's answer for a swap path it does not port yet.
func isNotPorted(err error) bool {
	return err != nil && err.Error() == "unipoolv3: swap path not ported yet"
}

// CalcAmountOut quotes the pair's swapWithHint for TokenAmountIn at the block time the swap runs at. Until the swap's
// commit is vendored, it refuses every swap with ErrSwapNotYetSupported once it has checked its inputs.
func (s *PoolSimulator) CalcAmountOut(params pool.CalcAmountOutParams) (*pool.CalcAmountOutResult, error) {
	tokenAmountIn, tokenOut := params.TokenAmountIn, params.TokenOut
	indexIn, indexOut := s.GetTokenIndex(tokenAmountIn.Token), s.GetTokenIndex(tokenOut)
	if indexIn < 0 || indexOut < 0 || indexIn == indexOut {
		return nil, ErrInvalidToken
	}
	var amountIn uint256.Int
	if tokenAmountIn.Amount == nil || tokenAmountIn.Amount.Sign() <= 0 || amountIn.SetFromBig(tokenAmountIn.Amount) {
		return nil, ErrInvalidAmountIn
	}

	now := s.now()
	res, err := s.swap(s.request(indexOut == 0, &amountIn, now))
	if err != nil {
		return nil, err
	}
	if res.AmountOut.IsZero() {
		return nil, ErrZeroAmountOut
	}
	gas, kStar := swapGas(&s.state, &res, indexOut == 0)
	var fee uint256.Int
	fee.Add(&res.Flow.LpFee, &res.Flow.MakerFee)
	fee.Add(&fee, &res.Flow.ProtocolFee)
	return &pool.CalcAmountOutResult{
		TokenAmountOut: &pool.TokenAmount{Token: s.Info.Tokens[indexOut], Amount: res.AmountOut.ToBig()},
		Fee:            &pool.TokenAmount{Token: s.Info.Tokens[indexIn], Amount: fee.ToBig()},
		Gas:            gas,
		SwapInfo:       &SwapInfo{KStar: kStar, post: &res.Post, now: now},
	}, nil
}

// CalcAmountIn returns the smallest input whose exact-in quote delivers at least TokenAmountOut, searched on the
// exact-in simulation itself (the pair has no exact-out swap), so the answer is its inverse by construction: the
// input returned delivers the output (the result is that input's own quote), and one unit less does not. When the
// pair's capacity caps the fill, it returns the largest input the pair accepts and the part of TokenAmountOut it
// leaves unfilled in RemainingTokenAmountOut. Until the swap's commit is vendored every quote is refused, and so it
// returns ErrSwapNotYetSupported once it has checked its inputs.
func (s *PoolSimulator) CalcAmountIn(params pool.CalcAmountInParams) (*pool.CalcAmountInResult, error) {
	tokenAmountOut, tokenIn := params.TokenAmountOut, params.TokenIn
	indexIn, indexOut := s.GetTokenIndex(tokenIn), s.GetTokenIndex(tokenAmountOut.Token)
	if indexIn < 0 || indexOut < 0 || indexIn == indexOut {
		return nil, ErrInvalidToken
	}
	var want uint256.Int
	if tokenAmountOut.Amount == nil || tokenAmountOut.Amount.Sign() <= 0 || want.SetFromBig(tokenAmountOut.Amount) {
		return nil, ErrInvalidAmountOut
	}
	now := s.now()
	isToken0Out := indexOut == 0
	quote := func(in *uint256.Int) (sdk.SwapResult, error) { return s.swap(s.request(isToken0Out, in, now)) }

	in, res, remaining, err := smallestInput(&want, quote)
	if err != nil {
		return nil, err
	}
	gas, kStar := swapGas(&s.state, &res, isToken0Out)
	var fee uint256.Int
	fee.Add(&res.Flow.LpFee, &res.Flow.MakerFee)
	fee.Add(&fee, &res.Flow.ProtocolFee)
	result := &pool.CalcAmountInResult{
		TokenAmountIn: &pool.TokenAmount{Token: s.Info.Tokens[indexIn], Amount: in.ToBig()},
		Fee:           &pool.TokenAmount{Token: s.Info.Tokens[indexIn], Amount: fee.ToBig()},
		Gas:           gas,
		SwapInfo:      &SwapInfo{KStar: kStar, post: &res.Post, now: now},
	}
	if !remaining.IsZero() {
		result.RemainingTokenAmountOut = &pool.TokenAmount{Token: s.Info.Tokens[indexOut], Amount: remaining.ToBig()}
	}
	return result, nil
}

// maxSwapInput is the largest SwapParams.amountIn, a uint128.
var maxSwapInput = new(uint256.Int).Sub(new(uint256.Int).Lsh(uint256.NewInt(1), 128), uint256.NewInt(1))

// probe outcomes of smallestInput.
const (
	short   = iota // the quote delivers less than wanted
	enough         // the quote delivers at least what is wanted
	refused        // the pair refuses the swap
)

// smallestInput finds the smallest input in [1, 2^128-1] whose quote delivers at least want. The pair refuses small
// inputs (a dust leg) and inputs past its capacity, so the search first finds an input the pair accepts (want, then
// halving, then doubling), then brackets: from an input that falls short it doubles until a quote delivers, and a
// refusal above an input that fell short is the capacity, bisected down to a delivering input. It ends bisecting
// between the last input that does not deliver and the first that does. When no input up to the capacity (or up to
// 2^128-1) delivers want, it returns the largest accepted input found below the capacity and the part of want its
// quote leaves unfilled. The result is the quote of the input returned, so the caller never reports a number the
// simulation did not produce. An error that is not a refusal of the pair (the swap path not supported yet, a defect
// of the port) stops the search and is returned as is.
func smallestInput(want *uint256.Int, quote func(*uint256.Int) (sdk.SwapResult, error)) (uint256.Int,
	sdk.SwapResult, uint256.Int, error) {
	probe := func(in *uint256.Int) (sdk.SwapResult, int, error) {
		res, err := quote(in)
		if err != nil {
			var re *revert.Error
			if errors.As(err, &re) {
				return res, refused, nil
			}
			return res, refused, err
		}
		if res.AmountOut.Lt(want) {
			return res, short, nil
		}
		return res, enough, nil
	}
	double := func(x *uint256.Int) {
		if x.BitLen() >= 128 {
			x.Set(maxSwapInput)
		} else {
			x.Lsh(x, 1)
		}
	}
	var one uint256.Int
	one.SetOne()

	// an input the pair accepts
	var x uint256.Int
	x.Set(want)
	if x.Gt(maxSwapInput) {
		x.Set(maxSwapInput)
	}
	res, got, err := probe(&x)
	if err != nil {
		return uint256.Int{}, sdk.SwapResult{}, uint256.Int{}, err
	}
	if got == refused {
		found := false
		start := x
		for y := new(uint256.Int).Rsh(&start, 1); !y.IsZero() && !found; y.Rsh(y, 1) {
			if res, got, err = probe(y); err != nil {
				return uint256.Int{}, sdk.SwapResult{}, uint256.Int{}, err
			}
			if got != refused {
				x.Set(y)
				found = true
			}
		}
		for y := start; !found && !y.Eq(maxSwapInput); {
			double(&y)
			if res, got, err = probe(&y); err != nil {
				return uint256.Int{}, sdk.SwapResult{}, uint256.Int{}, err
			}
			if got != refused {
				x.Set(&y)
				found = true
			}
		}
		if !found {
			return uint256.Int{}, sdk.SwapResult{}, uint256.Int{}, ErrInsufficientLiquidity
		}
	}

	// lo never delivers (0 is not an input), hi delivers; loRes is lo's quote once lo is an accepted input
	var lo, hi, mid uint256.Int
	var loRes sdk.SwapResult
	best := res
	// capped: no input delivers want; lo is the largest accepted input found below the capacity
	capped := func() (uint256.Int, sdk.SwapResult, uint256.Int, error) {
		if loRes.AmountOut.IsZero() {
			return uint256.Int{}, sdk.SwapResult{}, uint256.Int{}, ErrInsufficientLiquidity
		}
		var remaining uint256.Int
		remaining.Sub(want, &loRes.AmountOut)
		return lo, loRes, remaining, nil
	}
	if got == enough {
		hi.Set(&x)
	} else {
		lo.Set(&x)
		loRes = res
	bracket:
		for y := x; ; {
			if y.Eq(maxSwapInput) {
				return capped()
			}
			double(&y)
			r, g, err := probe(&y)
			if err != nil {
				return uint256.Int{}, sdk.SwapResult{}, uint256.Int{}, err
			}
			switch g {
			case enough:
				hi.Set(&y)
				best = r
				break bracket
			case short:
				lo.Set(&y)
				loRes = r
				continue
			}
			// refused above an input that fell short: past the capacity; bisect (lo, y) down to a delivering input,
			// or to the capacity when none delivers
			tooBig := y
			for {
				mid.Sub(&tooBig, &lo)
				if mid.Eq(&one) {
					return capped()
				}
				mid.Rsh(&mid, 1)
				mid.Add(&mid, &lo)
				r, g, err := probe(&mid)
				if err != nil {
					return uint256.Int{}, sdk.SwapResult{}, uint256.Int{}, err
				}
				switch g {
				case enough:
					hi.Set(&mid)
					best = r
					break bracket
				case short:
					lo.Set(&mid)
					loRes = r
				default:
					tooBig.Set(&mid)
				}
			}
		}
	}
	for {
		mid.Sub(&hi, &lo)
		if mid.Eq(&one) {
			return hi, best, uint256.Int{}, nil
		}
		mid.Rsh(&mid, 1)
		mid.Add(&mid, &lo)
		r, g, err := probe(&mid)
		if err != nil {
			return uint256.Int{}, sdk.SwapResult{}, uint256.Int{}, err
		}
		if g == enough {
			hi.Set(&mid)
			best = r
		} else {
			lo.Set(&mid)
		}
	}
}

// CloneState copies the state UpdateBalance replaces: the state's five slices are copied, so no write to the clone
// reaches the original.
func (s *PoolSimulator) CloneState() pool.IPoolSimulator {
	cloned := *s
	cloned.state = s.state.Clone()
	cloned.Info.Reserves = balances(&cloned.state)
	return &cloned
}

// UpdateBalance applies the swap CalcAmountOut simulated: the pair's state becomes the state that swap left, its
// transient storage included, so the route's next swaps on the pair run in the same transaction at the same block
// time. Nothing is recomputed.
func (s *PoolSimulator) UpdateBalance(params pool.UpdateBalanceParams) {
	info, ok := params.SwapInfo.(*SwapInfo)
	if !ok || info == nil || info.post == nil {
		return
	}
	s.state = info.post.Clone()
	s.routeTime = info.now
	s.Info.Reserves = balances(&s.state)
}

func (s *PoolSimulator) GetMetaInfo(_, _ string) any {
	return pool.MetaInfo{BlockNumber: s.Info.BlockNumber}
}
