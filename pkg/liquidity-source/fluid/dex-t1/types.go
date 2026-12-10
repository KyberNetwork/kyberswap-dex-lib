package dexT1

import (
	"math/big"

	"github.com/ethereum/go-ethereum/common"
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
	CenterPrice              *big.Int
	ChainState               *ChainState `json:"chainState,omitempty"`
}

// ChainState carries the raw Liquidity-layer balances and the price snapshot needed to evolve
// reserves exactly (wei-for-wei) across repeated uses of the pool within one route. The exchange
// prices, range prices, fee and revenueCut are fixed at the tracker block; only the raw balances
// change during a swap. Nil for synthetic fixtures, which fall back to the approximate shift.
type ChainState struct {
	RawSupply0      *big.Int `json:"rawSupply0"`
	RawSupply1      *big.Int `json:"rawSupply1"`
	RawBorrow0      *big.Int `json:"rawBorrow0"`
	RawBorrow1      *big.Int `json:"rawBorrow1"`
	Supply0Interest bool     `json:"supply0Interest"`
	Supply1Interest bool     `json:"supply1Interest"`
	Borrow0Interest bool     `json:"borrow0Interest"`
	Borrow1Interest bool     `json:"borrow1Interest"`
	SupplyExPrice0  *big.Int `json:"supplyExPrice0"`
	SupplyExPrice1  *big.Int `json:"supplyExPrice1"`
	BorrowExPrice0  *big.Int `json:"borrowExPrice0"`
	BorrowExPrice1  *big.Int `json:"borrowExPrice1"`
	GeometricMean   *big.Int `json:"geometricMean"`
	UpperRange      *big.Int `json:"upperRange"`
	LowerRange      *big.Int `json:"lowerRange"`
	Fee             *big.Int `json:"fee"`        // 1e6 base, raw on-chain fee
	RevenueCut      *big.Int `json:"revenueCut"` // 1e8 base
	ColEnabled      bool     `json:"colEnabled"`
	DebtEnabled     bool     `json:"debtEnabled"`

	// Packed Liquidity storage words and block timestamp, used to evolve user limits, total amounts
	// and the exchange-price config exactly like the operate path (see chain_evolve.go).
	Timestamp         int64    `json:"timestamp"`
	UserSupplyWord0   *big.Int `json:"userSupplyWord0"`
	UserSupplyWord1   *big.Int `json:"userSupplyWord1"`
	UserBorrowWord0   *big.Int `json:"userBorrowWord0"`
	UserBorrowWord1   *big.Int `json:"userBorrowWord1"`
	ConfigWord0       *big.Int `json:"configWord0"`
	ConfigWord1       *big.Int `json:"configWord1"`
	TotalAmountsWord0 *big.Int `json:"totalAmountsWord0"`
	TotalAmountsWord1 *big.Int `json:"totalAmountsWord1"`
	Configs2Word0     *big.Int `json:"configs2Word0"`
	Configs2Word1     *big.Int `json:"configs2Word1"`
	MaxUtilDex0       *big.Int `json:"maxUtilDex0"` // 1e2 base
	MaxUtilDex1       *big.Int `json:"maxUtilDex1"`

	// Liquidity-layer token balances (native token decimals; ETH balance for the native token).
	// The chain cannot pay out more than this: the resolver caps limits by it and the operate
	// transfer reverts beyond it. Nil for snapshots tracked before the balances were read.
	LiquidityBalance0 *big.Int `json:"liquidityBalance0,omitempty"`
	LiquidityBalance1 *big.Int `json:"liquidityBalance1,omitempty"`

	// OldModule marks a Liquidity deployment running the pre-2026 userModule (e.g. bsc): config
	// bits 44-57 hold the storage-update threshold instead of token decimals + min-operate exponent,
	// the borrow exchange-price increase and the supply ratio round down, and there is no
	// _minOperateAmount check. Detected from the config words themselves (see oldModuleConfig).
	OldModule bool `json:"oldModule,omitempty"`

	// StorageUpdateThreshold is the operate userModule's STORAGE_UPDATE_THRESHOLD immutable (1e2
	// base): 20 on ethereum, 10 on the other new-module chains. Read once per process per Liquidity
	// deployment (see StorageUpdateThreshold); zero in snapshots tracked before the read existed,
	// which keep the ethereum default. Unused for OldModule (threshold lives in the config word).
	StorageUpdateThreshold uint64 `json:"storageUpdateThreshold,omitempty"`

	// dexVariables slot 0 oracle snapshot (poolT1 common/variables.sol), decoded at fetch:
	// olderPrice bits 1-40, lastPrice bits 41-80, centerPrice bits 81-120 (each BigMath 32/8),
	// lastSwapTime bits 121-153. _updateOracle bounds a swap against the STORED older/last price,
	// not the pre-swap pool price. Nil OracleLastPrice means the snapshot predates the oracle read;
	// the quote then falls back to the conservative pool-price bound.
	OracleOlderPrice   *big.Int `json:"oracleOlderPrice,omitempty"`
	OracleLastPrice    *big.Int `json:"oracleLastPrice,omitempty"`
	OracleCenterPrice  *big.Int `json:"oracleCenterPrice,omitempty"`
	OracleLastSwapTime int64    `json:"oracleLastSwapTime,omitempty"`

	// oracleEvolved marks that a swap was already applied to this snapshot in the current route.
	// The first swap always executes in a later block than the snapshot (new-block oracle branch),
	// even when Timestamp == OracleLastSwapTime; only later swaps of the route share that block.
	// Unexported so a persisted/serialized snapshot always starts fresh.
	oracleEvolved bool
}

