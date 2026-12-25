package poe

import (
	"slices"
	"time"

	"github.com/goccy/go-json"
	"github.com/holiman/uint256"
	"github.com/samber/lo"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	u256 "github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/big256"
)

type PoolSimulator struct {
	pool.Sim

	reserveX *uint256.Int
	reserveY *uint256.Int
	price    *uint256.Int
	feeHbps  *uint256.Int
	alpha    *uint256.Int
	expiry   uint64

	// quoteAt is the indexing clock (snapshot time); 0 means the wall clock.
	quoteAt int64
}

var _ = pool.RegisterFactory(DexType, func(params pool.FactoryParams) (*PoolSimulator, error) {
	sim, err := NewPoolSimulator(params.EntityPool)
	if err != nil {
		return nil, err
	}
	if t := pool.QuoteTime(params.Opts.StaleCheck, params.EntityPool.Timestamp); !t.IsZero() {
		sim.quoteAt = t.Unix()
	}
	return sim, nil
})

func NewPoolSimulator(ep entity.Pool) (*PoolSimulator, error) {
	var extra Extra
	if err := json.Unmarshal([]byte(ep.Extra), &extra); err != nil {
		return nil, err
	}

	if len(ep.Reserves) != 2 {
		return nil, ErrZeroReserve
	}
	sim, err := pool.SimFromEntity(ep)
	if err != nil {
		return nil, err
	}

	return &PoolSimulator{
		Sim:      sim,
		reserveX: new(uint256.Int).Set(&sim.Info.Reserves[0]),
		reserveY: new(uint256.Int).Set(&sim.Info.Reserves[1]),
		price:    extra.Price,
		feeHbps:  extra.FeeHbps,
		alpha:    extra.Alpha,
		expiry:   extra.Expiry,
	}, nil
}

func (s *PoolSimulator) CalcAmtOut(param pool.CalcAmtOutParams) (*pool.CalcAmtOutResult, error) {
	tokenAmountIn := param.TokenAmountIn
	tokenOut := param.TokenOut

	indexIn, indexOut := s.GetTokenIndex(tokenAmountIn.Token), s.GetTokenIndex(tokenOut)
	if indexIn < 0 || indexOut < 0 {
		return nil, ErrInvalidToken
	}

	if err := s.validate(); err != nil {
		return nil, err
	}

	isXtoY := indexIn == 0

	q, err := getQuote(s.reserveX, s.reserveY, &tokenAmountIn.Amount, isXtoY, s.price, s.feeHbps, s.alpha)
	if err != nil {
		return nil, err
	}

	remaining := pool.TokenAmt{Token: tokenAmountIn.Token}
	remaining.Amount.Sub(&tokenAmountIn.Amount, q.actualIn) // actualIn <= amountIn

	return &pool.CalcAmtOutResult{
		TokenAmountOut:         &pool.TokenAmt{Token: tokenOut, Amount: *q.amountOut},
		RemainingTokenAmountIn: &remaining,
		Gas:                    defaultGas,
	}, nil
}

