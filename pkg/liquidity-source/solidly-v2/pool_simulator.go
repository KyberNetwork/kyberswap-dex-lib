package solidlyv2

import (
	"errors"
	"fmt"
	"slices"

	"github.com/KyberNetwork/blockchain-toolkit/number"
	"github.com/goccy/go-json"
	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	velodromev2 "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/velodrome-v2"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/big256"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/valueobject"
)

var (
	ErrPoolIsPaused             = errors.New("pool is paused")
	ErrInvalidAmountIn          = errors.New("invalid amountIn")
	ErrInvalidAmountOut         = errors.New("invalid amountOut")
	ErrInvalidReserve           = errors.New("invalid reserve")
	ErrInsufficientOutputAmount = errors.New("INSUFFICIENT_OUTPUT_AMOUNT")
	ErrInsufficientInputAmount  = errors.New("INSUFFICIENT_INPUT_AMOUNT")
	ErrInsufficientLiquidity    = errors.New("INSUFFICIENT_LIQUIDITY")
	ErrK                        = errors.New("K")
	ErrY                        = errors.New("!Y")
)

type (
	PoolSimulator struct {
		pool.Sim

		stable       bool
		decimals0    *uint256.Int
		decimals1    *uint256.Int
		feePrecision *uint256.Int

		isPaused bool
		fee      *uint256.Int
		keepsFee bool // the fee stays in the pair's reserves

		gas Gas
	}

	Gas struct {
		Swap int64
	}
)

var _ = pool.RegisterFactory0(DexType, NewPoolSimulator)

func NewPoolSimulator(entityPool entity.Pool) (*PoolSimulator, error) {
	var staticExtra velodromev2.PoolStaticExtra
	if err := json.Unmarshal([]byte(entityPool.StaticExtra), &staticExtra); err != nil {
		return nil, err
	}

	var extra velodromev2.PoolExtra
	if err := json.Unmarshal([]byte(entityPool.Extra), &extra); err != nil {
		return nil, err
	}

	sim, err := pool.SimFromEntity(entityPool)
	if err != nil {
		return nil, err
	}

	return &PoolSimulator{
		Sim: sim,

		stable:    staticExtra.Stable,
		decimals0: staticExtra.Decimal0,
		decimals1: staticExtra.Decimal1,

		isPaused: extra.IsPaused,

		feePrecision: uint256.NewInt(staticExtra.FeePrecision),
		fee:          uint256.NewInt(extra.Fee),
		keepsFee:     entityPool.Exchange == valueobject.ExchangeShadowLegacy,

		gas: defaultGas,
	}, nil
}

func (s *PoolSimulator) CalcAmtOut(params pool.CalcAmtOutParams) (*pool.CalcAmtOutResult, error) {
	if s.isPaused {
		return nil, ErrPoolIsPaused
	}

	amountIn := &params.TokenAmountIn.Amount

	// the pair's checked math reverts for a huge input, where these would wrap
	feeAmount, overflow := new(uint256.Int).MulOverflow(amountIn, s.fee)
	if overflow {
		return nil, ErrInvalidAmountIn
	}
	feeAmount.Div(feeAmount, s.feePrecision)
	amountInAfterFee := new(uint256.Int).Sub(amountIn, feeAmount)

	amountOut, err := s.getAmountOut(
		amountInAfterFee,
		params.TokenAmountIn.Token,
	)
	if err != nil {
		return nil, err
	}

	return &pool.CalcAmtOutResult{
		TokenAmountOut: &pool.TokenAmt{Token: params.TokenOut, Amount: *amountOut},
		SwapInfo:       velodromev2.SwapInfo{Fee: *feeAmount},
		Gas:            s.gas.Swap,
	}, nil
}

func (s *PoolSimulator) CalcAmtIn(params pool.CalcAmtInParams) (*pool.CalcAmtInResult, error) {
	if s.isPaused {
		return nil, ErrPoolIsPaused
	}

	amountIn, err := s.getAmountIn(
		&params.TokenAmountOut.Amount,
		params.TokenAmountOut.Token,
	)
	if err != nil {
		return nil, err
	}

	var fee uint256.Int
	fee.MulDivOverflow(amountIn, s.fee, s.feePrecision)

	return &pool.CalcAmtInResult{
		TokenAmountIn: &pool.TokenAmt{Token: params.TokenIn, Amount: *amountIn},
		SwapInfo:      velodromev2.SwapInfo{Fee: fee},
		Gas:           s.gas.Swap,
	}, nil
}

