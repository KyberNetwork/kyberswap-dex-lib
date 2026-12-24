package forteamm

import (
	"github.com/ethereum/go-ethereum/common"
	"github.com/holiman/uint256"
)

// Extra is the mutable pool state. Curve values are Float128 packed floats.
type Extra struct {
	X           *uint256.Int `json:"x"`
	B           *uint256.Int `json:"b"`
	C           *uint256.Int `json:"c"`
	BigC        *uint256.Int `json:"bigC"`
	V           *uint256.Int `json:"v"`
	XMin        *uint256.Int `json:"xMin"`
	XMax        *uint256.Int `json:"xMax"`
	LpFee       uint16       `json:"lpFee"`
	ProtocolFee uint16       `json:"protocolFee"`
	Paused      bool         `json:"paused"`
}

// SwapInfo carries the curve state after the swap, so UpdateBalance never recomputes it.
type SwapInfo struct {
	X *uint256.Int `json:"x"`
	B *uint256.Int `json:"b"`
	C *uint256.Int `json:"c"`
}

type PoolMeta struct {
	BlockNumber uint64 `json:"blockNumber"`
}

type tbcResult struct {
	B    *uint256.Int
	Cc   *uint256.Int
	BigC *uint256.Int
	XMin *uint256.Int
	XMax *uint256.Int
	V    *uint256.Int
	Zn   *uint256.Int
}

type feeInfoResult struct {
	LpFee       uint16
	ProtocolFee uint16
	Collector   common.Address
	Proposed    common.Address
	Collected   *uint256.Int
}
