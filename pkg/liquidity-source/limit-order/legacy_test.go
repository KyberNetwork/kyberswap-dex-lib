package limitorder

import (
	"math/big"

	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/swaplimit"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/testutil"
)

// Test-only adapter: it keeps the big.Int call shapes of the tests and their expected values over the native
// methods. The fee is the sum of the fees of the filled orders.

type amountOutParams struct {
	TokenAmountIn pool.TokenAmount
	TokenOut      string
	Limit         pool.SwapLimit
}

type amountInParams struct {
	TokenAmountOut pool.TokenAmount
	TokenIn        string
	Limit          pool.SwapLimit
}

type updateParams struct {
	TokenAmountIn, TokenAmountOut, Fee pool.TokenAmount
	SwapInfo                           any
	SwapLimit                          pool.SwapLimit
}

// NewInventory has key: "<maker>:<makerAsset>", value: maker's min(balance, allowance) for makerAsset.
func NewInventory(balance map[string]*big.Int) pool.SwapLimit {
	return swaplimit.NewInventory(DexTypeLimitOrder, swaplimit.ToU256Balances(balance))
}

func toAmt(t pool.TokenAmount) (amt pool.TokenAmt) {
	amt.Token = t.Token
	if t.Amount != nil {
		amt.Amount.SetFromBig(t.Amount)
	}
	return amt
}

// toBig keeps zero as big.Int's canonical zero, so results stay reflect.DeepEqual to big.NewInt(0).
func toBig(z *uint256.Int) *big.Int {
	if z.IsZero() {
		return new(big.Int)
	}
	return z.ToBig()
}

func totalFee(token string, info any) *pool.TokenAmount {
	orders := info.(SwapInfo).FilledOrders
	if orders == nil { // no order on this side
		return &pool.TokenAmount{Token: token}
	}
	var total uint256.Int
	for _, o := range orders {
		total.Add(&total, uint256.MustFromDecimal(o.FeeAmount))
	}
	return &pool.TokenAmount{Token: token, Amount: toBig(&total)}
}

func (p *PoolSimulator) CalcAmountOut(params amountOutParams) (*testutil.CalcAmountOutResult, error) {
	res, err := p.CalcAmtOut(pool.CalcAmtOutParams{TokenAmountIn: toAmt(params.TokenAmountIn),
		TokenOut: params.TokenOut, Limit: params.Limit})
	if err != nil {
		return nil, err
	}
	return &testutil.CalcAmountOutResult{
		TokenAmountOut: &pool.TokenAmount{Token: params.TokenOut, Amount: toBig(&res.TokenAmountOut.Amount)},
		Fee:            totalFee(params.TokenOut, res.SwapInfo),
		Gas:            res.Gas,
		SwapInfo:       res.SwapInfo,
	}, nil
}

func (p *PoolSimulator) CalcAmountIn(params amountInParams) (*testutil.CalcAmountInResult, error) {
	if a := params.TokenAmountOut.Amount; a.Sign() <= 0 || a.BitLen() > 256 {
		return nil, ErrCannotFulfillAmountOut
	}
	res, err := p.CalcAmtIn(pool.CalcAmtInParams{TokenAmountOut: toAmt(params.TokenAmountOut),
		TokenIn: params.TokenIn, Limit: params.Limit})
	if err != nil {
		return nil, err
	}
	return &testutil.CalcAmountInResult{
		TokenAmountIn: &pool.TokenAmount{Token: params.TokenIn, Amount: toBig(&res.TokenAmountIn.Amount)},
		Fee:           totalFee(params.TokenAmountOut.Token, res.SwapInfo),
		Gas:           res.Gas,
		SwapInfo:      res.SwapInfo,
	}, nil
}

func (p *PoolSimulator) UpdateBalance(params updateParams) {
	p.UpdateState(pool.UpdateStateParams{TokenAmountIn: toAmt(params.TokenAmountIn),
		TokenAmountOut: toAmt(params.TokenAmountOut), SwapInfo: params.SwapInfo, SwapLimit: params.SwapLimit})
}

func (p *PoolSimulator) CalculateLimit() map[string]*big.Int {
	limits := p.CalcLimit()
	if limits == nil {
		return nil
	}
	out := make(map[string]*big.Int, len(limits))
	for k, v := range limits {
		out[k] = toBig(v)
	}
	return out
}
