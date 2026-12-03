package tracker

import (
	"context"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/unipool/v3/internal/unipoolv3"
)

// LogFilter is one eth_getLogs / eth_subscribe("logs") filter: logs of any of Addresses whose topics match Topics
// position by position (an empty position matches anything, several values are alternatives).
type LogFilter struct {
	Addresses []unipoolv3.Address
	Topics    [][]Hash
}

// Filters are the logs a tracker of these pairs must receive, every one of them, for each block it follows: every log of each pair (any pair log can change a State
// field: the update re-reads the scalars and the ticks the logs name), each token's Transfer from or to a pair (a
// donation moves balanceOf with no pair log), and the beacon's Upgraded (a new implementation is refused).
func Filters(cfg *Config, pairs []Watched) []LogFilter {
	var addrs []unipoolv3.Address
	var pairTopics []Hash
	tokens := map[unipoolv3.Address]bool{}
	var toks []unipoolv3.Address
	for _, p := range pairs {
		addrs = append(addrs, p.Pair)
		var w Hash
		copy(w[12:], p.Pair[:])
		pairTopics = append(pairTopics, w)
		for _, t := range p.Tokens {
			if !tokens[t] {
				tokens[t] = true
				toks = append(toks, t)
			}
		}
	}
	return []LogFilter{
		{Addresses: addrs},
		{Addresses: toks, Topics: [][]Hash{{topicTransfer}, pairTopics}},
		{Addresses: toks, Topics: [][]Hash{{topicTransfer}, nil, pairTopics}},
		{Addresses: []unipoolv3.Address{cfg.Beacon}, Topics: [][]Hash{{topicUpgraded}}},
	}
}

// Watched is a tracked pair and its two tokens (State.Token[i].TokenAddress).
type Watched struct {
	Pair   unipoolv3.Address
	Tokens [2]unipoolv3.Address
}

// WatchedOf is the Watched of a snapshot.
func WatchedOf(s *Snapshot) Watched {
	return Watched{Pair: s.Pair.Address, Tokens: [2]unipoolv3.Address{s.State.Token[0].TokenAddress, s.State.Token[1].TokenAddress}}
}

// Refresh brings snap to target: it re-reads, at target's hash, every part of the State the logs say may have
// changed since snap.Block, and moves ReadAt to target. logs are every log of Filters in (snap.Block, target] on the
// chain target belongs to, plus the Removed logs of blocks a reorg took back since snap.Block; a reorg below
// snap.Block is a full Read (ErrReorg). The parts: any pair log → the pair
// and token scalars, both balances, the four bitmaps' words, every tick the logs name and every tick the State
// holds (U1); a Transfer from or to the pair → that token's balance (U2); Upgraded → the pins (U3); no log → only
// ReadAt moves (U0). Not built yet.
func Refresh(ctx context.Context, rpc RPC, cfg *Config, snap *Snapshot, target BlockRef, logs []Log) (*Snapshot, Stats, error) {
	return nil, Stats{}, ErrNotBuilt
}

// Tracker follows a chain for a set of pairs without a log stream of its own: each Step reads the new headers by
// number up to the node's head (or a tag such as "safe"), checks each one's ParentHash against the block before,
// reads each block's logs by its hash (eth_getLogs with blockHash, EIP-234, the Filters' addresses), keeps the
// last Depth blocks' logs to undo a reorg, and calls Refresh once per pair touched. Not built yet.
type Tracker struct {
	rpc   RPC
	cfg   *Config
	depth int
	snaps map[unipoolv3.Address]*Snapshot
}

// NewTracker returns a tracker keeping depth blocks of logs for reorgs.
func NewTracker(rpc RPC, cfg *Config, depth int) *Tracker {
	return &Tracker{rpc: rpc, cfg: cfg, depth: depth, snaps: map[unipoolv3.Address]*Snapshot{}}
}

// Add starts tracking a snapshot's pair from its block.
func (t *Tracker) Add(s *Snapshot) { t.snaps[s.Pair.Address] = s.Clone() }

// Snapshot returns a deep copy of a tracked pair's current snapshot, nil if untracked.
func (t *Tracker) Snapshot(pair unipoolv3.Address) *Snapshot {
	s, ok := t.snaps[pair]
	if !ok {
		return nil
	}
	return s.Clone()
}

// Change is what one Step did to one pair.
type Change struct {
	Pair    unipoolv3.Address
	From    BlockRef
	To      BlockRef
	Touched bool // a log of Filters named the pair or its tokens; false: only ReadAt moved
	Reorged bool
	Stats   Stats
}

// Step advances every tracked pair to `to` (a tag or a number). Not built yet.
func (t *Tracker) Step(ctx context.Context, to BlockID) ([]Change, error) {
	return nil, ErrNotBuilt
}
