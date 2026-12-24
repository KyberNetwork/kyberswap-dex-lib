package weeth

import (
	"errors"
	"strings"

	"github.com/KyberNetwork/blockchain-toolkit/number"
	"github.com/holiman/uint256"

	"github.com/goccy/go-json"
	"github.com/samber/lo"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/etherfi/common"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
)

var (
	ErrInvalidAmountIn = errors.New("invalid amountIn")
)

type PoolSimulator struct {
	pool.Sim

	totalShares      *uint256.Int
	totalPooledEther *uint256.Int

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

func (s *PoolSimulator) CalcAmtOut(param pool.CalcAmtOutParams) (*pool.CalcAmtOutResult, error) {
	if param.TokenAmountIn.Amount.IsZero() {
		return nil, ErrInvalidAmountIn
	}

	convert, gas := s.amountForShare, s.gas.Unwrap
	if param.TokenAmountIn.Token == s.Info.Tokens[0] {
		convert, gas = s.shareForAmount, s.gas.Wrap
	}

	amountOut, err := convert(&param.TokenAmountIn.Amount)
	if err != nil {
		return nil, err
	}

	return &pool.CalcAmtOutResult{
		TokenAmountOut: &pool.TokenAmt{Token: param.TokenOut, Amount: amountOut},
		Gas:            gas,
	}, nil
}

func (s *PoolSimulator) UpdateState(pool.UpdateStateParams) {}

func (s *PoolSimulator) CloneState() pool.IPoolSim { return nil }

func (s *PoolSimulator) GetMetaInfo(tokenIn, tokenOut string) any {
	return PoolMeta{
		BlockNumber:     s.Info.BlockNumber,
		ApprovalAddress: s.GetApprovalAddress(tokenIn, tokenOut),
		Pool:            common.LiquidityPool,
		EETHToken:       common.EETH,
	}
}

func (s *PoolSimulator) GetApprovalAddress(tokenIn, _ string) string {
	return lo.Ternary(strings.EqualFold(tokenIn, s.Info.Tokens[0]), "", s.Info.Address)
}

func (s *PoolSimulator) shareForAmount(eETHAmount *uint256.Int) (share uint256.Int, err error) {
	if s.totalPooledEther.IsZero() {
		return share, nil
	}
	if _, overflow := share.MulDivOverflow(eETHAmount, s.totalShares, s.totalPooledEther); overflow {
		err = number.ErrOverflow
	}
	return share, err
}

func (s *PoolSimulator) amountForShare(weETHAmount *uint256.Int) (amount uint256.Int, err error) {
	if s.totalShares.IsZero() {
		return amount, nil
	}
	if _, overflow := amount.MulDivOverflow(weETHAmount, s.totalPooledEther, s.totalShares); overflow {
		err = number.ErrOverflow
	}
	return amount, err
}
