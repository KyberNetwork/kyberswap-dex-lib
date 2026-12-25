package camelot

import (
	"errors"
	"slices"
	"strings"

	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/big256"

	"github.com/goccy/go-json"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
)

type (
	PoolSimulator struct {
		pool.Sim

		StableSwap           bool
		Token0FeePercent     *uint256.Int
		Token1FeePercent     *uint256.Int
		PrecisionMultiplier0 *uint256.Int
		PrecisionMultiplier1 *uint256.Int
		FeeDenominator       *uint256.Int

		Factory *Factory

		gas Gas
	}
)

var _ = pool.RegisterFactory0(DexTypeCamelot, NewPoolSimulator)

func NewPoolSimulator(entityPool entity.Pool) (*PoolSimulator, error) {
	var extra Extra
	if err := json.Unmarshal([]byte(entityPool.Extra), &extra); err != nil {
		return nil, err
	}

	var staticExtra StaticExtra
	if err := json.Unmarshal([]byte(entityPool.StaticExtra), &staticExtra); err != nil {
		return nil, err
	}

	sim, err := pool.SimFromEntity(entityPool)
	if err != nil {
		return nil, err
	}

	return &PoolSimulator{
		Sim:                  sim,
		StableSwap:           extra.StableSwap,
		Token0FeePercent:     extra.Token0FeePercent,
		Token1FeePercent:     extra.Token1FeePercent,
		PrecisionMultiplier0: extra.PrecisionMultiplier0,
		PrecisionMultiplier1: extra.PrecisionMultiplier1,
		FeeDenominator:       staticExtra.FeeDenominator,
		Factory:              extra.Factory,
		gas:                  DefaultGas,
	}, nil
}

// CalcAmtOut simulates swapping through the pool and returns amountOut, fee and gas
// Swapping between token0 and token1 has the same logic but using different configs, such as Token0FeePercent or Token1FeePercent
// ,so I implemented two different functions to reduce if/else statements
// https://arbiscan.deth.net/address/0x84652bb2539513BAf36e225c930Fdd8eaa63CE27
func (p *PoolSimulator) CalcAmtOut(param pool.CalcAmtOutParams) (*pool.CalcAmtOutResult, error) {
	tokenAmountIn := param.TokenAmountIn
	tokenOut := param.TokenOut
	if strings.EqualFold(tokenAmountIn.Token, p.Info.Tokens[0]) {
		return p._swap0To1(tokenAmountIn, tokenOut)
	}

	return p._swap1To0(tokenAmountIn, tokenOut)
}

func (p *PoolSimulator) CloneState() pool.IPoolSim {
	cloned := *p
	cloned.Info.Reserves = slices.Clone(p.Info.Reserves)
	return &cloned
}

func (p *PoolSimulator) UpdateState(params pool.UpdateStateParams) {
	indexIn, indexOut := 1, 0
	if strings.EqualFold(params.TokenAmountIn.Token, p.Info.Tokens[0]) {
		indexIn, indexOut = 0, 1
	}
	si, _ := params.SwapInfo.(SwapInfo)
	p.Info.Reserves[indexIn].Add(&p.Info.Reserves[indexIn], &params.TokenAmountIn.Amount)
	// cannot wrap for a quoted swap: the fee is part of the input, and the output is below the reserve
	p.Info.Reserves[indexIn].Sub(&p.Info.Reserves[indexIn], &si.Fee)
	p.Info.Reserves[indexOut].Sub(&p.Info.Reserves[indexOut], &params.TokenAmountOut.Amount)
}

func (p *PoolSimulator) GetMetaInfo(tokenIn string, _ string) any {
	var swapFee uint32
	if strings.EqualFold(tokenIn, p.Info.Tokens[0]) {
		swapFee = uint32(p.Token0FeePercent.Uint64())
	} else {
		swapFee = uint32(p.Token1FeePercent.Uint64())
	}

	return Meta{
		SwapFee:      swapFee,
		FeePrecision: uint32(p.FeeDenominator.Uint64()),
		BlockNumber:  p.Info.BlockNumber,
	}
}

