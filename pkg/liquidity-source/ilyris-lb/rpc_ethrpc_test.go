package ilyrislb

import (
	"testing"

	"github.com/KyberNetwork/ethrpc/abi"
	"github.com/holiman/uint256"

	"github.com/ethereum/go-ethereum/common"
)

// ethrpc unpacks a single-tuple output into the target's first field; a bare lensPoolState
// target panicked on every live read (the fake-chain tests never reach this decode).
func TestLensPoolStateDecode(t *testing.T) {
	want := lensPoolState{
		Pool: common.HexToAddress("0x01"), TokenX: common.HexToAddress("0x02"), TokenY: common.HexToAddress("0x03"),
		DecimalsX: 18, DecimalsY: 6, BinStepBps: 10, SwapFeeBps: 1,
		ActiveId: -7877, ActivePriceX18: uint256.NewInt(1), TotalFeeRate: uint256.NewInt(100000),
		BaseFeeRate: uint256.NewInt(1), ReserveX: uint256.NewInt(2), ReserveY: uint256.NewInt(3),
		ScannedFrom: -1, ScannedTo: 1, PopulatedBins: uint256.NewInt(4),
		MarketGuard: common.HexToAddress("0x04"),
	}
	data, err := abi.PackArgs(lensABI.Methods["getPoolState"].Outputs, want)
	if err != nil {
		t.Fatal(err)
	}
	var res struct{ State lensPoolState }
	if err := abi.UnpackIntoInterface(&lensABI, &res, "getPoolState", data); err != nil {
		t.Fatal(err)
	}
	if res.State.TokenY != want.TokenY || res.State.ActiveId != -7877 || res.State.TotalFeeRate.Uint64() != 100000 {
		t.Fatalf("decoded %+v", res.State)
	}
}
