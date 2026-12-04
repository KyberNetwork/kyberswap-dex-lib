package troymintprop

import (
	"bytes"

	"github.com/ethereum/go-ethereum/accounts/abi"
	"github.com/samber/lo"
)

// troyMintABI merges the hook's views (markets, blockUse, feed, troyCutBps, openMin, closeMin,
// outstanding, isOpen, quote), the feed's (markPx, ticks, maxAge) and the PoolManager's ERC-6909
// balanceOf, which holds the vault's float.
var troyMintABI = lo.Must(abi.JSON(bytes.NewReader(troyMintABIJson)))
