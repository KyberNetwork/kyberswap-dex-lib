package velodromev1

import (
	"errors"
	"slices"

	"github.com/goccy/go-json"
	"github.com/holiman/uint256"
	"github.com/samber/lo"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	velodromev2 "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/velodrome-v2"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/big256"
)

type PoolSimulator struct {
	pool.Sim

	isPaused     bool
	stable       bool
	fee          *uint256.Int
	feePrecision *uint256.Int
	feeKept      uint64 // percentage of the fee that stays in the pair, see PoolExtra.FeeKept
	reserves     []*uint256.Int
	decimals     []*uint256.Int
	gas          int64

	// balances is balanceOf(pair) of each token (nil when unknown), see PoolExtra.Balance0.
	balances []*uint256.Int
}

var _ = pool.RegisterFactory0(DexType, NewPoolSimulator)

func NewPoolSimulator(entityPool entity.Pool) (*PoolSimulator, error) {
	var extra PoolExtra
	if err := json.Unmarshal([]byte(entityPool.Extra), &extra); err != nil {
		return nil, err
	}

	var staticExtra PoolStaticExtra
	if err := json.Unmarshal([]byte(entityPool.StaticExtra), &staticExtra); err != nil {
		return nil, err
	}

	reserves := make([]*uint256.Int, len(entityPool.Reserves))
	decimals := make([]*uint256.Int, len(entityPool.Tokens))
	for i, reserveStr := range entityPool.Reserves {
		token := entityPool.Tokens[i]
		var err error
		if reserves[i], err = big256.NewUint256(reserveStr); err != nil {
			return nil, ErrInvalidReserve
		}
		decimals[i] = big256.TenPow(token.Decimals)
	}

	var balances []*uint256.Int
	if extra.Balance0 != nil && extra.Balance1 != nil && len(reserves) == 2 {
		balances = []*uint256.Int{extra.Balance0, extra.Balance1}
	}

	sim, err := pool.SimFromEntity(entityPool)
	if err != nil {
		return nil, err
	}

	return &PoolSimulator{
		Sim:          sim,
		isPaused:     extra.IsPaused,
		stable:       staticExtra.Stable,
		fee:          uint256.NewInt(extra.Fee),
		feePrecision: uint256.NewInt(staticExtra.FeePrecision),
		feeKept:      min(uint64(extra.FeeKept), 100),
		reserves:     reserves,
		decimals:     decimals,
		gas:          lo.CoalesceOrEmpty(staticExtra.Gas, defaultGas+extraGasByExchange[entityPool.Exchange]),
		balances:     balances,
	}, nil
}

func (p *PoolSimulator) CalcAmtOut(params pool.CalcAmtOutParams) (*pool.CalcAmtOutResult, error) {
	if p.isPaused {
		return nil, ErrPoolIsPaused
	}
	tokenAmountIn, tokenOut := params.TokenAmountIn, params.TokenOut
	indexIn, indexOut := p.GetTokenIndex(tokenAmountIn.Token), p.GetTokenIndex(tokenOut)
	if indexIn < 0 || indexOut < 0 {
		return nil, ErrInvalidToken
	}

	amountIn := &tokenAmountIn.Amount

	// The executor quotes from the amount the pair credits (balanceIn + sent - reserveIn), not from the amount sent;
	// so does this when the balances are known. The reported fee is taken on that credited amount, as getAmountOut does.
	credited := amountIn
	if p.creditsBalanceDelta() {
		var creditedAmount uint256.Int
		if err := p.credit(&creditedAmount, indexIn, amountIn); err != nil {
			return nil, err
		}
		credited = &creditedAmount
	}
	var feeAmount uint256.Int
	feeAmount.MulDivOverflow(credited, p.fee, p.feePrecision)
	var amountInAfterFee uint256.Int
	amountInAfterFee.Sub(credited, &feeAmount)

	amountOut, err := p.getAmountOut(&amountInAfterFee, indexIn, indexOut)
	if err != nil {
		return nil, err
	} else if amountOut.Sign() <= 0 {
		return nil, ErrInsufficientOutputAmount
	} else if !amountOut.Lt(p.reserves[indexOut]) {
		return nil, ErrInsufficientLiquidity
	}

	swapInfo, err := p.checkSwap(indexIn, indexOut, amountIn, amountOut, &feeAmount)
	if err != nil {
		return nil, err
	}

	return &pool.CalcAmtOutResult{
		TokenAmountOut: &pool.TokenAmt{Token: tokenOut, Amount: *amountOut},
		Gas:            p.gas,
		SwapInfo:       swapInfo,
	}, nil
}

