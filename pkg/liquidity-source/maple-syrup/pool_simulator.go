package maplesyrup

import (
	"github.com/goccy/go-json"
	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/erc4626"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
)

type PoolSimulator struct {
	erc4626.PoolSimulator
	router       string
	active       bool
	liquidityCap *uint256.Int
}

var _ = pool.RegisterFactory0(DexType, NewPoolSimulator)

func NewPoolSimulator(p entity.Pool) (*PoolSimulator, error) {
	var extra Extra
	if err := json.Unmarshal([]byte(p.Extra), &extra); err != nil {
		return nil, err
	}

	erc4626PoolSimulator, err := erc4626.NewPoolSimulator(p)
	if err != nil {
		return nil, err
	}

	return &PoolSimulator{
		PoolSimulator: *erc4626PoolSimulator,
		router:        extra.Router,
		active:        extra.Active,
		liquidityCap:  extra.LiquidityCap,
	}, nil
}

func (s *PoolSimulator) CalcAmtOut(params pool.CalcAmtOutParams) (*pool.CalcAmtOutResult, error) {
	if !s.active {
		return nil, ErrNotActive
	}

	var total uint256.Int
	if total.Add(&params.TokenAmountIn.Amount, s.PoolSimulator.TotalAssets).Gt(s.liquidityCap) {
		return nil, ErrDepositGtLiqCap
	}

	return s.PoolSimulator.CalcAmtOut(params)
}

func (s *PoolSimulator) CloneState() pool.IPoolSim {
	cloned := *s
	cloned.MaxDeposit = new(uint256.Int).Set(s.MaxDeposit)
	cloned.TotalAssets = new(uint256.Int).Set(s.TotalAssets)
	return &cloned
}

func (s *PoolSimulator) UpdateState(params pool.UpdateStateParams) {
	s.PoolSimulator.UpdateState(params)
	s.TotalAssets = new(uint256.Int).Add(s.TotalAssets, &params.TokenAmountIn.Amount)
}

func (s *PoolSimulator) GetApprovalAddress(_, _ string) string {
	return s.router
}

func (s *PoolSimulator) GetMetaInfo(_, _ string) any {
	return Meta{
		BlockNumber: s.Info.BlockNumber,
		Router:      s.router,
	}
}
