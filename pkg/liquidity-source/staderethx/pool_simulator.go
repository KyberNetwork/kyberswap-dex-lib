package staderethx

import (
	"github.com/goccy/go-json"
	"github.com/holiman/uint256"
	"github.com/samber/lo"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/valueobject"
)

type PoolSimulator struct {
	pool.Sim

	paused          bool
	minDeposit      *uint256.Int
	maxDeposit      *uint256.Int
	exchangeRate    *uint256.Int
	totalETHXSupply *uint256.Int
	totalETHBalance *uint256.Int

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
		Sim:             sim,
		paused:          extra.Paused,
		minDeposit:      extra.MinDeposit,
		maxDeposit:      extra.MaxDeposit,
		totalETHXSupply: extra.TotalETHXSupply,
		totalETHBalance: extra.TotalETHBalance,
		gas:             defaultGas,
	}, nil
}

func (s *PoolSimulator) CalcAmtOut(params pool.CalcAmtOutParams) (*pool.CalcAmtOutResult, error) {
	if s.paused {
		return nil, ErrPoolPaused
	}

	if params.TokenAmountIn.Token != s.Info.Tokens[0] {
		return nil, ErrInvalidTokenIn
	}

	if params.TokenOut != s.Info.Tokens[1] {
		return nil, ErrInvalidTokenOut
	}

	amountIn := new(uint256.Int).Set(&params.TokenAmountIn.Amount)
	if amountIn.Cmp(s.minDeposit) < 0 || amountIn.Cmp(s.maxDeposit) > 0 {
		return nil, ErrInvalidDepositAmount
	}

	amountOut, err := s.previewDeposit(amountIn)
	if err != nil {
		return nil, err
	}

	// NOTE: using previewDeposit instead of calculating amountOut = amountIn * 1e18 / exchangeRate
	// (exchangeRate from staderStakePoolsManagerMethodGetExchangeRate) to avoid precision issue
	// amountOut = new(uint256.Int).Mul(amountIn, number.Number_1e18)
	// amountOut.Div(amountOut, s.exchangeRate)

	return &pool.CalcAmtOutResult{
		TokenAmountOut: &pool.TokenAmt{Token: params.TokenOut, Amount: *amountOut},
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
	if token == ETHx {
		return []string{WETH}
	}
	return []string{}
}

func (s *PoolSimulator) CanSwapFrom(token string) []string {
	if token == WETH {
		return []string{ETHx}
	}
	return []string{}
}

func (s *PoolSimulator) SwapReceiveNativeIn(tokenIn, _ string, chainId valueobject.ChainID) bool {
	return valueobject.IsWrappedNative(tokenIn, chainId)
}

func (s *PoolSimulator) SwapReturnNativeOut(_, tokenOut string, chainId valueobject.ChainID) bool {
	return valueobject.IsWrappedNative(tokenOut, chainId)
}

func (s *PoolSimulator) previewDeposit(assets *uint256.Int) (*uint256.Int, error) {
	supply := s.totalETHXSupply
	if assets.IsZero() || s.totalETHXSupply.IsZero() {
		return assets, nil
	} else {
		return mulDiv(assets, supply, s.totalETHBalance)
	}
}
