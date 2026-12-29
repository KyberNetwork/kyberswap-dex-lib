package rseth

import (
	"errors"
	"maps"

	"github.com/KyberNetwork/blockchain-toolkit/number"
	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/big256"

	"github.com/goccy/go-json"
	"github.com/samber/lo"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/valueobject"
)

var (
	ErrInvalidTokenIn             = errors.New("invalid tokenIn")
	ErrInvalidTokenOut            = errors.New("invalid tokenOut")
	ErrInvalidAmountToDeposit     = errors.New("invalid amount to deposit")
	ErrMaximumDepositLimitReached = errors.New("maximum deposit limit reached")
)

type PoolSimulator struct {
	pool.Sim

	// minAmountToDeposit: minAmountToDeposit
	minAmountToDeposit *uint256.Int

	// totalDepositByAsset: getTotalAssetDeposits
	totalDepositByAsset map[string]*uint256.Int

	// depositLimitByAsset: lrtConfig.depositLimitByAsset
	depositLimitByAsset map[string]*uint256.Int

	// priceByAsset: lrtOracle.getAssetPrice
	priceByAsset map[string]*uint256.Int

	// rsETHPrice: lrtOracle.rsETHPrice
	rsETHPrice *uint256.Int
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
		minAmountToDeposit:  extra.MinAmountToDeposit,
		totalDepositByAsset: extra.TotalDepositByAsset,
		depositLimitByAsset: extra.DepositLimitByAsset,
		priceByAsset:        extra.PriceByAsset,
		rsETHPrice:          extra.RSETHPrice,
	}, nil
}

func (s *PoolSimulator) CalcAmtOut(param pool.CalcAmtOutParams) (*pool.CalcAmtOutResult, error) {
	// Only deposit assets have an entry in these maps; rsETH (Tokens[0]) does not.
	tokenIn := param.TokenAmountIn.Token
	if s.totalDepositByAsset[tokenIn] == nil || s.depositLimitByAsset[tokenIn] == nil || s.priceByAsset[tokenIn] == nil {
		return nil, ErrInvalidTokenIn
	}

	if param.TokenOut != s.Info.Tokens[0] {
		return nil, ErrInvalidTokenOut
	}

	amountOut, err := s._beforeDeposit(param.TokenAmountIn.Token, &param.TokenAmountIn.Amount)
	if err != nil {
		return nil, err
	}

	return &pool.CalcAmtOutResult{
		TokenAmountOut: &pool.TokenAmt{Token: param.TokenOut, Amount: *amountOut},
		Gas:            defaultGas,
	}, nil
}

func (s *PoolSimulator) CloneState() pool.IPoolSim {
	cloned := *s
	cloned.totalDepositByAsset = maps.Clone(s.totalDepositByAsset)
	return &cloned
}

func (s *PoolSimulator) UpdateState(param pool.UpdateStateParams) {
	tokenIn := param.TokenAmountIn.Token
	s.totalDepositByAsset[tokenIn] = new(uint256.Int).Add(s.totalDepositByAsset[tokenIn], &param.TokenAmountIn.Amount)
}

func (s *PoolSimulator) CanSwapTo(address string) []string {
	if address == s.Info.Tokens[0] {
		return s.Info.Tokens[1:]
	}
	return nil
}

func (s *PoolSimulator) CanSwapFrom(address string) []string {
	if address == s.Info.Tokens[0] {
		return nil
	}
	return s.Info.Tokens[:1]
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

func (s *PoolSimulator) _beforeDeposit(
	asset string,
	depositAmount *uint256.Int,
) (*uint256.Int, error) {
	if depositAmount.IsZero() || depositAmount.Lt(s.minAmountToDeposit) {
		return nil, ErrInvalidAmountToDeposit
	}

	if depositAmount.Gt(s.getAssetCurrentLimit(asset)) {
		return nil, ErrMaximumDepositLimitReached
	}

	return s.getRsETHAmountToMint(asset, depositAmount)
}

func (s *PoolSimulator) getAssetCurrentLimit(asset string) *uint256.Int {
	totalDeposit := s.totalDepositByAsset[asset]
	depositLimit := s.depositLimitByAsset[asset]

	if totalDeposit.Gt(depositLimit) {
		return big256.U0
	}

	return new(uint256.Int).Sub(depositLimit, totalDeposit)
}

func (s *PoolSimulator) getRsETHAmountToMint(asset string, amount *uint256.Int) (*uint256.Int, error) {
	if s.rsETHPrice.IsZero() {
		return nil, number.ErrDivByZero
	}
	mintAmount, overflow := new(uint256.Int).MulDivOverflow(amount, s.priceByAsset[asset], s.rsETHPrice)
	if overflow {
		return nil, number.ErrOverflow
	}
	return mintAmount, nil
}
