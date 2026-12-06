package gateway

import (
	_ "embed"
)

//go:embed abi/InfinifiGateway.json
var gatewayBytes []byte

//go:embed abi/ERC20.json
var erc20Bytes []byte

//go:embed abi/ERC4626.json
var erc4626Bytes []byte

//go:embed abi/LockingController.json
var lockingControllerBytes []byte

//go:embed abi/RedeemController.json
var redeemControllerBytes []byte

//go:embed abi/BeforeRedeemHook.json
var beforeRedeemHookBytes []byte

//go:embed abi/Farm.json
var farmBytes []byte

//go:embed abi/FarmRegistry.json
var farmRegistryBytes []byte

//go:embed abi/Pausable.json
var pausableBytes []byte

//go:embed pools/ethereum.json
var ethereumPoolData []byte

var BytesByPath = map[string][]byte{
	"pools/ethereum.json": ethereumPoolData,
}
