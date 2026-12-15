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
		"pmm-20":                     {Base: 700000}, // Rave: adapter fill of an Ondo token, 673-689k measured on bsc
		"pmm-21":                     {Base: 520000}, // Tenderly on base: 504k settlement frame, 519k with the executor's transfers
		valueobject.ExchangeNativeV2: {Base: 144648},
		// Tenderly pool frame: 451141 (USDC->USDT), 727210 (USDT->USDC), 5 sims each; rounded-up average.
		valueobject.ExchangeClearRFQ:  {Base: 589176},
		valueobject.ExchangePrismProp: {Base: 207_000, Level: 3_800}, // Tenderly: executeFeltir frame 209-219k for 1-3 levels
	}
)