type CollateralReserves struct {
	Token0RealReserves      *big.Int `json:"token0RealReserves"`
	Token1RealReserves      *big.Int `json:"token1RealReserves"`
	Token0ImaginaryReserves *big.Int `json:"token0ImaginaryReserves"`
	Token1ImaginaryReserves *big.Int `json:"token1ImaginaryReserves"`
}

func (r CollateralReserves) Clone() CollateralReserves {
	return CollateralReserves{
		Token0RealReserves:      new(big.Int).Set(r.Token0RealReserves),
		Token1RealReserves:      new(big.Int).Set(r.Token1RealReserves),
		Token0ImaginaryReserves: new(big.Int).Set(r.Token0ImaginaryReserves),
		Token1ImaginaryReserves: new(big.Int).Set(r.Token1ImaginaryReserves),
	}
}

type DebtReserves struct {
	Token0Debt              *big.Int `json:"token0Debt"`
	Token1Debt              *big.Int `json:"token1Debt"`
	Token0RealReserves      *big.Int `json:"token0RealReserves"`
	Token1RealReserves      *big.Int `json:"token1RealReserves"`
	Token0ImaginaryReserves *big.Int `json:"token0ImaginaryReserves"`
	Token1ImaginaryReserves *big.Int `json:"token1ImaginaryReserves"`
}

func (r DebtReserves) Clone() DebtReserves {
	return DebtReserves{
		Token0Debt:              new(big.Int).Set(r.Token0Debt),
		Token1Debt:              new(big.Int).Set(r.Token1Debt),
		Token0RealReserves:      new(big.Int).Set(r.Token0RealReserves),
		Token1RealReserves:      new(big.Int).Set(r.Token1RealReserves),
		Token0ImaginaryReserves: new(big.Int).Set(r.Token0ImaginaryReserves),
		Token1ImaginaryReserves: new(big.Int).Set(r.Token1ImaginaryReserves),
	}
}

type TokenLimit struct {
	Available      *big.Int `json:"available"`      // maximum available swap amount
	ExpandsTo      *big.Int `json:"expandsTo"`      // maximum amount the available swap amount expands to
	ExpandDuration *big.Int `json:"expandDuration"` // duration for `available` to grow to `expandsTo`
}

func (t TokenLimit) Clone() TokenLimit {
	return TokenLimit{
		Available:      new(big.Int).Set(t.Available),
		ExpandsTo:      new(big.Int).Set(t.ExpandsTo),
		ExpandDuration: new(big.Int).Set(t.ExpandDuration),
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
	Fee                *big.Int           `json:"fee"`
	CenterPrice        *big.Int           `json:"centerPrice"`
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
