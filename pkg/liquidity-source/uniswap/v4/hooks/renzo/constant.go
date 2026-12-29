package renzo

import (
	"github.com/ethereum/go-ethereum/common"
	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/big256"
)

var (
	WAD           = uint256.NewInt(1e18)
	B1e12         = uint256.NewInt(1e12)
	q96           = new(uint256.Int).Lsh(big256.U1, 96)
	q192          = new(uint256.Int).Lsh(big256.U1, 192)
	HookAddresses = []common.Address{
		common.HexToAddress("0x09dea99d714a3a19378e3d80d1ad22ca46085080"),
	}
)
