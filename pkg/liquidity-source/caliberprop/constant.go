package caliberprop

import (
	"errors"

	"github.com/ethereum/go-ethereum/common"
	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/valueobject"
)

const (
	DexType = valueobject.ExchangeCaliberProp

	methodGetAllPairIds   = "getAllPairIds"
	methodGetPoolBalances = "getPoolBalances"
	methodBatchQuote      = "batchQuote"
	methodQuote           = "quote"

	defaultGas = 121632
)

var (
	ErrNoBalances      = errors.New("caliber-prop: getPoolBalances returned no balances")
	maxFetchPairCount  = uint256.NewInt(4)
	pairConfigBaseSlot = common.HexToHash("6")
)
