package uniswap

import (
	"fmt"
	"math/big"
	"slices"
	"strings"

	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/big256"
)

type PoolSimulator struct {
	pool.Sim
	swapFee uint256.Int // 1e18 = 100%
	gas     Gas
}

var _ = pool.RegisterFactory0(DexTypeUniswap, NewPoolSimulator)

func NewPoolSimulator(entityPool entity.Pool) (*PoolSimulator, error) {
	swapFeeFl := new(big.Float).Mul(big.NewFloat(entityPool.SwapFee), bOneFloat)
	swapFee, _ := swapFeeFl.Int(nil)
	sim, err := pool.SimFromEntity(entityPool)
	if err != nil {
		return nil, err
	}
	sim.Info.Address = strings.ToLower(sim.Info.Address)
	if len(entityPool.Reserves) != 2 || len(entityPool.Tokens) != 2 {
		sim.Info.Tokens, sim.Info.Reserves = make([]string, 2), make([]uint256.Int, 2)
	}

	s := &PoolSimulator{Sim: sim, gas: defaultGas}
	s.swapFee.SetFromBig(swapFee)
	return s, nil
}

func (t *PoolSimulator) CloneState() pool.IPoolSim {
	cloned := *t
	cloned.Info.Reserves = slices.Clone(t.Info.Reserves)
	return &cloned
}

func (t *PoolSimulator) CalcAmtOut(param pool.CalcAmtOutParams) (*pool.CalcAmtOutResult, error) {
	tokenAmountIn := param.TokenAmountIn
	tokenOut := param.TokenOut
	var tokenInIndex = t.GetTokenIndex(tokenAmountIn.Token)
	var tokenOutIndex = t.GetTokenIndex(tokenOut)

	if tokenInIndex < 0 || tokenOutIndex < 0 {
		return nil, fmt.Errorf("tokenInIndex: %v or tokenOutIndex: %v is not correct", tokenInIndex, tokenOutIndex)
	}

	var amountOut uint256.Int
	if err := getAmountOut(&amountOut, &tokenAmountIn.Amount, &t.Info.Reserves[tokenInIndex],
		&t.Info.Reserves[tokenOutIndex], &t.swapFee); err != nil {
		return nil, err
	}

	if amountOut.IsZero() {
		return nil, fmt.Errorf("invalid amount out: %v", amountOut.Dec())
	}

	return &pool.CalcAmtOutResult{
		TokenAmountOut: &pool.TokenAmt{Token: tokenOut, Amount: amountOut},
		Gas:            t.gas.SwapBase,
	}, nil
}

// getAmountOut sets res to reserveOut*amountInWithFee / (reserveIn*1e18 + amountInWithFee).
func getAmountOut(res, amountIn, reserveIn, reserveOut, swapFee *uint256.Int) error {
	var feeLeft, amountInWithFee, denominator uint256.Int
	if _, underflow := feeLeft.SubOverflow(bOne, swapFee); underflow {
		return ErrInvalidSwapFee
	}
	if _, overflow := amountInWithFee.MulOverflow(amountIn, &feeLeft); overflow {
		return ErrAmountInOverflow
	}
	_, overflow := denominator.MulOverflow(reserveIn, bOne)
	if !overflow {
		_, overflow = denominator.AddOverflow(&denominator, &amountInWithFee)
	}
	if overflow || denominator.IsZero() {
		return ErrAmountInOverflow
	}
	big256.MulDivDown(res, reserveOut, &amountInWithFee, &denominator) // res < reserveOut
	return nil
}

func (t *PoolSimulator) UpdateState(params pool.UpdateStateParams) {
	input, output := params.TokenAmountIn, params.TokenAmountOut
	var feeLeft, inputAmount uint256.Int
	// a quoted swap has swapFee <= 1e18
	big256.MulDivDown(&inputAmount, &input.Amount, feeLeft.Sub(bOne, &t.swapFee), bOne)
	for i := range t.Info.Tokens {
		if t.Info.Tokens[i] == input.Token {
			t.Info.Reserves[i].Add(&t.Info.Reserves[i], &inputAmount)
		}
		if t.Info.Tokens[i] == output.Token {
			// output < reserve: getAmountOut's result is below reserveOut.
			t.Info.Reserves[i].Sub(&t.Info.Reserves[i], &output.Amount)
		}
	}
}

func (t *PoolSimulator) GetMetaInfo(_ string, _ string) any {
	return Meta{
		SwapFee:     t.swapFee.Dec(),
		BlockNumber: t.Info.BlockNumber,
	}
}
