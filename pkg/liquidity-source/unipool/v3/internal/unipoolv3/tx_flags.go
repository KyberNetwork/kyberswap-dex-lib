//nolint:unused // reached through SwapExactIn once the swap commit is ported
package unipoolv3

// The transaction flags of UniPoolPairUtils that the swap's
// preamble writes: the parked verdict. Its readers are the sweep's (parked, claim.go;
// debtBookedOn, sweep.go); _markDebtBooked and _debtBooked serve the borrow and loan-move doors, reached by no swap,
// and are not ported.

// setParked records the preamble's parked verdict for the rest of the transaction: PARKED_TSLOT holds bit 0 for
// token0 and bit 1 for token1, which s.Tx.Parked keeps as two flags.
//
// port of UniPoolPairUtils._setParked.
func (x *call) setParked(parked0, parked1 bool) {
	// uint256 verdict = (parked0 ? 1 : 0) | (parked1 ? 2 : 0); tstore(PARKED_TSLOT, verdict): both bits written
	x.s.Tx.Parked[0] = parked0
	x.s.Tx.Parked[1] = parked1
}
