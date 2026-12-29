package composablestable

import (
	"slices"

	"github.com/KyberNetwork/blockchain-toolkit/number"
	"github.com/goccy/go-json"
	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/balancer/v2/math"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/balancer/v2/shared"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
)

type PoolSimulator struct {
	pool.Sim

	paused                 bool
	canNotUpdateTokenRates bool

	regularSimulator *regularSimulator
	bptSimulator     *bptSimulator

	vault       string
	poolID      string
	poolTypeVer int
}

var (
	_ shared.IBasePool = (*PoolSimulator)(nil)
	_ pool.IPoolSim    = (*PoolSimulator)(nil)
)

var _ = pool.RegisterFactory0(DexType, NewPoolSimulator)

func NewPoolSimulator(entityPool entity.Pool) (*PoolSimulator, error) {
	var (
		extra       Extra
		staticExtra StaticExtra
	)

	if err := json.Unmarshal([]byte(entityPool.Extra), &extra); err != nil {
		return nil, err
	}

	if err := json.Unmarshal([]byte(entityPool.StaticExtra), &staticExtra); err != nil {
		return nil, err
	}

	sim, err := pool.SimFromEntity(entityPool)
	if err != nil {
		return nil, err
	}

	regularSimulator := regularSimulator{
		Sim:               sim,
		bptIndex:          staticExtra.BptIndex,
		scalingFactors:    extra.ScalingFactors,
		amp:               extra.Amp,
		swapFeePercentage: extra.SwapFeePercentage,
	}

	bptSimulator := bptSimulator{
		Sim:                             sim,
		bptIndex:                        staticExtra.BptIndex,
		bptTotalSupply:                  extra.BptTotalSupply,
		amp:                             extra.Amp,
		scalingFactors:                  extra.ScalingFactors,
		lastJoinExit:                    extra.LastJoinExit,
		rateProviders:                   extra.RateProviders,
		tokenRateCaches:                 extra.TokenRateCaches,
		swapFeePercentage:               extra.SwapFeePercentage,
		protocolFeePercentageCache:      extra.ProtocolFeePercentageCache,
		tokenExemptFromYieldProtocolFee: extra.IsTokenExemptFromYieldProtocolFee,
		exemptFromYieldProtocolFee:      extra.IsExemptFromYieldProtocolFee,
		inRecoveryMode:                  extra.InRecoveryMode,

		poolTypeVer: staticExtra.PoolTypeVer,
	}

	return &PoolSimulator{
		Sim:                    sim,
		paused:                 extra.Paused,
		canNotUpdateTokenRates: extra.CanNotUpdateTokenRates,
		regularSimulator:       &regularSimulator,
		bptSimulator:           &bptSimulator,
		vault:                  staticExtra.Vault,
		poolID:                 staticExtra.PoolID,
		poolTypeVer:            staticExtra.PoolTypeVer,
	}, nil
}

func (s *PoolSimulator) GetPoolId() string {
	return s.poolID
}

func (s *PoolSimulator) OnJoin(_ string, _ *uint256.Int) (*uint256.Int, error) {
	return number.Zero, nil
}

func (s *PoolSimulator) OnExit(_ string, _ *uint256.Int) (*uint256.Int, error) {
	return number.Zero, nil
}

func (s *PoolSimulator) OnSwap(tokenIn, tokenOut string, amountIn *uint256.Int) (*uint256.Int, error) {
	if s.paused {
		return nil, ErrPoolPaused
	}

	if s.canNotUpdateTokenRates {
		return nil, ErrBeforeSwapJoinExit
	}

	indexIn := s.GetTokenIndex(tokenIn)
	indexOut := s.GetTokenIndex(tokenOut)
	if indexIn < 0 || indexOut < 0 {
		return nil, ErrUnknownToken
	}

	balances := make([]*uint256.Int, len(s.Info.Reserves))
	for i := range s.Info.Reserves {
		balances[i] = s.Info.Reserves[i].Clone()
	}

	var (
		amountOut *uint256.Int
		err       error
	)
	if tokenIn == s.Info.Address || tokenOut == s.Info.Address {
		amountOut, _, _, err = s.bptSimulator._swapWithBpt(true, amountIn, balances, indexIn, indexOut)
	} else {
		amountOut, _, _, err = s.regularSimulator._swapGivenIn(amountIn, balances, indexIn, indexOut)
	}

	return amountOut, err
}

