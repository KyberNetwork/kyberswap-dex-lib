package liquistatefun

import "errors"

const DexType = "liquistate-fun"

const (
	// bpsDenom is CurveConstants.BPS_DENOM.
	bpsDenom = 10_000
	// openingFeeStartBps and openingFeeSeconds are CurveConstants.SNIPE_START_BPS and
	// SNIPE_DURATION: buys in a curve's first seconds pay an extra fee that starts at 99% and falls
	// linearly to zero after five seconds.
	openingFeeStartBps = 9_900
	openingFeeSeconds  = 5
	// minCurveAge is how old a curve must be before the simulator quotes it. A route is executed
	// some time after it is quoted, and the opening fee moves every second, so a curve is not
	// routed until its opening window is well behind it.
	minCurveAge = 30

	// quoteTypeETH is QuoteType.ETH. Only ETH-quoted curves exist on Ethereum mainnet; USDC- and
	// stock-quoted curves are skipped at discovery.
	quoteTypeETH = 0

	defaultNewPoolLimit = 100
)

const (
	curveMethodFactory      = "factory"
	curveMethodCoin         = "coin"
	curveMethodQuoteType    = "quoteType"
	curveMethodLaunchedAt   = "launchedAt"
	curveMethodVirtualQuote = "virtualQuote"
	curveMethodLaunchSupply = "launchSupply"
	curveMethodGradMcapUsd  = "gradMcapUsd"
	curveMethodRealQuote    = "realQuote"
	curveMethodTokenReserve = "tokenReserve"
	curveMethodFeeBps       = "taxBps" // the curve's public getter for its per-coin fee rate
	curveMethodGraduated    = "graduated"

	factoryMethodAllCoinsLength = "allCoinsLength"
	factoryMethodAllCoins       = "allCoins"
	factoryMethodCurveOf        = "curveOf"
	factoryMethodOracle         = "oracle"
	factoryEventCoinCreated     = "CoinCreated"

	oracleMethodPriceUsd = "priceUsd"
)

// Gas measured through ks-dex-adapter-lib's LiquistateFunAdapter on an Ethereum mainnet fork
// against POC's live curve, cold storage, through a delegatecall harness: 167k for a buy, 159k for
// a sell. The buy that crosses the graduation market cap also opens and funds the Uniswap v4 pool
// in the same transaction, 843k in all.
var defaultGas = Gas{
	Buy:        170_000,
	Sell:       160_000,
	Graduation: 680_000,
}

var (
	ErrInvalidToken          = errors.New("invalid token")
	ErrInvalidAmount         = errors.New("invalid amount")
	ErrZeroAmount            = errors.New("zero amount")
	ErrGraduated             = errors.New("curve graduated, it trades on its Uniswap v4 pool now")
	ErrCurveTooYoung         = errors.New("curve is inside its opening window")
	ErrOraclePrice           = errors.New("oracle price unavailable, buys revert")
	ErrInsufficientRealQuote = errors.New("sell exceeds the curve's real quote")
	ErrInsufficientTokens    = errors.New("buy rounds to zero coins")
	ErrArithmetic            = errors.New("curve arithmetic error")
	ErrMalformedLog          = errors.New("malformed event log")
	ErrFailedCall            = errors.New("curve state call failed")
	ErrWrongFactory          = errors.New("curve does not belong to the configured factory")
	ErrUnsupportedQuote      = errors.New("only ETH-quoted curves are supported")
	ErrInvalidReserve        = errors.New("invalid reserve")
)
