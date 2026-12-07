// Package ladder provides a reusable IPoolSimulator base for pool types that
// price swaps against a small set of on-chain-probed (amountIn, amountOut)
// points rather than a closed-form formula (e.g. RFQ-style prop AMMs
// wrapping a private/opaque pricing engine). Embed *ladder.PoolSimulator and
// override GetMetaInfo (and CloneState, to downcast) as needed — see
// pkg/liquidity-source/order-book for the same embed-and-override shape.
package ladder

import (
	"math"
	"math/big"
	"time"

	"github.com/goccy/go-json"
	"github.com/holiman/uint256"
	"github.com/samber/lo"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	bignum "github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/bignumber"
)

// MaxAge is the default staleness bound for embedders without a
// protocol-specific one, mirroring order-book's MaxAge.
const MaxAge = time.Minute

type PoolSimulator struct {
	pool.Pool
	pool.Expiry `msgpack:"-"`

	Extra Extra
	Gas   int64

	Reserve0, Reserve1 *uint256.Int

	// splines are built once from Extra.Ladders (which never changes after
	// construction), so clones can safely share the same *Spline instances.
	splines [2]*Spline

	consumedIn  [2]float64
	consumedOut [2]float64
}

// NewPoolSimulator builds the shared ladder state from an entity.Pool, with
// no staleness enforcement. Embedders call this (or NewPoolSimulatorWith) for
// the common fields, then unmarshal their own StaticExtra and set Gas.
func NewPoolSimulator(ep entity.Pool) (*PoolSimulator, error) {
	return NewPoolSimulatorWith(ep, math.MaxInt64)
}

// NewPoolSimulatorWith is NewPoolSimulator with an explicit staleness bound:
// if the pool's state is older than maxAge, it returns ErrStale rather than
// risking a quote against a curve that's since drifted (these pools price
// against a live, continuously-updating feed -- see the "off by 10bps"
// investigation that motivated this check). Embedders that want this should
// register via pool.RegisterFactory and pass
// lo.Ternary(params.Opts.StaleCheck, MaxAge, math.MaxInt64) as maxAge (their
// own MaxAge, or this package's default), mirroring
// pkg/liquidity-source/order-book.
func NewPoolSimulatorWith(ep entity.Pool, maxAge time.Duration) (*PoolSimulator, error) {
	if time.Since(time.Unix(ep.Timestamp, 0)) > maxAge {
		return nil, ErrStale
	}
	if len(ep.Tokens) != 2 || len(ep.Reserves) != 2 {
		return nil, ErrInvalidToken
	}

	var extra Extra
	if err := json.Unmarshal([]byte(ep.Extra), &extra); err != nil {
		return nil, err
	}
	r0, err := uint256.FromDecimal(ep.Reserves[0])
	if err != nil {
		return nil, err
	}
	r1, err := uint256.FromDecimal(ep.Reserves[1])
	if err != nil {
		return nil, err
	}

	return &PoolSimulator{
		Info: pool.PoolInfo{
			Address:     ep.Address,
			Exchange:    ep.Exchange,
			Type:        ep.Type,
			Tokens:      lo.Map(ep.Tokens, func(t *entity.PoolToken, _ int) string { return t.Address }),
			Reserves:    lo.Map(ep.Reserves, func(s string, _ int) *big.Int { return bignum.NewBig(s) }),
			BlockNumber: ep.BlockNumber,
		},
		Expiry:   pool.NewExpiry(ep.Timestamp, maxAge),
		Extra:    extra,
		Reserve0: r0,
		Reserve1: r1,
		splines:  [2]*Spline{NewSpline(extra.Ladders[0]), NewSpline(extra.Ladders[1])},
	}, nil
}

func (s *PoolSimulator) CalcAmountOut(params pool.CalcAmountOutParams) (*pool.CalcAmountOutResult, error) {
	indexIn, indexOut := s.GetTokenIndex(params.TokenAmountIn.Token), s.GetTokenIndex(params.TokenOut)
	if indexIn < 0 || indexOut < 0 || indexIn == indexOut {
		return nil, ErrInvalidToken
	}

	amountInF, _ := params.TokenAmountIn.Amount.Float64()
	if amountInF <= 0 {
		return nil, ErrZeroAmountIn
	}

	spline, reserveOut := s.splines[0], s.Reserve1
	if indexIn == 1 {
		spline, reserveOut = s.splines[1], s.Reserve0
	}

	totalIn := s.consumedIn[indexIn] + amountInF
	totalOut, err := spline.QuoteAmountOut(totalIn)
	if err != nil {
		return nil, err
	} else if totalOut < s.consumedOut[indexIn] {
		return nil, ErrNoQuote
	}
	amountOutF := totalOut - s.consumedOut[indexIn]
	if amountOutF <= 0 {
		return nil, ErrNoQuote
	}

	amountOutBig, _ := big.NewFloat(amountOutF).Int(nil)
	if amountOutBig.Sign() <= 0 {
		return nil, ErrNoQuote
	} else if reserveOut != nil && amountOutBig.Cmp(reserveOut.ToBig()) > 0 {
		return nil, ErrInsufficientLiquidity
	}

	if limit := params.Limit; limit != nil {
		if amountOutBig.Cmp(limit.GetLimit(params.TokenOut)) > 0 {
			return nil, pool.ErrNotEnoughInventory
		}
	}

	return &pool.CalcAmountOutResult{
		TokenAmountOut: &pool.TokenAmount{Token: params.TokenOut, Amount: amountOutBig},
		Fee:            &pool.TokenAmount{Token: params.TokenAmountIn.Token, Amount: bignum.ZeroBI},
		Gas:            s.Gas,
	}, nil
}

