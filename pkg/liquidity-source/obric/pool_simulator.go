package obric

import (
	"slices"
	"time"

	"github.com/goccy/go-json"
	"github.com/holiman/uint256"
	"github.com/samber/lo"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	u256 "github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/big256"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/bignumber"
)

type PoolSimulator struct {
	pool.Sim

	decimalsX, decimalsY uint8
	multYBase            *uint256.Int
	currentXK            *uint256.Int
	preK                 *uint256.Int
	feeMillionth         *uint256.Int
	priceMaxAge          uint64
	priceUpdateTime      uint64
	isLocked             bool
	enable               bool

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
	var staticExtra StaticExtra
	if err := json.Unmarshal([]byte(ep.StaticExtra), &staticExtra); err != nil {
		return nil, err
	}

	sim, err := pool.SimFromEntity(ep)
	if err != nil {
		return nil, err
	}
	// keep the entity's token casing
	sim.Info.Tokens = lo.Map(ep.Tokens, func(t *entity.PoolToken, _ int) string { return t.Address })

	return &PoolSimulator{
		Sim:             sim,
		decimalsX:       ep.Tokens[0].Decimals,
		decimalsY:       ep.Tokens[1].Decimals,
		multYBase:       bignumber.NewUint256(staticExtra.MultYBase),
		currentXK:       bignumber.NewUint256(extra.CurrentXK),
		preK:            bignumber.NewUint256(extra.PreK),
		feeMillionth:    uint256.NewInt(extra.FeeMillionth),
		priceMaxAge:     extra.PriceMaxAge,
		priceUpdateTime: extra.PriceUpdateTime,
		isLocked:        extra.IsLocked,
		enable:          extra.Enable,
	}, nil
}

func (s *PoolSimulator) CalcAmtOut(param pool.CalcAmtOutParams) (*pool.CalcAmtOutResult, error) {
	var (
		tokenAmountIn = param.TokenAmountIn
		tokenOut      = param.TokenOut
	)

	indexIn, indexOut := s.GetTokenIndex(tokenAmountIn.Token), s.GetTokenIndex(tokenOut)
	if indexIn < 0 || indexOut < 0 {
		return nil, ErrInvalidToken
	}

	amountIn := &tokenAmountIn.Amount
	if amountIn.Sign() <= 0 {
		return nil, ErrInvalidAmountIn
	}

	if err := s.validate(); err != nil {
		return nil, err
	}

	k := s.calculateK()
	if k.IsZero() {
		return nil, ErrZeroCurrentXK
	}

	currentYK := new(uint256.Int).Div(k, s.currentXK)

	isXtoY := indexIn == 0

	var currentLK, currentRK *uint256.Int
	if isXtoY {
		currentLK = new(uint256.Int).Set(s.currentXK)
		currentRK = currentYK
	} else {
		currentLK = currentYK
		currentRK = new(uint256.Int).Set(s.currentXK)
	}

	newLK := new(uint256.Int).Add(currentLK, amountIn)
	newRK := new(uint256.Int).Div(k, newLK)

	if currentRK.Cmp(newRK) <= 0 {
		return nil, ErrInsufficientLiquidity
	}
	outputBeforeFee := new(uint256.Int).Sub(currentRK, newRK)

	reserveOut := &s.Info.Reserves[indexOut]
	if reserveOut.Sign() <= 0 {
		return nil, ErrInsufficientLiquidity
	}

	if outputBeforeFee.Cmp(reserveOut) > 0 {
		return nil, ErrInsufficientLiquidity
	}

	fee := u256.MulDiv(outputBeforeFee, s.feeMillionth, millionth)

	amountOut := new(uint256.Int).Sub(outputBeforeFee, fee)

	return &pool.CalcAmtOutResult{
		TokenAmountOut: &pool.TokenAmt{Token: tokenOut, Amount: *amountOut},
		Gas:            defaultGas,
	}, nil
}

