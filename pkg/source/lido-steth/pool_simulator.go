package lido_steth

import (
	"fmt"
	"strings"

	"github.com/KyberNetwork/blockchain-toolkit/number"
	"github.com/holiman/uint256"
	"github.com/samber/lo"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/valueobject"
)

type PoolSimulator struct {
	pool.Sim
	gas     int64
	chainID valueobject.ChainID
}

var _ = pool.RegisterFactory1(DexTypeLidoStETH, NewPoolSimulator)

func NewPoolSimulator(entityPool entity.Pool, chainID valueobject.ChainID) (*PoolSimulator, error) {
	numTokens := len(entityPool.Tokens)
	if numTokens != 2 || !valueobject.IsWrappedNative(entityPool.Tokens[0].Address, chainID) {
		return nil, fmt.Errorf("invalid pool tokens %v, %v", entityPool, numTokens)
	}
	if numTokens != len(entityPool.Reserves) {
		return nil, fmt.Errorf("invalid pool reserves %v, %v", entityPool, numTokens)
	}

	sim, err := pool.SimFromEntity(entityPool)
	if err != nil {
		return nil, err
	}
	sim.Info.Address = strings.ToLower(entityPool.Address)
	sim.Info.Tokens = lo.Map(entityPool.Tokens, func(t *entity.PoolToken, _ int) string { return t.Address })

	return &PoolSimulator{
		Sim:     sim,
		gas:     DefaultGas,
		chainID: chainID,
	}, nil
}

func (p *PoolSimulator) CalcAmtOut(param pool.CalcAmtOutParams) (*pool.CalcAmtOutResult, error) {
	tokenAmountIn := param.TokenAmountIn
	tokenOut := param.TokenOut
	stEth := p.Info.Tokens[1]
	// can only swap from ETH to stETH
	if !valueobject.IsWrappedNative(tokenAmountIn.Token, p.chainID) || !strings.EqualFold(tokenOut, stEth) {
		return nil, fmt.Errorf("invalid tokenIn/Out %v %v", tokenAmountIn.Token, tokenOut)
	}

	/*
		function getSharesByPooledEth(uint256 _ethAmount) public view returns (uint256) {
					return _ethAmount
							.mul(_getTotalShares())
							.div(_getTotalPooledEther());
		}
		function getPooledEthByShares(uint256 _sharesAmount) public view returns (uint256) {
			return _sharesAmount
					.mul(_getTotalPooledEther())
					.div(_getTotalShares());
		}
	*/

	// convert input ETH to number of shares, then back to stETH
	totalPooledEther := p.Info.Reserves[0]
	totalShares := p.Info.Reserves[1]
	if totalPooledEther.IsZero() || totalShares.IsZero() {
		return nil, number.ErrDivByZero
	}
	var shares, amountOut uint256.Int
	if _, overflow := shares.MulDivOverflow(&tokenAmountIn.Amount, &totalShares, &totalPooledEther); overflow {
		return nil, number.ErrOverflow
	}
	if _, overflow := amountOut.MulDivOverflow(&shares, &totalPooledEther, &totalShares); overflow {
		return nil, number.ErrOverflow
	}
	totalGas := p.gas

	return &pool.CalcAmtOutResult{
		TokenAmountOut: &pool.TokenAmt{
			Token:  tokenOut,
			Amount: amountOut,
		},
		SwapInfo: struct{}{},
		Gas:      totalGas,
	}, nil
}

func (p *PoolSimulator) UpdateState(params pool.UpdateStateParams) {
	amountIn, amountOut := &params.TokenAmountIn.Amount, &params.TokenAmountOut.Amount
	if !strings.EqualFold(params.TokenAmountIn.Token, p.Info.Tokens[0]) {
		amountIn, amountOut = amountOut, amountIn
	}
	p.Info.Reserves[0].Add(&p.Info.Reserves[0], amountIn)
	p.Info.Reserves[1].Add(&p.Info.Reserves[1], amountOut)
}

func (p *PoolSimulator) CloneState() pool.IPoolSim { return nil }

func (p *PoolSimulator) CanSwapTo(address string) []string {
	// can only swap from ETH to stETH
	// to convert back (withdraw) we'll need to interact with another contract
	if strings.EqualFold(p.Info.Tokens[1], address) {
		return []string{p.Info.Tokens[0]}
	}
	return nil
}

func (p *PoolSimulator) CanSwapFrom(address string) []string {
	// can only swap from ETH to stETH
	// to convert back (withdraw) we'll need to interact with another contract
	if strings.EqualFold(p.Info.Tokens[0], address) {
		return []string{p.Info.Tokens[1]}
	}
	return nil
}

func (p *PoolSimulator) GetMetaInfo(_ string, _ string) any {
	return pool.MetaInfo{BlockNumber: p.Info.BlockNumber}
}

func (s *PoolSimulator) SwapReceiveNativeIn(tokenIn, _ string, chainId valueobject.ChainID) bool {
	return valueobject.IsWrappedNative(tokenIn, chainId)
}

func (s *PoolSimulator) SwapReturnNativeOut(_, tokenOut string, chainId valueobject.ChainID) bool {
	return valueobject.IsWrappedNative(tokenOut, chainId)
}
