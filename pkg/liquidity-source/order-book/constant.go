package orderbook

import (
	"time"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/valueobject"
)

const (
	DexType = "orderbook"

	MaxAge = time.Minute
)

var (
	defaultGas = Gas{Base: 68331}
	gasByDex   = map[string]Gas{
		valueobject.ExchangePmm7:     {Base: 922091},
		valueobject.ExchangePmm13:    {Base: 574269},
		"pmm-20":                     {Base: 700000}, // Rave: adapter fill of an Ondo token on ethereum; see gasByChain
		"pmm-21":                     {Base: 520000}, // Tenderly on base: 504k settlement frame, 519k with the executor's transfers
		valueobject.ExchangeNativeV2: {Base: 144648},
		// Tenderly pool frame: 451141 (USDC->USDT), 727210 (USDT->USDC), 5 sims each; rounded-up average.
		valueobject.ExchangeClearRFQ:  {Base: 589176},
		valueobject.ExchangePrismProp: {Base: 207_000, Level: 3_800}, // Tenderly: executeFeltir frame 209-219k for 1-3 levels
	}
	// gasByChainDex overrides gasByDex where a venue's fills cost differently per chain.
	gasByChainDex = map[valueobject.ChainID]map[string]Gas{
		// Rave: executor's swap frame averaged over traced fills; Robinhood is near p90 (440k) to avoid OOG.
		valueobject.ChainIDBase:      {"pmm-20": {Base: 367778}},
		valueobject.ChainIDBSC:       {"pmm-20": {Base: 505886}},
		valueobject.ChainIDRobinhood: {"pmm-20": {Base: 435000}},
	}
)
