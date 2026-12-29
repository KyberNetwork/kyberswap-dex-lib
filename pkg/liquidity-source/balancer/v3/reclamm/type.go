package reclamm

import (
	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/balancer/v3/shared"
)

type Extra struct {
	*shared.Extra
	LastVirtualBalances       []*uint256.Int `json:"lastVirtualBalances"`
	DailyPriceShiftBase       *uint256.Int   `json:"dailyPriceShiftBase"`
	LastTimestamp             *uint256.Int   `json:"lastTimestamp"`
	CurrentTimestamp          *uint256.Int   `json:"currentTimestamp"`
	CenterednessMargin        *uint256.Int   `json:"centerednessMargin"`
	StartFourthRootPriceRatio *uint256.Int   `json:"startFourthRootPriceRatio"`
	EndFourthRootPriceRatio   *uint256.Int   `json:"endFourthRootPriceRatio"`
	PriceRatioUpdateStartTime *uint256.Int   `json:"priceRatioUpdateStartTime"`
	PriceRatioUpdateEndTime   *uint256.Int   `json:"priceRatioUpdateEndTime"`
}

type RpcResult struct {
	shared.RpcResult
	DynamicDataRpc
}

type DynamicDataRpc struct {
	Data struct {
		BalancesLiveScaled18        []*uint256.Int
		TokenRates                  []*uint256.Int
		StaticSwapFeePercentage     *uint256.Int
		TotalSupply                 *uint256.Int
		LastTimestamp               *uint256.Int
		LastVirtualBalances         []*uint256.Int
		DailyPriceShiftExponent     *uint256.Int
		DailyPriceShiftBase         *uint256.Int
		CenterednessMargin          *uint256.Int
		CurrentPriceRatio           *uint256.Int
		CurrentFourthRootPriceRatio *uint256.Int
		StartFourthRootPriceRatio   *uint256.Int
		EndFourthRootPriceRatio     *uint256.Int
		PriceRatioUpdateStartTime   uint32
		PriceRatioUpdateEndTime     uint32
		IsPoolInitialized           bool
		IsPoolPaused                bool
		IsPoolInRecoveryMode        bool
	}
}
