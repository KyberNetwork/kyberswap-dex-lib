package liquiditybookv21

import (
	"github.com/ethereum/go-ethereum/common"
	"github.com/holiman/uint256"
)

type Metadata struct {
	Offset int `json:"offset"`
}

type Extra struct {
	RpcBlockTimestamp uint64            `json:"rpcBlockTimestamp"`
	StaticFeeParams   staticFeeParams   `json:"staticFeeParams"`
	VariableFeeParams variableFeeParams `json:"variableFeeParams"`
	ActiveBinID       uint32            `json:"activeBinId"`
	BinStep           uint16            `json:"binStep"`
	Bins              []Bin             `json:"bins"`
}

type SwapInfo struct {
	AmountsInLeft      *uint256.Int        `json:"-"`
	NewParameters      *parameters         `json:"-"`
	NewActiveID        uint32              `json:"-"`
	BinsReserveChanges []binReserveChanges `json:"-"`
}

type QueryRpcPoolStateResult struct {
	BlockTimestamp    uint64            `json:"blockTimestamp"`
	BlockNumber       uint64            `json:"blockNumber"`
	StaticFeeParams   staticFeeParams   `json:"staticFeeParams"`
	VariableFeeParams variableFeeParams `json:"variableFeeParams"`
	Reserves          reserves          `json:"reserves"`
	ActiveBinID       uint32            `json:"activeBinId"`
	BinStep           uint16            `json:"binStep"`
}

type querySubgraphPoolStateResult struct {
	Bins []Bin `json:"bins"`
}

type staticFeeParams struct {
	BaseFactor               uint16 `json:"baseFactor"`
	FilterPeriod             uint16 `json:"filterPeriod"`
	DecayPeriod              uint16 `json:"decayPeriod"`
	ReductionFactor          uint16 `json:"reductionFactor"`
	VariableFeeControl       uint32 `json:"variableFeeControl"`
	ProtocolShare            uint16 `json:"protocolShare"`
	MaxVolatilityAccumulator uint32 `json:"maxVolatilityAccumulator"`
}

type variableFeeParams struct {
	VolatilityAccumulator uint32 `json:"volatilityAccumulator"`
	VolatilityReference   uint32 `json:"volatilityReference"`
	IdReference           uint32 `json:"idReference"`
	TimeOfLastUpdate      uint64 `json:"timeOfLastUpdate"`
}

type reserves struct {
	ReserveX *uint256.Int `json:"reserveX"`
	ReserveY *uint256.Int `json:"reserveY"`
}

type swapResult struct {
	Amount             *uint256.Int
	Fee                *uint256.Int
	BinsReserveChanges []binReserveChanges
	Parameters         *parameters
	NewActiveID        uint32
}

// subgraph

type lbpairSubgraphResp struct {
	ID     string            `json:"id"`
	TokenX tokenSubgraphResp `json:"tokenX"`
	TokenY tokenSubgraphResp `json:"tokenY"`
	Bins   []binSubgraphResp `json:"bins"`
}

type binSubgraphResp struct {
	ID          string `json:"id"`
	BinID       string `json:"binId"`
	ReserveX    string `json:"reserveX"`
	ReserveY    string `json:"reserveY"`
	TotalSupply string `json:"totalSupply"`
}

type tokenSubgraphResp struct {
	Decimals string `json:"decimals"`
}

// rpc

type staticFeeParamsResp struct {
	BaseFactor               uint16
	FilterPeriod             uint16
	DecayPeriod              uint16
	ReductionFactor          uint16
	VariableFeeControl       uint32
	ProtocolShare            uint16
	MaxVolatilityAccumulator uint32
}

type variableFeeParamsResp struct {
	VolatilityAccumulator uint32
	VolatilityReference   uint32
	IdReference           uint32
	TimeOfLastUpdate      uint64
}

type bin struct {
	BinReserveX *uint256.Int
	BinReserveY *uint256.Int
}

// events. Read fields outside the topics are pointers: a log with no data leaves them nil, as abigen did.

// lbPairCreated is LBPairCreated or LBPairCreated0, which adds NativePriceUSD.
type lbPairCreated struct {
	TokenX, TokenY common.Address
	BinStep        uint256.Int
	LBPair         common.Address
	Pid            uint256.Int
	NativePriceUSD uint256.Int
}

// priceData is the trailing tuple of the events suffixed 0.
type priceData struct {
	TokenX, TokenY, Native uint256.Int
}

type swapEvent struct {
	Sender, To              common.Address
	Id                      *uint32
	AmountsIn, AmountsOut   [32]byte
	VolatilityAccumulator   uint32
	TotalFees, ProtocolFees [32]byte
	PriceData               priceData
}

// binsEvent is DepositedToBins(0) or WithdrawnFromBins(0).
type binsEvent struct {
	Sender, To common.Address
	Ids        []uint256.Int
	Amounts    [][32]byte
	PriceData  priceData
}

type flashLoanEvent struct {
	Sender, Receiver        common.Address
	ActiveId                *uint32
	Amounts                 [32]byte
	TotalFees, ProtocolFees [32]byte
	PriceData               priceData
}

type transferBatchEvent struct {
	Sender, From, To common.Address
	Ids, Amounts     []uint256.Int
}
