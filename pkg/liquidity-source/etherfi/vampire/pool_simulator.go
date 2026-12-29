package etherfivampire

import (
	"time"

	"github.com/KyberNetwork/blockchain-toolkit/number"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/big256"

	"github.com/goccy/go-json"
	"github.com/holiman/uint256"
	"github.com/samber/lo"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/curve/plain"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/etherfi/common"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
)

type PoolSimulator struct {
	pool.Sim
	PoolExtra
	curveStETHToETHSimulator *plain.PoolSimulator
}

var _ = pool.RegisterFactory0(DexType, NewPoolSimulator)

func NewPoolSimulator(entityPool entity.Pool) (*PoolSimulator, error) {
	var extra PoolExtra
	if err := json.Unmarshal([]byte(entityPool.Extra), &extra); err != nil {
		return nil, err
	}

	curveStETHToETHSimulator, err := plain.NewPoolSimulator(entity.Pool{
		Address:  curveStETHToETHPool,
		Reserves: extra.CurveStETHToETH.Reserves,
		Tokens: []*entity.PoolToken{
			{Address: common.WETH, Decimals: 18, Swappable: true},
			{Address: common.STETH, Decimals: 18, Swappable: true},
		},
		Extra:       extra.CurveStETHToETH.Extra,
		StaticExtra: extra.CurveStETHToETH.StaticExtra,
	})
	if err != nil {
		return nil, err
	}

	sim, err := pool.SimFromEntity(entityPool)
	if err != nil {
		return nil, err
	}
	sim.Info.Tokens = lo.Map(entityPool.Tokens, func(t *entity.PoolToken, _ int) string { return t.Address })

	return &PoolSimulator{
		Sim:                      sim,
		PoolExtra:                extra,
		curveStETHToETHSimulator: curveStETHToETHSimulator,
	}, nil
}

func (s *PoolSimulator) CanSwapTo(token string) []string {
	if token == common.EETH || token == common.WEETH {
		return []string{common.STETH, common.WSTETH}
	}

	return nil
}

func (s *PoolSimulator) CanSwapFrom(token string) []string {
	if token == common.STETH || token == common.WSTETH {
		return []string{common.EETH, common.WEETH}
	}

	return nil
}

func (s *PoolSimulator) CalcAmtOut(param pool.CalcAmtOutParams) (*pool.CalcAmtOutResult, error) {
	// Only stETH/wstETH -> eETH/weETH is quoted (CanSwapFrom/CanSwapTo); other pairs would be priced as eETH.
	if tIn := param.TokenAmountIn.Token; tIn != common.STETH && tIn != common.WSTETH ||
		param.TokenOut != common.EETH && param.TokenOut != common.WEETH {
		return nil, ErrInvalidTokenPair
	}

	gasUsed := int64(0)
	amountIn := param.TokenAmountIn.Amount

	if param.TokenAmountIn.Token == common.WSTETH {
		if err := s.wstETHUnwrap(&amountIn); err != nil {
			return nil, err
		}
		gasUsed += wstETHUnwrapGas
	}

	share, dx, err := s.vampireDepositWithERC20StETH(&amountIn)
	if err != nil {
		return nil, err
	}

	if param.TokenAmountIn.Token == common.STETH {
		gasUsed += stETHDepositWithERC20Gas
	} else {
		gasUsed += wstETHDepositWithERC20Gas
	}

	// The executor reads amountForShare(share) after the deposit, so use post-deposit totals.
	var pooledEther, totalShares uint256.Int
	pooledEther.Add(s.LiquidityPool.TotalPooledEther, dx)
	totalShares.Add(s.EETH.TotalShares, share)
	amountOut, err := amountForShare(share, &pooledEther, &totalShares)
	if err != nil {
		return nil, err
	}

	if param.TokenOut == common.WEETH {
		// weETH.wrap mints LiquidityPool.sharesForAmount(eETH amount).
		if amountOut, err = sharesForAmount(&amountOut, &pooledEther, &totalShares); err != nil {
			return nil, err
		}
		gasUsed += wrapWeETHGas
	}

	return &pool.CalcAmtOutResult{
		TokenAmountOut: &pool.TokenAmt{
			Token:  param.TokenOut,
			Amount: amountOut,
		},
		Gas:      gasUsed,
		SwapInfo: SwapInfo{dx: dx, share: share},
	}, nil
}

