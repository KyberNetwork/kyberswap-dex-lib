package spirehypercoreprop

import (
	"math"
	"math/big"
	"time"

	"github.com/goccy/go-json"
	"github.com/samber/lo"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	bignum "github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/bignumber"
)

var (
	pipsBI      = big.NewInt(pips)
	maxAmountBI = new(big.Int).Lsh(big.NewInt(1), 120)
)

type PoolSimulator struct {
	pool.Pool
	pxDen          *big.Int
	bid            *big.Int
	ask            *big.Int
	baseHalfSpread int64
	skewMax        int64
	impactSlope    int64
	paused         bool
}

var _ = pool.RegisterFactory(DexType, NewPoolSimulator)

func NewPoolSimulator(params pool.FactoryParams) (*PoolSimulator, error) {
	return NewPoolSimulatorWith(params.EntityPool, lo.Ternary(params.Opts.StaleCheck, MaxAge, math.MaxInt64))
}

func NewPoolSimulatorWith(ep entity.Pool, maxAge time.Duration) (*PoolSimulator, error) {
	if time.Since(time.Unix(ep.Timestamp, 0)) > maxAge {
		return nil, ErrStale
	}
	if len(ep.Tokens) != 2 || len(ep.Reserves) != 2 {
		return nil, ErrInvalidState
	}

	var staticExtra StaticExtra
	if err := json.Unmarshal([]byte(ep.StaticExtra), &staticExtra); err != nil {
		return nil, err
	}
	pxDen, ok := new(big.Int).SetString(staticExtra.PxDen, 10)
	if !ok || pxDen.Sign() <= 0 {
		return nil, ErrInvalidState
	}

	var extra Extra
	if err := json.Unmarshal([]byte(ep.Extra), &extra); err != nil {
		return nil, err
	}
	if extra.Bid == 0 || extra.Bid >= extra.Ask {
		return nil, ErrInvalidState
	}

	reserves := make([]*big.Int, 2)
	for i, r := range ep.Reserves {
		v, ok := new(big.Int).SetString(r, 10)
		if !ok || v.Sign() < 0 {
			return nil, ErrInvalidState
		}
		reserves[i] = v
	}

	return &PoolSimulator{
		Pool: pool.Pool{Info: pool.PoolInfo{
			Address:     ep.Address,
			Exchange:    ep.Exchange,
			Type:        ep.Type,
			Tokens:      lo.Map(ep.Tokens, func(t *entity.PoolToken, _ int) string { return t.Address }),
			Reserves:    reserves,
			BlockNumber: ep.BlockNumber,
		}},
		pxDen:          pxDen,
		bid:            new(big.Int).SetUint64(extra.Bid),
		ask:            new(big.Int).SetUint64(extra.Ask),
		baseHalfSpread: int64(extra.BaseHalfSpread),
		skewMax:        int64(extra.SkewMax),
		impactSlope:    int64(extra.ImpactSlope),
		paused:         extra.Paused,
	}, nil
}

func (s *PoolSimulator) CloneState() pool.IPoolSimulator {
	cloned := *s
	cloned.Info.Reserves = []*big.Int{
		new(big.Int).Set(s.Info.Reserves[0]),
		new(big.Int).Set(s.Info.Reserves[1]),
	}
	return &cloned
}

// skew mirrors HyperCorePropPool._skew exactly (integer division truncated toward zero).
func (s *PoolSimulator) skew(r0, r1 *big.Int) (int64, error) {
	mid2 := new(big.Int).Add(s.bid, s.ask)
	den2 := new(big.Int).Lsh(s.pxDen, 1)
	v0 := new(big.Int).Mul(r0, mid2)
	v0.Quo(v0, den2)

	tot := new(big.Int).Add(v0, r1)
	if tot.Sign() <= 0 {
		return 0, ErrInsufficientLiquidity
	}
	diff := new(big.Int).Sub(v0, r1)
	num := new(big.Int).Mul(big.NewInt(s.skewMax), diff)
	return new(big.Int).Quo(num, tot).Int64(), nil
}

