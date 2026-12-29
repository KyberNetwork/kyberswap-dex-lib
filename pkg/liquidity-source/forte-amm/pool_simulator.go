package forteamm

import (
	"errors"
	"math/big"

	"github.com/goccy/go-json"
	"github.com/holiman/uint256"
	"github.com/samber/lo"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	bignum "github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/bignumber"
)

// PoolSimulator ports ALTBCPool.simSwap/swap. Tokens[0] is the xToken (18 decimals), Tokens[1]
// the yToken (collateral, <= 18 decimals).
type PoolSimulator struct {
	pool.Pool
	curve       curve
	lpFee       uint64
	protocolFee uint64
	paused      bool
	yDecDiff    uint8
	blockNumber uint64
}

var _ = pool.RegisterFactory0(DexType, NewPoolSimulator)

func NewPoolSimulator(ep entity.Pool) (*PoolSimulator, error) {
	var extra Extra
	if err := json.Unmarshal([]byte(ep.Extra), &extra); err != nil {
		return nil, err
	}
	if len(ep.Tokens) != 2 || ep.Tokens[1].Decimals == 0 || ep.Tokens[1].Decimals > 18 ||
		extra.X == nil || extra.B == nil || extra.C == nil || extra.BigC == nil || extra.V == nil ||
		extra.XMin == nil || extra.XMax == nil {
		return nil, ErrInvalidState
	}
	return &PoolSimulator{
		Pool: pool.Pool{Info: pool.PoolInfo{
			Address:     ep.Address,
			Exchange:    ep.Exchange,
			Type:        ep.Type,
			Tokens:      lo.Map(ep.Tokens, func(t *entity.PoolToken, _ int) string { return t.Address }),
			Reserves:    lo.Map(ep.Reserves, func(r string, _ int) *big.Int { return bignum.NewBig(r) }),
			BlockNumber: ep.BlockNumber,
		}},
		curve: curve{x: *extra.X, b: *extra.B, c: *extra.C, bigC: *extra.BigC, v: *extra.V,
			xMin: *extra.XMin, xMax: *extra.XMax},
		lpFee:       uint64(extra.LpFee),
		protocolFee: uint64(extra.ProtocolFee),
		paused:      extra.Paused,
		yDecDiff:    18 - ep.Tokens[1].Decimals,
		blockNumber: ep.BlockNumber,
	}, nil
}

// feeOn is _determineFeeAmountSell: amount*fee/10000 + 1 when fee > 0.
func feeOn(amount *uint256.Int, fee uint64) (r uint256.Int) {
	if fee > 0 {
		r.Mul(amount, uint256.NewInt(fee)) // amount < 2^128 in practice; checked by caller bound
		r.Div(&r, uint256.NewInt(percentageDenom))
		r.AddUint64(&r, 1)
	}
	return
}

