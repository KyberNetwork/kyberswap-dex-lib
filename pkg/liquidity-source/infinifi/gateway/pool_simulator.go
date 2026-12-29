package gateway

import (
	"slices"
	"strings"

	"github.com/goccy/go-json"
	"github.com/holiman/uint256"
	"github.com/samber/lo"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/big256"
)

type PoolSimulator struct {
	pool.Sim
	Extra

	// Token addresses for quick lookup
	usdc        string
	iusd        string
	siusd       string
	liusdTokens []string
}

// Register the pool simulator factory
var _ = pool.RegisterFactory0(DexType, NewPoolSimulator)

func NewPoolSimulator(entityPool entity.Pool) (*PoolSimulator, error) {
	var extra Extra
	if err := json.Unmarshal([]byte(entityPool.Extra), &extra); err != nil {
		return nil, err
	}

	sim, err := pool.SimFromEntity(entityPool)
	if err != nil {
		return nil, err
	}

	tokens := sim.Info.Tokens
	liusdTokenAddrs := make([]string, 0)
	if len(tokens) > 3 {
		liusdTokenAddrs = tokens[3:]
	}

	return &PoolSimulator{
		Sim:         sim,
		usdc:        tokens[0],
		iusd:        tokens[1],
		siusd:       tokens[2],
		liusdTokens: liusdTokenAddrs,
		Extra:       extra,
	}, nil
}

func (s *PoolSimulator) CalcAmtOut(params pool.CalcAmtOutParams) (*pool.CalcAmtOutResult, error) {
	tokenIn := strings.ToLower(params.TokenAmountIn.Token)
	tokenOut := strings.ToLower(params.TokenOut)
	amountIn := &params.TokenAmountIn.Amount

	// Check if contract is paused
	if s.IsPaused {
		return nil, ErrContractPaused
	}

	// Determine swap type and calculate output
	var amountOut *uint256.Int
	var err error
	var gas int64
	var swapInfo SwapInfo
	switch {
	case tokenIn == s.usdc && tokenOut == s.iusd:
		// USDC → iUSD (mint)
		swapInfo = SwapInfo{
			Action:            ActionMint,
			QuoterControllers: []string{MintControllerAddress},
		}
		amountOut, err = s.calculateMint(amountIn)
		gas = gasMint

	case tokenIn == s.iusd && tokenOut == s.usdc:
		// iUSD → USDC (redeem)
		swapInfo = SwapInfo{
			Action:            ActionRedeem,
			QuoterControllers: []string{RedeemControllerAddress},
		}
		amountOut, err = s.calculateRedeem(amountIn)
		gas = gasRedeem

	case tokenIn == s.iusd && tokenOut == s.siusd:
		// iUSD → siUSD (stake)
		swapInfo = SwapInfo{
			Action: ActionStake,
		}
		amountOut, err = s.calculateStake(amountIn)
		gas = gasStake

	case tokenIn == s.siusd && tokenOut == s.iusd:
		// siUSD → iUSD (unstake)
		swapInfo = SwapInfo{
			Action: ActionUnstake,
		}
		amountOut, err = s.calculateUnstake(amountIn)
		gas = gasUnstake

	case tokenIn == s.iusd && s.isLIUSD(tokenOut):
		// iUSD → liUSD (lock/createPosition)
		bucketIndex := s.getLIUSDIndex(tokenOut)
		swapInfo = SwapInfo{
			Action:            ActionCreatePosition,
			QuoterControllers: []string{LockControllerAddress},
			UnwindingEpochs:   int(s.LIUSDBuckets[bucketIndex].Index),
		}
		amountOut, err = s.calculateLock(amountIn, bucketIndex)
		gas = gasCreatePosition

	case tokenIn == s.usdc && tokenOut == s.siusd:
		// USDC → siUSD (mintAndStake)
		swapInfo = SwapInfo{
			Action:            ActionMintAndStake,
			QuoterControllers: []string{MintControllerAddress},
		}
		amountOut, err = s.calculateMintAndStake(amountIn)
		gas = gasMintAndStake

	case tokenIn == s.usdc && s.isLIUSD(tokenOut):
		// USDC → liUSD (mintAndLock)
		bucketIndex := s.getLIUSDIndex(tokenOut)
		swapInfo = SwapInfo{
			Action:            ActionMintAndLock,
			QuoterControllers: []string{MintControllerAddress, LockControllerAddress},
			UnwindingEpochs:   int(s.LIUSDBuckets[bucketIndex].Index),
		}
		amountOut, err = s.calculateMintAndLock(amountIn, bucketIndex)
		gas = gasMintAndLock

	case tokenIn == s.siusd && tokenOut == s.usdc:
		// siUSD → USDC (unstakeAndRedeem)
		swapInfo = SwapInfo{
			Action:            ActionUnstakeAndRedeem,
			QuoterControllers: []string{RedeemControllerAddress},
		}
		amountOut, err = s.calculateUnstakeAndRedeem(amountIn)
		gas = gasUnstakeAndRedeem

	default:
		// All other paths are unsupported
		return nil, ErrSwapNotSupported
	}
	if err != nil {
		return nil, err
	}

	return &pool.CalcAmtOutResult{
		TokenAmountOut: &pool.TokenAmt{
			Token:  tokenOut,
			Amount: *amountOut,
		},
		SwapInfo: swapInfo,
		Gas:      gas,
	}, nil
}

