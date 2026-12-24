package syncswapv2stable

import (
	"fmt"

	"github.com/KyberNetwork/logger"
	"github.com/goccy/go-json"
	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/syncswap"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/syncswap/syncswapstable"
)

type PoolSimulator struct {
	pool.Sim
	vaultAddress              string
	swapFees                  []*uint256.Int
	tokenPrecisionMultipliers []*uint256.Int
	A                         *uint256.Int
	gas                       syncswap.Gas
}

var _ = pool.RegisterFactory0(PoolTypeSyncSwapV2Stable, NewPoolSimulator)

func NewPoolSimulator(entityPool entity.Pool) (*PoolSimulator, error) {
	var extra ExtraStablePool
	if err := json.Unmarshal([]byte(entityPool.Extra), &extra); err != nil {
		return nil, err
	}

	sim, err := pool.SimFromEntity(entityPool)
	if err != nil {
		return nil, err
	}

	var vaultAddress = extra.VaultAddress

	var swapFees = make([]*uint256.Int, 2)
	swapFees[0] = extra.SwapFee0To1
	swapFees[1] = extra.SwapFee1To0

	var tokenPrecisionMultipliers = make([]*uint256.Int, 2)
	tokenPrecisionMultipliers[0] = extra.Token0PrecisionMultiplier
	tokenPrecisionMultipliers[1] = extra.Token1PrecisionMultiplier

	return &PoolSimulator{
		Sim:                       sim,
		vaultAddress:              vaultAddress,
		swapFees:                  swapFees,
		tokenPrecisionMultipliers: tokenPrecisionMultipliers,
		A:                         extra.A,
		gas:                       syncswapstable.DefaultGas,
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

	amountOut, feeDeductedAmountIn := getAmountOut(
		&tokenAmountIn.Amount,
		&p.Info.Reserves[tokenInIndex],
		&p.Info.Reserves[tokenOutIndex],
		p.swapFees[tokenInIndex],
		p.tokenPrecisionMultipliers[tokenInIndex],
		p.tokenPrecisionMultipliers[tokenOutIndex],
		p.A,
	)

	if amountOut == nil {
		return nil, ErrReserveViolation
	}

	if amountOut.IsZero() {
		return nil, fmt.Errorf("amountOut is 0")
	}

	if amountOut.Gt(&p.Info.Reserves[tokenOutIndex]) {
		return nil, fmt.Errorf("amountOut is %s bigger then reserve %s", amountOut.Dec(), p.Info.Reserves[tokenOutIndex].Dec())
	}

	return &pool.CalcAmtOutResult{
		TokenAmountOut: &pool.TokenAmt{Token: tokenOut, Amount: *amountOut},
		Gas:            p.gas.Swap,
		SwapInfo:       SwapInfo{FeeDeductedAmountIn: feeDeductedAmountIn},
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

	amountIn := _getAmountIn(
		p.swapFees[tokenInIndex],
		&tokenAmountOut.Amount,
		&p.Info.Reserves[tokenInIndex],
		&p.Info.Reserves[tokenOutIndex],
		p.tokenPrecisionMultipliers[tokenInIndex],
		p.tokenPrecisionMultipliers[tokenOutIndex],
		p.A,
	)

	if amountIn.IsZero() {
		return nil, fmt.Errorf("amountIn is 0")
	}

	return &pool.CalcAmtInResult{
		TokenAmountIn: &pool.TokenAmt{Token: tokenIn, Amount: *amountIn},
		Gas:           p.gas.Swap,
	}, nil
}

func (p *PoolSimulator) UpdateState(params pool.UpdateStateParams) {
	var input, output = params.TokenAmountIn, params.TokenAmountOut
	var tokenInIndex = p.GetTokenIndex(input.Token)
	var tokenOutIndex = p.GetTokenIndex(output.Token)
	info, ok := params.SwapInfo.(SwapInfo)
	if !ok {
		logger.Warnf("failed to UpdateBalance for syncswapv2stable %v %v pool, wrong swapInfo type", p.Info.Address, p.Info.Exchange)
		return
	}

	p.Info.Reserves[tokenInIndex].Add(&p.Info.Reserves[tokenInIndex], info.FeeDeductedAmountIn)
	// cannot wrap: CalcAmtOut and CalcAmtIn refuse an amountOut above the reserve
	p.Info.Reserves[tokenOutIndex].Sub(&p.Info.Reserves[tokenOutIndex], &output.Amount)
}

// CloneState is not supported.
func (p *PoolSimulator) CloneState() pool.IPoolSim { return nil }

func (p *PoolSimulator) GetMetaInfo(_ string, _ string) any {
	return syncswap.Meta{
		VaultAddress: addressZero,
		BlockNumber:  p.Info.BlockNumber,
	}
}