// quote mirrors simSwap and also derives the post-swap curve state (swap()).
func (s *PoolSimulator) quote(sellingX bool, amountIn *uint256.Int) (out *uint256.Int, next *curve, err error) {
	if s.paused {
		return nil, nil, ErrPoolPaused
	}
	minIn := uint64(1)
	if !sellingX {
		if s.lpFee > 0 {
			minIn++
		}
		if s.protocolFee > 0 {
			minIn++
		}
	}
	if amountIn.Lt(uint256.NewInt(minIn)) || amountIn[3]>>63 != 0 {
		return nil, nil, ErrZeroAmount
	}
	cv := &s.curve
	var yMul uint256.Int
	yMul.Exp(uint256.NewInt(10), uint256.NewInt(uint64(s.yDecDiff)))

	var amountOut, lpFee, protoFee uint256.Int
	var raw uint256.Int
	if sellingX {
		a, err := toFloat(amountIn, -18)
		if err != nil {
			return nil, nil, err
		}
		upd, err := fSub(&cv.x, &a)
		if err != nil {
			return nil, nil, err
		}
		if fGt(&cv.xMin, &upd) {
			return nil, nil, ErrXOutOfBounds
		}
		d0, err := cv.dn(&cv.x)
		if err != nil {
			return nil, nil, err
		}
		d1, err := cv.dn(&upd)
		if err != nil {
			return nil, nil, err
		}
		if raw, err = fSub(&d0, &d1); err != nil {
			return nil, nil, err
		}
		if amountOut, err = toDecimals(&raw, 18); err != nil {
			return nil, nil, err
		}
		amountOut.Div(&amountOut, &yMul)
		if amountOut.IsZero() {
			return nil, nil, ErrZeroOutput
		}
		lpFee, protoFee = feeOn(&amountOut, s.lpFee), feeOn(&amountOut, s.protocolFee)
		fees := new(uint256.Int).Add(&lpFee, &protoFee)
		if amountOut.Lt(fees) {
			return nil, nil, ErrInsufficientFees
		}
		amountOut.Sub(&amountOut, fees)
		next = &curve{}
		*next = *cv
		if err = next.setX(&upd); err != nil {
			return nil, nil, err
		}
	} else {
		lpFee, protoFee = feeOn(amountIn, s.lpFee), feeOn(amountIn, s.protocolFee)
		fees := new(uint256.Int).Add(&lpFee, &protoFee)
		var in uint256.Int
		if amountIn.Lt(fees) {
			return nil, nil, ErrInsufficientFees
		}
		in.Sub(amountIn, fees)
		if _, o := in.MulOverflow(&in, &yMul); o {
			return nil, nil, ErrZeroAmount
		}
		a, err := toFloat(&in, -18)
		if err != nil {
			return nil, nil, err
		}
		d0, err := cv.dn(&cv.x)
		if err != nil {
			return nil, nil, err
		}
		dMax, err := cv.dn(&cv.xMax)
		if err != nil {
			return nil, nil, err
		}
		d1, err := fAdd(&d0, &a)
		if err != nil {
			return nil, nil, err
		}
		if fGt(&d1, &dMax) {
			return nil, nil, ErrDnTooLarge
		}
		xNew, err := cv.xOfNPlus1(&d1)
		if err != nil {
			return nil, nil, err
		}
		if raw, err = fSub(&xNew, &cv.x); err != nil {
			return nil, nil, err
		}
		if amountOut, err = toDecimals(&raw, 18); err != nil {
			return nil, nil, err
		}
		if amountOut.IsZero() {
			return nil, nil, ErrZeroOutput
		}
		// swap(): x = x.add(toPackedFloat(amountOut, -18)) with the integer amountOut
		af, err := toFloat(&amountOut, -18)
		if err != nil {
			return nil, nil, err
		}
		nx, err := fAdd(&cv.x, &af)
		if err != nil {
			return nil, nil, err
		}
		next = &curve{}
		*next = *cv
		if err = next.setX(&nx); err != nil {
			return nil, nil, err
		}
	}
	return &amountOut, next, nil
}

func (s *PoolSimulator) CalcAmountOut(params pool.CalcAmountOutParams) (*pool.CalcAmountOutResult, error) {
	in, outTok := params.TokenAmountIn, params.TokenOut
	idxIn, idxOut := s.GetTokenIndex(in.Token), s.GetTokenIndex(outTok)
	if idxIn < 0 || idxOut < 0 || idxIn == idxOut {
		return nil, ErrInvalidToken
	}
	if in.Amount.Sign() <= 0 {
		return nil, ErrZeroAmount
	}
	amountIn, overflow := uint256.FromBig(in.Amount)
	if overflow {
		return nil, ErrZeroAmount
	}
	out, next, err := s.quote(idxIn == 0, amountIn)
	if err != nil {
		return nil, err
	}
	gas := int64(gasBuyX)
	if idxIn == 0 {
		gas = gasSellX
	}
	return &pool.CalcAmountOutResult{
		TokenAmountOut: &pool.TokenAmount{Token: outTok, Amount: out.ToBig()},
		Fee:            &pool.TokenAmount{Token: s.Info.Tokens[1], Amount: big.NewInt(0)},
		Gas:            gas,
		SwapInfo:       SwapInfo{X: &next.x, B: &next.b, C: &next.c},
	}, nil
}