func (s *PoolSimulator) CalcAmtOut(params pool.CalcAmtOutParams) (*pool.CalcAmtOutResult, error) {
	if s.paused {
		return nil, ErrPoolPaused
	}

	if s.canNotUpdateTokenRates {
		return nil, ErrBeforeSwapJoinExit
	}

	tokenAmountIn := params.TokenAmountIn
	tokenOut := params.TokenOut

	indexIn := s.GetTokenIndex(tokenAmountIn.Token)
	indexOut := s.GetTokenIndex(tokenOut)
	if indexIn < 0 || indexOut < 0 {
		return nil, ErrUnknownToken
	}

	amountIn := &tokenAmountIn.Amount

	balances := make([]*uint256.Int, len(s.Info.Reserves))
	for i := range s.Info.Reserves {
		balances[i] = s.Info.Reserves[i].Clone()
	}

	var (
		amountOut *uint256.Int
		swapInfo  *SwapInfo
		err       error
	)
	if tokenAmountIn.Token == s.Info.Address || tokenOut == s.Info.Address {
		amountOut, _, swapInfo, err = s.bptSimulator._swapWithBpt(true, amountIn, balances, indexIn, indexOut)
	} else {
		amountOut, _, swapInfo, err = s.regularSimulator._swapGivenIn(amountIn, balances, indexIn, indexOut)
	}
	if err != nil {
		return nil, err
	}

	return &pool.CalcAmtOutResult{
		TokenAmountOut: &pool.TokenAmt{
			Token:  tokenOut,
			Amount: *amountOut,
		},
		Gas:      DefaultGas.Swap,
		SwapInfo: swapInfo,
	}, nil
}

func (s *PoolSimulator) CalcAmtIn(params pool.CalcAmtInParams) (*pool.CalcAmtInResult, error) {
	if s.paused {
		return nil, ErrPoolPaused
	}

	if s.canNotUpdateTokenRates {
		return nil, ErrBeforeSwapJoinExit
	}

	tokenAmountOut := params.TokenAmountOut
	tokenIn := params.TokenIn

	indexIn := s.GetTokenIndex(tokenIn)
	indexOut := s.GetTokenIndex(tokenAmountOut.Token)
	if indexIn < 0 || indexOut < 0 {
		return nil, ErrUnknownToken
	}

	amountIn := &tokenAmountOut.Amount

	balances := make([]*uint256.Int, len(s.Info.Reserves))
	for i := range s.Info.Reserves {
		balances[i] = s.Info.Reserves[i].Clone()
	}

	var (
		amountOut *uint256.Int
		swapInfo  *SwapInfo
		err       error
	)
	if tokenAmountOut.Token == s.Info.Address || tokenIn == s.Info.Address {
		amountOut, _, swapInfo, err = s.bptSimulator._swapWithBpt(false, amountIn, balances, indexIn, indexOut)
	} else {
		amountOut, _, swapInfo, err = s.regularSimulator._swapGivenOut(amountIn, balances, indexIn, indexOut)
	}
	if err != nil {
		return nil, err
	}

	return &pool.CalcAmtInResult{
		TokenAmountIn: &pool.TokenAmt{Token: tokenIn, Amount: *amountOut},
		Gas:           DefaultGas.Swap,
		SwapInfo:      swapInfo,
	}, nil
}

func (s *PoolSimulator) GetMetaInfo(tokenIn string, tokenOut string) any {
	return PoolMetaInfo{
		Vault:           s.vault,
		PoolID:          s.poolID,
		TokenOutIndex:   s.GetTokenIndex(tokenOut),
		BlockNumber:     s.Info.BlockNumber,
		ApprovalAddress: s.GetApprovalAddress(tokenIn, tokenOut),
	}
}

func (s *PoolSimulator) GetApprovalAddress(_, _ string) string {
	return s.vault
}