func (p *PoolSimulator) CalcAmtIn(params pool.CalcAmtInParams) (*pool.CalcAmtInResult, error) {
	if p.isPaused {
		return nil, ErrPoolIsPaused
	}
	tokenAmountOut, tokenIn := params.TokenAmountOut, params.TokenIn
	indexIn, indexOut := p.GetTokenIndex(tokenIn), p.GetTokenIndex(tokenAmountOut.Token)
	if indexIn < 0 || indexOut < 0 {
		return nil, ErrInvalidToken
	}

	amountOut := &tokenAmountOut.Amount
	if amountOut.IsZero() {
		return nil, ErrInsufficientOutputAmount
	}
	if !amountOut.Lt(p.reserves[indexOut]) {
		return nil, ErrInsufficientLiquidity
	}

	// getAmountIn finds the amount the pair has to credit; the router sends that amount less what the pair already
	// credits (balanceIn - reserveIn), when the balances are known
	amountIn, err := p.getAmountIn(amountOut, indexIn, indexOut)
	if err != nil {
		return nil, err
	} else if amountIn.Sign() <= 0 {
		return nil, ErrInsufficientInputAmount
	}
	if p.creditsBalanceDelta() {
		if err = p.sendFor(amountIn, indexIn); err != nil {
			return nil, err
		}
	}

	// the pair moves the fee of the amount it credits out; without the balances that is amountIn
	var fee uint256.Int
	fee.MulDivOverflow(amountIn, p.fee, p.feePrecision)
	swapInfo, err := p.checkSwap(indexIn, indexOut, amountIn, amountOut, &fee)
	if err != nil {
		return nil, err
	}

	return &pool.CalcAmtInResult{
		TokenAmountIn: &pool.TokenAmt{Token: params.TokenIn, Amount: *amountIn},
		Gas:           p.gas,
		SwapInfo:      swapInfo,
	}, nil
}

func (p *PoolSimulator) CloneState() pool.IPoolSim {
	cloned := *p
	cloned.reserves = slices.Clone(p.reserves)
	cloned.balances = slices.Clone(p.balances)
	return &cloned
}

func (p *PoolSimulator) UpdateState(params pool.UpdateStateParams) {
	indexIn := p.GetTokenIndex(params.TokenAmountIn.Token)
	indexOut := p.GetTokenIndex(params.TokenAmountOut.Token)
	if indexIn < 0 || indexOut < 0 {
		return
	}
	amtIn, amtOut := params.TokenAmountIn.Amount.Clone(), params.TokenAmountOut.Amount.Clone()
	if p.balances != nil {
		// the pair syncs its reserves to the balances at the end of swap
		if info, ok := params.SwapInfo.(SwapInfo); ok {
			p.setBalances(&info.NewBalance0, &info.NewBalance1)
			return
		}
		// no usable SwapInfo (a result that did not come from this pool's CalcAmtOut/CalcAmtIn): swap again
		if post, err := p.swap(indexIn, indexOut, amtIn, amtOut); err == nil {
			p.setBalances(&post[0], &post[1])
			return
		}
		p.balances = nil // not a swap the pair accepts: stop trusting the balances and update as without them
	}
	if info, ok := params.SwapInfo.(FeeSwapInfo); ok {
		amtIn.Sub(amtIn, &info.Fee) // cannot wrap: it is a fraction of the input
	}
	p.reserves[indexIn] = amtIn.Add(p.reserves[indexIn], amtIn)
	// cannot wrap for a quoted swap: the quote refuses an amountOut not below the reserve
	p.reserves[indexOut] = amtOut.Sub(p.reserves[indexOut], amtOut)
}

