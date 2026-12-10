// SPDX-License-Identifier: MIT
pragma solidity 0.8.20;

/// @title Code dex-lib runs in place of a Frontier Vault's own code (an eth_call code override).
/// @notice A Frontier rate provider answers getRate() with the rate a swap gets only when msg.sender is the
/// Vault and the Vault's reentrancy guard is entered. Under this code the Vault's own views, which delegate to
/// its extension, therefore return the token rates and live balances of a swap.
/// @dev EXTENSION is replaced, in the compiled runtime code, with the address the Vault's getVaultExtension()
/// returns. The contract has no constructor and no immutables, so its runtime code runs as is.
contract VaultStub {
    /// @custom:patched This 20-byte constant is the only place the address occurs in the runtime code.
    address private constant EXTENSION = 0x1234567890AbcdEF1234567890aBcdef12345678;

    bytes32 private constant MAGIC = bytes32("KyberSwapVaultStub");

    function reentrancyGuardEntered() external pure returns (bool) {
        return true;
    }

    /// @notice A selector the Vault does not have: its answer tells this code apart from the Vault's own.
    function vaultStubProbe() external pure returns (bytes32) {
        return MAGIC;
    }

    // Not payable: a refresh calls the Vault with no value.
    fallback() external {
        address extension = EXTENSION;
        assembly {
            calldatacopy(0, 0, calldatasize())
            let ok := delegatecall(gas(), extension, 0, calldatasize(), 0, 0)
            returndatacopy(0, 0, returndatasize())
            switch ok
            case 0 { revert(0, returndatasize()) }
            default { return(0, returndatasize()) }
        }
    }
}
