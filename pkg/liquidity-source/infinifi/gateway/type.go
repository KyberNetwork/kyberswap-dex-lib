package gateway

import (
	"math/big"

	"github.com/ethereum/go-ethereum/common"
	"github.com/holiman/uint256"
)

// Extra contains the pool state data that gets updated from on-chain
type Extra struct {
	IsPaused bool `json:"isPaused"`

	// Token supplies
	IUSDSupply       *big.Int `json:"iusdSupply"`       // Total iUSD supply
	SIUSDTotalAssets *big.Int `json:"siusdTotalAssets"` // siUSD vault total assets (iUSD backing)
	SIUSDSupply      *big.Int `json:"siusdSupply"`      // Total siUSD shares

	// liUSD bucket data - each bucket has its own exchange rate
	LIUSDBuckets []bucket `json:"liusdBuckets"`

	// State the iUSD -> USDC redeem path depends on. Nil until the tracker has refreshed the pool.
	Redeem *RedeemState `json:"redeem,omitempty"`
}

// RedeemState mirrors what RedeemController.redeem and its beforeRedeemHook read on-chain.
type RedeemState struct {
	Controller   common.Address `json:"controller"`
	Hook         common.Address `json:"hook"`
	Rebalancer   common.Address `json:"rebalancer"`
	FarmRegistry common.Address `json:"farmRegistry"`

	Ratio            *uint256.Int `json:"ratio"`       // asset wei paid per 1e18 receipt wei (receiptToAsset(1e18))
	Liquidity        *uint256.Int `json:"liquidity"`   // RedeemController.liquidity()
	QueueLength      *uint256.Int `json:"queueLength"` // pending redemptions; non-empty queue pays nothing
	MinAmount        *uint256.Int `json:"minAmount"`   // RedeemController.minRedemptionAmount()
	Paused           bool         `json:"paused"`      // RedeemController.paused()
	HookPaused       bool         `json:"hookPaused"`  // hook paused: no farm is drained
	RebalancerPaused bool         `json:"rebalancerPaused"`
	Unreadable       bool         `json:"unreadable,omitempty"` // the last refresh could not read this state
	Farms            []RedeemFarm `json:"farms"`                // hook priority order
}

type RedeemFarm struct {
	Address   common.Address `json:"address"`
	Liquidity *uint256.Int   `json:"liquidity"`
	Paused    bool           `json:"paused"`
	IsFarm    bool           `json:"isFarm"`
}

// Meta contains metadata about the pool state
type Meta struct {
	BlockNumber uint64 `json:"blockNumber"`
}

type Action int

const (
	ActionMint             Action = iota // 0: mint => USDC → iUSD
	ActionRedeem                         // 1: redeem => iUSD → USDC
	ActionStake                          // 2: stake => iUSD → siUSD
	ActionUnstake                        // 3: unstake => siUSD → iUSD
	ActionMintAndStake                   // 4: mint and stake => USDC → siUSD
	ActionCreatePosition                 // 5: create position => iUSD → liUSD
	ActionMintAndLock                    // 6: mint and lock => USDC → liUSD
	ActionUnstakeAndRedeem               // 7: unstake and redeem => siUSD → USDC
)

const (
	// https://github.com/InfiniFi-Labs/infinifi-protocol/blob/master/deployment/configuration/addresses.1.json
	MintControllerAddress   = "0x49877d937B9a00d50557bdC3D87287b5c3a4C256"
	RedeemControllerAddress = "0xCb1747E89a43DEdcF4A2b831a0D94859EFeC7601"
	LockControllerAddress   = "0x1d95cC100D6Cd9C7BbDbD7Cb328d99b3D6037fF7"
)

type SwapInfo struct {
	Action            Action   `json:"action"`
	QuoterControllers []string `json:"quoterControllers"`
	UnwindingEpochs   int      `json:"unwindingEpochs"`
}