// setBalances stores the balances after a swap as both the balances and the reserves (the pair syncs them), as copies
// so that the caller's values are not shared with the state.
func (p *PoolSimulator) setBalances(balance0, balance1 *uint256.Int) {
	p.reserves = []*uint256.Int{balance0.Clone(), balance1.Clone()}
	p.balances = []*uint256.Int{balance0.Clone(), balance1.Clone()}
}

func (p *PoolSimulator) GetMetaInfo(_ string, _ string) any {
	exchange := p.GetExchange()
	return PoolMeta{
		Fee:             p.fee.Uint64(),
		FeePrecision:    p.feePrecision.Uint64(),
		Stable:          p.stable,
		ApprovalAddress: routerAddressByExchange[exchange],
		BlockNumber:     p.Info.BlockNumber,
	}
}

// creditsBalanceDelta tells whether the executor credits the pair with balanceIn + sent - reserveIn: it does for every
// exchange it swaps with directly (executeVelodrome, executeSolidlyV2, executeMetadex: amountIn =
// balanceOf(pair) - reserveIn after the transfer). The exchanges that swap through their own router (the ones with a
// router address) quote from the amount sent. Without the balances nothing is known to credit.
func (p *PoolSimulator) creditsBalanceDelta() bool {
	if p.balances == nil {
		return false
	}
	_, viaRouter := routerAddressByExchange[p.Info.Exchange]
	return !viaRouter
}

// credit sets credited to what the executor's pair is credited when the router sends sent:
// balanceIn + sent - reserveIn. The executor subtracts without a check, so a result below zero would wrap and
// the swap would revert; a zero is rejected by the pair. The caller checks that the balances are known.
func (p *PoolSimulator) credit(credited *uint256.Int, indexIn int, sent *uint256.Int) error {
	if _, overflow := credited.AddOverflow(p.balances[indexIn], sent); overflow {
		return ErrInvalidAmountIn
	} else if _, underflow := credited.SubOverflow(credited, p.reserves[indexIn]); underflow || credited.IsZero() {
		return ErrInsufficientInputAmount
	}
	return nil
}

// sendFor turns the amount to be credited, in place, into the amount the router has to send: the credited amount
// less the surplus of the pair on the input side (balanceIn - reserveIn), or plus its deficit. It is the inverse of
// credit. The caller checks that the balances are known.
func (p *PoolSimulator) sendFor(amount *uint256.Int, indexIn int) error {
	balanceIn, reserveIn := p.balances[indexIn], p.reserves[indexIn]
	if balanceIn.Lt(reserveIn) {
		var deficit uint256.Int
		if _, overflow := amount.AddOverflow(amount, deficit.Sub(reserveIn, balanceIn)); overflow {
			return ErrInvalidAmountIn
		}
		return nil
	}
	var surplus uint256.Int
	surplus.Sub(balanceIn, reserveIn)
	if !amount.Gt(&surplus) { // the pair already credits that much: nothing is left to send
		return ErrInsufficientInputAmount
	}
	amount.Sub(amount, &surplus)
	return nil
}

// checkSwap runs swap when the balances are known and returns the SwapInfo UpdateState needs. When the balances are
// unknown UpdateState needs the fee instead, so it returns a FeeSwapInfo.
func (p *PoolSimulator) checkSwap(indexIn, indexOut int, amountIn, amountOut *uint256.Int, fee *uint256.Int) (any, error) {
	if p.balances == nil {
		return FeeSwapInfo{Fee: p.leavingFee(fee)}, nil
	}
	post, err := p.swap(indexIn, indexOut, amountIn, amountOut)
	if err != nil {
		return nil, err
	}
	return SwapInfo{NewBalance0: post[0], NewBalance1: post[1], fee: *fee}, nil
}

