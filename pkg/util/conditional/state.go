// Package conditional holds what every conditional-state builder feed shares: a builder (Titan,
// 48club, ...) publishes the storage writes of its live maker quotes, and a taker prices by
// running eth_call with those writes as state overrides. How the state is fetched differs per
// builder (see the titan and club48 packages).
package conditional

import (
	"context"
	"math/big"

	"github.com/ethereum/go-ethereum"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/ethclient/gethclient"
)

// State is one builder snapshot. It is valid for a few seconds: use it right away, never cache it.
type State struct {
	// Overrides holds per account the storage writes (StateDiff) of the live quotes.
	Overrides map[common.Address]gethclient.OverrideAccount
	// BlockNumber is the block the builder is building, when the feed reports it.
	BlockNumber *big.Int
	// BlockTimestamp is the block.timestamp to simulate at; 0 means do not override the block.
	BlockTimestamp uint64
	// PinNumber overrides block.number to BlockNumber even without a BlockTimestamp, for feeds that
	// carry no block time.
	PinNumber bool
}

// CallOverrides returns the state diffs as eth_call overrides, in a new map the caller may extend.
func (s State) CallOverrides() map[common.Address]gethclient.OverrideAccount {
	override := make(map[common.Address]gethclient.OverrideAccount, len(s.Overrides))
	for addr, acct := range s.Overrides {
		if len(acct.StateDiff) > 0 {
			override[addr] = gethclient.OverrideAccount{StateDiff: acct.StateDiff}
		}
	}
	return override
}

// Call runs msg at latest with override. When the state carries a timestamp (or PinNumber) it
// simulates the builder's target block, number included: a block.number-keyed venue underflows on
// head and reports stale past it.
func (s State) Call(ctx context.Context, gc *gethclient.Client, msg ethereum.CallMsg,
	override map[common.Address]gethclient.OverrideAccount) ([]byte, error) {
	if s.BlockTimestamp != 0 || s.PinNumber {
		return gc.CallContractWithBlockOverrides(ctx, msg, nil, &override,
			gethclient.BlockOverrides{Number: s.BlockNumber, Time: s.BlockTimestamp})
	}
	return gc.CallContract(ctx, msg, nil, &override)
}