func (p *PoolSimulator) _swap0To1(
	tokenAmountIn pool.TokenAmt,
	tokenOut string,
) (*pool.CalcAmtOutResult, error) {
	amountIn := &tokenAmountIn.Amount
	amountOut, err := p.getAmountOut(amountIn, tokenAmountIn.Token)
	if err != nil {
		return nil, err
	}

	if amountOut.IsZero() {
		return nil, ErrInsufficientOutputAmount
	} else if !amountOut.Lt(&p.Info.Reserves[1]) {
		return nil, ErrInsufficientLiquidity
	}

	var fee uint256.Int
	if err := mulDiv(&fee, amountIn, p.Token0FeePercent, p.FeeDenominator); err != nil {
		return nil, err
	}

	if p.StableSwap && p.Factory != nil && p.Factory.FeeTo != ZeroAddress {
		var ownerFee, share, denom uint256.Int
		if err := errors.Join(
			mul(&share, p.FeeDenominator, p.Factory.OwnerFeeShare),
			mul(&share, &share, p.Token0FeePercent),
			mul(&denom, p.FeeDenominator, p.FeeDenominator),
			mul(&denom, &denom, p.FeeDenominator),
			mulDiv(&ownerFee, amountIn, &share, &denom),
			sub(&fee, &fee, &ownerFee),
		); err != nil {
			return nil, err
		}
	}

	var balance0Adjusted, balance1Adjusted uint256.Int
	if err := errors.Join(
		add(&balance0Adjusted, &p.Info.Reserves[0], amountIn),
		sub(&balance0Adjusted, &balance0Adjusted, &fee),
	); err != nil {
		return nil, err
	}
	// amountOut is below the reserve, checked above
	balance1Adjusted.Sub(&p.Info.Reserves[1], amountOut)

	if err := p.checkK(&balance0Adjusted, &balance1Adjusted); err != nil {
		return nil, err
	}

	return &pool.CalcAmtOutResult{
		TokenAmountOut: &pool.TokenAmt{
			Token:  tokenOut,
			Amount: *amountOut,
		},
		SwapInfo: SwapInfo{Fee: fee},
		Gas:      p.gas.Swap,
	}, nil
}

func (p *PoolSimulator) _swap1To0(
	tokenAmountIn pool.TokenAmt,
	tokenOut string,
) (*pool.CalcAmtOutResult, error) {
	amountIn := &tokenAmountIn.Amount
	amountOut, err := p.getAmountOut(amountIn, tokenAmountIn.Token)
	if err != nil {
		return nil, err
	}

	if amountOut.IsZero() {
		return nil, ErrInsufficientOutputAmount
	} else if !amountOut.Lt(&p.Info.Reserves[0]) {
		return nil, ErrInsufficientLiquidity
	}

	var fee uint256.Int
	if err := mulDiv(&fee, amountIn, p.Token1FeePercent, p.FeeDenominator); err != nil {
		return nil, err
	}

	if p.StableSwap && p.Factory != nil && p.Factory.FeeTo != ZeroAddress {
		var ownerFee, share, denom uint256.Int
		if err := errors.Join(
			mul(&share, p.FeeDenominator, p.Factory.OwnerFeeShare),
			mul(&share, &share, p.Token1FeePercent),
			mul(&denom, p.FeeDenominator, p.FeeDenominator),
			mul(&denom, &denom, p.FeeDenominator),
			mulDiv(&ownerFee, amountIn, &share, &denom),
			sub(&fee, &fee, &ownerFee),
		); err != nil {
			return nil, err
		}
	}

	var balance0Adjusted, balance1Adjusted uint256.Int
	// amountOut is below the reserve, checked above
	balance0Adjusted.Sub(&p.Info.Reserves[0], amountOut)
	if err := errors.Join(
		add(&balance1Adjusted, &p.Info.Reserves[1], amountIn),
		sub(&balance1Adjusted, &balance1Adjusted, &fee),
	); err != nil {
		return nil, err
	}

	if err := p.checkK(&balance0Adjusted, &balance1Adjusted); err != nil {
		return nil, err
	}

	return &pool.CalcAmtOutResult{
		TokenAmountOut: &pool.TokenAmt{
			Token:  tokenOut,
			Amount: *amountOut,
		},
		SwapInfo: SwapInfo{Fee: fee},
		Gas:      p.gas.Swap,
	}, nil
}

// checkK is the pair's `require(_k(balances) >= _k(reserves), 'CamelotPair: K')`.
func (p *PoolSimulator) checkK(balance0, balance1 *uint256.Int) error {
	if !p.StableSwap { // xy >= k; a product past 256 bits beats one that fits
		var kBefore, kAfter uint256.Int
		_, afterOverflow := kAfter.MulOverflow(balance0, balance1)
		if err := mul(&kBefore, &p.Info.Reserves[0], &p.Info.Reserves[1]); err != nil {
			return err
		} else if !afterOverflow && kAfter.Lt(&kBefore) {
			return ErrInvalidK
		}
		return nil
	}

	var kBefore, kAfter uint256.Int
	if err := errors.Join(
		p._k(&kBefore, &p.Info.Reserves[0], &p.Info.Reserves[1]),
		p._k(&kAfter, balance0, balance1),
	); err != nil {
		return err
	} else if kAfter.Lt(&kBefore) {
		return ErrInvalidK
	}
	return nil
}

