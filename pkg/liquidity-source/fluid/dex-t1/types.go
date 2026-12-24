package dexT1

import (
	"github.com/ethereum/go-ethereum/common"
	"github.com/holiman/uint256"
)

type PoolMeta struct {
	BlockNumber     uint64 `json:"blockNumber"`
	ApprovalAddress string `json:"approvalAddress,omitempty"`
}

type PoolExtra struct {
	CollateralReserves       CollateralReserves
	DebtReserves             DebtReserves
	IsSwapAndArbitragePaused bool
	DexLimits                DexLimits
	CenterPrice              *uint256.Int
	ChainState               *ChainState `json:"chainState,omitempty"`
}

// ChainState carries the raw Liquidity-layer balances and the price snapshot needed to evolve
// reserves exactly (wei-for-wei) across repeated uses of the pool within one route. The exchange
// prices, range prices, fee and revenueCut are fixed at the tracker block; only the raw balances
// change during a swap. Nil for synthetic fixtures, which fall back to the approximate shift.
type ChainState struct {
	RawSupply0      *uint256.Int `json:"rawSupply0"`
	RawSupply1      *uint256.Int `json:"rawSupply1"`
	RawBorrow0      *uint256.Int `json:"rawBorrow0"`
	RawBorrow1      *uint256.Int `json:"rawBorrow1"`
	Supply0Interest bool         `json:"supply0Interest"`
	Supply1Interest bool         `json:"supply1Interest"`
	Borrow0Interest bool         `json:"borrow0Interest"`
	Borrow1Interest bool         `json:"borrow1Interest"`
	SupplyExPrice0  *uint256.Int `json:"supplyExPrice0"`
	SupplyExPrice1  *uint256.Int `json:"supplyExPrice1"`
	BorrowExPrice0  *uint256.Int `json:"borrowExPrice0"`
	BorrowExPrice1  *uint256.Int `json:"borrowExPrice1"`
	GeometricMean   *uint256.Int `json:"geometricMean"`
	UpperRange      *uint256.Int `json:"upperRange"`
	LowerRange      *uint256.Int `json:"lowerRange"`
	Fee             *uint256.Int `json:"fee"`        // 1e6 base, raw on-chain fee
	RevenueCut      *uint256.Int `json:"revenueCut"` // 1e8 base
	ColEnabled      bool         `json:"colEnabled"`
	DebtEnabled     bool         `json:"debtEnabled"`

	// Packed Liquidity storage words and block timestamp, used to evolve user limits, total amounts
	// and the exchange-price config exactly like the operate path (see chain_evolve.go).
	Timestamp         int64        `json:"timestamp"`
	UserSupplyWord0   *uint256.Int `json:"userSupplyWord0"`
	UserSupplyWord1   *uint256.Int `json:"userSupplyWord1"`
	UserBorrowWord0   *uint256.Int `json:"userBorrowWord0"`
	UserBorrowWord1   *uint256.Int `json:"userBorrowWord1"`
	ConfigWord0       *uint256.Int `json:"configWord0"`
	ConfigWord1       *uint256.Int `json:"configWord1"`
	TotalAmountsWord0 *uint256.Int `json:"totalAmountsWord0"`
	TotalAmountsWord1 *uint256.Int `json:"totalAmountsWord1"`
	Configs2Word0     *uint256.Int `json:"configs2Word0"`
	Configs2Word1     *uint256.Int `json:"configs2Word1"`
	MaxUtilDex0       *uint256.Int `json:"maxUtilDex0"` // 1e2 base
	MaxUtilDex1       *uint256.Int `json:"maxUtilDex1"`

	// Liquidity-layer token balances (native token decimals; ETH balance for the native token).
	// The chain cannot pay out more than this: the resolver caps limits by it and the operate
	// transfer reverts beyond it. Nil for snapshots tracked before the balances were read.
	LiquidityBalance0 *uint256.Int `json:"liquidityBalance0,omitempty"`
	LiquidityBalance1 *uint256.Int `json:"liquidityBalance1,omitempty"`

	// OldModule marks a Liquidity deployment running the pre-2026 userModule (e.g. bsc): config
	// bits 44-57 hold the storage-update threshold instead of token decimals + min-operate exponent,
	// the borrow exchange-price increase and the supply ratio round down, and there is no
	// _minOperateAmount check. Detected from the operate implementation probe (see DetectModule).
	OldModule bool `json:"oldModule,omitempty"`

	// StorageUpdateThreshold is the operate userModule's STORAGE_UPDATE_THRESHOLD immutable (1e2
	// base): 20 on ethereum, 10 on the other new-module chains. Read once per process per Liquidity
	// deployment (see DetectModule); zero in snapshots tracked before the read existed,
	// which keep the ethereum default. Unused for OldModule (threshold lives in the config word).
	StorageUpdateThreshold uint64 `json:"storageUpdateThreshold,omitempty"`

	// dexVariables slot 0 oracle snapshot (poolT1 common/variables.sol), decoded at fetch:
	// olderPrice bits 1-40, lastPrice bits 41-80, centerPrice bits 81-120 (each BigMath 32/8),
	// lastSwapTime bits 121-153. _updateOracle bounds a swap against the STORED older/last price,
	// not the pre-swap pool price. Nil OracleLastPrice means the snapshot predates the oracle read;
	// the quote then falls back to the conservative pool-price bound.
	OracleOlderPrice   *uint256.Int `json:"oracleOlderPrice,omitempty"`
	OracleLastPrice    *uint256.Int `json:"oracleLastPrice,omitempty"`
	OracleCenterPrice  *uint256.Int `json:"oracleCenterPrice,omitempty"`
	OracleLastSwapTime int64        `json:"oracleLastSwapTime,omitempty"`

	// oracleEvolved marks that a swap was already applied to this snapshot in the current route.
	// The first swap always executes in a later block than the snapshot (new-block oracle branch),
	// even when Timestamp == OracleLastSwapTime; only later swaps of the route share that block.
	// Unexported so a persisted/serialized snapshot always starts fresh.
	oracleEvolved bool
}

