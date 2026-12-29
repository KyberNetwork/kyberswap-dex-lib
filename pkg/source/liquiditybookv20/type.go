package liquiditybookv20

import (
	"github.com/ethereum/go-ethereum/common"
	"github.com/holiman/uint256"
)

type Metadata struct {
	Offset int `json:"offset"`
}

type Extra struct {
	RpcBlockTimestamp uint64        `json:"rpcBlockTimestamp"`
	FeeParameters     feeParameters `json:"feeParameters"`
	ActiveBinID       uint32        `json:"activeBinId"`
	Bins              []Bin         `json:"bins"`
}

type QueryRpcPoolStateResult struct {
	BlockTimestamp uint64        `json:"blockTimestamp"`
	BlockNumber    uint64        `json:"blockNumber"`
	FeeParameters  feeParameters `json:"feeParameters"`
	ReservesAndID  reservesAndID `json:"reserves"`
}

type BinResp struct {
	ReserveX *uint256.Int
	ReserveY *uint256.Int
}

type reservesAndID struct {
	ReserveX *uint256.Int `json:"reserveX"`
	ReserveY *uint256.Int `json:"reserveY"`
	ActiveId *uint256.Int `json:"activeId"`
}

type querySubgraphPoolStateResult struct {
	Bins []Bin `json:"bins"`
}

type getSwapOutResult struct {
	AmountOut          *uint256.Int
	Fee                *uint256.Int
	BinsReserveChanges []binReserveChanges
	FeeParameters      feeParameters
	NewActiveID        uint32
}

type SwapInfo struct {
	BinsReserveChanges []binReserveChanges `json:"-"`
	NewFeeParameters   feeParameters       `json:"-"`
	NewActiveID        uint32              `json:"-"`
}

// rpc

type feeParametersRpcResp struct {
	State feeParametersRpc
}

type feeParametersRpc struct {
	BinStep                  uint16
	BaseFactor               uint16
	FilterPeriod             uint16
	DecayPeriod              uint16
	ReductionFactor          uint16
	VariableFeeControl       uint32
	ProtocolShare            uint16
	MaxVolatilityAccumulated uint32
	VolatilityAccumulated    uint32
	VolatilityReference      uint32
	IndexRef                 uint32
	Time                     uint64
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

// events

type lbPairCreated struct {
	TokenX, TokenY common.Address
	BinStep        uint256.Int
	LBPair         common.Address
	Pid            uint256.Int
}

type swapEvent struct {
	Sender, Recipient           common.Address
	Id                          uint256.Int
	SwapForY                    bool
	AmountIn, AmountOut         uint256.Int
	VolatilityAccumulated, Fees uint256.Int
}

// binEvent is DepositedToBin or WithdrawnFromBin.
type binEvent struct {
	Sender, Recipient common.Address
	Id                uint256.Int
	AmountX, AmountY  uint256.Int
}

type transferBatchEvent struct {
	Sender, From, To common.Address
	Ids, Amounts     []uint256.Int
}