// getAmountOut is zero when there is nothing to pay out.
func (p *PoolSimulator) getAmountOut(amountIn *uint256.Int, tokenIn string) (*uint256.Int, error) {
	var feePercent *uint256.Int

	if strings.EqualFold(tokenIn, p.Info.Tokens[0]) {
		feePercent = p.Token0FeePercent
	} else {
		feePercent = p.Token1FeePercent
	}

	return p._getAmountOut(amountIn, tokenIn, &p.Info.Reserves[0], &p.Info.Reserves[1], feePercent)
}

func (p *PoolSimulator) _getAmountOut(
	amountIn *uint256.Int,
	tokenIn string,
	_reserve0 *uint256.Int,
	_reserve1 *uint256.Int,
	feePercent *uint256.Int,
) (*uint256.Int, error) {
	isSwapFrom0To1 := strings.EqualFold(tokenIn, p.Info.Tokens[0])
	amountOut := new(uint256.Int)

	if p.StableSwap {
		var in, fee, xy, x, y uint256.Int
		if err := errors.Join(
			mulDiv(&fee, amountIn, feePercent, p.FeeDenominator),
			sub(&in, amountIn, &fee),
			p._k(&xy, _reserve0, _reserve1),
			mulDiv(&x, _reserve0, big256.BONE, p.PrecisionMultiplier0),
			mulDiv(&y, _reserve1, big256.BONE, p.PrecisionMultiplier1),
		); err != nil {
			return nil, err
		}

		reserveA, reserveB := &x, &y
		precisionIn, precisionOut := p.PrecisionMultiplier0, p.PrecisionMultiplier1
		if !isSwapFrom0To1 {
			reserveA, reserveB = &y, &x
			precisionIn, precisionOut = precisionOut, precisionIn
		}

		if err := errors.Join(
			mulDiv(&in, &in, big256.BONE, precisionIn),
			add(&in, &in, reserveA),
		); err != nil {
			return nil, err
		}

		newY, err := p._getY(&in, &xy, reserveB)
		if err != nil {
			return nil, err
		}
		if newY.Gt(reserveB) { // nothing to pay out
			return amountOut, nil
		}

		return amountOut, mulDiv(amountOut, newY.Sub(reserveB, newY), precisionOut, big256.BONE)
	}

	reserveA, reserveB := _reserve0, _reserve1
	if !isSwapFrom0To1 {
		reserveA, reserveB = _reserve1, _reserve0
	}

	var in, denominator uint256.Int
	if err := errors.Join(
		sub(&in, p.FeeDenominator, feePercent),
		mul(&in, amountIn, &in),
		mul(&denominator, reserveA, p.FeeDenominator),
		add(&denominator, &denominator, &in),
	); err != nil {
		return nil, err
	}

	return amountOut, mulDiv(amountOut, &in, reserveB, &denominator)
}

// _k is the stable curve's x3y+y3x over the balances scaled by their precision multipliers.
func (p *PoolSimulator) _k(z, balance0, balance1 *uint256.Int) error {
	var _x, _y, _a, _b, _c uint256.Int
	return errors.Join(
		mulDiv(&_x, balance0, big256.BONE, p.PrecisionMultiplier0),
		mulDiv(&_y, balance1, big256.BONE, p.PrecisionMultiplier1),
		mulDiv(&_a, &_x, &_y, big256.BONE),
		mulDiv(&_b, &_x, &_x, big256.BONE),
		mulDiv(&_c, &_y, &_y, big256.BONE),
		add(&_b, &_b, &_c),
		mulDiv(z, &_a, &_b, big256.BONE),
	)
}

func (p *PoolSimulator) _getY(x0, xy, y *uint256.Int) (*uint256.Int, error) {
	_y := new(uint256.Int).Set(y)

	var k, d, dy uint256.Int
	for range 255 {
		if err := errors.Join(_f(&k, x0, _y), _d(&d, x0, _y)); err != nil {
			return nil, err
		}

		// if k < xy { dy = (xy - k) * 1e18 / _d(x0, y); y+=dy; }
		// else      { dy = (k - xy) * 1e18 / _d(x0, y); y-=dy; }
		below := k.Lt(xy)
		if below {
			dy.Sub(xy, &k)
		} else {
			dy.Sub(&k, xy)
		}
		if err := mulDiv(&dy, &dy, big256.BONE, &d); err != nil {
			return nil, err
		}

		if below {
			if err := add(_y, _y, &dy); err != nil {
				return nil, err
			}
		} else if err := sub(_y, _y, &dy); err != nil {
			return nil, err
		}

		if dy.CmpUint64(1) <= 0 {
			return _y, nil
		}
	}

	return _y, nil
}
