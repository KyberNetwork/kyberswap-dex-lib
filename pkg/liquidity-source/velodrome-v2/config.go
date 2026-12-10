package velodromev2

import "github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/tokentax"

type Config struct {
	DexID          string `json:"dexID"`
	FeePrecision   uint64 `json:"feePrecision"`
	FactoryAddress string `json:"factoryAddress"`
	NewPoolLimit   int    `json:"newPoolLimit"`
	// TokenTax tracks each pool's token transfer tax (tokentax.Track) against the pool itself and has
	// the simulator price it. Off by default. The executor's velodrome swap pays the pool, then swaps
	// what its balance gained, so a sell tax as well as a buy tax executes as priced.
	TokenTax tokentax.Config `json:"tokenTax" mapstructure:"tokenTax"`
}
