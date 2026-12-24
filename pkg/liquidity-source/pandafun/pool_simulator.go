package pandafun

import (
	"errors"

	"github.com/goccy/go-json"
	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/big256"
)

// Extra is nil-free unless the pool is graduated. Reserves[0] is two's complement: UpdateState
// takes a sell's panda amount from the base reserve, which can drive it below zero.
type PoolSimulator struct {
	pool.Sim
	Extra
}

var _ = pool.RegisterFactory0(DexType, NewPoolSimulator)

var (
	ErrTradeBelowMin         = errors.New("PandaPool: TRADE_BELOW_MIN")
	ErrInsufficientLiquidity = errors.New("PandaPool: INSUFFICIENT_LIQUIDITY")
	ErrPoolGraduated         = errors.New("PandaPool: GRADUATED")
	ErrInvalidToken          = errors.New("invalid token")
	ErrInvalidExtra          = errors.New("PandaPool: INVALID_EXTRA")
)

func NewPoolSimulator(entityPool entity.Pool) (*PoolSimulator, error) {
	var extra Extra

	if err := json.Unmarshal([]byte(entityPool.Extra), &extra); err != nil {
		return nil, err
	}

	if !extra.Graduated && (extra.MinTradeSize == nil || extra.AmountInBuyRemainingTokens == nil ||
		extra.Liquidity == nil || extra.BuyFee == nil || extra.SellFee == nil || extra.SqrtPa == nil ||
		extra.SqrtPb == nil) {
		return nil, ErrInvalidExtra
	}

	sim, err := pool.SimFromEntity(entityPool)
	if err != nil {
		return nil, err
	}

	return &PoolSimulator{Sim: sim, Extra: extra}, nil
}

func (p *PoolSimulator) CalcAmtOut(params pool.CalcAmtOutParams) (*pool.CalcAmtOutResult, error) {
	if p.Graduated {
		return nil, ErrPoolGraduated
	}
	tokenIn := params.TokenAmountIn.Token
	tokenOut := params.TokenOut

	// tokens[0] is baseToken, tokens[1] is pandaToken
	if tokenIn == p.Info.Tokens[0] && tokenOut == p.Info.Tokens[1] {
		return p.getAmountOutBuy(params)
	} else if tokenIn == p.Info.Tokens[1] && tokenOut == p.Info.Tokens[0] {
		return p.getAmountOutSell(params)
	} else {
		return nil, ErrInvalidToken
	}
}

func (p *PoolSimulator) getAmountOutBuy(params pool.CalcAmtOutParams) (*pool.CalcAmtOutResult, error) {
	amountIn := &params.TokenAmountIn.Amount
	var tmp uint256.Int
	if _, overflow := tmp.AddOverflow(amountIn, oneGwei); !overflow && tmp.Lt(p.MinTradeSize) {
		return nil, ErrTradeBelowMin
	}

	if amountIn.Gt(p.AmountInBuyRemainingTokens) || p.Liquidity.IsZero() {
		return nil, ErrInsufficientLiquidity
	}

	var fee, baseReserveNew uint256.Int
	big256.MulDivUp(&fee, amountIn, p.BuyFee, big256.UBasisPoint)
	if _, underflow := baseReserveNew.SubOverflow(amountIn, &fee); underflow {
		return nil, ErrInsufficientLiquidity
	}
	baseReserveNew.Add(&p.Info.Reserves[0], &baseReserveNew) // wraps back if Reserves[0] is negative
	if baseReserveNew.Sign() < 0 {
		return nil, ErrInsufficientLiquidity
	}

	var sqrtPNew uint256.Int
	_, overflow := sqrtPNew.MulDivOverflow(&baseReserveNew, priceScale, p.Liquidity)
	if _, addOverflow := sqrtPNew.AddOverflow(&sqrtPNew, p.SqrtPa); overflow || addOverflow || sqrtPNew.Gt(p.SqrtPb) {
		sqrtPNew.Set(p.SqrtPb)
	}

	var denominator, diff, pandaReserveNew, amountOut uint256.Int
	if _, overflow = denominator.MulOverflow(&sqrtPNew, p.SqrtPb); overflow || denominator.IsZero() {
		return nil, ErrInsufficientLiquidity
	}
	diff.Sub(p.SqrtPb, &sqrtPNew) // sqrtPNew is capped at SqrtPb
	big256.MulDivUp(&pandaReserveNew, p.Liquidity, &diff, &denominator)

	if _, underflow := amountOut.SubOverflow(&p.Info.Reserves[1], &pandaReserveNew); underflow {
		return nil, ErrInsufficientLiquidity
	}

	return &pool.CalcAmtOutResult{
		TokenAmountOut: &pool.TokenAmt{
			Token:  p.Info.Tokens[1],
			Amount: amountOut,
		},
		Gas: defaultGas,
	}, nil
}

