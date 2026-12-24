package fraxswap

import (
	"errors"
	"slices"
	"strings"

	"github.com/KyberNetwork/logger"
	"github.com/goccy/go-json"
	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
)

var (
	ErrInsufficientInputAmount = errors.New("INSUFFICIENT_INPUT_AMOUNT")
	ErrInsufficientLiquidity   = errors.New("INSUFFICIENT_LIQUIDITY")
	ErrOverflow                = errors.New("OVERFLOW")
	ErrNoFee                   = errors.New("fraxswap: no fee in extra")
)

var FeePrecision = uint256.NewInt(10000) // basis point, fixed in contract

type (
	PoolSimulator struct {
		pool.Sim

		Fee uint256.Int

		gas Gas
	}
)

var _ = pool.RegisterFactory0(DexTypeFraxswap, NewPoolSimulator)

func NewPoolSimulator(entityPool entity.Pool) (*PoolSimulator, error) {
	var extra Extra
	if err := json.Unmarshal([]byte(entityPool.Extra), &extra); err != nil {
		return nil, err
	}

	if extra.Fee == nil {
		return nil, ErrNoFee
	}

	sim, err := pool.SimFromEntity(entityPool)
	if err != nil {
		logger.WithFields(logger.Fields{
			"address": entityPool.Address,
		}).Debug(err.Error())
		return nil, err
	}
	sim.Info.Address = strings.ToLower(sim.Info.Address)

	return &PoolSimulator{
		Sim: sim,
		Fee: *extra.Fee,
		gas: DefaultGas,
	}, nil
}

func (p *PoolSimulator) CalcAmtOut(param pool.CalcAmtOutParams) (*pool.CalcAmtOutResult, error) {
	tokenAmountIn := param.TokenAmountIn
	tokenOut := param.TokenOut
	reserveOut := &p.Info.Reserves[0]
	if strings.EqualFold(tokenAmountIn.Token, p.Info.Tokens[0]) {
		reserveOut = &p.Info.Reserves[1]
	}

	amountOut, err := p.getAmountOut(&tokenAmountIn.Amount, tokenAmountIn.Token)
	if err != nil {
		return nil, err
	}

	if !amountOut.Lt(reserveOut) {
		return &pool.CalcAmtOutResult{}, ErrInsufficientLiquidity
	}

	return &pool.CalcAmtOutResult{
		TokenAmountOut: &pool.TokenAmt{Token: tokenOut, Amount: *amountOut},
		Gas:            p.gas.Swap,
	}, nil
}

// CloneState copies the reserves slice UpdateState writes by index.
func (p *PoolSimulator) CloneState() pool.IPoolSim {
	cloned := *p
	cloned.Info.Reserves = slices.Clone(p.Info.Reserves)
	return &cloned
}

func (p *PoolSimulator) UpdateState(params pool.UpdateStateParams) {
	amountOut, err := p.getAmountOut(&params.TokenAmountIn.Amount, params.TokenAmountIn.Token)
	if err != nil {
		return
	}

	// amountIn * Fee fits: getAmountOut refuses it otherwise.
	var amountIn uint256.Int
	amountIn.Div(amountIn.Mul(&params.TokenAmountIn.Amount, &p.Fee), FeePrecision)

	indexIn := 1
	if strings.EqualFold(params.TokenAmountIn.Token, p.Info.Tokens[0]) {
		indexIn = 0
	}
	p.Info.Reserves[indexIn].Add(&p.Info.Reserves[indexIn], &amountIn)
	// amountOut < reserveOut by the formula in getAmountOut
	p.Info.Reserves[1-indexIn].Sub(&p.Info.Reserves[1-indexIn], amountOut)
}

func (p *PoolSimulator) GetMetaInfo(_ string, _ string) any {
	var swapFee uint256.Int
	swapFee.Sub(FeePrecision, &p.Fee) // the pair keeps fee <= 10000

	return Meta{
		SwapFee:      uint32(swapFee.Uint64()),
		FeePrecision: uint32(FeePrecision.Uint64()),
		BlockNumber:  p.Info.BlockNumber,
	}
}

// getAmountOut given an input amount of an asset and pair reserves, returns the maximum output amount of the other asset
// amountOut = (amountIn * fee * reserveOut) / ((reserveIn * 10000) + (amountIn * fee))
// https://github.com/FraxFinance/frax-solidity/blob/012909d168ec0eb549aa9689c0d5cd0cafee400b/src/echidna/FraxswapPairV2.sol#L868
func (p *PoolSimulator) getAmountOut(amountIn *uint256.Int, tokenIn string) (*uint256.Int, error) {
	indexIn := 1
	if strings.EqualFold(tokenIn, p.Info.Tokens[0]) {
		indexIn = 0
	}
	reserveIn, reserveOut := &p.Info.Reserves[indexIn], &p.Info.Reserves[1-indexIn]

	if amountIn.IsZero() {
		return nil, ErrInsufficientInputAmount
	}

	if reserveIn.IsZero() || reserveOut.IsZero() {
		return nil, ErrInsufficientLiquidity
	}

	// the pair's checked math reverts on overflow
	var amountInWithFee, numerator, denominator uint256.Int
	if _, overflow := amountInWithFee.MulOverflow(amountIn, &p.Fee); overflow {
		return nil, ErrOverflow
	}
	if _, overflow := numerator.MulOverflow(&amountInWithFee, reserveOut); overflow {
		return nil, ErrOverflow
	}
	if _, overflow := denominator.MulOverflow(reserveIn, FeePrecision); overflow {
		return nil, ErrOverflow
	}
	if _, overflow := denominator.AddOverflow(&denominator, &amountInWithFee); overflow {
		return nil, ErrOverflow
	}

	return new(uint256.Int).Div(&numerator, &denominator), nil
}