// CalcAmtIn estimates the input required for a desired output. The
// on-chain pool has no exact-out entrypoint (getQuote/swap only take
// amountIn), so this binary-searches getQuote — which is monotonic in
// amountIn — for the smallest input whose quoted output meets the target.
func (s *PoolSimulator) CalcAmtIn(param pool.CalcAmtInParams) (*pool.CalcAmtInResult, error) {
	tokenAmountOut := param.TokenAmountOut
	tokenIn := param.TokenIn

	indexIn, indexOut := s.GetTokenIndex(tokenIn), s.GetTokenIndex(tokenAmountOut.Token)
	if indexIn < 0 || indexOut < 0 {
		return nil, ErrInvalidToken
	}

	if tokenAmountOut.Amount.IsZero() {
		return nil, ErrInvalidAmountOut
	}

	if err := s.validate(); err != nil {
		return nil, err
	}

	isXtoY := indexIn == 0
	realReserveOut := lo.Ternary(isXtoY, s.reserveY, s.reserveX)
	amountOut := &tokenAmountOut.Amount
	if amountOut.Cmp(realReserveOut) >= 0 {
		return nil, ErrInsufficientLiquidity
	}

	quoteOut := func(amountIn *uint256.Int) *uint256.Int {
		q, err := getQuote(s.reserveX, s.reserveY, amountIn, isXtoY, s.price, s.feeHbps, s.alpha)
		if err != nil {
			return u256.U0
		}
		return q.amountOut
	}

	loAmt, hiAmt := new(uint256.Int), uint256.NewInt(1)
	for quoteOut(hiAmt).Lt(amountOut) {
		loAmt.Set(hiAmt)
		hiAmt = new(uint256.Int).Lsh(hiAmt, 1)
		if hiAmt.Cmp(realReserveOut) >= 0 {
			hiAmt = new(uint256.Int).Set(realReserveOut)
			break
		}
	}

	if quoteOut(hiAmt).Lt(amountOut) {
		return nil, ErrInsufficientLiquidity
	}

	for range 256 {
		var diff uint256.Int
		// lo can pass hi, since mid below is hi/2, not the middle: a negative diff also ends the search.
		if _, underflow := diff.SubOverflow(hiAmt, loAmt); underflow || !diff.Gt(u256.U1) {
			break
		}
		mid := new(uint256.Int).Add(loAmt, &diff)
		mid.Rsh(mid, 1)

		if quoteOut(mid).Cmp(amountOut) >= 0 {
			hiAmt = mid
		} else {
			loAmt = mid
		}
	}

	q, err := getQuote(s.reserveX, s.reserveY, hiAmt, isXtoY, s.price, s.feeHbps, s.alpha)
	if err != nil {
		return nil, err
	}

	return &pool.CalcAmtInResult{
		TokenAmountIn: &pool.TokenAmt{Token: tokenIn, Amount: *q.actualIn},
		Gas:           defaultGas,
	}, nil
}

func (s *PoolSimulator) UpdateState(params pool.UpdateStateParams) {
	indexIn, indexOut := s.GetTokenIndex(params.TokenAmountIn.Token), s.GetTokenIndex(params.TokenAmountOut.Token)
	if indexIn < 0 || indexOut < 0 {
		return
	}

	amountIn, amountOut := &params.TokenAmountIn.Amount, &params.TokenAmountOut.Amount
	s.Info.Reserves[indexIn].Add(&s.Info.Reserves[indexIn], amountIn)
	if _, underflow := s.Info.Reserves[indexOut].SubOverflow(&s.Info.Reserves[indexOut], amountOut); underflow {
		s.Info.Reserves[indexOut].Clear()
	}

	isXtoY := indexIn == 0
	if isXtoY {
		s.reserveX.Add(s.reserveX, amountIn)
		s.reserveY.Sub(s.reserveY, amountOut)
	} else {
		s.reserveY.Add(s.reserveY, amountIn)
		s.reserveX.Sub(s.reserveX, amountOut)
	}
}

func (s *PoolSimulator) CloneState() pool.IPoolSim {
	cloned := *s
	cloned.Info.Reserves = slices.Clone(s.Info.Reserves) // UpdateState writes its slots
	cloned.reserveX = new(uint256.Int).Set(s.reserveX)
	cloned.reserveY = new(uint256.Int).Set(s.reserveY)

	return &cloned
}

func (s *PoolSimulator) GetMetaInfo(tokenIn, _ string) any {
	return PoolMeta{
		BlockNumber: s.Info.BlockNumber,
		IsXtoY:      s.GetTokenIndex(tokenIn) == 0,
	}
}

// now is the quote clock: the indexing snapshot time when set, else the wall clock.
func (s *PoolSimulator) now() int64 {
	if s.quoteAt > 0 {
		return s.quoteAt
	}
	return time.Now().Unix()
}

func (s *PoolSimulator) validate() error {
	if s.alpha.Cmp(uBps) <= 0 {
		return ErrInvalidAlpha
	}

	if s.price.IsZero() {
		return ErrZeroReserve
	}

	now := uint64(s.now())
	if now > s.expiry {
		return ErrExpiredOracle
	}

	return nil
}