// calculateMint: USDC → iUSD (1:1 via MintController)
func (s *PoolSimulator) calculateMint(usdcAmount *uint256.Int) (*uint256.Int, error) {
	iusdAmount, overflow := new(uint256.Int).MulOverflow(usdcAmount, big256.TenPow(12))
	if overflow {
		return nil, ErrOverflow
	}
	return iusdAmount, nil
}

func (s *PoolSimulator) calculateRedeem(iusdAmount *uint256.Int) (*uint256.Int, error) {
	if s.Redeem == nil {
		// never tracked: keep the 1:1 assumption
		return new(uint256.Int).Div(iusdAmount, big256.TenPow(12)), nil
	}
	if s.Redeem.Unreadable {
		return nil, ErrRedeemStateUnreadable
	}
	if s.Redeem.Paused {
		return nil, ErrContractPaused
	}
	if !s.Redeem.QueueLength.IsZero() {
		return nil, ErrRedemptionQueued
	}
	var want uint256.Int
	amount := iusdAmount
	if amount.Lt(s.Redeem.MinAmount) {
		return nil, ErrRedeemAmountTooLow
	}
	// assetAmountOut = _convertReceiptToAsset(amount, convertRatio)
	big256.MulWadDown(&want, amount, s.Redeem.Ratio)
	if want.IsZero() {
		return nil, ErrRedeemAmountTooLow
	}
	capacity, err := s.redeemCapacity()
	if err != nil {
		return nil, err
	}
	if capacity.Lt(&want) {
		return nil, pool.ErrNotEnoughInventory
	}
	return &want, nil
}

// redeemCapacity is RedeemController.liquidity() as seen after the hook ran.
func (s *PoolSimulator) redeemCapacity() (uint256.Int, error) {
	var capacity uint256.Int
	capacity.Set(s.Redeem.Liquidity)
	if s.Redeem.HookPaused {
		return capacity, nil
	}
	for i := range s.Redeem.Farms {
		farm := &s.Redeem.Farms[i]
		if !farm.IsFarm || farm.Paused || farm.Liquidity.IsZero() {
			continue
		}
		// ManualRebalancer.singleMovement reverts on its own pause
		if s.Redeem.RebalancerPaused {
			return capacity, ErrContractPaused
		}
		capacity.Add(&capacity, farm.Liquidity)
	}
	return capacity, nil
}

// calculateStake: iUSD → siUSD (ERC4626 share conversion)
// mulDiv returns x*y/d rounded down, at full precision.
func mulDiv(x, y, d *uint256.Int) (*uint256.Int, error) {
	if d.IsZero() {
		return nil, ErrOverflow
	}
	res, overflow := new(uint256.Int).MulDivOverflow(x, y, d)
	if overflow {
		return nil, ErrOverflow
	}
	return res, nil
}

func (s *PoolSimulator) calculateStake(iusdAmount *uint256.Int) (*uint256.Int, error) {
	if s.SIUSDTotalAssets.IsZero() || s.SIUSDSupply.IsZero() {
		return iusdAmount.Clone(), nil
	}
	return mulDiv(iusdAmount, s.SIUSDSupply, s.SIUSDTotalAssets)
}

func (s *PoolSimulator) calculateUnstake(siusdAmount *uint256.Int) (*uint256.Int, error) {
	if s.SIUSDSupply.IsZero() {
		return new(uint256.Int), nil
	}
	return mulDiv(siusdAmount, s.SIUSDTotalAssets, s.SIUSDSupply)
}

func (s *PoolSimulator) calculateLock(iusdAmount *uint256.Int, bucketIndex int) (*uint256.Int, error) {
	// https://etherscan.io/address/0x1d95cc100d6cd9c7bbdbd7cb328d99b3d6037ff7#code#F16#L207

	totalShares := s.LIUSDBuckets[bucketIndex].TotalSupply
	totalReceiptTokens := s.LIUSDBuckets[bucketIndex].BucketData.TotalReceiptTokens

	if totalShares.IsZero() {
		return iusdAmount.Clone(), nil
	}
	return mulDiv(iusdAmount, totalShares, totalReceiptTokens)
}