// swap mirrors the checks of DystPair.swap after the quote: the pair pays amountOut out of its balance, then takes
// as input whatever its balances hold above the reserves (this is how a donation, or a deficit, changes what the
// swapper is credited), moves the fee of the input out of the pair, and requires the curve not to decrease. It
// returns the balances after the swap, which the pair stores as its new reserves. amountIn is the amount the router
// sent to the pair (what the pair credits for it is derived here, from the balances); amountOut was quoted from the
// reserves and the credited amount. The caller checks that the balances are known.
// The results are values on the stack: this runs on every quote.
func (p *PoolSimulator) swap(indexIn, indexOut int, amountIn, amountOut *uint256.Int) (post [2]uint256.Int, err error) {
	reserveOut := p.reserves[indexOut]
	// require(amount0Out < _reserve0 && amount1Out < _reserve1)
	if !amountOut.Lt(reserveOut) {
		return post, ErrInsufficientLiquidity
	}
	// safeTransfer(to, amountOut)
	if p.balances[indexOut].Lt(amountOut) {
		return post, ErrInsufficientBalance
	}

	// the router has sent amountIn before the swap
	if _, overflow := post[indexIn].AddOverflow(p.balances[indexIn], amountIn); overflow {
		return post, ErrInvalidAmountIn
	}
	post[indexOut].Sub(p.balances[indexOut], amountOut)

	// amountXIn = balanceX > reserveX - amountXOut ? balanceX - (reserveX - amountXOut) : 0
	var reservesAfterOut, credited [2]uint256.Int
	reservesAfterOut[0].Set(p.reserves[0])
	reservesAfterOut[1].Set(p.reserves[1])
	reservesAfterOut[indexOut].Sub(reserveOut, amountOut)
	for i := range post {
		if post[i].Gt(&reservesAfterOut[i]) {
			credited[i].Sub(&post[i], &reservesAfterOut[i])
		}
	}
	// require(amount0In > 0 || amount1In > 0)
	if credited[0].IsZero() && credited[1].IsZero() {
		return post, ErrInsufficientInputAmount
	}

	// _update0/_update1 move the fee of the input out of the pair (to the treasury and the fees contract)
	var fees [2]uint256.Int
	for i := range post {
		fees[i].MulDivOverflow(&credited[i], p.fee, p.feePrecision)
		post[i].Sub(&post[i], &fees[i])
	}

	// require(_k(balance0, balance1) >= _k(reserve0, reserve1))
	if p._k(&post[0], &post[1]).Lt(p._k(p.reserves[0], p.reserves[1])) {
		return post, ErrK
	}
	// the pairs that keep all of the fee check the curve without it, and it is in the reserves they store
	for i := range post {
		leaving := p.leavingFee(&fees[i])
		post[i].Add(&post[i], fees[i].Sub(&fees[i], &leaving))
	}
	return post, nil
}

// leavingFee is the part of fee that leaves the pair, rounded down as the pair does.
func (p *PoolSimulator) leavingFee(fee *uint256.Int) (leaving uint256.Int) {
	if p.feeKept == 0 {
		return *fee
	}
	leaving.MulDivOverflow(fee, uint256.NewInt(100-p.feeKept), big256.U100)
	return leaving
}

