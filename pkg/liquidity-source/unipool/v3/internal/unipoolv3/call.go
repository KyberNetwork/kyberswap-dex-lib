//nolint:unused // reached through SwapExactIn once the swap commit is ported
package unipoolv3

import "github.com/holiman/uint256"

// call is one entry point's execution on a private copy of the state: the receiver of every
// storage-bound function. A Solidity `IUniPoolPairCore.Storage storage s` parameter is x.s, a `TokenStorage storage`
// parameter is a side index (0 token0, 1 token1), block.timestamp is x.now and block.number x.num. A revert is a
// revert.Throw that unwinds the whole call; only an exported entry point recovers it, on a state the call owns
// alone, so a refused call leaves the caller's state as the EVM does.
type call struct {
	s   *State // IUniPoolPairCore.Storage storage s, plus the transaction's transient storage (s.Tx)
	now uint64 // block.timestamp
	num uint64 // block.number
}

// Read-only words of the storage-bound ports. Never the receiver of a uint256 operation.
var (
	zero       uint256.Int
	maxUint256 = func() uint256.Int { var z uint256.Int; z.SetAllOne(); return z }()
)

// word widens a storage integer narrower than 64 bits to the uint256 Solidity computes it in.
func word(v uint64) uint256.Int {
	var z uint256.Int
	z.SetUint64(v)
	return z
}
