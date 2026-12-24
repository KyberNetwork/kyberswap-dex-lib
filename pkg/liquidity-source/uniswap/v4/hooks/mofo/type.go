package mofo

import "github.com/holiman/uint256"

// poolInfoRaw is the ethrpc.Call decode target for MofoHook's `pools` public mapping getter, field order matching
// hookABI's outputs (uint24 and uint40 decode into *uint256.Int).
type poolInfoRaw struct {
	FeePips           *uint256.Int
	LaunchedAt        *uint256.Int
	CoinIsCurrency1   bool
	BirthSqrtPriceX96 *uint256.Int
}
