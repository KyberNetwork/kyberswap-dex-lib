package clearv2

import "github.com/KyberNetwork/kyberswap-dex-lib/pkg/valueobject"

// Config wires the ClearReserveFactory. The oracle is read from it on every refresh because
// the factory can repoint it. Historical discovery is owned by the consumer's backfill config.
type Config struct {
	DexID   string              `json:"dexId"`
	ChainID valueobject.ChainID `json:"chainId"`
	Factory string              `json:"factory"`
}
