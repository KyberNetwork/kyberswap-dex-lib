package uniswapv2

import (
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/tokentax"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/valueobject"
)

type Config struct {
	DexID          string              `json:"dexID"`
	ChainID        valueobject.ChainID `json:"chainId"`
	FactoryAddress string              `json:"factoryAddress"`
	RouterAddress  string              `json:"routerAddress"`
	RouterSelector uint32              `json:"routerSelector"`
	Gas            int64               `json:"gas"`
	Fee            uint64              `json:"fee"`
	FeePrecision   uint64              `json:"feePrecision"`
	FeeTracker     *FeeTrackerCfg      `json:"feeTracker"`
	NewPoolLimit   int                 `json:"newPoolLimit"`
	// TokenTax tracks each pair's token transfer tax (tokentax.Track) and has the simulator price it.
	// Unset, it is on where uniswap-v2 tracked it before (taxOnByDefault) and off elsewhere.
	TokenTax tokentax.Config `json:"tokenTax" mapstructure:"tokenTax"`
}

type FeeTrackerCfg struct {
	Target   string   `json:"target"`
	Selector uint32   `json:"selector"`
	Args     []string `json:"args"`
}
