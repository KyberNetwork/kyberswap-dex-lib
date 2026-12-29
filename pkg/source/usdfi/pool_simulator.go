package usdfi

import (
	"errors"
	"fmt"
	"math/big"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/bignumber"

	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/big256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
)

type PoolSimulator struct {
	pool.Sim
	swapFee  uint256.Int
	Decimals []*uint256.Int
	stable   bool
	isPaused bool
	gas      Gas
}

var _ = pool.RegisterFactory0(DexTypeUSDFi, NewPoolSimulator)

func NewPoolSimulator(entityPool entity.Pool) (*PoolSimulator, error) {
	sim, err := pool.SimFromEntity(entityPool)
	if err != nil {
		return nil, err
	}

	// big.Float keeps the 64-bit rounding of fee*1e18, which float64 multiplication does not
	swapFeeBI, _ := new(big.Float).Mul(big.NewFloat(entityPool.SwapFee), bignumber.BoneFloat).Int(nil)
	swapFee, overflow := uint256.FromBig(swapFeeBI)
	if overflow {
		return nil, errors.New("swapFee overflow")
	}

	var decimals = []*uint256.Int{
		big256.TenPow(entityPool.Tokens[0].Decimals),
		big256.TenPow(entityPool.Tokens[1].Decimals),
	}

	staticExtra, err := extractStaticExtra(entityPool.StaticExtra)
	if err != nil {
		return nil, err
	}

	extra, err := extractExtra(entityPool.Extra)
	if err != nil {
		return nil, err
	}

	return &PoolSimulator{
		Sim:      sim,
		swapFee:  *swapFee,
		Decimals: decimals,
		stable:   staticExtra.Stable,
		isPaused: extra.FactoryPaused,
		gas:      DefaultGas,
	}, nil
}

func (p *PoolSimulator) CalcAmtOut(param pool.CalcAmtOutParams) (*pool.CalcAmtOutResult, error) {
	tokenAmountIn := param.TokenAmountIn
	tokenOut := param.TokenOut
	var tokenInIndex = p.GetTokenIndex(tokenAmountIn.Token)
	var tokenOutIndex = p.GetTokenIndex(tokenOut)

	if tokenInIndex < 0 || tokenOutIndex < 0 {
		return &pool.CalcAmtOutResult{}, fmt.Errorf("tokenInIndex %v or tokenOutIndex %v is not correct", tokenInIndex, tokenOutIndex)
	}

	amountOut, err := getAmountOut(
		&tokenAmountIn.Amount,
		&p.Info.Reserves[tokenInIndex],
		&p.Info.Reserves[tokenOutIndex],
		p.Decimals[tokenInIndex],
		p.Decimals[tokenOutIndex],
		&p.swapFee,
		p.stable,
	)
	if err != nil {
		return &pool.CalcAmtOutResult{}, err
	}

	if amountOut.IsZero() {
		return &pool.CalcAmtOutResult{}, errors.New("amountOut is 0")
	}

	if amountOut.Gt(&p.Info.Reserves[tokenOutIndex]) {
		return &pool.CalcAmtOutResult{}, fmt.Errorf("amountOut is %s bigger than reserve %s", amountOut, &p.Info.Reserves[tokenOutIndex])
	}

	return &pool.CalcAmtOutResult{
		TokenAmountOut: &pool.TokenAmt{Token: tokenOut, Amount: *amountOut},
		Gas:            p.gas.Swap,
	}, nil
}

func (p *PoolSimulator) UpdateState(params pool.UpdateStateParams) {
	input, output := params.TokenAmountIn, params.TokenAmountOut
	inputAmount, err := calAmountAfterFee(&input.Amount, &p.swapFee)
	if err != nil {
		return
	}

	for i, token := range p.Info.Tokens {
		if token == input.Token {
			p.Info.Reserves[i].Add(&p.Info.Reserves[i], inputAmount)
		}
		if token == output.Token {
			// cannot wrap for a quoted swap: its output is at most the reserve
			p.Info.Reserves[i].Sub(&p.Info.Reserves[i], &output.Amount)
		}
	}
}

// CloneState is not supported.
func (p *PoolSimulator) CloneState() pool.IPoolSim {
	return nil
}

func (p *PoolSimulator) GetMetaInfo(tokenIn string, tokenOut string) any {
	return MetaInfo{
		Stable:      p.stable,
		BlockNumber: p.Info.BlockNumber,
	}
}
