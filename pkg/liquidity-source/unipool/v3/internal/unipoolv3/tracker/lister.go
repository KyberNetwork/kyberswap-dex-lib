package tracker

import (
	"context"
)

// Lister lists the factory's pairs (there is no allPairs getter to page: pairs come from PairCreated logs,
// IUniPoolFactory) and checks each one's pins at the block it reads: the address's runtime codehash is
// Config.ProxyCodehash, its ERC-1967 beacon slot names Config.Beacon, and the beacon's implementation is one of
// Config.Implementations with its codehash (PairInfo.Supported; a pair on another implementation is listed and
// never simulated). Its cursor (Next) is the first block not scanned yet, so new pairs are picked up block by
// block; an integrator stores it (Kyber: GetNewPools' metadataBytes).
type Lister struct {
	rpc  RPC
	cfg  *Config
	next uint64
}

// NewLister returns a lister scanning from block from (0: cfg.FactoryFromBlock).
func NewLister(rpc RPC, cfg *Config, from uint64) *Lister {
	if from == 0 {
		from = cfg.FactoryFromBlock
	}
	return &Lister{rpc: rpc, cfg: cfg, next: from}
}

// Next is the first block the next Pairs call scans.
func (l *Lister) Next() uint64 { return l.next }

// Pairs returns the pairs created in [Next(), to] (to resolved by one header read; a tag such as "safe" keeps a
// reorg from un-listing a pair), each with its pins checked at to, and moves Next past to. Not built yet.
func (l *Lister) Pairs(ctx context.Context, to BlockID) ([]PairInfo, error) {
	return nil, ErrNotBuilt
}
