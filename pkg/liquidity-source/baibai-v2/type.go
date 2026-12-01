package baibaiv2

import (
	"github.com/KyberNetwork/int256"
	"github.com/holiman/uint256"
)

type StaticExtra struct {
	Vault string `json:"vault"`
}

type PoolMeta struct {
	BlockNumber     uint64 `json:"blockNumber"`
	Vault           string `json:"vault"`
	Base            string `json:"base"`
	ApprovalAddress string `json:"approvalAddress"`
	Executor        string `json:"executor"`
	PriorityTipWei  uint64 `json:"priorityTipWei"`
}

// Extra is the quote and accounting snapshot used for all splits of a pair.
// Bucket availability includes the refill as of the block-pinned state read.
type Extra struct {
	Word                     uint256.Int `json:"word"`
	BlockTimestamp           uint64      `json:"blockTimestamp"`
	RefSqrtX96               uint256.Int `json:"refSqrtX96"`
	BandPpm                  uint32      `json:"bandPpm"`
	OffsetStepPpb            uint32      `json:"offsetStepPpb"`
	RefEpoch                 uint8       `json:"refEpoch"`
	Lot                      uint256.Int `json:"lot"`
	MinCliffBlocks           uint16      `json:"minCliffBlocks"`
	MaxAgeBlocks             uint32      `json:"maxAgeBlocks"`
	AgeStepPips              uint16      `json:"ageStepPips"`
	AgeSlopePipsPerBlock     uint16      `json:"ageSlopePipsPerBlock"`
	ProtocolFeePips          uint16      `json:"protocolFeePips"`
	CallerSurchargePips      uint32      `json:"callerSurchargePips"`
	ExecutionLagBlocks       *uint64     `json:"executionLagBlocks,omitempty"`
	PriorityTipWei           uint64      `json:"priorityTipWei"`
	PriorityTipFloorWei      uint64      `json:"priorityTipFloorWei"`
	PrioritySlopePipsPerMwei uint32      `json:"prioritySlopePipsPerMwei"`
	PriorityCapPips          uint32      `json:"priorityCapPips"`
	Executor                 string      `json:"executor"`
	Paused                   bool        `json:"paused"`
	B20Paused                bool        `json:"b20Paused"`
	CumAtoms                 int256.Int  `json:"cumAtoms"`
	FreeBaseBalance          uint256.Int `json:"freeBaseBalance"`
	FreeQuoteBalance         uint256.Int `json:"freeQuoteBalance"`
	BaseBucketAvail          uint256.Int `json:"baseBucketAvail"`
	QuoteBucketAvail         uint256.Int `json:"quoteBucketAvail"`
	ProtocolFeesOwed         uint256.Int `json:"protocolFeesOwed"`
}

type swapInfo struct {
	poolAddress                   string
	swapSeq                       uint64
	cumAtoms                      int256.Int
	amountIn, amountOut, protoFee uint256.Int
	buy                           bool
}
