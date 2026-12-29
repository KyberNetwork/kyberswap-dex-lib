package eeth

import (
	"errors"

	"github.com/KyberNetwork/blockchain-toolkit/number"
	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/big256"

	"github.com/goccy/go-json"
	"github.com/samber/lo"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/etherfi/common"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/valueobject"
)

var (
	ErrUnsupportedSwap = errors.New("unsupported swap")
	ErrInvalidAmount   = errors.New("invalid amount")
)

// PoolSimulator only support deposits ETH and get eETH
type PoolSimulator struct {
	pool.Sim

	totalPooledEther *uint256.Int
	totalShares      *uint256.Int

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
		Sim:              sim,
		totalPooledEther: extra.TotalPooledEther,
		totalShares:      extra.TotalShares,
		gas:              defaultGas,
	}, nil
}

func (s *PoolSimulator) CanSwapTo(token string) []string {
	if token == common.EETH {
		return []string{common.WETH}
	}
	return []string{}
}

func (s *PoolSimulator) CanSwapFrom(token string) []string {
	if token == common.WETH {
		return []string{common.EETH}
	}
	return []string{}
}

func (s *PoolSimulator) CalcAmtOut(param pool.CalcAmtOutParams) (*pool.CalcAmtOutResult, error) {
	// NOTE: only support tokenIn is WETH and tokenOut is eETH
	if param.TokenAmountIn.Token != s.Info.Tokens[0] || param.TokenOut != s.Info.Tokens[1] {
		return nil, ErrUnsupportedSwap
	}

	amount := &param.TokenAmountIn.Amount
	if amount.Gt(big256.UMaxU128) || amount.IsZero() {
		return nil, ErrInvalidAmount
	}

	share, err := s.sharesForDepositAmount(amount)
	if err != nil {
		return nil, err
	} else if share.IsZero() {
		return nil, ErrInvalidAmount
	}

	amountOut, err := s.amountForShare(&share, amount)
	if err != nil {
		return nil, err
	}

	return &pool.CalcAmtOutResult{
		TokenAmountOut: &pool.TokenAmt{Token: s.Info.Tokens[1], Amount: amountOut},
		Gas:            s.gas.Deposit,
	}, nil
}

func (s *PoolSimulator) UpdateState(param pool.UpdateStateParams) {
	s.totalPooledEther.Add(s.totalPooledEther, &param.TokenAmountIn.Amount)
	s.totalShares.Add(s.totalShares, &param.TokenAmountOut.Amount)
}

func (s *PoolSimulator) CloneState() pool.IPoolSim { return nil }

func (s *PoolSimulator) GetMetaInfo(_ string, _ string) any {
	return PoolMeta{
		BlockNumber: s.Info.BlockNumber,
		Pool:        common.LiquidityPool,
		EETHToken:   common.EETH,
	}
}

func (s *PoolSimulator) SwapReceiveNativeIn(tokenIn, _ string, chainId valueobject.ChainID) bool {
	return valueobject.IsWrappedNative(tokenIn, chainId)
}

func (s *PoolSimulator) SwapReturnNativeOut(_, tokenOut string, chainId valueobject.ChainID) bool {
	return valueobject.IsWrappedNative(tokenOut, chainId)
}

func (s *PoolSimulator) sharesForDepositAmount(depositAmount *uint256.Int) (share uint256.Int, err error) {
	if s.totalPooledEther.IsZero() {
		return *depositAmount, nil
	}
	if _, overflow := share.MulDivOverflow(depositAmount, s.totalShares, s.totalPooledEther); overflow {
		err = number.ErrOverflow
	}
	return share, err
}

func (s *PoolSimulator) amountForShare(share, depositAmount *uint256.Int) (amount uint256.Int, err error) {
	var totalShares, totalPooledEther uint256.Int
	totalShares.Add(s.totalShares, share)
	totalPooledEther.Add(s.totalPooledEther, depositAmount)
	if _, overflow := amount.MulDivOverflow(share, &totalPooledEther, &totalShares); overflow {
		err = number.ErrOverflow
	}
	return amount, err
}
