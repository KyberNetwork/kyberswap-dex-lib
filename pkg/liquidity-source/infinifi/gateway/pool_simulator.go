package gateway

import (
	"math/big"
	"strings"

	"github.com/goccy/go-json"
	"github.com/holiman/uint256"
	"github.com/samber/lo"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/big256"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/bignumber"
)

type PoolSimulator struct {
	pool.Pool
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

	tokens := make([]string, len(entityPool.Tokens))
	reserves := make([]*big.Int, len(entityPool.Reserves))
	for i, token := range entityPool.Tokens {
		tokens[i] = token.Address
	}
	for i, reserve := range entityPool.Reserves {
		reserves[i] = bignumber.NewBig(reserve)
	}

	// Identify token positions
	// tokens[0] = USDC
	// tokens[1] = iUSD
	// tokens[2] = siUSD
	// tokens[3+] = liUSD tokens
	liusdTokenAddrs := make([]string, 0)
	if len(tokens) > 3 {
		liusdTokenAddrs = tokens[3:]
	}

	return &PoolSimulator{
		Info: pool.PoolInfo{
			Address:     entityPool.Address,
			Exchange:    entityPool.Exchange,
			Type:        entityPool.Type,
			Tokens:      tokens,
			Reserves:    reserves,
			BlockNumber: entityPool.BlockNumber,
		},
		usdc:        tokens[0],
		iusd:        tokens[1],
		siusd:       tokens[2],
		liusdTokens: liusdTokenAddrs,
		Extra:       extra,
	}, nil
}

func (s *PoolSimulator) CalcAmountOut(params pool.CalcAmountOutParams) (*pool.CalcAmountOutResult, error) {
	tokenIn := strings.ToLower(params.TokenAmountIn.Token)
	tokenOut := strings.ToLower(params.TokenOut)
	amountIn := params.TokenAmountIn.Amount

	// Check if contract is paused
	if s.IsPaused {
		return nil, ErrContractPaused
	}

	// Determine swap type and calculate output
	var amountOut *big.Int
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
		amountOut = s.calculateMint(amountIn)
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
		amountOut = s.calculateStake(amountIn)
		gas = gasStake

	case tokenIn == s.siusd && tokenOut == s.iusd:
		// siUSD → iUSD (unstake)
		swapInfo = SwapInfo{
			Action: ActionUnstake,
		}
		amountOut = s.calculateUnstake(amountIn)
		gas = gasUnstake

	case tokenIn == s.iusd && s.isLIUSD(tokenOut):
		// iUSD → liUSD (lock/createPosition)
		bucketIndex := s.getLIUSDIndex(tokenOut)
		swapInfo = SwapInfo{
			Action:            ActionCreatePosition,
			QuoterControllers: []string{LockControllerAddress},
			UnwindingEpochs:   int(s.LIUSDBuckets[bucketIndex].Index),
		}
		amountOut = s.calculateLock(amountIn, bucketIndex)
		gas = gasCreatePosition

	case tokenIn == s.usdc && tokenOut == s.siusd:
		// USDC → siUSD (mintAndStake)
		swapInfo = SwapInfo{
			Action:            ActionMintAndStake,
			QuoterControllers: []string{MintControllerAddress},
		}
		amountOut = s.calculateMintAndStake(amountIn)
		gas = gasMintAndStake

	case tokenIn == s.usdc && s.isLIUSD(tokenOut):
		// USDC → liUSD (mintAndLock)
		bucketIndex := s.getLIUSDIndex(tokenOut)
		swapInfo = SwapInfo{
			Action:            ActionMintAndLock,
			QuoterControllers: []string{MintControllerAddress, LockControllerAddress},
			UnwindingEpochs:   int(s.LIUSDBuckets[bucketIndex].Index),
		}
		amountOut = s.calculateMintAndLock(amountIn, bucketIndex)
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

	return &pool.CalcAmountOutResult{
		TokenAmountOut: &pool.TokenAmount{
			Token:  tokenOut,
			Amount: amountOut,
		},
		Fee: &pool.TokenAmount{
			Token:  tokenIn,
			Amount: big.NewInt(0), // No fees on these operations
		},
		SwapInfo: swapInfo,
		Gas:      gas,
	}, nil
}

