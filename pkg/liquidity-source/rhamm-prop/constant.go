package rhammprop

import (
	"errors"
	"time"
)

const (
	DexType = "rhamm-prop"

	// maxAssetID is the highest uint8 assetId the vault can register (0 is reserved).
	maxAssetID = 255

	// maxAge bounds a probed ladder. quote() reverts once the price is older than its
	// price-too-old window, so a ladder past maxAge may price a price that no longer lands.
	maxAge = 2 * time.Minute

	// defaultGas is the integer average of two test-dex swap measurements on Robinhood (NVDA/USDG):
	// sell 159090, buy 163584, both stable across 5 runs; (159090+163584)/2 = 161337.
	defaultGas int64 = 161_337
)

var (
	ErrNoUSDG        = errors.New("rhamm-prop: vault returned a zero USDG")
	ErrInvalidToken  = errors.New("rhamm-prop: invalid token address")
	ErrNoBlockNumber = errors.New("rhamm-prop: multicall returned no block number")
	ErrPaused        = errors.New("rhamm-prop: paused")
)
