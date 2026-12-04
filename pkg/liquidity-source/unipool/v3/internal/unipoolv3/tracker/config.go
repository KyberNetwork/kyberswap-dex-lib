package tracker

import (
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/unipool/v3/internal/unipoolv3"
)

// Implementation is a pair implementation the tracker accepts: the beacon's implementation() address and that
// address's code hash (read through eth_getProof's codeHash, no code download).
type Implementation struct {
	Address  unipoolv3.Address
	Codehash Hash
}

// ReadMethod is how the reader fetches storage words.
type ReadMethod uint8

const (
	// ReadStorageAt reads each slot with eth_getStorageAt, batched (one JSON-RPC call per slot; every node serves it).
	ReadStorageAt ReadMethod = iota
	// ReadProof reads each round's slots with one eth_getProof (one call per round; the answer carries a Merkle
	// proof per slot, about 1.6 kB each on Ethereum: 1 024 keys answered 1 651 189 bytes).
	ReadProof
)

// Config is everything chain-specific the tracker needs. It holds no default: an integrator builds it from its own
// configuration.
type Config struct {
	ChainID uint64
	// Factory emits PairCreated; FactoryFromBlock is the first block the lister scans.
	Factory          unipoolv3.Address
	FactoryFromBlock uint64
	// Beacon is the pairs' UpgradeableBeacon; it emits Upgraded(address) when its implementation changes.
	Beacon unipoolv3.Address
	// ProxyCodehash is the runtime codehash every pair proxy of Beacon has (OpenZeppelin 5.4's BeaconProxy holds the
	// beacon as an immutable, so the code names it).
	ProxyCodehash Hash
	// Implementations are the implementations whose state this SDK version simulates; any other is ErrImplementation.
	Implementations []Implementation
	// Method is how storage is read (ReadStorageAt by default).
	Method ReadMethod
	// MaxLogRange is the widest block span of one eth_getLogs (0: the whole span, split in halves on a node's
	// range or result-size refusal).
	MaxLogRange uint64
	// LogOverlap is how many blocks up to the end of the log scan a ReadSince queries again: the blocks whose logs
	// a node had not indexed yet, or served from another fork, when the scan was read.
	LogOverlap uint64
}

func (c *Config) supported(impl unipoolv3.Address) (Implementation, bool) {
	for _, i := range c.Implementations {
		if i.Address == impl {
			return i, true
		}
	}
	return Implementation{}, false
}
