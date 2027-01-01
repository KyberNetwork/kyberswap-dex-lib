package fxsave

import "github.com/holiman/uint256"

// Extra is the state both deposit legs price from.
type Extra struct {
	// StablePrice is fxBASE.getStableTokenPriceWithScale(), 0 while fxBASE rejects deposits.
	StablePrice   *uint256.Int `json:"price"`
	YieldBalance  *uint256.Int `json:"yield"`  // fxBASE.totalYieldToken (fxUSD)
	StableBalance *uint256.Int `json:"stable"` // USDC held by fxBASE and its strategy
	BaseSupply    *uint256.Int `json:"baseSupply"`
	SaveSupply    *uint256.Int `json:"saveSupply"`
	SaveAssets    *uint256.Int `json:"saveAssets"`
}

type SwapInfo struct {
	// Shares is the fxBASE minted by the first leg and deposited into fxSAVE.
	Shares *uint256.Int `json:"shares"`
}

type PoolMeta struct {
	BlockNumber uint64 `json:"blockNumber"`
}
