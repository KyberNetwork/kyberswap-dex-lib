package xtrahype

import (
	"github.com/ethereum/go-ethereum/common"

	abiutil "github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/abi"
)

var (
	xtraHookABI    = abiutil.MustParseABI(xtraHookABIJson)
	priceOracleABI = abiutil.MustParseABI(priceOracleABIJson)

	poolConfiguredTopic = xtraHookABI.Events["PoolConfigured"].ID
	recordedTopic       = priceOracleABI.Events["Recorded"].ID
)

// isTrackedTopic reports whether a log of a hook or a reference changes what a pool quotes.
func isTrackedTopic(topic common.Hash) bool {
	return topic == poolConfiguredTopic || topic == recordedTopic
}