// CalcAmountIn finds the smallest input whose CalcAmountOut covers the target; if the pool
// cannot fill it all, it returns the largest feasible input with the unfilled output remaining.
func (s *PoolSimulator) CalcAmountIn(params pool.CalcAmountInParams) (*pool.CalcAmountInResult, error) {
	out, inTok := params.TokenAmountOut, params.TokenIn
	idxIn, idxOut := s.GetTokenIndex(inTok), s.GetTokenIndex(out.Token)
	if idxIn < 0 || idxOut < 0 || idxIn == idxOut {
		return nil, ErrInvalidToken
	}
	target, overflow := uint256.FromBig(out.Amount)
	if overflow || target.IsZero() {
		return nil, ErrZeroAmount
	}
	sellingX := idxIn == 0
	lo, hi := uint256.NewInt(0), uint256.NewInt(1)
	var hiOut *uint256.Int
	for {
		o, _, err := s.quote(sellingX, hi)
		if err == nil {
			if !o.Lt(target) {
				hiOut = o
				break
			}
			lo.Set(hi)
		} else if !isTooSmall(err) {
			break // infeasible
		} else {
			lo.Set(hi)
		}
		if hi[3] > 1<<60 {
			return nil, ErrInsufficientFees
		}
		hi.Lsh(hi, 1)
	}
	var mid uint256.Int
	for {
		mid.Sub(hi, lo)
		if mid.Cmp(uint256.NewInt(1)) <= 0 {
			break
		}
		mid.Rsh(&mid, 1)
		mid.Add(&mid, lo)
		o, _, err := s.quote(sellingX, &mid)
		switch {
		case err == nil && !o.Lt(target):
			hi.Set(&mid)
			hiOut = o
		case err == nil || isTooSmall(err):
			lo.Set(&mid)
		default:
			hi.Set(&mid)
			hiOut = nil
		}
	}
	amountIn, gotOut := hi, hiOut
	if hiOut == nil { // capped: take the largest feasible input
		if lo.IsZero() {
			return nil, ErrZeroOutput
		}
		amountIn = lo
	}
	var (
		next *curve
		err  error
	)
	if gotOut, next, err = s.quote(sellingX, amountIn); err != nil {
		return nil, err
	}
	res := &pool.CalcAmountInResult{
		TokenAmountIn: &pool.TokenAmount{Token: inTok, Amount: amountIn.ToBig()},
		Fee:           &pool.TokenAmount{Token: s.Info.Tokens[1], Amount: big.NewInt(0)},
		Gas:           gasBuyX,
		SwapInfo:      SwapInfo{X: &next.x, B: &next.b, C: &next.c},
	}
	if sellingX {
		res.Gas = gasSellX
	}
	if gotOut.Lt(target) {
		res.RemainingTokenAmountOut = &pool.TokenAmount{Token: out.Token, Amount: new(uint256.Int).Sub(target, gotOut).ToBig()}
	}
	return res, nil
}

func isTooSmall(err error) bool {
	return errors.Is(err, ErrZeroOutput) || errors.Is(err, ErrZeroAmount) || errors.Is(err, ErrInsufficientFees)
}

func (s *PoolSimulator) UpdateBalance(params pool.UpdateBalanceParams) {
	info, ok := params.SwapInfo.(SwapInfo)
	if !ok {
		return
	}
	s.curve.x, s.curve.b, s.curve.c = *info.X, *info.B, *info.C
}

func (s *PoolSimulator) CloneState() pool.IPoolSimulator {
	c := *s
	return &c
}

func (s *PoolSimulator) GetMetaInfo(_, _ string) any {
	return PoolMeta{BlockNumber: s.blockNumber}
}