// CollateralReserves, DebtReserves and TokenLimit are unsigned as tracked. After UpdateBalance, limits
// (and reserves derived from a degenerate price) can go below zero: they then read as two's complement.
type CollateralReserves struct {
	Token0RealReserves      *uint256.Int `json:"token0RealReserves"`
	Token1RealReserves      *uint256.Int `json:"token1RealReserves"`
	Token0ImaginaryReserves *uint256.Int `json:"token0ImaginaryReserves"`
	Token1ImaginaryReserves *uint256.Int `json:"token1ImaginaryReserves"`
}

func (r CollateralReserves) Clone() CollateralReserves {
	return CollateralReserves{
		Token0RealReserves:      new(uint256.Int).Set(r.Token0RealReserves),
		Token1RealReserves:      new(uint256.Int).Set(r.Token1RealReserves),
		Token0ImaginaryReserves: new(uint256.Int).Set(r.Token0ImaginaryReserves),
		Token1ImaginaryReserves: new(uint256.Int).Set(r.Token1ImaginaryReserves),
	}
}

type DebtReserves struct {
	Token0Debt              *uint256.Int `json:"token0Debt"`
	Token1Debt              *uint256.Int `json:"token1Debt"`
	Token0RealReserves      *uint256.Int `json:"token0RealReserves"`
	Token1RealReserves      *uint256.Int `json:"token1RealReserves"`
	Token0ImaginaryReserves *uint256.Int `json:"token0ImaginaryReserves"`
	Token1ImaginaryReserves *uint256.Int `json:"token1ImaginaryReserves"`
}