func (s *PoolSimulator) UpdateState(params pool.UpdateStateParams) {
	indexIn := s.GetTokenIndex(params.TokenAmountIn.Token)
	indexOut := s.GetTokenIndex(params.TokenAmountOut.Token)
	if indexIn < 0 || indexOut < 0 {
		return
	}
	si, _ := params.SwapInfo.(velodromev2.SwapInfo)
	s.Info.Reserves[indexIn].Add(&s.Info.Reserves[indexIn], &params.TokenAmountIn.Amount)
	// cannot wrap for a quoted swap: the fee is a fraction of the input, and the output is at most the reserve
	if !s.keepsFee {
		s.Info.Reserves[indexIn].Sub(&s.Info.Reserves[indexIn], &si.Fee)
	}
	s.Info.Reserves[indexOut].Sub(&s.Info.Reserves[indexOut], &params.TokenAmountOut.Amount)
}

func (s *PoolSimulator) GetMetaInfo(_ string, _ string) any {
	return velodromev2.PoolMeta{
		Fee:          s.fee.Uint64(),
		FeePrecision: s.feePrecision.Uint64(),
		BlockNumber:  s.Info.BlockNumber,
	}
}

func (p *PoolSimulator) CloneState() pool.IPoolSim {
	cloned := *p
	cloned.Info.Reserves = slices.Clone(p.Info.Reserves)
	return &cloned
}

func (s *PoolSimulator) getAmountOut(
	amountIn *uint256.Int,
	tokenIn string,
) (*uint256.Int, error) {
	reserve0, reserve1 := &s.Info.Reserves[0], &s.Info.Reserves[1]

	amountOut, err := s._getAmountOut(amountIn, tokenIn, reserve0, reserve1)
	if err != nil {
		return nil, err
	}

	if amountOut.Cmp(number.Zero) <= 0 {
		return nil, ErrInsufficientOutputAmount
	}

	if tokenIn == s.Info.Tokens[0] && !amountOut.Lt(reserve1) {
		return nil, ErrInsufficientLiquidity
	}

	if tokenIn == s.Info.Tokens[1] && !amountOut.Lt(reserve0) {
		return nil, ErrInsufficientLiquidity
	}

	var balance0, balance1 *uint256.Int
	if tokenIn == s.Info.Tokens[0] {
		balance0 = new(uint256.Int).Add(reserve0, amountIn)
		balance1 = new(uint256.Int).Sub(reserve1, amountOut)
	} else {
		balance0 = new(uint256.Int).Sub(reserve0, amountOut)
		balance1 = new(uint256.Int).Add(reserve1, amountIn)
	}

	if s._k(balance0, balance1).Cmp(s._k(reserve0, reserve1)) < 0 {
		return nil, ErrK
	}

	return amountOut, nil
}

func (s *PoolSimulator) _getAmountOut(
	amountIn *uint256.Int,
	tokenIn string,
	_reserve0 *uint256.Int,
	_reserve1 *uint256.Int,
) (*uint256.Int, error) {
	if s.stable {
		xy := s._k(_reserve0, _reserve1)
		_reserve0 = new(uint256.Int).Div(new(uint256.Int).Mul(_reserve0, number.Number_1e18), s.decimals0)
		_reserve1 = new(uint256.Int).Div(new(uint256.Int).Mul(_reserve1, number.Number_1e18), s.decimals1)

		if tokenIn == s.Info.Tokens[0] {
			x0, err := stableX0(amountIn, s.decimals0, _reserve0, _reserve1)
			if err != nil {
				return nil, err
			}
			y, err := s._get_y(x0, xy, _reserve1)
			if err != nil {
				return nil, err
			}

			y = new(uint256.Int).Sub(_reserve1, y)

			return new(uint256.Int).Div(new(uint256.Int).Mul(y, s.decimals1), number.Number_1e18), nil
		}

		x0, err := stableX0(amountIn, s.decimals1, _reserve1, _reserve0)
		if err != nil {
			return nil, err
		}
		y, err := s._get_y(x0, xy, _reserve0)
		if err != nil {
			return nil, err
		}

		y = new(uint256.Int).Sub(_reserve0, y)
		return new(uint256.Int).Div(new(uint256.Int).Mul(y, s.decimals0), number.Number_1e18), nil
	}

	if tokenIn != s.Info.Tokens[0] {
		_reserve0, _reserve1 = _reserve1, _reserve0
	}

	numerator, overflow := new(uint256.Int).MulOverflow(amountIn, _reserve1)
	if overflow {
		return nil, ErrInvalidAmountIn
	}

	return numerator.Div(numerator, new(uint256.Int).Add(_reserve0, amountIn)), nil
}