func (p *PoolSimulator) getAmountOutSell(params pool.CalcAmtOutParams) (*pool.CalcAmtOutResult, error) {
	var pandaReserveNew, denominator uint256.Int
	_, addOverflow := pandaReserveNew.AddOverflow(&p.Info.Reserves[1], &params.TokenAmountIn.Amount)
	_, mulOverflow := denominator.MulOverflow(&pandaReserveNew, p.SqrtPb)
	_, sumOverflow := denominator.AddOverflow(&denominator, p.Liquidity)
	if addOverflow || mulOverflow || sumOverflow || p.Liquidity.IsZero() {
		return nil, ErrInsufficientLiquidity
	}

	var sqrtPNew uint256.Int
	big256.MulDivUp(&sqrtPNew, p.Liquidity, p.SqrtPb, &denominator)

	if sqrtPNew.Lt(p.SqrtPa) {
		sqrtPNew.Set(p.SqrtPa)
	}

	var diff, baseReserveNew uint256.Int
	diff.Sub(&sqrtPNew, p.SqrtPa) // sqrtPNew is floored at SqrtPa
	big256.MulDivUp(&baseReserveNew, p.Liquidity, &diff, priceScale)

	if p.Info.Reserves[0].Sign() < 0 || p.Info.Reserves[0].Lt(&baseReserveNew) {
		return nil, ErrInsufficientLiquidity
	}

	var deltaBaseReserve, tmp uint256.Int
	deltaBaseReserve.Sub(&p.Info.Reserves[0], &baseReserveNew) // checked above
	if _, overflow := tmp.AddOverflow(&deltaBaseReserve, oneGwei); !overflow && tmp.Lt(p.MinTradeSize) {
		return nil, ErrTradeBelowMin
	}

	var fee, amountOut uint256.Int
	big256.MulDivUp(&fee, &deltaBaseReserve, p.SellFee, big256.UBasisPoint)
	if _, underflow := amountOut.SubOverflow(&deltaBaseReserve, &fee); underflow {
		return nil, ErrInsufficientLiquidity
	}

	return &pool.CalcAmtOutResult{
		TokenAmountOut: &pool.TokenAmt{
			Token:  p.Info.Tokens[0],
			Amount: amountOut,
		},
		Gas: defaultGas,
	}, nil
}

func (p *PoolSimulator) CloneState() pool.IPoolSim { return nil }

func (p *PoolSimulator) UpdateState(params pool.UpdateStateParams) {
	// Since we don't need sqrtP in calculation, we only need to update new reserves
	tokenIn := params.TokenAmountIn.Token
	tokenOut := params.TokenAmountOut.Token
	r0, r1 := &p.Info.Reserves[0], &p.Info.Reserves[1]

	if tokenIn == p.Info.Tokens[0] && tokenOut == p.Info.Tokens[1] {
		r0.Add(r0, &params.TokenAmountIn.Amount)
		r1.Sub(r1, &params.TokenAmountOut.Amount) // amountOut was quoted from r1
	} else if tokenIn == p.Info.Tokens[1] && tokenOut == p.Info.Tokens[0] {
		r0.Sub(r0, &params.TokenAmountIn.Amount) // may go negative, see PoolSimulator
		r1.Add(r1, &params.TokenAmountIn.Amount)
	}
}

func (p *PoolSimulator) GetMetaInfo(_ string, _ string) any {
	return pool.MetaInfo{BlockNumber: p.Info.BlockNumber}
}
