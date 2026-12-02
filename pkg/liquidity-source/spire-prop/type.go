package spireprop

import (
	"github.com/KyberNetwork/int256"
	"github.com/holiman/uint256"
)

type StaticExtra struct {
	Entrypoint string `json:"entrypoint"`
	Vault      string `json:"vault"`
}

// PoolMeta feeds the encoder: it calls entrypoint.swapVault(vault, base, ...), and the
// entrypoint (router) pulls tokenIn from the executor, so it is also the approval target.
type PoolMeta struct {
	BlockNumber     uint64 `json:"blockNumber"`
	Entrypoint      string `json:"entrypoint"`
	Vault           string `json:"vault"`
	Base            string `json:"base"`
	ApprovalAddress string `json:"approvalAddress"`
}

// Extra is the quote and accounting snapshot of one (vault, base) pair.
// Bucket availability includes the refill as of the block-pinned state read.
type Extra struct {
	Word                 uint256.Int `json:"word"`
	BlockTimestamp       uint64      `json:"blockTimestamp"`
	RefSqrtX96           uint256.Int `json:"refSqrtX96"`
	BandPpm              uint32      `json:"bandPpm"`
	OffsetStepPpb        uint32      `json:"offsetStepPpb"`
	RefEpoch             uint8       `json:"refEpoch"`
	Lot                  uint256.Int `json:"lot"`
	MinCliffBlocks       uint16      `json:"minCliffBlocks"`
	MaxAgeBlocks         uint32      `json:"maxAgeBlocks"`
	AgeStepPips          uint16      `json:"ageStepPips"`
	AgeSlopePipsPerBlock uint16      `json:"ageSlopePipsPerBlock"`
	ProtocolFeePips      uint16      `json:"protocolFeePips"`
	CallerSurchargePips  uint32      `json:"callerSurchargePips"`
	PriorityPips         uint32      `json:"priorityPips"`
	ExecutionLagBlocks   uint64      `json:"executionLagBlocks"`
	// Paused covers pair paused/unlisted, a custom pricer, and a vault the factory no
	// longer approves.
	Paused           bool        `json:"paused"`
	B20Paused        bool        `json:"b20Paused"`
	CumAtoms         int256.Int  `json:"cumAtoms"`
	FreeBaseBalance  uint256.Int `json:"freeBaseBalance"`
	FreeQuoteBalance uint256.Int `json:"freeQuoteBalance"`
	BaseBucketAvail  uint256.Int `json:"baseBucketAvail"`
	QuoteBucketAvail uint256.Int `json:"quoteBucketAvail"`
}

type swapInfo struct {
	poolAddress                   string
	swapSeq                       uint64
	cumAtoms                      int256.Int
	amountIn, amountOut, protoFee uint256.Int
	buy                           bool
}