func (s *PoolSimulator) CalcAmountOut(params pool.CalcAmountOutParams) (*pool.CalcAmountOutResult, error) {
	if s.paused {
		return nil, ErrPaused
	}
	inIdx := s.GetTokenIndex(params.TokenAmountIn.Token)
	outIdx := s.GetTokenIndex(params.TokenOut)
	if inIdx < 0 || outIdx < 0 || inIdx == outIdx {
		return nil, ErrInvalidToken
	}
	amtIn := params.TokenAmountIn.Amount
	if amtIn == nil || amtIn.Sign() <= 0 {
		return nil, ErrZeroAmountIn
	}
	if amtIn.Cmp(maxAmountBI) >= 0 {
		return nil, ErrAmountInTooLarge
	}

	r0, r1 := s.Info.Reserves[0], s.Info.Reserves[1]
	skew, err := s.skew(r0, r1)
	if err != nil {
		return nil, err
	}

	var amtOut *big.Int
	if inIdx == 0 {
		// zeroForOne: pool buys token0 at bid * (1 - h)
		hs := s.baseHalfSpread + skew
		var h int64
		if hs > 0 {
			h = hs
		}
		gross := new(big.Int).Mul(amtIn, s.bid)
		gross.Quo(gross, s.pxDen)
		if gross.Cmp(r1) >= 0 {
			return nil, ErrInsufficientLiquidity
		}
		imp := new(big.Int).Mul(big.NewInt(s.impactSlope), gross)
		imp.Quo(imp, r1)
		h += imp.Int64()
		if h >= pips {
			return nil, ErrNoQuote
		}
		// amtOut = amtIn * bid * (PIPS - h) / (pxDen * PIPS)
		num := new(big.Int).Mul(amtIn, s.bid)
		num.Mul(num, big.NewInt(pips-h))
		den := new(big.Int).Mul(s.pxDen, pipsBI)
		amtOut = num.Quo(num, den)
	} else {
		// oneForZero: pool sells token0 at ask * (1 + h)
		hs := s.baseHalfSpread - skew
		var h int64
		if hs > 0 {
			h = hs
		}
		gross := new(big.Int).Mul(amtIn, s.pxDen)
		gross.Quo(gross, s.ask)
		if gross.Cmp(r0) >= 0 {
			return nil, ErrInsufficientLiquidity
		}
		imp := new(big.Int).Mul(big.NewInt(s.impactSlope), gross)
		imp.Quo(imp, r0)
		h += imp.Int64()
		// amtOut = amtIn * pxDen * PIPS / (ask * (PIPS + h))
		num := new(big.Int).Mul(amtIn, s.pxDen)
		num.Mul(num, pipsBI)
		den := new(big.Int).Mul(s.ask, big.NewInt(pips+h))
		amtOut = num.Quo(num, den)
	}

	if amtOut.Sign() <= 0 {
		return nil, ErrNoQuote
	}
	if amtOut.Cmp(s.Info.Reserves[outIdx]) > 0 {
		return nil, ErrInsufficientLiquidity
	}

	return &pool.CalcAmountOutResult{
		TokenAmountOut: &pool.TokenAmount{Token: params.TokenOut, Amount: amtOut},
		Fee:            &pool.TokenAmount{Token: params.TokenAmountIn.Token, Amount: bignum.ZeroBI},
		Gas:            defaultGas,
	}, nil
}

func (s *PoolSimulator) UpdateBalance(params pool.UpdateBalanceParams) {
	inIdx := s.GetTokenIndex(params.TokenAmountIn.Token)
	outIdx := s.GetTokenIndex(params.TokenAmountOut.Token)
	if inIdx < 0 || outIdx < 0 || inIdx == outIdx ||
		params.TokenAmountIn.Amount == nil || params.TokenAmountOut.Amount == nil ||
		params.TokenAmountIn.Amount.Sign() <= 0 || params.TokenAmountOut.Amount.Sign() <= 0 {
		return
	}
	if params.TokenAmountOut.Amount.Cmp(s.Info.Reserves[outIdx]) > 0 {
		return
	}
	s.Info.Reserves[inIdx] = new(big.Int).Add(s.Info.Reserves[inIdx], params.TokenAmountIn.Amount)
	s.Info.Reserves[outIdx] = new(big.Int).Sub(s.Info.Reserves[outIdx], params.TokenAmountOut.Amount)
}

func (s *PoolSimulator) GetMetaInfo(_, _ string) any {
	return PoolMeta{BlockNumber: s.Info.BlockNumber}
}