func (s *PoolSimulator) UpdateState(param pool.UpdateStateParams) {
	swapInfo := param.SwapInfo.(SwapInfo)
	s.StETHTokenInfo.TotalDepositedThisPeriod.Add(s.StETHTokenInfo.TotalDepositedThisPeriod, swapInfo.dx)
	s.StETHTokenInfo.TotalDeposited.Add(s.StETHTokenInfo.TotalDeposited, swapInfo.dx)
	s.LiquidityPool.TotalPooledEther.Add(s.LiquidityPool.TotalPooledEther, swapInfo.dx)
	s.EETH.TotalShares.Add(s.EETH.TotalShares, swapInfo.share)
}

func (s *PoolSimulator) CloneState() pool.IPoolSim { return nil }

func (s *PoolSimulator) GetMetaInfo(_, _ string) any {
	return pool.MetaInfo{BlockNumber: s.Info.BlockNumber}
}

func (s *PoolSimulator) wstETHUnwrap(amountIn *uint256.Int) error {
	// Mutate the amountIn parameter.
	if s.StETH.TotalShares.IsZero() {
		return number.ErrDivByZero
	}
	if _, overflow := amountIn.MulDivOverflow(amountIn, s.StETH.TotalPooledEther, s.StETH.TotalShares); overflow {
		return number.ErrOverflow
	}
	return nil
}

func (s *PoolSimulator) vampireDepositWithERC20StETH(amountIn *uint256.Int) (*uint256.Int, *uint256.Int, error) {
	// Step 1: vampire.quoteByDiscountedValue
	// Assume with StETH, `isWhitelisted` is always true & `isL2Eth` is always false.

	// vampire.quoteByMarketValue
	amount := *amountIn
	if s.Vampire.QuoteStEthWithCurve {
		quoteWithCurve, _, _ := s.curveStETHToETHSimulator.GetDy(1, 0, amountIn, nil)
		if quoteWithCurve != nil && quoteWithCurve.Lt(&amount) {
			amount = *quoteWithCurve
		}
	}

	// We only need to apply `discountInBasisPoints`.
	var discounted, dx uint256.Int
	if _, underflow := discounted.SubOverflow(big256.UBasisPoint, s.StETHTokenInfo.DiscountInBasisPoints); underflow {
		return nil, nil, ErrInvalidAmount
	}
	if _, overflow := dx.MulDivOverflow(&discounted, &amount, big256.UBasisPoint); overflow {
		return nil, nil, number.ErrOverflow
	}

	// Step 2: check vampire.isDepositCapReached
	info := s.StETHTokenInfo
	totalDepositedThisPeriod := *info.TotalDepositedThisPeriod
	if time.Now().Unix() >= int64(info.TimeBoundCapClockStartTime)+int64(s.Vampire.TimeBoundCapRefreshInterval) {
		totalDepositedThisPeriod.Clear()
	}

	var timeBoundCap, totalCap, tmp uint256.Int
	timeBoundCap.Mul(tmp.SetUint64(uint64(info.TimeBoundCapInEther)), big256.BONE) // uint32 * 1e18 fits
	totalCap.Mul(tmp.SetUint64(uint64(info.TotalCapInEther)), big256.BONE)

	if _, overflow := tmp.AddOverflow(&totalDepositedThisPeriod, &dx); overflow || tmp.Gt(&timeBoundCap) {
		return nil, nil, ErrDepositCapReached
	}
	if _, overflow := tmp.AddOverflow(info.TotalDeposited, &dx); overflow || tmp.Gt(&totalCap) {
		return nil, nil, ErrDepositCapReached
	}

	// Step 3: liquidityPool.depositToRecipient
	if s.LiquidityPool.TotalPooledEther.IsZero() {
		return nil, nil, number.ErrDivByZero
	}
	var eEthShare uint256.Int
	if _, overflow := eEthShare.MulDivOverflow(&dx, s.EETH.TotalShares, s.LiquidityPool.TotalPooledEther); overflow {
		return nil, nil, number.ErrOverflow
	}

	if dx.Gt(big256.UMaxU128) || dx.IsZero() || eEthShare.IsZero() {
		return nil, nil, ErrInvalidAmount
	}

	return &eEthShare, &dx, nil
}

// amountForShare mirrors LiquidityPool.amountForShare.
func amountForShare(share, pooledEther, totalShares *uint256.Int) (amount uint256.Int, err error) {
	if totalShares.IsZero() {
		return amount, nil
	}
	if _, overflow := amount.MulDivOverflow(share, pooledEther, totalShares); overflow {
		err = number.ErrOverflow
	}
	return amount, err
}

// sharesForAmount mirrors LiquidityPool.sharesForAmount.
func sharesForAmount(amount, pooledEther, totalShares *uint256.Int) (share uint256.Int, err error) {
	if pooledEther.IsZero() {
		return share, nil
	}
	if _, overflow := share.MulDivOverflow(amount, totalShares, pooledEther); overflow {
		err = number.ErrOverflow
	}
	return share, err
}
