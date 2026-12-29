package wombatstable

import (
	"errors"

	"github.com/goccy/go-json"
	"github.com/holiman/uint256"
	"github.com/samber/lo"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/velocore-v2/math"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/big256"
)

var (
	ErrInvalidToken         = errors.New("invalid token")
	ErrInvariant            = errors.New("invariant")
	ErrOverflow             = errors.New("overflow")
	ErrNonPositiveAmountOut = errors.New("non positive amount out")
	ErrAmountInTooLarge     = errors.New("amount in too large")
)

// PoolSimulator keeps signed quantities as two's complement: compare with Sign, divide with SDiv.
type PoolSimulator struct {
	pool.Sim

	amp             *uint256.Int
	fee1e18         *uint256.Int
	lpTokenBalances map[string]*uint256.Int
	tokenInfo       map[string]tokenInfo

	vault    string
	wrappers map[string]string
}

var _ = pool.RegisterFactory0(DexType, NewPoolSimulator)

func NewPoolSimulator(entityPool entity.Pool) (*PoolSimulator, error) {
	var (
		extra       Extra
		staticExtra StaticExtra
	)

	if err := json.Unmarshal([]byte(entityPool.Extra), &extra); err != nil {
		return nil, err
	}

	if err := json.Unmarshal([]byte(entityPool.StaticExtra), &staticExtra); err != nil {
		return nil, err
	}

	sim, err := pool.SimFromEntity(entityPool)
	if err != nil {
		return nil, err
	}

	return &PoolSimulator{
		Sim:             sim,
		amp:             extra.Amp,
		fee1e18:         lo.CoalesceOrEmpty(extra.Fee1e18, new(uint256.Int)),
		lpTokenBalances: extra.LpTokenBalances,
		tokenInfo:       extra.TokenInfo,
		vault:           staticExtra.Vault,
		wrappers:        staticExtra.Wrappers,
	}, nil
}

func (p *PoolSimulator) CalcAmtOut(params pool.CalcAmtOutParams) (*pool.CalcAmtOutResult, error) {
	tokenAmountIn, tokenOut := params.TokenAmountIn, params.TokenOut

	err := p.validateTokens([]string{tokenAmountIn.Token, tokenOut})
	if err != nil {
		return nil, err
	}

	// keeps amount*1e18 inside int256
	if tokenAmountIn.Amount.BitLen() > maxAmountBits {
		return nil, ErrAmountInTooLarge
	}

	// NOTE: LP swap is not supported
	// because it does not have IERC20 standard.
	amountOut, err := p.swap(tokenAmountIn.Token, tokenOut, &tokenAmountIn.Amount)
	if err != nil {
		return nil, err
	}

	amountOut.Neg(amountOut)
	if amountOut.Sign() <= 0 {
		return nil, ErrNonPositiveAmountOut
	}

	// The pool pays out the full amount; the fee part of it goes to the gauge.
	paidOut := amountOut.Clone()
	var fee uint256.Int
	fee.MulDivOverflow(amountOut, p.fee1e18, big256.BONE)
	if _, underflow := amountOut.SubOverflow(amountOut, &fee); underflow || amountOut.IsZero() {
		return nil, ErrNonPositiveAmountOut
	}

	return &pool.CalcAmtOutResult{
		TokenAmountOut: &pool.TokenAmt{Token: tokenOut, Amount: *amountOut},
		SwapInfo:       SwapInfo{PaidOut: paidOut},
		Gas:            p.gas(params),
	}, nil
}

func (p *PoolSimulator) gas(params pool.CalcAmtOutParams) int64 {
	// NOTE: with sc execution, tx failed if swap between
	// USDT+ and USD+ through a pool containing them.

	if _, ok := p.wrappers[params.TokenAmountIn.Token]; ok {
		return defaultGas.SwapConvertIn
	}

	if _, ok := p.wrappers[params.TokenOut]; ok {
		return defaultGas.SwapConvertOut
	}

	return defaultGas.SwapNoConvert
}

func (p *PoolSimulator) UpdateState(params pool.UpdateStateParams) {
	paidOut := &params.TokenAmountOut.Amount
	if si, ok := params.SwapInfo.(SwapInfo); ok && si.PaidOut != nil {
		paidOut = si.PaidOut
	}
	for idx, token := range p.Info.Tokens {
		if token == params.TokenAmountIn.Token {
			p.Info.Reserves[idx].Add(&p.Info.Reserves[idx], &params.TokenAmountIn.Amount)
		}
		if token == params.TokenAmountOut.Token {
			// paidOut = Au - newAu <= reserve, as newAu >= 0
			p.Info.Reserves[idx].Sub(&p.Info.Reserves[idx], paidOut)
		}
	}
}

// CloneState returns nil: cloning is not supported.
func (p *PoolSimulator) CloneState() pool.IPoolSim { return nil }

