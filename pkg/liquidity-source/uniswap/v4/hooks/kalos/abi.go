package kalos

import (
	"github.com/ethereum/go-ethereum/common"
	"github.com/samber/lo"

	abiutil "github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/abi"
)

var (
	kalosDynamicABI = abiutil.MustParseABI(kalosDynamicABIJson)
	poolManagerABI  = abiutil.MustParseABI(poolManagerABIJson)

	trackedTopics = lo.Map([]string{"PoolFeeParamsSet", "PoolConfigSet", "BookFrozen", "BookUnfrozen"},
		func(name string, _ int) common.Hash { return kalosDynamicABI.Events[name].ID })
)
