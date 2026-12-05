package aeroslipstreamxstocksw1

import (
	_ "embed"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/abi"
)

//go:embed abis/Hook.json
var hookJSON []byte

//go:embed abis/Pool.json
var poolJSON []byte

var (
	hookABI = abi.MustParseABI(hookJSON)
	poolABI = abi.MustParseABI(poolJSON)
)
