package boltprop

import (
	"errors"
	"time"
)

const (
	DexType = "bolt-prop"

	// defaultGas is the integer average of two cold pool.swap measurements on an Arbitrum fork
	// (USDC->WETH 186578, WETH->USDC 175981) with a minimal swapCallback caller; it excludes the
	// executor helper's own overhead. Bolt quotes 200k-250k per tx.
	defaultGas = 181_279

	// maxAge bounds quoting a ladder from a stalled tracker. An expired oracle price (posted every
	// 5s, lives about 7s) already empties the ladder on the next refresh.
	maxAge = 15 * time.Second

	// anchorCount is the number of decimals-sweep probes used to learn the price.
	anchorCount = 7
)

var (
	ErrInvalidToken  = errors.New("bolt-prop: invalid token address")
	ErrNoBlockNumber = errors.New("bolt-prop: multicall returned no block number")
)
