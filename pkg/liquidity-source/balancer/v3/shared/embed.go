package shared

import _ "embed"

//go:embed abis/VaultExplorer.json
var vaultExplorerJson []byte

//go:embed abis/ERC4626.json
var erc4626Json []byte

//go:embed abis/PoolFactory.json
var poolFactoryJson []byte

//go:embed abis/VaultStub.json
var vaultStubJson []byte

// VaultStub.sol's runtime code, compiled with solc 0.8.20 (paris keeps PUSH0 out, so every chain runs it):
// solc --evm-version paris --bin-runtime --overwrite -o abis VaultStub.sol && mv abis/VaultStub.bin-runtime abis/VaultStub.bin
//
//go:generate sh -c "solc --evm-version paris --bin-runtime --overwrite -o abis VaultStub.sol && mv abis/VaultStub.bin-runtime abis/VaultStub.bin"
//go:embed abis/VaultStub.bin
var vaultStubRuntimeHex string
