package hermes

import (
	"strings"

	"github.com/ethereum/go-ethereum/accounts/abi"
	"github.com/samber/lo"
)

// hermesABI is HermesHook.sisters and PoolManager.extsload.
var hermesABI = lo.Must(abi.JSON(strings.NewReader(`[
{"name":"sisters","type":"function","stateMutability":"view","inputs":[{"name":"","type":"bytes32"}],"outputs":[
{"name":"main","type":"tuple","components":[{"name":"currency0","type":"address"},{"name":"currency1","type":"address"},
{"name":"fee","type":"uint24"},{"name":"tickSpacing","type":"int24"},{"name":"hooks","type":"address"}]},
{"name":"quoteIs0","type":"bool"},{"name":"set","type":"bool"}]},
{"name":"extsload","type":"function","stateMutability":"view","inputs":[{"name":"slot","type":"bytes32"}],
"outputs":[{"name":"","type":"bytes32"}]}]`)))
