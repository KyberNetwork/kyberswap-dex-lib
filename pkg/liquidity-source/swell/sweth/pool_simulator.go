package sweth

import (
	"github.com/KyberNetwork/blockchain-toolkit/number"
	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/big256"

	"github.com/goccy/go-json"
	"github.com/samber/lo"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/swell/common"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/valueobject"
)

// PoolSimulator only support deposits ETH and get eETH
type PoolSimulator struct {
	pool.Sim

	paused bool

	swETHToETHRate *uint256.Int

	gas Gas
}

var _ = pool.RegisterFactory0(DexType, NewPoolSimulator)

func NewPoolSimulator(entityPool entity.Pool) (*PoolSimulator, error) {
	var extra PoolExtra
	if err := json.Unmarshal([]byte(entityPool.Extra), &extra); err != nil {
		return nil, err
	}
	sim, err := pool.SimFromEntity(entityPool)
	if err != nil {
		return nil, err
	}
	sim.Info.Tokens = lo.Map(entityPool.Tokens, func(item *entity.PoolToken, _ int) string { return item.Address })

	return &PoolSimulator{
		Sim:            sim,
		paused:         extra.Paused,
		swETHToETHRate: extra.SWETHToETHRate,
		gas:            defaultGas,
	}, nil
}

func (s *PoolSimulator) CalcAmtOut(param pool.CalcAmtOutParams) (*pool.CalcAmtOutResult, error) {
	// NOTE: only support tokenIn is WETH and tokenOut is swETH
	if param.TokenAmountIn.Token != s.Info.Tokens[0] || param.TokenOut != s.Info.Tokens[1] {
		return nil, ErrUnsupportedSwap
	}

	if s.paused {
		return nil, ErrPaused
	}

	if s.swETHToETHRate.IsZero() {
		return nil, number.ErrDivByZero
	}
	var amountOut uint256.Int
	if _, overflow := amountOut.MulDivOverflow(&param.TokenAmountIn.Amount, big256.BONE, s.swETHToETHRate); overflow {
		return nil, number.ErrOverflow
	}

	return &pool.CalcAmtOutResult{
		TokenAmountOut: &pool.TokenAmt{Token: s.Info.Tokens[1], Amount: amountOut},
		Gas:            s.gas.Deposit,
	}, nil
}

func (s *PoolSimulator) UpdateState(pool.UpdateStateParams) {}

func (s *PoolSimulator) CloneState() pool.IPoolSim { return nil }

func (s *PoolSimulator) GetMetaInfo(_ string, _ string) any {
	return PoolMeta{
		BlockNumber: s.Info.BlockNumber,
	}
}

func (s *PoolSimulator) CanSwapTo(token string) []string {
	if token == common.SWETH {
		return []string{common.WETH}
	}
	return []string{}
}

func (s *PoolSimulator) CanSwapFrom(token string) []string {
	if token == common.WETH {
		return []string{common.SWETH}
	}
	return []string{}
}

func (s *PoolSimulator) SwapReceiveNativeIn(tokenIn, _ string, chainId valueobject.ChainID) bool {
	return valueobject.IsWrappedNative(tokenIn, chainId)
}

func (s *PoolSimulator) SwapReturnNativeOut(_, tokenOut string, chainId valueobject.ChainID) bool {
	return valueobject.IsWrappedNative(tokenOut, chainId)
}
