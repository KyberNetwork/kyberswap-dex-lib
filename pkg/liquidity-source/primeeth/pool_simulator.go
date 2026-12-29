package primeeth

import (
	"github.com/KyberNetwork/blockchain-toolkit/number"
	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/big256"

	"github.com/goccy/go-json"
	"github.com/samber/lo"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/valueobject"
)

type PoolSimulator struct {
	pool.Sim

	paused              bool
	totalAssetDeposit   *uint256.Int
	depositLimitByAsset *uint256.Int
	minAmountToDeposit  *uint256.Int
	primeETHPrice       *uint256.Int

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
		Sim:                 sim,
		paused:              extra.Paused,
		totalAssetDeposit:   extra.TotalAssetDeposit,
		depositLimitByAsset: extra.DepositLimitByAsset,
		minAmountToDeposit:  extra.MinAmountToDeposit,
		primeETHPrice:       extra.PrimeETHPrice,
		gas:                 defaultGas,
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

	primeETHAmount, err := s._beforeDeposit(&params.TokenAmountIn.Amount)
	if err != nil {
		return nil, err
	}

	// amountOut = _mint(primeETHAmount)
	// IPrimeETH(primeETH).mint(msg.sender, amount);
	// PrimeStakedETH.mint(amount) rate is 1:1

	return &pool.CalcAmtOutResult{
		TokenAmountOut: &pool.TokenAmt{Token: params.TokenOut, Amount: *primeETHAmount},
		Gas:            s.gas.Deposit,
	}, nil
}

func (s *PoolSimulator) UpdateState(params pool.UpdateStateParams) {
	s.totalAssetDeposit = new(uint256.Int).Add(s.totalAssetDeposit, &params.TokenAmountIn.Amount)
}

func (s *PoolSimulator) CloneState() pool.IPoolSim { return nil }

func (s *PoolSimulator) GetMetaInfo(_ string, _ string) any {
	return PoolMeta{
		BlockNumber: s.Info.BlockNumber,
		DepositPool: lrtDepositPool,
		WETH:        WETH,
	}
}

func (s *PoolSimulator) CanSwapTo(token string) []string {
	if token == PrimeETH {
		return []string{WETH}
	}
	return []string{}
}

func (s *PoolSimulator) CanSwapFrom(token string) []string {
	if token == WETH {
		return []string{PrimeETH}
	}
	return []string{}
}

func (s *PoolSimulator) SwapReceiveNativeIn(tokenIn, _ string, chainId valueobject.ChainID) bool {
	return valueobject.IsWrappedNative(tokenIn, chainId)
}

func (s *PoolSimulator) SwapReturnNativeOut(_, tokenOut string, chainId valueobject.ChainID) bool {
	return valueobject.IsWrappedNative(tokenOut, chainId)
}

func (s *PoolSimulator) _beforeDeposit(depositAmount *uint256.Int) (*uint256.Int, error) {
	if depositAmount.IsZero() || depositAmount.Lt(s.minAmountToDeposit) {
		return nil, ErrInvalidAmountToDeposit
	}

	if depositAmount.Gt(s.getAssetCurrentLimit()) {
		return nil, ErrMaximumDepositLimitReached
	}

	return s.getMintAmount(depositAmount)
}

func (s *PoolSimulator) getAssetCurrentLimit() *uint256.Int {
	if s.totalAssetDeposit.Gt(s.depositLimitByAsset) {
		return big256.U0
	}
	return new(uint256.Int).Sub(s.depositLimitByAsset, s.totalAssetDeposit)
}

func (s *PoolSimulator) getMintAmount(amount *uint256.Int) (*uint256.Int, error) {
	// primeEthAmount = (amount * lrtOracle.getAssetPrice(asset)) / lrtOracle.primeETHPrice();
	// lrtOracle.getAssetPrice(WETH) = 10^18
	if s.primeETHPrice.IsZero() {
		return nil, number.ErrDivByZero
	}
	mintAmount, overflow := new(uint256.Int).MulDivOverflow(amount, big256.BONE, s.primeETHPrice)
	if overflow {
		return nil, number.ErrOverflow
	}
	return mintAmount, nil
}
