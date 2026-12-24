package v2

import (
	"fmt"

	"github.com/goccy/go-json"
	"github.com/holiman/uint256"
	"github.com/samber/lo"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/big256"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/valueobject"
)

type PoolSimulator struct {
	pool.Sim
	extra Extra
}

var _ = pool.RegisterFactory0(DexType, NewPoolSimulator)

func NewPoolSimulator(entityPool entity.Pool) (*PoolSimulator, error) {
	var extra Extra
	if err := json.Unmarshal([]byte(entityPool.Extra), &extra); err != nil {
		return nil, err
	}

	sim, err := pool.SimFromEntity(entityPool)
	if err != nil {
		return nil, err
	}

	return &PoolSimulator{
		Sim:   sim,
		extra: extra,
	}, nil
}

func (s *PoolSimulator) CalcAmtOut(param pool.CalcAmtOutParams) (*pool.CalcAmtOutResult, error) {
	indexIn, indexOut := s.GetTokenIndex(param.TokenAmountIn.Token), s.GetTokenIndex(param.TokenOut)
	if indexIn < 0 || indexOut < 0 {
		return nil, fmt.Errorf("invalid token")
	}

	isMint := indexIn == 1
	if s.extra.IsMintPaused && isMint {
		return nil, fmt.Errorf("mint is paused")
	}

	rate := s.extra.ExchangeRateStored
	if rate == nil || (isMint && rate.IsZero()) {
		return nil, fmt.Errorf("invalid exchange rate")
	}

	var amountOut uint256.Int
	mul, div := rate, big256.BONE // redeem: cToken -> underlying, amountIn * exchangeRate
	if isMint {
		mul, div = big256.BONE, rate // mint: underlying -> cToken, amountIn / exchangeRate
	}
	if _, overflow := amountOut.MulOverflow(&param.TokenAmountIn.Amount, mul); overflow {
		return nil, fmt.Errorf("overflow")
	}
	amountOut.Div(&amountOut, div)

	return &pool.CalcAmtOutResult{
		TokenAmountOut: &pool.TokenAmt{Token: param.TokenOut, Amount: amountOut},
		Gas:            lo.Ternary(isMint, mintGas, redeemGas),
	}, nil
}

func (s *PoolSimulator) GetMetaInfo(_ string, _ string) any {
	return PoolMeta{
		BlockNumber: s.Info.BlockNumber,
	}
}

func (s *PoolSimulator) CloneState() pool.IPoolSim { return s }

func (s *PoolSimulator) UpdateState(_ pool.UpdateStateParams) {}

func (s *PoolSimulator) SwapReceiveNativeIn(tokenIn, _ string, chainId valueobject.ChainID) bool {
	return valueobject.IsWrappedNative(tokenIn, chainId)
}

func (s *PoolSimulator) SwapReturnNativeOut(_, tokenOut string, chainId valueobject.ChainID) bool {
	return valueobject.IsWrappedNative(tokenOut, chainId)
}
