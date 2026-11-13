package boltprop

import (
	"errors"
	"time"
)

const (
	DexType = "bolt-prop"

	// defaultGas is the integer average of two pool.swap measurements on a Base Sepolia fork
	// (WETH->bUSD 185646, bUSD->WETH 164710) with a minimal swapCallback caller; it excludes
	// the executor helper's own overhead, which is not deployed yet. Bolt quotes 200k-250k per tx.
	defaultGas = 175_178

	// maxAge bounds quoting a probed ladder: Bolt's oracle prices expire within seconds.
	maxAge = 15 * time.Second

	// anchorCount is the number of decimals-sweep probes used to learn the price.
	anchorCount = 7
)

var (
	ErrInvalidToken  = errors.New("bolt-prop: invalid token address")
	ErrNoBlockNumber = errors.New("bolt-prop: multicall returned no block number")
)