func (r DebtReserves) Clone() DebtReserves {
	return DebtReserves{
		Token0Debt:              new(uint256.Int).Set(r.Token0Debt),
		Token1Debt:              new(uint256.Int).Set(r.Token1Debt),
		Token0RealReserves:      new(uint256.Int).Set(r.Token0RealReserves),
		Token1RealReserves:      new(uint256.Int).Set(r.Token1RealReserves),
		Token0ImaginaryReserves: new(uint256.Int).Set(r.Token0ImaginaryReserves),
		Token1ImaginaryReserves: new(uint256.Int).Set(r.Token1ImaginaryReserves),
	}
}

type TokenLimit struct {
	Available      *uint256.Int `json:"available"`      // maximum available swap amount
	ExpandsTo      *uint256.Int `json:"expandsTo"`      // maximum amount the available swap amount expands to
	ExpandDuration *uint256.Int `json:"expandDuration"` // duration for `available` to grow to `expandsTo`
}

func (t TokenLimit) Clone() TokenLimit {
	return TokenLimit{
		Available:      new(uint256.Int).Set(t.Available),
		ExpandsTo:      new(uint256.Int).Set(t.ExpandsTo),
		ExpandDuration: new(uint256.Int).Set(t.ExpandDuration),
	}
}

type DexLimits struct {
	WithdrawableToken0 TokenLimit `json:"withdrawableToken0"`
	WithdrawableToken1 TokenLimit `json:"withdrawableToken1"`
	BorrowableToken0   TokenLimit `json:"borrowableToken0"`
	BorrowableToken1   TokenLimit `json:"borrowableToken1"`
}

func (d DexLimits) Clone() DexLimits {
	return DexLimits{
		WithdrawableToken0: d.WithdrawableToken0.Clone(),
		WithdrawableToken1: d.WithdrawableToken1.Clone(),
		BorrowableToken0:   d.BorrowableToken0.Clone(),
		BorrowableToken1:   d.BorrowableToken1.Clone(),
	}
}

type PoolWithReserves struct {
	PoolAddress        common.Address     `json:"poolAddress" abi:"pool"`
	Token0Address      common.Address     `json:"token0Address" abi:"token0"`
	Token1Address      common.Address     `json:"token1Address" abi:"token1"`
	Fee                *uint256.Int       `json:"fee"`
	CenterPrice        *uint256.Int       `json:"centerPrice"`
	CollateralReserves CollateralReserves `json:"collateralReserves"`
	DebtReserves       DebtReserves       `json:"debtReserves"`
	Limits             DexLimits          `json:"limits"`
}

type Gas struct {
	Swap int64
}

type StaticExtra struct {
	DexReservesResolver string         `json:"dexReservesResolver"`
	HasNative           bool           `json:"hasNative"`
	Constants           *PoolConstants `json:"constants,omitempty"`
}

// PoolConstants caches the pool's immutable constantsView fields (Liquidity address and storage
// slots) so a refresh can batch every read into one multicall. Nil for pools listed before the
// cache existed; the tracker then reads constantsView first and pins the rest to that block.
type PoolConstants struct {
	Liquidity               string `json:"liquidity"`
	Token0                  string `json:"token0"`
	Token1                  string `json:"token1"`
	SupplyToken0Slot        string `json:"supplyToken0Slot"`
	BorrowToken0Slot        string `json:"borrowToken0Slot"`
	SupplyToken1Slot        string `json:"supplyToken1Slot"`
	BorrowToken1Slot        string `json:"borrowToken1Slot"`
	ExchangePriceToken0Slot string `json:"exchangePriceToken0Slot"`
	ExchangePriceToken1Slot string `json:"exchangePriceToken1Slot"`
}

type SwapInfo struct {
	HasNative             bool               `json:"hasNative"`
	NewCollateralReserves CollateralReserves `json:"-"`
	NewDebtReserves       DebtReserves       `json:"-"`
	NewDexLimits          DexLimits          `json:"-"`
	NewChainState         *ChainState        `json:"-"`
}
