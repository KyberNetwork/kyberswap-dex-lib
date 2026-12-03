// Package tracker reads the exact unipoolv3.State of a deployed UniPool v3 pair from a JSON-RPC node, lists the
// factory's pairs, and keeps a State current block by block.
//
// The simulator takes its state whole (unipoolv3.State: every slot a later swap can read). Read gives it: the pair's
// scalars, both tokens' scalars and balanceOf(pair), the exec and loan grids and the cells complete, every tick whose
// storage is not zero, all read at one block hash
// (EIP-1898, requireCanonical), after the pins: the address is a pair proxy of the configured beacon, and the beacon
// serves an implementation of Config.Implementations with its codehash. Anything else is refused (ErrProxy,
// ErrImplementation), never simulated.
//
// Refresh brings a snapshot to a later block by re-reading, at that block, the parts the logs in between can have
// changed (Filters lists the logs it needs: the pair's, its tokens' Transfer from or to it, the beacon's Upgraded); it
// never patches a field from a log. Tracker follows a chain for an integrator without a log stream; Lister lists the
// pairs from the factory's PairCreated logs.
//
// Storage is decoded at solc's layout of IUniPoolPairCore.Storage (layout_gen.go, generated from
// the storage layout and unipoolv3/state.go); the events at the deployed ABI's
// (events_gen.go). The package depends on the standard library and github.com/holiman/uint256 only; the node is
// reached through the RPC interface, so an integrator plugs in its own client (HTTPClient is the net/http one).
package tracker