// stableX0 is amountIn scaled to 1e18 plus reserveIn, an error where the pair's checked curve math would revert.
func stableX0(amountIn, decimals, reserveIn, reserveOut *uint256.Int) (*uint256.Int, error) {
	x0, overflow := new(uint256.Int).MulOverflow(amountIn, number.Number_1e18)
	if overflow {
		return nil, ErrInvalidAmountIn
	}
	x0.Div(x0, decimals)
	if _, overflow = x0.AddOverflow(x0, reserveIn); overflow || velodromev2.CurveOverflows(x0, reserveOut) {
		return nil, ErrInvalidAmountIn
	}
	return x0, nil
}

// getAmountIn returns an amount in the pair accepts for amountOut: it needs amountOut below the reserve, and the
// curve not to decrease once the fee of the input has left the pair.
func (s *PoolSimulator) getAmountIn(
	amountOut *uint256.Int,
	tokenOut string,
) (*uint256.Int, error) {
	reserve0, reserve1 := &s.Info.Reserves[0], &s.Info.Reserves[1]
	indexIn, indexOut, reserveOut := 1, 0, reserve0
	if tokenOut == s.Info.Tokens[1] {
		indexIn, indexOut, reserveOut = 0, 1, reserve1
	}

	if amountOut.IsZero() {
		return nil, ErrInsufficientOutputAmount
	}
	if !amountOut.Lt(reserveOut) {
		return nil, ErrInsufficientLiquidity
	}

	amountIn, err := s._getAmountIn(amountOut, tokenOut, reserve0, reserve1)
	if err != nil {
		return nil, err
	}

	err = velodromev2.CoverAmountIn(amountIn, func(amountIn *uint256.Int) bool {
		var fee, net uint256.Int
		if _, overflow := fee.MulOverflow(amountIn, s.fee); overflow {
			return false
		}
		net.Sub(amountIn, fee.Div(&fee, s.feePrecision))
		out, err := s.getAmountOut(&net, s.Info.Tokens[indexIn])
		if err == nil {
			return !out.Lt(amountOut)
		}
		// where the forward quote cannot price it, the pair only checks the curve
		return !errors.Is(err, ErrInvalidAmountIn) && s.keepsK(&net, amountOut, indexIn, indexOut)
	})
	if err != nil {
		return nil, err
	}

	return amountIn, nil
}

// keepsK is the pair's K check for a swap adding netIn (the input less its fee) and taking amountOut.
func (s *PoolSimulator) keepsK(netIn, amountOut *uint256.Int, indexIn, indexOut int) bool {
	var balances [2]uint256.Int
	if _, overflow := balances[indexIn].AddOverflow(&s.Info.Reserves[indexIn], netIn); overflow {
		return false
	}
	balances[indexOut].Sub(&s.Info.Reserves[indexOut], amountOut)
	return !s._k(&balances[0], &balances[1]).Lt(s._k(&s.Info.Reserves[0], &s.Info.Reserves[1]))
}

func (s *PoolSimulator) _getAmountIn(
	amountOut *uint256.Int,
	tokenOut string,
	_reserve0 *uint256.Int,
	_reserve1 *uint256.Int,
) (amountIn *uint256.Int, err error) {
	if s.stable {
		xy := s._k(_reserve0, _reserve1)
		var tmp uint256.Int
		_reserve0 = big256.MulDivDown(new(uint256.Int), _reserve0, number.Number_1e18, s.decimals0)
		_reserve1 = big256.MulDivDown(new(uint256.Int), _reserve1, number.Number_1e18, s.decimals1)

		if tokenOut == s.Info.Tokens[0] {
			amountOutScaled := big256.MulDivUp(&tmp, amountOut, number.Number_1e18, s.decimals0)
			newReserve0 := amountOutScaled.Sub(_reserve0, amountOutScaled)
			x, err := s._get_y(newReserve0, xy, _reserve1)
			if err != nil {
				return nil, err
			}
			if amountIn = x; x.Lt(_reserve1) {
				x.Clear()
			} else {
				x.Sub(x, _reserve1)
			}
			tmp.Sub(s.feePrecision, s.fee)
			amountIn = big256.MulDivUp(&tmp, amountIn, s.feePrecision, &tmp)
			return big256.MulWadUp(&tmp, amountIn, s.decimals1), nil
		}

		amountOutScaled := big256.MulDivUp(&tmp, amountOut, number.Number_1e18, s.decimals1)
		newReserve1 := amountOutScaled.Sub(_reserve1, amountOutScaled)
		x, err := s._get_y(newReserve1, xy, _reserve0)
		if err != nil {
			return nil, err
		}
		if amountIn = x; x.Lt(_reserve0) {
			x.Clear()
		} else {
			x.Sub(x, _reserve0)
		}
		tmp.Sub(s.feePrecision, s.fee)
		amountIn = big256.MulDivUp(&tmp, amountIn, s.feePrecision, &tmp)
		return big256.MulWadUp(&tmp, amountIn, s.decimals0), nil
	}

	defer func() {
		if r := recover(); r != nil {
			if recoveredError, ok := r.(error); ok {
				err = recoveredError
			} else {
				err = fmt.Errorf("unexpected panic: %v", r)
			}
		}
	}()

	var reserveIn, reserveOut *uint256.Int
	if tokenOut == s.Info.Tokens[0] {
		reserveIn = _reserve1
		reserveOut = _reserve0
	} else {
		reserveIn = _reserve0
		reserveOut = _reserve1
	}

	numerator := velodromev2.SafeMul(
		velodromev2.SafeMul(reserveIn, amountOut),
		s.feePrecision,
	)
	denominator := velodromev2.SafeMul(
		velodromev2.SafeSub(reserveOut, amountOut),
		velodromev2.SafeSub(s.feePrecision, s.fee),
	)

	return velodromev2.SafeAdd(new(uint256.Int).Div(numerator, denominator), number.Number_1), nil
}

