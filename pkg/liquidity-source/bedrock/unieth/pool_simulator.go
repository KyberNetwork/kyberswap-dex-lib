package unieth

import (
	"github.com/KyberNetwork/blockchain-toolkit/number"
	"github.com/holiman/uint256"

	"github.com/goccy/go-json"
	"github.com/samber/lo"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/valueobject"
)

type PoolSimulator struct {
	pool.Sim

	paused         bool
	totalSupply    *uint256.Int
	currentReserve *uint256.Int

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
	sim.Info.Tokens = lo.Map(entityPool.Tokens, func(t *entity.PoolToken, _ int) string { return t.Address })

	return &PoolSimulator{
		Sim:            sim,
		paused:         extra.Paused,
		totalSupply:    extra.TotalSupply,
		currentReserve: extra.CurrentReserve,
		gas:            defaultGas,
	}, nil
}

func (s *PoolSimulator) CalcAmtOut(params pool.CalcAmtOutParams) (*pool.CalcAmtOutResult, error) {
	if s.paused {
		return nil, ErrPaused
	}

	// NOTE: only allow to mint uniETH from ETH, so tokenIn has to be WETH and tokenOut has to be uniETH
	if params.TokenAmountIn.Token != s.Info.Tokens[0] || params.TokenOut != s.Info.Tokens[1] {
		return nil, ErrUnsupportedSwap
	}

	amountOut := params.TokenAmountIn.Amount // default exchange ratio 1:1

	if !s.currentReserve.IsZero() { // avert division overflow
		if _, overflow := amountOut.MulDivOverflow(s.totalSupply, &params.TokenAmountIn.Amount,
			s.currentReserve); overflow {
			return nil, number.ErrOverflow
		}
	}

	return &pool.CalcAmtOutResult{
		TokenAmountOut: &pool.TokenAmt{Token: params.TokenOut, Amount: amountOut},
		Gas:            s.gas.Mint,
	}, nil
}

func (s *PoolSimulator) UpdateState(params pool.UpdateStateParams) {
	s.currentReserve = new(uint256.Int).Add(s.currentReserve, &params.TokenAmountIn.Amount)
	s.totalSupply = new(uint256.Int).Add(s.totalSupply, &params.TokenAmountOut.Amount)
}

func (s *PoolSimulator) CloneState() pool.IPoolSim { return nil }

func (s *PoolSimulator) CanSwapTo(token string) []string {
	if token == UNIETH {
		return []string{WETH}
	}
	return []string{}
}

func (s *PoolSimulator) CanSwapFrom(token string) []string {
	if token == WETH {
		return []string{UNIETH}
	}
	return []string{}
}

func (s *PoolSimulator) GetMetaInfo(_ string, _ string) any {
	return PoolMeta{
		BlockNumber: s.Info.BlockNumber,
	}
}

func (s *PoolSimulator) SwapReceiveNativeIn(tokenIn, _ string, chainId valueobject.ChainID) bool {
	return valueobject.IsWrappedNative(tokenIn, chainId)
}

func (s *PoolSimulator) SwapReturnNativeOut(_, tokenOut string, chainId valueobject.ChainID) bool {
	return valueobject.IsWrappedNative(tokenOut, chainId)
}
