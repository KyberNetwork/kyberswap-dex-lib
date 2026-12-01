#!/usr/bin/env bash
# Regenerates anvil_artifacts.json (ABI + creation bytecode) from a built
# mm-platform/contracts checkout (`forge build`, solc 0.8.30, osaka,
# optimizer_runs = 100_000_000) plus the Multicall in Multicall.sol.txt.
#   MM_OUT=/path/to/mm-platform/contracts/out MC_OUT=/path/to/multicall/out ./gen_anvil_artifacts.sh
set -euo pipefail
MM_OUT=${MM_OUT:?mm-platform contracts out dir}
MC_OUT=${MC_OUT:?Multicall out dir}
cd "$(dirname "$0")"
entry() { jq -c --arg n "$1" '{($n): {abi: .abi, bytecode: .bytecode.object}}' "$2"; }
{
  entry PropVaultFactory "$MM_OUT/PropVaultFactory.sol/PropVaultFactory.json"
  entry PropVault "$MM_OUT/PropVault.sol/PropVault.json"
  entry PropVaultExtension "$MM_OUT/PropVaultExtension.sol/PropVaultExtension.json"
  entry KinkedCurvePricer "$MM_OUT/KinkedCurvePricer.sol/KinkedCurvePricer.json"
  entry BaibaiRouterV2 "$MM_OUT/BaibaiRouterV2.sol/BaibaiRouterV2.json"
  entry ERC1967Proxy "$MM_OUT/ERC1967Proxy.sol/ERC1967Proxy.json"
  entry MockToken "$MM_OUT/V2Mocks.sol/MockToken.json"
  entry MockB20Registry "$MM_OUT/V2Mocks.sol/MockB20Registry.json"
  entry Multicall "$MC_OUT/Multicall.sol/Multicall.json"
} | jq -s 'add' > anvil_artifacts.json
