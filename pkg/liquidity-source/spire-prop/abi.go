package spireprop

import (
	"strings"

	"github.com/ethereum/go-ethereum/accounts/abi"
)

const tokenStateABI = `[
	{"name":"cumAtoms","type":"int128"},{"name":"protocolFeesOwed","type":"uint128"},
	{"name":"bucketAvail","type":"uint128"},{"name":"bucketCap","type":"uint128"},
	{"name":"refillRatePerSec","type":"uint64"},{"name":"lastRefillTs","type":"uint40"}
]`

var (
	factoryABI = mustABI(`[
		{"type":"function","name":"vaults","stateMutability":"view","inputs":[],"outputs":[{"type":"address[]"}]},
		{"type":"function","name":"isApprovedVault","stateMutability":"view",
			"inputs":[{"name":"vault","type":"address"}],"outputs":[{"type":"bool"}]},
		{"type":"function","name":"DEFAULT_PRICER","stateMutability":"view","inputs":[],"outputs":[{"type":"address"}]}
	]`)
	vaultABI = mustABI(`[
		{"type":"function","name":"listedBases","stateMutability":"view","inputs":[],"outputs":[{"type":"address[]"}]},
		{"type":"function","name":"QUOTE_TOKEN","stateMutability":"view","inputs":[],"outputs":[{"type":"address"}]},
		{"type":"function","name":"callerSurchargePips","stateMutability":"view",
			"inputs":[{"name":"caller","type":"address"},{"name":"base","type":"address"}],"outputs":[{"type":"uint32"}]},
		{"type":"function","name":"priorityFeePips","stateMutability":"view",
			"inputs":[{"name":"base","type":"address"},{"name":"tip","type":"uint256"}],"outputs":[{"type":"uint256"}]},
		{"type":"function","name":"quoteAt","stateMutability":"view","inputs":[
			{"name":"base","type":"address"},{"name":"tokenIn","type":"address"},{"name":"amountIn","type":"uint256"},
			{"name":"taker","type":"address"},{"name":"blockNumber","type":"uint256"},{"name":"tip","type":"uint256"}],
			"outputs":[{"name":"amountOut","type":"uint256"},{"name":"fee","type":"uint256"}]},
		{"type":"function","name":"getPairState","stateMutability":"view","inputs":[{"name":"base","type":"address"}],
			"outputs":[{"name":"state","type":"tuple","components":[
				{"name":"config","type":"tuple","components":[
					{"name":"quoteStore","type":"address"},{"name":"refSqrtX96","type":"uint160"},
					{"name":"refEpoch","type":"uint8"},{"name":"bandPpm","type":"uint32"},
					{"name":"offsetStepPpb","type":"uint32"},{"name":"lot","type":"uint96"},
					{"name":"ageStepPips","type":"uint16"},{"name":"ageSlopePipsPerBlock","type":"uint16"},
					{"name":"protocolFeePips","type":"uint16"},{"name":"oracle","type":"address"},
					{"name":"oracleKind","type":"uint8"},{"name":"oracleMaxAge","type":"uint32"},
					{"name":"b20Registry","type":"address"},{"name":"cachedMultiplier","type":"uint256"},
					{"name":"baseDecimals","type":"uint8"},{"name":"quoteDecimals","type":"uint8"},
					{"name":"listed","type":"bool"},{"name":"paused","type":"bool"},
					{"name":"minCliffBlocks","type":"uint16"},{"name":"maxAgeBlocks","type":"uint16"},
					{"name":"priorityTipFloorMwei","type":"uint16"},{"name":"priorityPipsPerMwei","type":"uint16"},
					{"name":"priorityCapPips","type":"uint16"},{"name":"pendingProtocolFeePips","type":"uint16"},
					{"name":"hasPendingProtocolFee","type":"bool"},{"name":"lastRefUpdateTs","type":"uint40"},
					{"name":"pricer","type":"address"},{"name":"pricerVersion","type":"uint16"}
				]},
				{"name":"baseState","type":"tuple","components":` + tokenStateABI + `},
				{"name":"quoteState","type":"tuple","components":` + tokenStateABI + `},
				{"name":"word","type":"uint256"},{"name":"netAtoms","type":"int256"},
				{"name":"freeBaseBalance","type":"uint256"},{"name":"freeQuoteBalance","type":"uint256"},
				{"name":"b20Paused","type":"bool"},{"name":"quoteData","type":"bytes"}
			]}]}
	]`)
)

func mustABI(source string) abi.ABI {
	parsed, err := abi.JSON(strings.NewReader(source))
	if err != nil {
		panic(err)
	}
	return parsed
}