func (s *PoolSimulator) _k(x *uint256.Int, y *uint256.Int) *uint256.Int {
	if s.stable {
		_x := new(uint256.Int).Div(new(uint256.Int).Mul(x, number.Number_1e18), s.decimals0)
		_y := new(uint256.Int).Div(new(uint256.Int).Mul(y, number.Number_1e18), s.decimals1)
		_a := new(uint256.Int).Div(new(uint256.Int).Mul(_x, _y), number.Number_1e18)
		_b := new(uint256.Int).Add(
			new(uint256.Int).Div(
				new(uint256.Int).Mul(_x, _x),
				number.Number_1e18,
			),
			new(uint256.Int).Div(
				new(uint256.Int).Mul(_y, _y),
				number.Number_1e18,
			),
		)
		return new(uint256.Int).Div(new(uint256.Int).Mul(_a, _b), number.Number_1e18)
	}

	return new(uint256.Int).Mul(x, y)
}

func (s *PoolSimulator) _get_y(x0 *uint256.Int, xy *uint256.Int, y *uint256.Int) (*uint256.Int, error) {
	for range 255 {
		k := _f(x0, y)

		if k.Cmp(xy) < 0 {
			dy := new(uint256.Int).Div(
				new(uint256.Int).Mul(new(uint256.Int).Sub(xy, k), number.Number_1e18),
				_d(x0, y),
			)

			if dy.Cmp(number.Zero) == 0 {
				if k.Cmp(xy) == 0 {
					return y, nil
				}

				if s._k(x0, new(uint256.Int).Add(y, number.Number_1)).Cmp(xy) > 0 {
					return new(uint256.Int).Add(y, number.Number_1), nil
				}

				dy = number.Number_1
			}

			y = new(uint256.Int).Add(y, dy)
		} else {
			dy := new(uint256.Int).Div(
				new(uint256.Int).Mul(new(uint256.Int).Sub(k, xy), number.Number_1e18),
				_d(x0, y),
			)

			if dy.Cmp(number.Zero) == 0 {
				if k.Cmp(xy) == 0 || _f(x0, new(uint256.Int).Sub(y, number.Number_1)).Cmp(xy) < 0 {
					return y, nil
				}

				dy = number.Number_1
			}

			y = new(uint256.Int).Sub(y, dy)
		}
	}

	return nil, ErrY
}

func _f(x0 *uint256.Int, y *uint256.Int) *uint256.Int {
	_a := new(uint256.Int).Div(new(uint256.Int).Mul(x0, y), number.Number_1e18)
	_b := new(uint256.Int).Add(
		new(uint256.Int).Div(
			new(uint256.Int).Mul(x0, x0),
			number.Number_1e18,
		),
		new(uint256.Int).Div(
			new(uint256.Int).Mul(y, y),
			number.Number_1e18,
		),
	)
	return new(uint256.Int).Div(new(uint256.Int).Mul(_a, _b), number.Number_1e18)
}

func _d(x0 *uint256.Int, y *uint256.Int) *uint256.Int {
	return new(uint256.Int).Add(
		new(uint256.Int).Div(
			new(uint256.Int).Mul(
				number.Number_3,
				new(uint256.Int).Mul(
					x0,
					new(uint256.Int).Div(new(uint256.Int).Mul(y, y), number.Number_1e18),
				),
			),
			number.Number_1e18,
		),
		new(uint256.Int).Mul(
			new(uint256.Int).Div(new(uint256.Int).Mul(x0, x0), number.Number_1e18),
			new(uint256.Int).Div(x0, number.Number_1e18),
		),
	)
}
