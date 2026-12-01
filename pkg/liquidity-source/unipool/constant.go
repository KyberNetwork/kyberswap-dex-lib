package unipool

const (
	DexType = "unipool"

	defaultGas = 217659

	// Gas a liquidating swap adds, measured on arbitrum EV/USD₮0 with idle EV collateral (executor
	// getReservesAndFees + pair.swap): 1 tick +100.7k, 2 ticks +157.9k.
	liquidationFirstTickGas = 100_700
	liquidationNextTickGas  = 57_200

	bpsDivisor = 10_000

	// aave MathUtils.SECONDS_PER_YEAR, and the 365 days of UniPoolPairState.calcInterestMultiplier
	secondsPerYear = 31_536_000

	factoryMethodGetAllPairsLength = "getAllPairsLength"
	factoryMethodGetPairAtIndex    = "getPairAtIndex"
	factoryMethodGetVault          = "getVault"

	pairMethodGetTokens                = "getTokens"
	pairMethodGetReserves              = "getReserves"
	pairMethodGetVirtualReserves       = "getVirtualReserves"
	pairMethodGetLastUpdateTimestamp   = "getLastUpdateTimestamp"
	pairMethodGetPriceDecay            = "getPriceDecay"
	pairMethodGetFeesBps               = "getFeesBps"
	pairMethodGetTotalBorrowed0        = "getTotalBorrowed0"
	pairMethodGetTotalBorrowed1        = "getTotalBorrowed1"
	pairMethodGetSwapPriceToleranceBps = "getSwapPriceToleranceBps"
	pairMethodGetInterestMultiplier0   = "getInterestMultiplier0"
	pairMethodGetInterestMultiplier1   = "getInterestMultiplier1"
	pairMethodGetInterestParamsBps     = "getInterestParamsBps"
	pairMethodGetBorrowLimitBps        = "getBorrowLimitBps"
	pairMethodGetTotalLoans            = "getTotalLoans"
	pairMethodGetLowestTick0           = "getLowestTick0"
	pairMethodGetLowestTick1           = "getLowestTick1"
	pairMethodGetTickVersion           = "getTickVersion"
	pairMethodGetTickData0             = "getTickData0"
	pairMethodGetTickData1             = "getTickData1"

	vaultMethodGetAavePool         = "getAavePool"
	vaultMethodGetYieldAccumulator = "getYieldAccumulator"
	vaultMethodGetAssetData        = "getAssetData"
	vaultMethodGetAaveTokenSupport = "getAaveTokenSupport"
	vaultMethodGetTickShares       = "getTickShares"

	aaveMethodGetReserveData       = "getReserveData"
	aaveMethodGetVirtualUnderlying = "getVirtualUnderlyingBalance"
	aTokenMethodScaledBalanceOf    = "scaledBalanceOf"

	factoryEventPairCreated = "PairCreated"

	// maxCallsPerMulticall bounds the per-tick reads of one multicall.
	maxCallsPerMulticall = 300

	// defaultNewPoolLimit is the page of factory pairs the lister reads when the config sets none.
	defaultNewPoolLimit = 100
)

// Pair storage the tracker reads without a getter (IUniPoolPair.Storage at UniPoolPairUtils.STORAGE_MAIN).
const (
	pairStorageMain = "0x437b3950e7479785ca551c4cb45c62a70cbd1a37f13845eeab0b7f480290cd00"
	// S+9 / S+19: TokenStorage word 0 of token0 / token1, lowestTick in bits 176-191
	pairSlotTokenWord0, pairSlotTokenWord1 = 9, 19
	// S+18 / S+28: TokenStorage.tickBitmap of token0 / token1
	pairSlotBitmap0, pairSlotBitmap1 = 18, 28
)

// swapPriceToleranceDisabled mirrors the on-chain `type(uint16).max` sentinel
// for which UniPoolPairSwap.swap skips the _validateSpreads check.
const swapPriceToleranceDisabled uint16 = 0xFFFF
