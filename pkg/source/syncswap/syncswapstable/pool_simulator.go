package syncswapstable

import (
	"fmt"

	"github.com/goccy/go-json"
	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/syncswap"
)

type PoolSimulator struct {
	pool.Sim
	vaultAddress              string
	swapFees                  []*uint256.Int
	tokenPrecisionMultipliers []*uint256.Int
	gas                       syncswap.Gas
	vaultBalances             []*uint256.Int
}

var _ = pool.RegisterFactory0(syncswap.PoolTypeSyncSwapStable, NewPoolSimulator)

func NewPoolSimulator(entityPool entity.Pool) (*PoolSimulator, error) {
	var extra syncswap.ExtraStablePool
	if err := json.Unmarshal([]byte(entityPool.Extra), &extra); err != nil {
		return nil, err
	}

	sim, err := pool.SimFromEntity(entityPool)
	if err != nil {
		return nil, err
	}

	return &PoolSimulator{
		Sim:                       sim,
		vaultAddress:              extra.VaultAddress,
		swapFees:                  []*uint256.Int{extra.SwapFee0To1, extra.SwapFee1To0},
		tokenPrecisionMultipliers: []*uint256.Int{extra.Token0PrecisionMultiplier, extra.Token1PrecisionMultiplier},
		gas:                       DefaultGas,
		vaultBalances:             []*uint256.Int{extra.VaultBalance0, extra.VaultBalance1},
	}, nil
}

func (p *PoolSimulator) CalcAmtOut(param pool.CalcAmtOutParams) (*pool.CalcAmtOutResult, error) {
	tokenAmountIn := param.TokenAmountIn
	tokenOut := param.TokenOut
	var tokenInIndex = p.GetTokenIndex(tokenAmountIn.Token)
	var tokenOutIndex = p.GetTokenIndex(tokenOut)

	if tokenInIndex < 0 || tokenOutIndex < 0 {
		return nil, fmt.Errorf("tokenInIndex %v or tokenOutIndex %v is not correct", tokenInIndex, tokenOutIndex)
	}

	var amountOut uint256.Int
	if err := getAmountOut(
		&amountOut,
		&tokenAmountIn.Amount,
		&p.Info.Reserves[tokenInIndex],
		&p.Info.Reserves[tokenOutIndex],
		p.swapFees[tokenInIndex],
		p.tokenPrecisionMultipliers[tokenInIndex],
		p.tokenPrecisionMultipliers[tokenOutIndex],
	); err != nil {
		return nil, err
	}

	if amountOut.IsZero() {
		return nil, fmt.Errorf("amountOut is 0")
	}

	if amountOut.Gt(&p.Info.Reserves[tokenOutIndex]) {
		return nil, fmt.Errorf("amountOut is %s bigger than reserve %s", amountOut.Dec(), p.Info.Reserves[tokenOutIndex].Dec())
	}

	if vb := p.vaultBalances[tokenInIndex]; vb != nil && tokenAmountIn.Amount.Gt(vb) {
		return nil, fmt.Errorf("amountIn is %s bigger than vault balance %s", tokenAmountIn.Amount.Dec(), vb.Dec())
	}

	if vb := p.vaultBalances[tokenOutIndex]; vb != nil && amountOut.Gt(vb) {
		return nil, fmt.Errorf("amountOut is %s bigger than vault balance %s", amountOut.Dec(), vb.Dec())
	}

	return &pool.CalcAmtOutResult{
		TokenAmountOut: &pool.TokenAmt{Token: tokenOut, Amount: amountOut},
		Gas:            p.gas.Swap,
	}, nil
}

func (p *PoolSimulator) CalcAmtIn(param pool.CalcAmtInParams) (*pool.CalcAmtInResult, error) {
	tokenAmountOut := param.TokenAmountOut
	tokenIn := param.TokenIn
	var tokenInIndex = p.GetTokenIndex(tokenIn)
	var tokenOutIndex = p.GetTokenIndex(tokenAmountOut.Token)

	if tokenInIndex < 0 || tokenOutIndex < 0 {
		return nil, fmt.Errorf("tokenInIndex %v or tokenOutIndex %v is not correct", tokenInIndex, tokenOutIndex)
	}

	if tokenAmountOut.Amount.Gt(&p.Info.Reserves[tokenOutIndex]) {
		return nil, fmt.Errorf("expected amountOut is %s bigger than reserve %s",
			tokenAmountOut.Amount.Dec(), p.Info.Reserves[tokenOutIndex].Dec())
	}

	var amountIn uint256.Int
	if err := _getAmountIn(
		&amountIn,
		p.swapFees[tokenInIndex],
		&tokenAmountOut.Amount,
		&p.Info.Reserves[tokenInIndex],
		&p.Info.Reserves[tokenOutIndex],
		p.tokenPrecisionMultipliers[tokenInIndex],
		p.tokenPrecisionMultipliers[tokenOutIndex],
	); err != nil {
		return nil, err
	}

	if amountIn.IsZero() {
		return nil, fmt.Errorf("amountIn is 0")
	}

	return &pool.CalcAmtInResult{
		TokenAmountIn: &pool.TokenAmt{Token: tokenIn, Amount: amountIn},
		Gas:           p.gas.Swap,
	}, nil
}

func (p *PoolSimulator) UpdateState(params pool.UpdateStateParams) {
	var input, output = params.TokenAmountIn, params.TokenAmountOut
	var tokenInIndex = p.GetTokenIndex(input.Token)
	var tokenOutIndex = p.GetTokenIndex(output.Token)

	var inputAmount uint256.Int
	if err := calAmountAfterFee(&inputAmount, &input.Amount, p.swapFees[tokenInIndex]); err != nil {
		return
	}

	p.Info.Reserves[tokenInIndex].Add(&p.Info.Reserves[tokenInIndex], &inputAmount)
	// cannot wrap: CalcAmtOut and CalcAmtIn refuse an amountOut above the reserve
	p.Info.Reserves[tokenOutIndex].Sub(&p.Info.Reserves[tokenOutIndex], &output.Amount)
}

// CloneState is not supported.
func (p *PoolSimulator) CloneState() pool.IPoolSim { return nil }

func (p *PoolSimulator) GetMetaInfo(_ string, _ string) any {
	return syncswap.Meta{
		VaultAddress: p.vaultAddress,
		BlockNumber:  p.Info.BlockNumber,
	}
}