func (p *PoolSimulator) getAmountOut(amountIn *uint256.Int, indexIn, indexOut int) (*uint256.Int, error) {
	if p.stable {
		xy := p._k(p.reserves[0], p.reserves[1])
		decimalsA, decimalsB := p.decimals[indexIn], p.decimals[indexOut]
		var _reserveIn, _reserveOut uint256.Int
		_reserveIn.Div(_reserveIn.Mul(p.reserves[indexIn], big256.BONE), decimalsA)
		_reserveOut.Div(_reserveOut.Mul(p.reserves[indexOut], big256.BONE), decimalsB)

		// the pair's checked math reverts for a huge input, where these would wrap
		amountIn, overflow := new(uint256.Int).MulOverflow(amountIn, big256.BONE)
		if overflow {
			return nil, ErrInvalidAmountIn
		}
		amountIn.Div(amountIn, decimalsA)
		if _, overflow = _reserveIn.AddOverflow(amountIn, &_reserveIn); overflow ||
			velodromev2.CurveOverflows(&_reserveIn, &_reserveOut) {
			return nil, ErrInvalidAmountIn
		}
		y, err := p._get_y(&_reserveIn, xy, &_reserveOut)
		if err != nil {
			return nil, err
		}
		y = y.Sub(&_reserveOut, y)

		return y.Div(y.Mul(y, decimalsB), big256.BONE), nil
	}

	var amountOut uint256.Int
	amountOut.MulDivOverflow(amountIn, p.reserves[indexOut], amountOut.Add(p.reserves[indexIn], amountIn))
	return &amountOut, nil
}

func (p *PoolSimulator) getAmountIn(amountOut *uint256.Int, indexIn, indexOut int) (*uint256.Int, error) {
	if p.stable {
		xy := p._k(p.reserves[0], p.reserves[1])
		decimalsA, decimalsB := p.decimals[indexIn], p.decimals[indexOut]
		var _reserveIn, _reserveOut uint256.Int
		_reserveIn.Div(_reserveIn.Mul(p.reserves[indexIn], big256.BONE), decimalsA)
		_reserveOut.Div(_reserveOut.Mul(p.reserves[indexOut], big256.BONE), decimalsB)

		var tmp uint256.Int
		amountOutScaled := tmp.Mul(amountOut, big256.BONE)
		amountOutScaled.Div(amountOutScaled, decimalsB)

		y, err := p._get_y(_reserveOut.Sub(&_reserveOut, amountOutScaled), xy, &_reserveIn)
		if err != nil {
			return nil, err
		}
		x := y.Sub(y, &_reserveIn)

		result := x.Div(x.Mul(x, decimalsA), big256.BONE)

		amountIn := big256.MulDivUp(result, result, p.feePrecision, tmp.Sub(p.feePrecision, p.fee))
		return amountIn, p.cover(amountIn, amountOut, indexIn, indexOut)
	}

	var tmp1, tmp2 uint256.Int
	tmp2.Mul(tmp1.Sub(p.reserves[indexOut], amountOut), tmp2.Sub(p.feePrecision, p.fee))
	amountIn := big256.MulDivUp(new(uint256.Int), tmp1.Mul(p.reserves[indexIn], amountOut), p.feePrecision, &tmp2)
	return amountIn, p.cover(amountIn, amountOut, indexIn, indexOut)
}

// cover raises amountIn until the pair's curve does not decrease once the fee of the input has left the pair, and the
// forward quote, where it can price amountIn, gives amountOut.
func (p *PoolSimulator) cover(amountIn, amountOut *uint256.Int, indexIn, indexOut int) error {
	return velodromev2.CoverAmountIn(amountIn, func(amountIn *uint256.Int) bool {
		var fee, net uint256.Int
		fee.MulDivOverflow(amountIn, p.fee, p.feePrecision)
		net.Sub(amountIn, &fee)
		out, err := p.getAmountOut(&net, indexIn, indexOut)
		if err == nil && out.Lt(amountOut) {
			return false
		}
		var balances [2]uint256.Int
		if errors.Is(err, ErrInvalidAmountIn) {
			return false
		} else if _, overflow := balances[indexIn].AddOverflow(p.reserves[indexIn], &net); overflow {
			return false
		}
		balances[indexOut].Sub(p.reserves[indexOut], amountOut)
		return !p._k(&balances[0], &balances[1]).Lt(p._k(p.reserves[0], p.reserves[1]))
	})
}