// QuoteAmountIn is the exact-out inverse of CalcAmountOut. It is not named
// CalcAmountIn on purpose: a promoted CalcAmountIn would enable exact-out for
// every embedder, including ones that override CalcAmountOut. Embedders opt in
// by defining CalcAmountIn themselves.
func (s *PoolSimulator) QuoteAmountIn(params pool.CalcAmountInParams) (*pool.CalcAmountInResult, error) {
	amountOut := params.TokenAmountOut.Amount
	indexIn, indexOut := s.GetTokenIndex(params.TokenIn), s.GetTokenIndex(params.TokenAmountOut.Token)
	if indexIn < 0 || indexOut < 0 || indexIn == indexOut {
		return nil, ErrInvalidToken
	} else if amountOut == nil || amountOut.Sign() <= 0 {
		return nil, ErrNoQuote
	}

	spline, reserveOut := s.splines[0], s.Reserve1
	if indexIn == 1 {
		spline, reserveOut = s.splines[1], s.Reserve0
	}
	if reserveOut != nil && reserveOut.CmpBig(amountOut) < 0 {
		return nil, ErrInsufficientLiquidity
	} else if limit := params.Limit; limit != nil && amountOut.Cmp(limit.GetLimit(params.TokenAmountOut.Token)) > 0 {
		return nil, pool.ErrNotEnoughInventory
	}

	// Round the target up so reaching it in float means reaching amountOut in wei.
	amountOutF, acc := amountOut.Float64()
	if acc == big.Below {
		amountOutF = math.Nextafter(amountOutF, math.Inf(1))
	}
	consumedIn, consumedOut := s.consumedIn[indexIn], s.consumedOut[indexIn]
	totalIn, err := spline.QuoteAmountIn(consumedOut + amountOutF)
	if err != nil {
		return nil, err
	}
	amountInF := math.Ceil(totalIn - consumedIn)
	if amountInF <= 0 {
		return nil, ErrNoQuote
	}
	// Float rounding and CalcAmountOut's truncation can leave the forward quote
	// a wei short: nudge amountIn up, bounded, until the forward path reaches it.
	for i, step := 0, max(1, amountInF*1e-15); ; i, step = i+1, step*4 {
		totalOut, err := spline.QuoteAmountOut(consumedIn + amountInF)
		if err != nil {
			return nil, ErrInsufficientLiquidity
		} else if totalOut-consumedOut >= amountOutF {
			break
		} else if i == 8 {
			return nil, ErrNoQuote
		}
		amountInF = math.Ceil(amountInF + step)
	}
	amountIn, _ := big.NewFloat(amountInF).Int(nil)

	return &pool.CalcAmountInResult{
		TokenAmountIn: &pool.TokenAmount{Token: params.TokenIn, Amount: amountIn},
		Fee:           &pool.TokenAmount{Token: params.TokenIn, Amount: bignum.ZeroBI},
		Gas:           s.Gas,
	}, nil
}

func (s *PoolSimulator) UpdateBalance(params pool.UpdateBalanceParams) {
	indexIn := s.GetTokenIndex(params.TokenAmountIn.Token)
	if indexIn < 0 || indexIn > 1 {
		return
	}
	inU, inOverflow := uint256.FromBig(params.TokenAmountIn.Amount)
	outU, outOverflow := uint256.FromBig(params.TokenAmountOut.Amount)
	if inOverflow || outOverflow || inU == nil || outU == nil {
		return
	}

	inF, _ := params.TokenAmountIn.Amount.Float64()
	outF, _ := params.TokenAmountOut.Amount.Float64()
	s.consumedIn[indexIn] += inF
	s.consumedOut[indexIn] += outF

	if indexIn == 0 {
		s.Reserve0 = new(uint256.Int).Add(s.Reserve0, inU)
		s.Reserve1 = new(uint256.Int).Sub(s.Reserve1, outU)
	} else {
		s.Reserve1 = new(uint256.Int).Add(s.Reserve1, inU)
		s.Reserve0 = new(uint256.Int).Sub(s.Reserve0, outU)
	}
	s.Info.Reserves[0] = s.Reserve0.ToBig()
	s.Info.Reserves[1] = s.Reserve1.ToBig()

	if limit := params.SwapLimit; limit != nil {
		_, _, _ = limit.UpdateLimit(
			params.TokenAmountOut.Token,
			params.TokenAmountIn.Token,
			params.TokenAmountOut.Amount,
			params.TokenAmountIn.Amount,
		)
	}
}

func (s *PoolSimulator) CloneState() pool.IPoolSimulator {
	cloned := *s
	cloned.Info.Reserves = []*big.Int{new(big.Int).Set(s.Info.Reserves[0]), new(big.Int).Set(s.Info.Reserves[1])}
	return &cloned
}

func (s *PoolSimulator) GetMetaInfo(_, _ string) any {
	return PoolMeta{BlockNumber: s.Info.BlockNumber}
}

// CalculateLimit reports each token's remaining ladder-side reserve. Callers
// that share inventory across multiple pools (e.g. one vault backing many
// pairs) should also call pool.RegisterUseSwapLimit for their DexType.
func (s *PoolSimulator) CalculateLimit() map[string]*big.Int {
	tokens := s.GetTokens()
	return map[string]*big.Int{
		tokens[0]: s.Reserve0.ToBig(),
		tokens[1]: s.Reserve1.ToBig(),
	}
}