func (s *PoolSimulator) calculateMintAndStake(usdcAmount *uint256.Int) (*uint256.Int, error) {
	iusdAmount, err := s.calculateMint(usdcAmount)
	if err != nil {
		return nil, err
	}
	return s.calculateStake(iusdAmount)
}

func (s *PoolSimulator) calculateMintAndLock(usdcAmount *uint256.Int, bucketIndex int) (*uint256.Int, error) {
	iusdAmount, err := s.calculateMint(usdcAmount)
	if err != nil {
		return nil, err
	}
	return s.calculateLock(iusdAmount, bucketIndex)
}

func (s *PoolSimulator) calculateUnstakeAndRedeem(siusdAmount *uint256.Int) (*uint256.Int, error) {
	iusdAmount, err := s.calculateUnstake(siusdAmount)
	if err != nil {
		return nil, err
	}
	return s.calculateRedeem(iusdAmount)
}

func (s *PoolSimulator) getLIUSDIndex(tokenAddr string) int {
	for i, addr := range s.liusdTokens {
		if addr == tokenAddr {
			return i
		}
	}
	return -1
}

// isLIUSD checks if a token address is one of the liUSD tokens
func (s *PoolSimulator) isLIUSD(tokenAddr string) bool {
	return lo.Contains(s.liusdTokens, tokenAddr)
}

func (s *PoolSimulator) UpdateState(params pool.UpdateStateParams) {
	tokenIn := strings.ToLower(params.TokenAmountIn.Token)
	tokenOut := strings.ToLower(params.TokenAmountOut.Token)
	amountIn := &params.TokenAmountIn.Amount
	amountOut := &params.TokenAmountOut.Amount

	// Update state based on swap type
	switch {
	case tokenIn == s.usdc && tokenOut == s.iusd:
		// USDC → iUSD (mint)
		s.IUSDSupply = new(uint256.Int).Add(s.IUSDSupply, amountOut)

	case tokenIn == s.iusd && tokenOut == s.usdc:
		// iUSD → USDC (redeem)
		s.applyRedeem(amountIn)

	case tokenIn == s.iusd && tokenOut == s.siusd:
		// iUSD → siUSD (stake)
		s.SIUSDTotalAssets = new(uint256.Int).Add(s.SIUSDTotalAssets, amountIn)
		s.SIUSDSupply = new(uint256.Int).Add(s.SIUSDSupply, amountOut)

	case tokenIn == s.siusd && tokenOut == s.iusd:
		// siUSD → iUSD (unstake)
		s.SIUSDTotalAssets = subFloor(s.SIUSDTotalAssets, amountOut)
		s.SIUSDSupply = subFloor(s.SIUSDSupply, amountIn)

	case tokenIn == s.iusd && s.isLIUSD(tokenOut):
		// iUSD → liUSD (lock/createPosition)
		for i, liusdAddr := range s.liusdTokens {
			if tokenOut == liusdAddr {
				s.LIUSDBuckets[i].TotalSupply = new(uint256.Int).Add(s.LIUSDBuckets[i].TotalSupply, amountOut)
				s.LIUSDBuckets[i].BucketData.TotalReceiptTokens = new(uint256.Int).Add(s.LIUSDBuckets[i].BucketData.TotalReceiptTokens,
					amountIn)
				break
			}
		}

	case tokenIn == s.usdc && tokenOut == s.siusd:
		// USDC → siUSD (mintAndStake)
		// Calculate intermediate iUSD amount
		iusdAmount, _ := s.calculateMint(amountIn) // cannot fail: CalcAmtOut computed it
		// Update iUSD supply (mint)
		s.IUSDSupply = new(uint256.Int).Add(s.IUSDSupply, iusdAmount)
		// Update siUSD vault state (stake)
		s.SIUSDTotalAssets = new(uint256.Int).Add(s.SIUSDTotalAssets, iusdAmount)
		s.SIUSDSupply = new(uint256.Int).Add(s.SIUSDSupply, amountOut)

	case tokenIn == s.usdc && s.isLIUSD(tokenOut):
		// USDC → liUSD (mintAndLock)
		// Calculate intermediate iUSD amount
		iusdAmount, _ := s.calculateMint(amountIn) // cannot fail: CalcAmtOut computed it
		// Update iUSD supply (mint)
		s.IUSDSupply = new(uint256.Int).Add(s.IUSDSupply, iusdAmount)
		// Update liUSD bucket state (lock)
		for i, liusdAddr := range s.liusdTokens {
			if tokenOut == liusdAddr {
				s.LIUSDBuckets[i].TotalSupply = new(uint256.Int).Add(s.LIUSDBuckets[i].TotalSupply, amountOut)
				s.LIUSDBuckets[i].BucketData.TotalReceiptTokens = new(uint256.Int).Add(s.LIUSDBuckets[i].BucketData.TotalReceiptTokens,
					iusdAmount)
				break
			}
		}

	case tokenIn == s.siusd && tokenOut == s.usdc:
		// siUSD → USDC (unstakeAndRedeem)
		// Calculate intermediate iUSD amount
		iusdAmount, _ := s.calculateUnstake(amountIn) // cannot fail: CalcAmtOut computed it
		// Update siUSD vault state (unstake)
		s.SIUSDTotalAssets = subFloor(s.SIUSDTotalAssets, iusdAmount)
		s.SIUSDSupply = subFloor(s.SIUSDSupply, amountIn)
		// Update iUSD supply (redeem)
		s.applyRedeem(iusdAmount)
	}
	// Update reserves for display
	s.Info.Reserves[1] = *s.SIUSDTotalAssets
	s.Info.Reserves[2] = *s.SIUSDSupply
	for i, bucket := range s.LIUSDBuckets {
		if i+2 < len(s.Info.Reserves) {
			s.Info.Reserves[i+2] = *bucket.TotalSupply
		}
	}
}

