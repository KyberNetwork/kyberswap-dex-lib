package unipoolv3

import "github.com/holiman/uint256"

// call is one entry point's execution on a private copy of the state: the receiver of every
// storage-bound function. A Solidity `IUniPoolPairCore.Storage storage s` parameter is x.s, a `TokenStorage storage`
// parameter is a side index (0 token0, 1 token1), block.timestamp is x.now. A revert is a
// revert.Throw that unwinds the whole call; only an exported entry point recovers it, on a state the call owns
// alone, so a refused call leaves the caller's state as the EVM does.
type call struct {
	s   *State // IUniPoolPairCore.Storage storage s, plus the transaction's transient storage (s.Tx)
	now uint64 // block.timestamp

	work *Work

	planHint uint64 // swapWithHint's kStar + 1: where the split plan's boundary search starts (1 or less: unhinted)

	// countHint, when not zero, is the fewest walls filled for which the swap also counts the plan it runs when sent with
	// the hint of the walls it fills (hint.go); hinted is what that count found.
	countHint uint64
	hinted    hintCount

	ownsCells bool // s.Cells is the call's own copy (cellAt)
}

// zero is read only.
var zero uint256.Int

// word widens a storage integer narrower than 64 bits to the uint256 Solidity computes it in.
func word(v uint64) uint256.Int {
	var z uint256.Int
	z.SetUint64(v)
	return z
}