func (s *PoolSimulator) CalcAmtIn(param pool.CalcAmtInParams) (*pool.CalcAmtInResult, error) {
	var (
		tokenAmountOut = param.TokenAmountOut
		tokenIn        = param.TokenIn
	)

	indexIn, indexOut := s.GetTokenIndex(tokenIn), s.GetTokenIndex(tokenAmountOut.Token)
	if indexIn < 0 || indexOut < 0 {
		return nil, ErrInvalidToken
	}

	amountOut := &tokenAmountOut.Amount
	if amountOut.Sign() <= 0 {
		return nil, ErrInvalidAmountOut
	}

	if err := s.validate(); err != nil {
		return nil, err
	}

	k := s.calculateK()
	if k.IsZero() {
		return nil, ErrZeroCurrentXK
	}

	currentYK := new(uint256.Int).Div(k, s.currentXK)

	isXtoY := indexIn == 0

	var currentLK, currentRK *uint256.Int
	if isXtoY {
		currentLK = new(uint256.Int).Set(s.currentXK)
		currentRK = currentYK
	} else {
		currentLK = currentYK
		currentRK = new(uint256.Int).Set(s.currentXK)
	}

	reserveOut := &s.Info.Reserves[indexOut]
	if reserveOut.Sign() <= 0 {
		return nil, ErrInsufficientLiquidity
	}

	if amountOut.Cmp(reserveOut) > 0 {
		return nil, ErrInsufficientLiquidity
	}

	feeDenom := new(uint256.Int).Sub(millionth, s.feeMillionth)
	if feeDenom.IsZero() {
		return nil, ErrInsufficientLiquidity
	}
	outputPlusFee := u256.MulDiv(amountOut, millionth, feeDenom)

	if outputPlusFee.Cmp(currentRK) >= 0 {
		return nil, ErrInsufficientLiquidity
	}

	newRK := new(uint256.Int).Sub(currentRK, outputPlusFee)
	newLK := new(uint256.Int).Div(k, newRK)

	if newLK.Cmp(currentLK) <= 0 {
		return nil, ErrInsufficientLiquidity
	}

	amountIn := new(uint256.Int).Sub(newLK, currentLK)

	return &pool.CalcAmtInResult{
		TokenAmountIn: &pool.TokenAmt{Token: tokenIn, Amount: *amountIn},
		Gas:           defaultGas,
	}, nil
}

// now is the quote clock: the indexing snapshot time when set, else the wall clock.
func (s *PoolSimulator) now() int64 {
	if s.quoteAt > 0 {
		return s.quoteAt
	}
	return time.Now().Unix()
}

func (s *PoolSimulator) validate() error {
	if !s.enable {
		return ErrPoolDisabled
	}

	if s.currentXK.IsZero() {
		return ErrZeroCurrentXK
	}

	if s.isLocked {
		return ErrPoolLocked
	}

	now := uint64(s.now())
	if now+priceBufferSeconds > s.priceUpdateTime+s.priceMaxAge {
		return ErrPriceStale
	}

	return nil
}

func (s *PoolSimulator) calculateK() *uint256.Int {
	k := s.preK.Clone()

	if s.multYBase.IsZero() {
		return u256.New0()
	}

	if s.decimalsX > s.decimalsY {
		multFactor := u256.TenPow(uint64(s.decimalsX - s.decimalsY))
		k.Div(k, multFactor)
		k.Div(k, s.multYBase)
	} else {
		multFactor := u256.TenPow(uint64(s.decimalsY - s.decimalsX))
		k.MulDivOverflow(k, multFactor, s.multYBase)
	}

	return k
}

func (s *PoolSimulator) UpdateState(params pool.UpdateStateParams) {
	indexIn, indexOut := s.GetTokenIndex(params.TokenAmountIn.Token), s.GetTokenIndex(params.TokenAmountOut.Token)
	if indexIn < 0 || indexOut < 0 {
		return
	}

	amountIn := &params.TokenAmountIn.Amount
	s.Info.Reserves[indexIn].Add(&s.Info.Reserves[indexIn], amountIn)
	// an overdrawn reserve floors at zero, which quotes reject like a negative one
	if _, underflow := s.Info.Reserves[indexOut].SubOverflow(&s.Info.Reserves[indexOut], &params.TokenAmountOut.Amount); underflow {
		s.Info.Reserves[indexOut].Clear()
	}

	k := s.calculateK()
	if k.IsZero() {
		return
	}

	isXtoY := indexIn == 0
	if isXtoY {
		s.currentXK.Add(s.currentXK, amountIn)
	} else {
		currentYK := new(uint256.Int).Div(k, s.currentXK)
		newYK := new(uint256.Int).Add(currentYK, amountIn)
		s.currentXK.Div(k, newYK)
	}
}

func (s *PoolSimulator) CloneState() pool.IPoolSim {
	cloned := *s
	cloned.Info.Reserves = slices.Clone(s.Info.Reserves)
	cloned.currentXK = new(uint256.Int).Set(s.currentXK)
	return &cloned
}

func (s *PoolSimulator) GetMetaInfo(tokenIn, _ string) any {
	return PoolMeta{
		BlockNumber: s.Info.BlockNumber,
		IsXtoY:      s.GetTokenIndex(tokenIn) == 0,
	}
}
