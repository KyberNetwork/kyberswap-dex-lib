package forteamm

import "github.com/KyberNetwork/kyberswap-dex-lib/pkg/valueobject"

// Config is filled from the consumer's per-dex properties; Factory is the ALTBCFactory.
type Config struct {
	DexID   string              `json:"dexId"`
	ChainID valueobject.ChainID `json:"chainId"`
	Factory string              `json:"factory"`
}
