package nomiswapstable

import (
	"fmt"
	"slices"

	"github.com/goccy/go-json"
	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/nomiswap"
	uniswapv2 "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/uniswap/v2"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
)

type PoolSimulator struct {
	pool.Sim
	swapFee                   uint32
	tokenPrecisionMultipliers []*uint256.Int
	A                         *uint256.Int
	gas                       nomiswap.Gas
}

var _ = pool.RegisterFactory0(nomiswap.DexType, NewPoolSimulator)

func NewPoolSimulator(entityPool entity.Pool) (*PoolSimulator, error) {
	var extra nomiswap.ExtraStablePool
	if err := json.Unmarshal([]byte(entityPool.Extra), &extra); err != nil {
		return nil, err
	}

	sim, err := pool.SimFromEntity(entityPool)
	if err != nil {
		return nil, err
	}

	return &PoolSimulator{
		Sim:                       sim,
		swapFee:                   extra.SwapFee,
		tokenPrecisionMultipliers: []*uint256.Int{extra.Token0PrecisionMultiplier, extra.Token1PrecisionMultiplier},
		A:                         extra.A,
		gas:                       defaultGas,
	}, nil
}
func (p *PoolSimulator) CloneState() pool.IPoolSim {
	cloned := *p
	cloned.Info.Reserves = slices.Clone(p.Info.Reserves)
	return &cloned
}

func (p *PoolSimulator) CalcAmtOut(param pool.CalcAmtOutParams) (*pool.CalcAmtOutResult, error) {
	tokenAmountIn := param.TokenAmountIn
	tokenOut := param.TokenOut
	var tokenInIndex = p.GetTokenIndex(tokenAmountIn.Token)
	var tokenOutIndex = p.GetTokenIndex(tokenOut)
	// the pair's _update reverts above uint112, and the math below would wrap for a huge input
	if uniswapv2.CheckUint112Overflow(&p.Info.Reserves[tokenInIndex], &tokenAmountIn.Amount) {
		return nil, uniswapv2.ErrUint112Overflow
	}

	amountOut := getAmountOut(
		&tokenAmountIn.Amount,
		&p.Info.Reserves[tokenInIndex],
		&p.Info.Reserves[tokenOutIndex],
		uint256.NewInt(uint64(p.swapFee)),
		p.tokenPrecisionMultipliers[tokenInIndex],
		p.tokenPrecisionMultipliers[tokenOutIndex],
		p.A,
	)

	if amountOut.Sign() <= 0 {
		return &pool.CalcAmtOutResult{}, fmt.Errorf("amountOut is %d", amountOut.Uint64())
	}

	if amountOut.Gt(&p.Info.Reserves[tokenOutIndex]) {
		return &pool.CalcAmtOutResult{}, fmt.Errorf("amountOut is %d bigger then reserve %s", amountOut.Uint64(),
			p.Info.Reserves[tokenOutIndex].Dec())
	}

	return &pool.CalcAmtOutResult{
		TokenAmountOut: &pool.TokenAmt{Token: tokenOut, Amount: *amountOut},
		// Gas:            p.gas.Swap,
	}, nil

}

func (p *PoolSimulator) UpdateState(params pool.UpdateStateParams) {
	input, output := &params.TokenAmountIn, &params.TokenAmountOut
	tokenInIndex := p.GetTokenIndex(input.Token)
	tokenOutIndex := p.GetTokenIndex(output.Token)

	inputAmount, _ := calAmountAfterFee(&input.Amount, uint256.NewInt(uint64(p.swapFee)))
	p.Info.Reserves[tokenInIndex].Add(&p.Info.Reserves[tokenInIndex], inputAmount)
	// output <= reserve: the quote refuses a larger one.
	p.Info.Reserves[tokenOutIndex].Sub(&p.Info.Reserves[tokenOutIndex], &output.Amount)
}

func (p *PoolSimulator) GetMetaInfo(tokenIn string, tokenOut string) any {
	return pool.MetaInfo{BlockNumber: p.Info.BlockNumber}
}