func (t *PoolSimulator) GetMetaInfo(_ string, _ string) any {
	return Meta{
		Vault:       t.vault,
		Wrappers:    t.wrappers,
		BlockNumber: t.Info.BlockNumber,
	}
}

// https://github.com/velocore/velocore-contracts/blob/c29678e5acbe5e60fc018e08289b49e53e1492f3/src/pools/wombat/WombatPool.sol#L164
func (p *PoolSimulator) swap(k string, u string, dAk *uint256.Int) (*uint256.Int, error) {
	Au, Lu, Du, err := p.tokenStatScaled(u)
	if err != nil {
		return nil, err
	}

	Ak, Lk, Dk, err := p.tokenStatScaled(k)
	if err != nil {
		return nil, err
	}

	var tmp uint256.Int
	newDk, err := p.partialInvariant(tmp.Add(&Ak, p.upscale(k, dAk)), &Lk)
	if err != nil {
		return nil, err
	}

	var newDu, absDu, fourAC uint256.Int
	newDu.Sub(newDu.Add(&Dk, &Du), &newDk)

	if _, overflow := fourAC.MulOverflow(fourAC.Mul(big256.U4, p.amp), &Lu); overflow {
		return nil, ErrOverflow
	}
	if _, overflow := fourAC.MulOverflow(fourAC.Div(&fourAC, big256.BONE), &Lu); overflow {
		return nil, ErrOverflow
	}

	var v uint256.Int
	absDu.Abs(&newDu)
	if _, overflow := v.MulOverflow(&absDu, &absDu); overflow {
		return nil, ErrOverflow
	}
	if _, overflow := v.AddOverflow(&v, &fourAC); overflow {
		return nil, ErrOverflow
	}

	newAu := new(uint256.Int).AddUint64(math.Common.SqrtRounding(&v, true), 1)
	newAu.SDiv(newAu.Add(&newDu, newAu), big256.U2)

	return p.downscale(u, newAu.Sub(newAu, &Au)), nil
}

func (p *PoolSimulator) validateTokens(tokens []string) error {
	dup := make(map[string]struct{})
	for _, t := range tokens {
		if p.GetTokenIndex(t) < 0 {
			return ErrInvalidToken
		}
		if _, ok := dup[t]; ok {
			return ErrInvalidToken
		}
		dup[t] = struct{}{}
	}
	return nil
}

// https://github.com/velocore/velocore-contracts/blob/c29678e5acbe5e60fc018e08289b49e53e1492f3/src/pools/wombat/WombatPool.sol#L145
func (p *PoolSimulator) tokenStatScaled(token string) (a, l, d uint256.Int, err error) {
	scale := big256.TenPow(p.tokenInfo[token].Scale)
	// lpTokenBalances = maxUint128 - minted, so this cannot wrap
	l.Mul(l.Sub(big256.UMaxU128, p.lpTokenBalances[token]), scale)
	a.Mul(p.getReserve(token), scale)
	d, err = p.partialInvariant(&a, &l)
	return a, l, d, err
}

// https://github.com/velocore/velocore-contracts/blob/c29678e5acbe5e60fc018e08289b49e53e1492f3/src/pools/wombat/WombatPool.sol#L137
func (p *PoolSimulator) partialInvariant(a, l *uint256.Int) (res uint256.Int, err error) {
	if a.IsZero() {
		if !l.IsZero() {
			return res, ErrInvariant
		}
		return res, nil
	}
	var tmp uint256.Int
	if _, overflow := tmp.MulOverflow(l, p.amp); overflow {
		return res, ErrOverflow
	}
	if _, overflow := tmp.MulOverflow(tmp.Div(&tmp, big256.BONE), l); overflow || tmp.Sign() < 0 {
		return res, ErrOverflow
	}
	res.Sub(a, tmp.SDiv(&tmp, a))
	return res, nil
}

// https://github.com/velocore/velocore-contracts/blob/c29678e5acbe5e60fc018e08289b49e53e1492f3/src/pools/wombat/WombatPool.sol#L152
func (p *PoolSimulator) upscale(t string, x *uint256.Int) *uint256.Int {
	return new(uint256.Int).Mul(x, big256.TenPow(p.tokenInfo[t].Scale))
}

// https://github.com/velocore/velocore-contracts/blob/c29678e5acbe5e60fc018e08289b49e53e1492f3/src/pools/wombat/WombatPool.sol#L158
func (p *PoolSimulator) downscale(t string, x *uint256.Int) *uint256.Int {
	return new(uint256.Int).SDiv(x, big256.TenPow(p.tokenInfo[t].Scale))
}

func (p *PoolSimulator) getReserve(token string) *uint256.Int {
	return &p.Info.Reserves[p.GetTokenIndex(token)]
}