func (p *PoolSimulator) _k(x *uint256.Int, y *uint256.Int) *uint256.Int {
	if p.stable {
		var _x, _y, _a uint256.Int
		_x.Div(_x.Mul(x, big256.BONE), p.decimals[0])
		_y.Div(_y.Mul(y, big256.BONE), p.decimals[1])
		_a.Div(_a.Mul(&_x, &_y), big256.BONE)
		_b := _x.Add(
			_x.Div(
				_x.Mul(&_x, &_x),
				big256.BONE,
			),
			_y.Div(
				_y.Mul(&_y, &_y),
				big256.BONE,
			),
		)
		return _a.Div(_a.Mul(&_a, _b), big256.BONE)
	}

	return new(uint256.Int).Mul(x, y)
}

func (p *PoolSimulator) _get_y(x0 *uint256.Int, xy *uint256.Int, y *uint256.Int) (*uint256.Int, error) {
	var dy uint256.Int
	y = y.Clone()
	for range 255 {
		k := p._f(x0, y)

		if k.Lt(xy) {
			dy.Div(
				dy.Mul(dy.Sub(xy, k), big256.BONE),
				_d(x0, y),
			)
			y.Add(y, &dy)
		} else {
			dy.Div(
				dy.Mul(dy.Sub(k, xy), big256.BONE),
				_d(x0, y),
			)
			y.Sub(y, &dy)
		}

		if dy.CmpUint64(1) <= 0 {
			return y, nil
		}
	}

	return y, nil
}

// _fSolidly is the f(x0, y) = x0*y^3 + x0^3*y of the Solidly pair (velodrome v1, dystopia) with its roundings:
// x0*(y*y/1e18*y/1e18)/1e18 + (x0*x0/1e18*x0/1e18)*y/1e18. It is not the form _k uses, ((x*y)*(x*x+y*y)); the two
// round differently, which is a few wei apart for a stable pair that is far from balanced.
func _fSolidly(x0 *uint256.Int, y *uint256.Int) *uint256.Int {
	var a, b, c uint256.Int
	a.Div(a.Mul(y, y), big256.BONE)
	a.Div(a.Mul(&a, y), big256.BONE)
	a.Div(a.Mul(&a, x0), big256.BONE)
	b.Div(b.Mul(x0, x0), big256.BONE)
	b.Div(b.Mul(&b, x0), big256.BONE)
	c.Div(c.Mul(&b, y), big256.BONE)
	return a.Add(&a, &c)
}

// _fK is f written like _k: (x0*y)*(x0*x0+y*y). The Velodrome v2 / Aerodrome pair iterates on it.
func _fK(x0 *uint256.Int, y *uint256.Int) *uint256.Int {
	var _a, _b uint256.Int
	_b.Add(
		_a.Div(
			_a.Mul(x0, x0),
			big256.BONE,
		),
		_b.Div(
			_b.Mul(y, y),
			big256.BONE,
		),
	)
	_a.Div(_a.Mul(x0, y), big256.BONE)
	return _a.Div(_a.Mul(&_a, &_b), big256.BONE)
}

// _f is the f of the exchange's pair: the Solidly form for the exchanges checked against the pair on-chain
// (solidlyCurveExchanges), _k's form for every other one.
func (p *PoolSimulator) _f(x0 *uint256.Int, y *uint256.Int) *uint256.Int {
	if _, ok := solidlyCurveExchanges[p.Info.Exchange]; ok {
		return _fSolidly(x0, y)
	}
	return _fK(x0, y)
}

func _d(x0 *uint256.Int, y *uint256.Int) *uint256.Int {
	var a, b uint256.Int
	return a.Add(
		a.Div(
			a.Mul(
				a.Mul(
					big256.U3,
					x0,
				),
				b.Div(b.Mul(y, y), big256.BONE),
			),
			big256.BONE,
		),
		b.Div(
			b.Mul(
				b.Div(b.Mul(x0, x0), big256.BONE),
				x0),
			big256.BONE),
	)
}
