package dualyield

import (
	"strings"

	"github.com/ethereum/go-ethereum/accounts/abi"
	"github.com/samber/lo"
)

var (
	hookABI = lo.Must(abi.JSON(strings.NewReader(
		// language=json
		`[
  {"type":"function","name":"poolVaultOf","stateMutability":"view","inputs":[{"name":"poolId","type":"bytes32"}],"outputs":[{"type":"address"}]},
  {"type":"function","name":"globalInflowPaused","stateMutability":"view","inputs":[],"outputs":[{"type":"bool"}]}
]`)))

	vaultABI = lo.Must(abi.JSON(strings.NewReader(
		// language=json
		`[
  {"type":"function","name":"buckets","stateMutability":"view","inputs":[],"outputs":[{"type":"tuple[]","components":[
    {"name":"tickLower","type":"int24"},{"name":"tickUpper","type":"int24"},{"name":"L","type":"uint128"}]}]},
  {"type":"function","name":"totalShares","stateMutability":"view","inputs":[],"outputs":[{"type":"uint256"}]},
  {"type":"function","name":"inflowPaused","stateMutability":"view","inputs":[],"outputs":[{"type":"bool"}]},
  {"type":"function","name":"deferredMask","stateMutability":"view","inputs":[],"outputs":[{"type":"uint256"}]},
  {"type":"function","name":"yieldMoveGas","stateMutability":"view","inputs":[],"outputs":[{"type":"uint32"}]}
]`)))
)
