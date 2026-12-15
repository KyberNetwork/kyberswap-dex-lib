package uniswapv2

import (
	"math/big"

	"github.com/holiman/uint256"
	"github.com/samber/lo"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/big256"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/bignumber"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/tokentax"
)

// Legacy big.Int CalcAmountOut, kept for parity tests until the golden data is removed.

func (s *PoolSimulator) CalcAmountOut(param pool.CalcAmountOutParams) (*pool.CalcAmountOutResult, error) {
	res, taxed, err := tokentax.CalcAmountOut(s.taxHandler, param, s.calcAmountOut)
	if err != nil || taxed.EffectiveAmountIn == nil {
		return res, err
	}
	res.SwapInfo = taxed
	return res, nil
}

func (s *PoolSimulator) calcAmountOut(param pool.CalcAmountOutParams) (*pool.CalcAmountOutResult, error) {
	tokenAmountIn, tokenOut := param.TokenAmountIn, param.TokenOut
	indexIn, indexOut := s.GetTokenIndex(tokenAmountIn.Token), s.GetTokenIndex(tokenOut)
	if indexIn < 0 || indexOut < 0 {
		return nil, ErrInvalidToken
	}

	amountIn, overflow := uint256.FromBig(tokenAmountIn.Amount)
	if overflow || amountIn.Sign() <= 0 {
		return nil, ErrInvalidAmountIn
	}

	reserveIn := s.reserves[indexIn]
	reserveOut := s.reserves[indexOut]

	// The pair keeps balances in uint112; a swap that pushes the input-side balance past 2^112-1
	// reverts on-chain with OVERFLOW. Headroom can be near zero for huge-supply tokens.
	if CheckUint112Overflow(reserveIn, amountIn) {
		return nil, ErrUint112Overflow
	}

	amountOut := s.getAmountOut(amountIn, reserveIn, reserveOut)
	if !amountOut.Lt(reserveOut) {
		return nil, ErrInsufficientLiquidity
	} else if amountOut.Sign() <= 0 {
		return nil, ErrInsufficientOutputAmount
	}

	b := &calcAmountOutBacking{}
	b.out = pool.TokenAmount{Token: s.Info.Tokens[indexOut],
		Amount: big256.ToBigBacked(&b.outBI, &b.outWords, amountOut)}
	b.fee = pool.TokenAmount{Token: s.Info.Tokens[indexIn], Amount: bignumber.ZeroBI}
	b.res = pool.CalcAmountOutResult{
		TokenAmountOut: &b.out,
		Fee:            &b.fee,
		Gas:            lo.CoalesceOrEmpty(s.Gas, defaultGas+extraGasByExchange[s.GetExchange()]),
	}
	return &b.res, nil
}

// calcAmountOutBacking holds everything a CalcAmountOut result points to, so a quote costs one allocation
// instead of four.
type calcAmountOutBacking struct {
	res      pool.CalcAmountOutResult
	out, fee pool.TokenAmount
	outBI    big.Int
	outWords [4]big.Word
}
