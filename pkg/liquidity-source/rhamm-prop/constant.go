package rhammprop

import (
	"errors"
	"time"
)

const (
	DexType = "rhamm-prop"

	// maxAge bounds a probed ladder. quote() reverts once the price is older than its
	// price-too-old window, so a ladder past maxAge may price a price that no longer lands.
	maxAge = 2 * time.Minute

	// defaultGas is a placeholder until e2e measurements exist; see NOTES.md.
	defaultGas int64 = 0
)

var (
	ErrNoUSDG        = errors.New("rhamm-prop: vault returned a zero USDG")
	ErrInvalidToken  = errors.New("rhamm-prop: invalid token address")
	ErrNoBlockNumber = errors.New("rhamm-prop: multicall returned no block number")
	ErrPaused        = errors.New("rhamm-prop: paused")
)
