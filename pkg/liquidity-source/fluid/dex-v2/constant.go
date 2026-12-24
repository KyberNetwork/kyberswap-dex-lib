package dexv2

import (
	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/big256"
)

const (
	DexType       = "fluid-dex-v2"
	tickChunkSize = 100

	D3_MODULE = 3

	TOKENS_DECIMALS_PRECISION = 9

	MIN_TICK = -524287
	MAX_TICK = -MIN_TICK

	DEX_V2_TICK_LIQUIDITY_GROSS_MAPPING_SLOT = 3 // liquidityGross
	DEX_V2_TICK_DATA_MAPPING_SLOT            = 4 // liquidityNet
	DEX_V2_TOKEN_RESERVES_MAPPING_SLOT       = 6

	LIQUIDITY_EXCHANGE_PRICES_MAPPING_SLOT = 5

	BITS_EXCHANGE_PRICES_FEE                   = 16
	BITS_EXCHANGE_PRICES_UTILIZATION           = 30
	BITS_EXCHANGE_PRICES_LAST_TIMESTAMP        = 58
	BITS_EXCHANGE_PRICES_SUPPLY_EXCHANGE_PRICE = 91
	BITS_EXCHANGE_PRICES_BORROW_EXCHANGE_PRICE = 155
	BITS_EXCHANGE_PRICES_SUPPLY_RATIO          = 219
	BITS_EXCHANGE_PRICES_BORROW_RATIO          = 234

	BITS_DEX_V2_VARIABLES2_PROTOCOL_FEE_0_TO_1  = 0
	BITS_DEX_V2_VARIABLES2_PROTOCOL_FEE_1_TO_0  = 12
	BITS_DEX_V2_VARIABLES2_POOL_ACCOUNTING_FLAG = 140
	BITS_DEX_V2_VARIABLES2_LP_FEE               = 156

	BITS_DEX_V2_VARIABLES2_TOKEN_0_DECIMALS = 30
	BITS_DEX_V2_VARIABLES2_TOKEN_1_DECIMALS = 34

	BITS_DEX_V2_TOKEN_RESERVES_TOKEN_0_RESERVES = 0
	BITS_DEX_V2_TOKEN_RESERVES_TOKEN_1_RESERVES = 128
)

var (
	// BaseGas is deliberately high. Measured through the router on Ethereum, a single D4 hop
	// costs ~258k beyond the router base (startOperation/settle dominate and are shared by hops
	// of one operation: a D4->D3->wrap route adds only ~60k per extra hop). Overestimating a
	// multi-hop route is preferred to underestimating a single hop.
	defaultGas = Gas{BaseGas: 260000, CrossInitTickGas: 21492}

	SECONDS_PER_YEAR = uint256.NewInt(365 * 24 * 60 * 60)

	FOUR_DECIMALS             = big256.TenPow(4)
	EXCHANGE_PRICES_PRECISION = big256.TenPow(12)
	TenPow27                  = big256.TenPow(27)
	TenPow54                  = big256.TenPow(54)

	X12  = uint256.NewInt(0xfff)
	X16  = uint256.NewInt(0xffff)
	X128 = new(uint256.Int).SubUint64(new(uint256.Int).Lsh(big256.U1, 128), 1)

	Q96 = new(uint256.Int).Lsh(big256.U1, 96)
)
