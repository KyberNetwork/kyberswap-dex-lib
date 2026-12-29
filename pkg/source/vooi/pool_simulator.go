package vooi

import (
	"errors"
	"fmt"

	"github.com/KyberNetwork/logger"
	"github.com/goccy/go-json"
	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/wombat"
)

var (
	ErrPoolIsPaused         = errors.New("pool is paused")
	ErrAssetDeactivated     = errors.New("asset was deactivated by owner")
	ErrMaxSupplyExceeded    = errors.New("forbidden: max supply exceeded")
	ErrSameAddress          = errors.New("same address")
	ErrInitialAmountTooHigh = errors.New("initial amount too high")
	ErrInvalidValue         = errors.New("invalid value")
	ErrNotEnoughCash        = errors.New("not enough cash")
	ErrAmountTooLow         = errors.New("amount too low")
	ErrForbidden            = errors.New("forbidden")
)

type (
	PoolSimulator struct {
		pool.Sim

		a      *uint256.Int
		lpFee  *uint256.Int
		paused bool

		assetByToken map[string]Asset
		indexByToken map[string]int

		gas Gas
	}

	PoolExtra struct {
		AssetByToken map[string]Asset `json:"assetByToken"`
		IndexByToken map[string]int   `json:"indexByToken"`
		A            *uint256.Int     `json:"a"`
		LPFee        *uint256.Int     `json:"lpFee"`
		Paused       bool             `json:"paused"`
	}

	PoolSimulatorMetadata struct {
		FromID      int    `json:"fromId"`
		ToID        int    `json:"toId"`
		BlockNumber uint64 `json:"blockNumber"`
	}

	Gas struct {
		Swap int64
	}

	vooiSwapInfo struct {
		newFromAssetCash uint256.Int
		newToAssetCash   uint256.Int
	}
)

var _ = pool.RegisterFactory0(DexTypeVooi, NewPoolSimulator)

func NewPoolSimulator(entityPool entity.Pool) (*PoolSimulator, error) {
	var poolExtra PoolExtra
	if err := json.Unmarshal([]byte(entityPool.Extra), &poolExtra); err != nil {
		return nil, err
	}

	sim, err := pool.SimFromEntity(entityPool)
	if err != nil {
		return nil, err
	}

	return &PoolSimulator{
		Sim: sim,

		a:      poolExtra.A,
		lpFee:  poolExtra.LPFee,
		paused: poolExtra.Paused,

		assetByToken: poolExtra.AssetByToken,
		indexByToken: poolExtra.IndexByToken,

		gas: defaultGas,
	}, nil
}

// CalcAmtOut calculate amount out from amount in, token in and token out
// Reference: https://lineascan.build/address/0xBc7f67fA9C72f9fcCf917cBCEe2a50dEb031462A
func (s *PoolSimulator) CalcAmtOut(
	param pool.CalcAmtOutParams,
) (res *pool.CalcAmtOutResult, err error) {
	// the math panics where the contract reverts
	defer func() {
		if r := recover(); r != nil {
			res, err = nil, fmt.Errorf("swap failed: %v", r)
		}
	}()

	tokenAmountIn := param.TokenAmountIn
	tokenOut := param.TokenOut
	if s.paused {
		return nil, ErrPoolIsPaused
	}

	if tokenAmountIn.Token == tokenOut {
		return nil, ErrSameAddress
	}

	// the amount is an int256 on chain: the top bit is the sign
	if tokenAmountIn.Amount.Sign() <= 0 {
		return nil, ErrInvalidValue
	}

	fromAsset, toAsset := s.assetByToken[tokenAmountIn.Token], s.assetByToken[tokenOut]

	if !fromAsset.Active {
		return nil, ErrAssetDeactivated
	}

	if !toAsset.Active {
		return nil, ErrAssetDeactivated
	}

	fromAmount := wombat.ToWAD(&tokenAmountIn.Amount, fromAsset.Decimals)
	if wombat.Add(fromAsset.Cash, fromAmount).Gt(fromAsset.MaxSupply) {
		return nil, ErrMaxSupplyExceeded
	}

	actualToAmount, _, newFromAssetCash, newToAssetCash, err := s._swap(
		fromAsset,
		toAsset,
		fromAmount,
		new(uint256.Int),
	)
	if err != nil {
		return nil, err
	}

	actualToAmount = wombat.FromWAD(actualToAmount, toAsset.Decimals)

	return &pool.CalcAmtOutResult{
		TokenAmountOut: &pool.TokenAmt{Token: tokenOut, Amount: *actualToAmount},
		Gas:            s.gas.Swap,
		SwapInfo: vooiSwapInfo{
			newFromAssetCash: *newFromAssetCash,
			newToAssetCash:   *newToAssetCash,
		},
	}, nil
}