// calculateMint: USDC → iUSD (1:1 via MintController)
func (s *PoolSimulator) calculateMint(usdcAmount *big.Int) *big.Int {
	// MintController provides 1:1 conversion
	// USDC has 6 decimals, iUSD has 18 decimals
	// Need to scale: iUSD = USDC * 10^12
	iusdAmount := new(big.Int).Mul(usdcAmount, bignumber.TenPowInt(12))
	return iusdAmount
}

// calculateRedeem mirrors RedeemController.redeem: the beforeRedeemHook moves farmed funds into
// the controller and only the resulting liquidity is paid out. A redeem the controller cannot pay
// in full is not quoted: the contract would pay what it holds and queue the rest for the recipient,
// so the input is spent but not all of it comes back as output.
func (s *PoolSimulator) calculateRedeem(iusdAmount *big.Int) (*big.Int, error) {
	if s.Redeem == nil {
		// never tracked: keep the 1:1 assumption
		return new(big.Int).Div(iusdAmount, bignumber.TenPowInt(12)), nil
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
	var amount, want uint256.Int
	amount.SetFromBig(iusdAmount)
	if amount.Lt(s.Redeem.MinAmount) {
		return nil, ErrRedeemAmountTooLow
	}
	// assetAmountOut = _convertReceiptToAsset(amount, convertRatio)
	big256.MulWadDown(&want, &amount, s.Redeem.Ratio)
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
	return want.ToBig(), nil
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
func (s *PoolSimulator) calculateStake(iusdAmount *big.Int) *big.Int {
	// ERC4626 formula: shares = assets * totalShares / totalAssets
	// If totalAssets == 0 (first deposit), shares = assets (1:1)
	if s.SIUSDTotalAssets.Sign() == 0 || s.SIUSDSupply.Sign() == 0 {
		return new(big.Int).Set(iusdAmount)
	}

	// shares = iusdAmount * siusdSupply / siusdTotalAssets
	siusdShares := new(big.Int).Mul(iusdAmount, s.SIUSDSupply)
	siusdShares.Div(siusdShares, s.SIUSDTotalAssets)

	return siusdShares
}

// calculateUnstake: siUSD → iUSD (ERC4626 share redemption)
func (s *PoolSimulator) calculateUnstake(siusdAmount *big.Int) *big.Int {
	// ERC4626 formula: assets = shares * totalAssets / totalShares
	// If totalShares == 0, return 0 (edge case)
	if s.SIUSDSupply.Sign() == 0 {
		return big.NewInt(0)
	}

	// assets = siusdAmount * siusdTotalAssets / siusdSupply
	iusdAmount := new(big.Int).Mul(siusdAmount, s.SIUSDTotalAssets)
	iusdAmount.Div(iusdAmount, s.SIUSDSupply)

	return iusdAmount
}

// calculateLock: iUSD → liUSD (share-based conversion via LockingController)
func (s *PoolSimulator) calculateLock(iusdAmount *big.Int, bucketIndex int) *big.Int {
	// LockingController.createPosition (line 216):
	// newShares = totalShares == 0 ? amount : amount.mulDivDown(totalShares, data.totalReceiptTokens)

	totalShares := s.LIUSDBuckets[bucketIndex].TotalSupply
	totalReceiptTokens := s.LIUSDBuckets[bucketIndex].BucketData.TotalReceiptTokens

	// If first deposit (no shares yet), 1:1 conversion
	if totalShares.Sign() == 0 {
		return new(big.Int).Set(iusdAmount)
	}

	// Otherwise: shares = iusdAmount * totalShares / totalReceiptTokens
	liusdShares := new(big.Int).Mul(iusdAmount, totalShares)
	liusdShares.Div(liusdShares, totalReceiptTokens)

	return liusdShares
}

// calculateMintAndStake: USDC → siUSD (combined mint + stake)
func (s *PoolSimulator) calculateMintAndStake(usdcAmount *big.Int) *big.Int {
	// First: USDC → iUSD (mint with decimal scaling)
	iusdAmount := s.calculateMint(usdcAmount)

	// Second: iUSD → siUSD (stake with ERC4626 conversion)
	siusdAmount := s.calculateStake(iusdAmount)

	return siusdAmount
}

// calculateMintAndLock: USDC → liUSD (combined mint + lock)
func (s *PoolSimulator) calculateMintAndLock(usdcAmount *big.Int, bucketIndex int) *big.Int {
	// First: USDC → iUSD (mint with decimal scaling)
	iusdAmount := s.calculateMint(usdcAmount)

	// Second: iUSD → liUSD (lock with bucket conversion)
	liusdAmount := s.calculateLock(iusdAmount, bucketIndex)

	return liusdAmount
}

// calculateUnstakeAndRedeem: siUSD → USDC (combined unstake + redeem)
func (s *PoolSimulator) calculateUnstakeAndRedeem(siusdAmount *big.Int) (*big.Int, error) {
	// First: siUSD → iUSD (unstake with ERC4626 conversion)
	iusdAmount := s.calculateUnstake(siusdAmount)

	// Second: iUSD → USDC (redeem with decimal scaling)
	return s.calculateRedeem(iusdAmount)
}

// getLIUSDIndex finds the index of a liUSD token in the liusdTokens array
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

func (s *PoolSimulator) UpdateBalance(params pool.UpdateBalanceParams) {
	tokenIn := strings.ToLower(params.TokenAmountIn.Token)
	tokenOut := strings.ToLower(params.TokenAmountOut.Token)
	amountIn := params.TokenAmountIn.Amount
	amountOut := params.TokenAmountOut.Amount

	// Update state based on swap type
	switch {
	case tokenIn == s.usdc && tokenOut == s.iusd:
		// USDC → iUSD (mint)
		s.IUSDSupply = new(big.Int).Add(s.IUSDSupply, amountOut)

	case tokenIn == s.iusd && tokenOut == s.usdc:
		// iUSD → USDC (redeem)
		s.applyRedeem(amountIn)

	case tokenIn == s.iusd && tokenOut == s.siusd:
		// iUSD → siUSD (stake)
		s.SIUSDTotalAssets = new(big.Int).Add(s.SIUSDTotalAssets, amountIn)
		s.SIUSDSupply = new(big.Int).Add(s.SIUSDSupply, amountOut)

	case tokenIn == s.siusd && tokenOut == s.iusd:
		// siUSD → iUSD (unstake)
		s.SIUSDTotalAssets = new(big.Int).Sub(s.SIUSDTotalAssets, amountOut)
		s.SIUSDSupply = new(big.Int).Sub(s.SIUSDSupply, amountIn)

	case tokenIn == s.iusd && s.isLIUSD(tokenOut):
		// iUSD → liUSD (lock/createPosition)
		for i, liusdAddr := range s.liusdTokens {
			if tokenOut == liusdAddr {
				s.LIUSDBuckets[i].TotalSupply = new(big.Int).Add(s.LIUSDBuckets[i].TotalSupply, amountOut)
				s.LIUSDBuckets[i].BucketData.TotalReceiptTokens = new(big.Int).Add(s.LIUSDBuckets[i].BucketData.TotalReceiptTokens,
					amountIn)
				break
			}
		}

	case tokenIn == s.usdc && tokenOut == s.siusd:
		// USDC → siUSD (mintAndStake)
		// Calculate intermediate iUSD amount
		iusdAmount := s.calculateMint(amountIn)
		// Update iUSD supply (mint)
		s.IUSDSupply = new(big.Int).Add(s.IUSDSupply, iusdAmount)
		// Update siUSD vault state (stake)
		s.SIUSDTotalAssets = new(big.Int).Add(s.SIUSDTotalAssets, iusdAmount)
		s.SIUSDSupply = new(big.Int).Add(s.SIUSDSupply, amountOut)

	case tokenIn == s.usdc && s.isLIUSD(tokenOut):
		// USDC → liUSD (mintAndLock)
		// Calculate intermediate iUSD amount
		iusdAmount := s.calculateMint(amountIn)
		// Update iUSD supply (mint)
		s.IUSDSupply = new(big.Int).Add(s.IUSDSupply, iusdAmount)
		// Update liUSD bucket state (lock)
		for i, liusdAddr := range s.liusdTokens {
			if tokenOut == liusdAddr {
				s.LIUSDBuckets[i].TotalSupply = new(big.Int).Add(s.LIUSDBuckets[i].TotalSupply, amountOut)
				s.LIUSDBuckets[i].BucketData.TotalReceiptTokens = new(big.Int).Add(s.LIUSDBuckets[i].BucketData.TotalReceiptTokens,
					iusdAmount)
				break
			}
		}

	case tokenIn == s.siusd && tokenOut == s.usdc:
		// siUSD → USDC (unstakeAndRedeem)
		// Calculate intermediate iUSD amount
		iusdAmount := s.calculateUnstake(amountIn)
		// Update siUSD vault state (unstake)
		s.SIUSDTotalAssets = new(big.Int).Sub(s.SIUSDTotalAssets, iusdAmount)
		s.SIUSDSupply = new(big.Int).Sub(s.SIUSDSupply, amountIn)
		// Update iUSD supply (redeem)
		s.applyRedeem(iusdAmount)
	}
	// Update reserves for display
	s.Info.Reserves[1] = new(big.Int).Set(s.SIUSDTotalAssets)
	s.Info.Reserves[2] = new(big.Int).Set(s.SIUSDSupply)
	for i, bucket := range s.LIUSDBuckets {
		if i+2 < len(s.Info.Reserves) {
			s.Info.Reserves[i+2] = new(big.Int).Set(bucket.TotalSupply)
		}
	}
}

// applyRedeem consumes a redeem calculateRedeem quoted, which the controller pays in full: the
// hook moves the asset amount out of the farms in priority order, the controller pays it and the
// receipt tokens are burned.
func (s *PoolSimulator) applyRedeem(iusdAmount *big.Int) {
	if s.Redeem == nil {
		s.IUSDSupply = new(big.Int).Sub(s.IUSDSupply, iusdAmount)
		return
	}
	var amount, want, remaining, pull uint256.Int
	amount.SetFromBig(iusdAmount)
	big256.MulWadDown(&want, &amount, s.Redeem.Ratio)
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
	s.IUSDSupply = new(big.Int).Sub(s.IUSDSupply, iusdAmount)
}

func (s *PoolSimulator) GetMetaInfo(_ string, _ string) any {
	return Meta{
		BlockNumber: s.Info.BlockNumber,
	}
}

func (s *PoolSimulator) CloneState() pool.IPoolSimulator {
	cloned := *s

	// Deep copy big.Int fields
	cloned.IUSDSupply = new(big.Int).Set(s.IUSDSupply)
	cloned.SIUSDTotalAssets = new(big.Int).Set(s.SIUSDTotalAssets)
	cloned.SIUSDSupply = new(big.Int).Set(s.SIUSDSupply)

	// Deep copy liUSD supplies and total receipts
	cloned.LIUSDBuckets = make([]bucket, len(s.LIUSDBuckets))
	for i := range s.LIUSDBuckets {
		cloned.LIUSDBuckets[i] = bucket{
			Index:       s.LIUSDBuckets[i].Index,
			TotalSupply: new(big.Int).Set(s.LIUSDBuckets[i].TotalSupply),
			BucketData: bucketData{
				ShareToken:         s.LIUSDBuckets[i].BucketData.ShareToken,
				TotalReceiptTokens: new(big.Int).Set(s.LIUSDBuckets[i].BucketData.TotalReceiptTokens),
				Multiplier:         new(big.Int).Set(s.LIUSDBuckets[i].BucketData.Multiplier),
			},
		}
	}
	if s.Redeem != nil {
		cloned.Redeem = s.Redeem.clone()
	}

	// Clone reserves
	cloned.Info.Reserves = make([]*big.Int, len(s.Info.Reserves))
	for i, r := range s.Info.Reserves {
		cloned.Info.Reserves[i] = new(big.Int).Set(r)
	}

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
