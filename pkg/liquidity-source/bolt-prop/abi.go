package boltprop

import (
	"bytes"

	"github.com/ethereum/go-ethereum/accounts/abi"
	"github.com/ethereum/go-ethereum/common"
	"github.com/holiman/uint256"
	"github.com/samber/lo"
)

var boltABI = lo.Must(abi.JSON(bytes.NewReader(abiJSON)))

// poolConfig is the decode target of LiquidityPool.getConfig(). The ABI lists the static tuple
// as flat outputs (identical encoding) because ethrpc cannot unpack a single tuple output.
type poolConfig struct {
	AdminAddress                common.Address `abi:"adminAddress"`
	BaseToken                   common.Address `abi:"baseToken"`
	OracleAddress               common.Address `abi:"oracleAddress"`
	SwapFeesAddress             common.Address `abi:"swapFeesAddress"`
	ProtocolFeeRecipientAddress common.Address `abi:"protocolFeeRecipientAddress"`
}

// poolQuote is one element of SwapFees.getAllPoolFeeConfigs().
type poolQuote struct {
	Pool  common.Address `abi:"pool"`
	Quote common.Address `abi:"quote"`
}

// swapResult is the decode target of simulateSwap(); only BaseOut is used.
type swapResult struct {
	BaseOut     *uint256.Int `abi:"baseOut"`
	ProtocolFee *uint256.Int `abi:"protocolFee"`
	LpFee       *uint256.Int `abi:"lpFee"`
	DynamicFee  *uint256.Int `abi:"dynamicFee"`
}