// CloneState is unimplemented.
func (s *PoolSimulator) CloneState() pool.IPoolSim { return nil }

func (s *PoolSimulator) UpdateState(params pool.UpdateStateParams) {
	swapInfo, ok := params.SwapInfo.(vooiSwapInfo)
	if !ok {
		logger.Warnf("failed to UpdateState for Vooi %v %v pool, wrong swapInfo type", s.Info.Address, s.Info.Exchange)
		return
	}
	fromAsset, toAsset := s.assetByToken[params.TokenAmountIn.Token], s.assetByToken[params.TokenAmountOut.Token]

	fromAsset.Cash = new(uint256.Int).Set(&swapInfo.newFromAssetCash)
	toAsset.Cash = new(uint256.Int).Set(&swapInfo.newToAssetCash)

	s.assetByToken[params.TokenAmountIn.Token] = fromAsset
	s.assetByToken[params.TokenAmountOut.Token] = toAsset
}

func (s *PoolSimulator) GetMetaInfo(tokenIn string, tokenOut string) any {
	return PoolSimulatorMetadata{
		FromID:      s.indexByToken[tokenIn],
		ToID:        s.indexByToken[tokenOut],
		BlockNumber: s.Info.BlockNumber,
	}
}

// _swap expect fromAmount and minimumToAmount to be in WAD
func (s *PoolSimulator) _swap(
	fromAsset Asset,
	toAsset Asset,
	fromAmount *uint256.Int,
	minimumToAmount *uint256.Int,
) (*uint256.Int, *uint256.Int, *uint256.Int, *uint256.Int, error) {
	newFromAssetCash, overflow := new(uint256.Int).AddOverflow(fromAmount, fromAsset.Cash)
	if overflow {
		return nil, nil, nil, nil, ErrInitialAmountTooHigh
	}

	actualToAmount, lpFeeAmount, err := s._quoteFrom(fromAsset, toAsset, fromAmount)
	if err != nil {
		return nil, nil, nil, nil, err
	}

	if minimumToAmount.Gt(actualToAmount) {
		return nil, nil, nil, nil, ErrAmountTooLow
	}

	// actualToAmount <= toCash (_quoteFrom checks)
	newToAssetCash := wombat.Add(wombat.Sub(toAsset.Cash, actualToAmount), lpFeeAmount)

	// revert if cov ratio < 1% to avoid precision error
	if wombat.WDiv(newToAssetCash, toAsset.Liability).Lt(minCovRatio) {
		return nil, nil, nil, nil, ErrForbidden
	}

	return actualToAmount, lpFeeAmount, newFromAssetCash, newToAssetCash, nil
}

// _quoteFrom Quotes the actual amount user would receive in a swap, taking in account slippage and lpFeeAmount
//   - @param fromAsset The initial asset
//   - @param toAsset The asset wanted by user
//   - @param fromAmount The amount to quote
//   - @return actualToAmount The actual amount user would receive
//   - @return lpFeeAmount The lpFeeAmount that will be applied
//     */
func (s *PoolSimulator) _quoteFrom(
	fromAsset Asset,
	toAsset Asset,
	fromAmount *uint256.Int,
) (*uint256.Int, *uint256.Int, error) {
	var (
		toCash        = toAsset.Cash
		toLiability   = toAsset.Liability
		fromCash      = fromAsset.Cash
		fromLiability = fromAsset.Liability
		ampFactor     = s.a
	)

	if toLiability.IsZero() || fromLiability.IsZero() {
		return nil, nil, ErrInvalidValue
	}

	idealToAmount := wombat.SwapDy(fromCash, toCash, fromLiability, toLiability, fromAmount, ampFactor)

	if toCash.Lt(idealToAmount) {
		return nil, nil, ErrNotEnoughCash
	}

	lpFeeAmount := wombat.WMul(idealToAmount, s.lpFee)
	actualToAmount := idealToAmount
	if !fromAmount.IsZero() {
		actualToAmount = wombat.Sub(idealToAmount, lpFeeAmount)
	}

	return actualToAmount, lpFeeAmount, nil
}