// CloneState gives the clone one reserves slice shared by all three pools, as NewPoolSimulator does.
// UpdateState writes reserves and bptSimulator's tokenRateCaches by index, so both are copied.
func (s *PoolSimulator) CloneState() pool.IPoolSim {
	cloned := *s
	reserves := slices.Clone(s.Info.Reserves)
	cloned.Info.Reserves = reserves
	if s.regularSimulator != nil {
		reg := *s.regularSimulator
		reg.Info.Reserves = reserves
		cloned.regularSimulator = &reg
	}
	if s.bptSimulator != nil {
		bpt := *s.bptSimulator
		bpt.Info.Reserves = reserves
		bpt.tokenRateCaches = slices.Clone(s.bptSimulator.tokenRateCaches)
		cloned.bptSimulator = &bpt
	}
	return &cloned
}

func (s *PoolSimulator) UpdateState(params pool.UpdateStateParams) {
	if params.TokenAmountIn.Token == s.Info.Address || params.TokenAmountOut.Token == s.Info.Address {
		s.bptSimulator.updateState(params)
		return
	}

	s.regularSimulator.updateState(params)
}

// GetReserves reports a reserve that wrapped below zero as 0. The swap math reads it as two's complement.
func (s *PoolSimulator) GetReserves() []uint256.Int {
	reserves := slices.Clone(s.Info.Reserves)
	for i := range reserves {
		if reserves[i].Sign() < 0 {
			reserves[i].Clear()
		}
	}
	return reserves
}

func (s *PoolSimulator) CalcLimit() map[string]*uint256.Int {
	tokens, reserves := s.GetTokens(), s.GetReserves()
	inventory := make(map[string]*uint256.Int, len(tokens))
	for i, token := range tokens {
		inventory[token] = &reserves[i]
	}
	return inventory
}

// https://etherscan.io/address/0x2ba7aa2213fa2c909cd9e46fed5a0059542b36b0#code#F22#L696
/**
 * @dev Reverses the `scalingFactor` applied to `amount`, resulting in a smaller or equal value depending on
 * whether it needed scaling or not. The result is rounded down.
 */
func _downscaleDown(amount *uint256.Int, scalingFactor *uint256.Int) (*uint256.Int, error) {
	return math.FixedPoint.DivDown(amount, scalingFactor)
}

// https://etherscan.io/address/0x2ba7aa2213fa2c909cd9e46fed5a0059542b36b0#code#F22#L717
/**
 * @dev Reverses the `scalingFactor` applied to `amount`, resulting in a smaller or equal value depending on
 * whether it needed scaling or not. The result is rounded up.
 */
func _downscaleUp(amount *uint256.Int, scalingFactor *uint256.Int) (*uint256.Int, error) {
	return math.FixedPoint.DivUp(amount, scalingFactor)
}

// https://etherscan.io/address/0x2ba7aa2213fa2c909cd9e46fed5a0059542b36b0#code#F22#L683
/**
 * @dev Same as `_upscale`, but for an entire array. This function does not return anything, but instead *mutates*
 * the `amounts` array.
 */
func _upscaleArray(balances []*uint256.Int, scalingFactors []*uint256.Int) ([]*uint256.Int, error) {
	upscaled := make([]*uint256.Int, len(balances))
	for i, balance := range balances {
		upscaledI, err := _upscale(balance, scalingFactors[i])
		if err != nil {
			return nil, err
		}
		upscaled[i] = upscaledI
	}
	return upscaled, nil
}

// https://etherscan.io/address/0x2ba7aa2213fa2c909cd9e46fed5a0059542b36b0#code#F22#L671
/**
 * @dev Applies `scalingFactor` to `amount`, resulting in a larger or equal value depending on whether it needed
 * scaling or not.
 */
func _upscale(amount *uint256.Int, scalingFactor *uint256.Int) (*uint256.Int, error) {
	return math.FixedPoint.MulDown(amount, scalingFactor)
}

func _dropBptItem(amounts []*uint256.Int, bptIndex int) []*uint256.Int {
	amountsWithoutBpt := make([]*uint256.Int, len(amounts)-1)

	for i := range amountsWithoutBpt {
		if i < bptIndex {
			amountsWithoutBpt[i] = amounts[i]
			continue
		}
		amountsWithoutBpt[i] = amounts[i+1]
	}

	return amountsWithoutBpt
}

func _skipBptIndex(index int, bptIndex int) int {
	if index < bptIndex {
		return index
	}
	return index - 1
}
