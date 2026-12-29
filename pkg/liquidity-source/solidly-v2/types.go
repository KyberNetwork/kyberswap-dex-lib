package solidlyv2

import (
	"github.com/holiman/uint256"

	"github.com/ethereum/go-ethereum/common"
)

type PoolMetadata struct {
	Dec0     *uint256.Int
	Dec1     *uint256.Int
	R0       *uint256.Int
	R1       *uint256.Int
	St       bool
	T0       common.Address
	T1       common.Address
	FeeRatio *uint256.Int
}

type ShadowLegacyMetadata struct {
	Dec0 *uint256.Int   `abi:"_decimals0"`
	Dec1 *uint256.Int   `abi:"_decimals1"`
	R0   *uint256.Int   `abi:"_reserve0"`
	R1   *uint256.Int   `abi:"_reserve1"`
	St   bool           `abi:"_stable"`
	T0   common.Address `abi:"_token0"`
	T1   common.Address `abi:"_token1"`
}

type MemecoreReserves struct {
	Reserve0           *uint256.Int
	Reserve1           *uint256.Int
	BlockTimestampLast uint32
}
