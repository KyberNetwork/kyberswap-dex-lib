package dynamicfee

import (
	"strings"

	"github.com/ethereum/go-ethereum/accounts/abi"
	"github.com/samber/lo"
)

var hookABI = lo.Must(abi.JSON(strings.NewReader(`[
{"name":"emergencyFlag","type":"function","stateMutability":"view","inputs":[],"outputs":[{"name":"","type":"bool"}]},
{"name":"poolConfigs","type":"function","stateMutability":"view","inputs":[{"name":"","type":"bytes32"}],"outputs":[
{"name":"alpha","type":"uint24"},{"name":"dffMax","type":"uint24"},{"name":"baseLpFee","type":"uint24"}]},
{"name":"poolEWVWAPParams","type":"function","stateMutability":"view","inputs":[{"name":"","type":"bytes32"}],"outputs":[
{"name":"weightedVolume","type":"uint256"},{"name":"weightedPriceVolume","type":"uint256"},{"name":"ewVWAPX","type":"uint256"}]}
]`)))
