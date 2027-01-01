package boltprop

import (
	"errors"
	"time"
)

const (
	DexType = "bolt-prop"

	// defaultGas is the integer average of the executeBolt frame in Tenderly sims of built routes on
	// Arbitrum (USDC->WETH 141234, WETH->USDC 147922).
	defaultGas = 144_578

	// maxAge bounds quoting a ladder from a stalled tracker. An expired oracle price (posted every
	// 5s, lives about 7s) already empties the ladder on the next refresh.
	maxAge = 15 * time.Second

	// anchorCount is the number of decimals-sweep probes used to learn the price.
	anchorCount = 7
)

var (
	ErrInvalidToken  = errors.New("bolt-prop: invalid token address")
	ErrNoBlockNumber = errors.New("bolt-prop: multicall returned no block number")
	ErrNoPool        = errors.New("bolt-prop: no pool in static extra")
)
