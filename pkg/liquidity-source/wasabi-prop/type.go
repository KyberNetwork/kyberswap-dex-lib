package wasabiprop

import "github.com/holiman/uint256"

type Extra struct {
	Samples [][][2]*uint256.Int `json:"samples"` // [tokenInIndex][]{amountIn, amountOut}
}

type StaticExtra struct {
	RouterAddress string `json:"routerAddress"`
}

type PoolMetaInfo struct {
	BlockNumber   uint64 `json:"blockNumber"`
	RouterAddress string `json:"routerAddress"`
}

type getReservesResult struct {
	BaseTokenReserves  *uint256.Int `json:"baseTokenReserves"`
	QuoteTokenReserves *uint256.Int `json:"quoteTokenReserves"`
}