// applyRedeem consumes a redeem calculateRedeem quoted, which the controller pays in full: the
// hook moves the asset amount out of the farms in priority order, the controller pays it and the
// receipt tokens are burned.
// subFloor returns max(x-y, 0): the quotes do not bound an unstake by the siUSD supply.
func subFloor(x, y *uint256.Int) *uint256.Int {
	res, underflow := new(uint256.Int).SubOverflow(x, y)
	if underflow {
		res.Clear()
	}
	return res
}

func (s *PoolSimulator) applyRedeem(iusdAmount *uint256.Int) {
	if s.Redeem == nil {
		s.IUSDSupply = subFloor(s.IUSDSupply, iusdAmount)
		return
	}
	var want, remaining, pull uint256.Int
	big256.MulWadDown(&want, iusdAmount, s.Redeem.Ratio)
	remaining.Set(&want)

	if !s.Redeem.HookPaused {
		for i := range s.Redeem.Farms {
			farm := &s.Redeem.Farms[i]
			if remaining.IsZero() || !farm.IsFarm || farm.Paused || farm.Liquidity.IsZero() {
				continue
			}
			pull.Set(big256.Min(farm.Liquidity, &remaining))
			farm.Liquidity.Sub(farm.Liquidity, &pull)
			s.Redeem.Liquidity.Add(s.Redeem.Liquidity, &pull)
			remaining.Sub(&remaining, &pull)
		}
	}
	s.Redeem.Liquidity.Sub(s.Redeem.Liquidity, &want)
	s.IUSDSupply = subFloor(s.IUSDSupply, iusdAmount)
}

func (s *PoolSimulator) GetMetaInfo(_ string, _ string) any {
	return Meta{
		BlockNumber: s.Info.BlockNumber,
	}
}

func (s *PoolSimulator) CloneState() pool.IPoolSim {
	cloned := *s

	// Deep copy the integer fields
	cloned.IUSDSupply = new(uint256.Int).Set(s.IUSDSupply)
	cloned.SIUSDTotalAssets = new(uint256.Int).Set(s.SIUSDTotalAssets)
	cloned.SIUSDSupply = new(uint256.Int).Set(s.SIUSDSupply)

	// Deep copy liUSD supplies and total receipts
	cloned.LIUSDBuckets = make([]bucket, len(s.LIUSDBuckets))
	for i := range s.LIUSDBuckets {
		cloned.LIUSDBuckets[i] = bucket{
			Index:       s.LIUSDBuckets[i].Index,
			TotalSupply: new(uint256.Int).Set(s.LIUSDBuckets[i].TotalSupply),
			BucketData: bucketData{
				ShareToken:         s.LIUSDBuckets[i].BucketData.ShareToken,
				TotalReceiptTokens: new(uint256.Int).Set(s.LIUSDBuckets[i].BucketData.TotalReceiptTokens),
				Multiplier:         new(uint256.Int).Set(s.LIUSDBuckets[i].BucketData.Multiplier),
			},
		}
	}
	if s.Redeem != nil {
		cloned.Redeem = s.Redeem.clone()
	}

	// Clone reserves
	cloned.Info.Reserves = slices.Clone(s.Info.Reserves)

	return &cloned
}

func (r *RedeemState) clone() *RedeemState {
	cloned := *r
	cloned.Ratio = new(uint256.Int).Set(r.Ratio)
	cloned.Liquidity = new(uint256.Int).Set(r.Liquidity)
	cloned.QueueLength = new(uint256.Int).Set(r.QueueLength)
	cloned.MinAmount = new(uint256.Int).Set(r.MinAmount)
	cloned.Farms = make([]RedeemFarm, len(r.Farms))
	for i := range r.Farms {
		cloned.Farms[i] = r.Farms[i]
		cloned.Farms[i].Liquidity = new(uint256.Int).Set(r.Farms[i].Liquidity)
	}
	return &cloned
}
