package unipool

import (
	"github.com/ethereum/go-ethereum/common"
	"github.com/holiman/uint256"
)

// Extra is the dynamic per-pool state serialized into entity.Pool.Extra.
//
// All values are raw storage snapshots from the pair (not projected to current time):
// the simulator interpolates the virtual reserves forward at quote time using
// LastUpdateTimestamp + PriceDecay, mirroring the on-chain previewVirtualReservesElapsed.
type Extra struct {
	Reserve0 *uint256.Int `json:"reserve0"`
	Reserve1 *uint256.Int `json:"reserve1"`

	VirtualReserve0In  *uint256.Int `json:"vr0In"`
	VirtualReserve0Out *uint256.Int `json:"vr0Out"`
	VirtualReserve1In  *uint256.Int `json:"vr1In"`
	VirtualReserve1Out *uint256.Int `json:"vr1Out"`

	LastUpdateTimestamp uint64 `json:"lastUpdateTs"`
	PriceDecay          uint64 `json:"priceDecay"`

	FeeLpBps   uint16 `json:"feeLpBps"`
	FeePoolBps uint16 `json:"feePoolBps"`

	TotalBorrowed0 *uint256.Int `json:"totalBorrowed0"`
	TotalBorrowed1 *uint256.Int `json:"totalBorrowed1"`

	// SwapPriceToleranceBps caps the spread between the AMM mid-price and the
	// buy/sell prices implied by the swap. Disabled if equal to math.MaxUint16.
	SwapPriceToleranceBps uint16 `json:"swapPriceToleranceBps"`

	// Lending is what every swap reads before pricing to run the pending liquidations. A pool without it has
	// not been tracked with it yet and cannot be quoted.
	Lending *Lending `json:"lending,omitempty"`

	// DependenciesStored is set once the pool-service registered the pool's dependency, the vault: its logs
	// (other pairs' collateral moves, migrations, upgrades) change the vault records the swaps read.
	DependenciesStored bool `json:"dependenciesStored,omitempty"`
}

// Lending is the loan book of the pair and the vault and Aave records of its two tokens, read at the same
// block as the rest of Extra.
type Lending struct {
	BorrowLimitBps uint16 `json:"borrowLimitBps"`
	// Sides[s] holds the loans of token s, collateralised in the other token
	Sides [2]LendingSide `json:"sides"`
	// Vault[i] is the vault record of token i, the collateral of the loans of token 1-i
	Vault [2]VaultAsset `json:"vault"`
	// VaultPaused is set when the vault's getYieldAccumulator reverts, as every vault call does once the vault is
	// upgraded to UniPoolPause: every swap reverts then. The vault records are not read.
	VaultPaused bool `json:"vaultPaused,omitempty"`
}

// LendingSide is the loan book of one token: TokenStorage of the pair plus its populated ticks.
type LendingSide struct {
	InterestMultiplier     *uint256.Int `json:"interestMultiplier"`
	TotalLoans             *uint256.Int `json:"totalLoans"`
	OptimalPointBps        uint16       `json:"optimalPointBps"`
	InterestRateBaseBps    uint32       `json:"interestRateBaseBps"`
	InterestRateOptimalBps uint32       `json:"interestRateOptimalBps"`
	InterestRateAddBps     uint32       `json:"interestRateAddBps"`
	// LowestTick is the stored TokenStorage.lowestTick, type(int16).max without loans.
	LowestTick int16 `json:"lowestTick"`
	// Ticks are all the populated ticks (bit set in the tick bitmap), ascending.
	Ticks []Tick `json:"ticks,omitempty"`
}

// Tick is a populated tick at its current version.
type Tick struct {
	Tick    int16        `json:"t"`
	Version *uint256.Int `json:"v"`
	Loans   *uint256.Int `json:"l"`
	Amount  *uint256.Int `json:"a"`
	// Shares are the vault shares of the tick.
	Shares *uint256.Int `json:"s"`
}

// VaultAsset is vault.getAssetData and vault.getAaveTokenSupport of a token, with the Aave reserve data and
// balances its withdrawals read.
type VaultAsset struct {
	TotalBalance   *uint256.Int `json:"totalBalance"`
	TotalShares    *uint256.Int `json:"totalShares"`
	IsIdle         bool         `json:"isIdle"`
	AaveSupported  bool         `json:"aaveSupported"`
	AavePaused     bool         `json:"aavePaused"`
	LiquidityIndex *uint256.Int `json:"liquidityIndex"`
	LiquidityRate  *uint256.Int `json:"liquidityRate"`
	AaveUpdatedAt  uint64       `json:"aaveUpdatedAt"`
	// ScaledBalance is aToken.scaledBalanceOf(vault), 0 for a token Aave does not list.
	ScaledBalance *uint256.Int `json:"scaledBalance"`
	// AaveLiquidity is aave.getVirtualUnderlyingBalance(token).
	AaveLiquidity *uint256.Int `json:"aaveLiquidity"`
}

// StaticExtra is the immutable per-pool data serialized into entity.Pool.StaticExtra.
type StaticExtra struct {
	FactoryAddress string `json:"factoryAddress"`
	// Vault and AavePool are read once by the tracker: factory.getVault() and vault.getAavePool().
	Vault    string `json:"vault,omitempty"`
	AavePool string `json:"aavePool,omitempty"`
}

// SwapInfo is the swap CalcAmountOut or CalcAmountIn priced, for UpdateBalance to apply.
type SwapInfo struct {
	// state is the pair after updateState and liquidateUntilStable at now, before the swap
	state       *pairState
	now         uint64
	isToken0Out bool
	amountIn    uint256.Int
	amountOut   uint256.Int
}

// zeroExtra returns an Extra with all amounts freshly allocated to 0.
// Used at pool discovery time (factory event or list updater) when the real
// state hasn't been tracked yet.
func zeroExtra() Extra {
	return Extra{
		Reserve0:           new(uint256.Int),
		Reserve1:           new(uint256.Int),
		VirtualReserve0In:  new(uint256.Int),
		VirtualReserve0Out: new(uint256.Int),
		VirtualReserve1In:  new(uint256.Int),
		VirtualReserve1Out: new(uint256.Int),
		TotalBorrowed0:     new(uint256.Int),
		TotalBorrowed1:     new(uint256.Int),
		Lending:            noLoans(),
	}
}

// noLoans is the Lending of a pair without any loan: what a pair holds before the tracker reads it.
func noLoans() *Lending {
	return &Lending{Sides: [2]LendingSide{{LowestTick: noTick}, {LowestTick: noTick}}}
}

// --- ABI receiver structs ---------------------------------------------------

// virtualReservesABI mirrors the Solidity `VirtualReserves` struct returned by
// pair.getVirtualReserves(). Field names match the tuple component names so the
// go-ethereum ABI unpacker can map them by PascalCase.
type virtualReservesABI struct {
	VirtualReserve0In  *uint256.Int
	VirtualReserve0Out *uint256.Int
	VirtualReserve1In  *uint256.Int
	VirtualReserve1Out *uint256.Int
}

// reservesABI receives pair.getReserves() => (uint256 reserve0, uint256 reserve1).
type reservesABI struct {
	Reserve0 *uint256.Int
	Reserve1 *uint256.Int
}

// feesBpsABI receives pair.getFeesBps() => (uint16 feeLpBps, uint16 feePoolBps, uint16 burnFeeBps).
type feesBpsABI struct {
	FeeLpBps   uint16
	FeePoolBps uint16
	BurnFeeBps uint16
}

// tokensABI receives pair.getTokens() => (address token0, address token1).
type tokensABI struct {
	Token0 common.Address
	Token1 common.Address
}
