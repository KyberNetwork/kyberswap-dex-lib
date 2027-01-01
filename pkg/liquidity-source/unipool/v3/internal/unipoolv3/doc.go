// Package unipoolv3 simulates a UniPool V3 pair's swap exactly: on a pair state read at a block, SwapExactIn returns the
// output the deployed pair delivers, refuses the swaps it reverts with the same error, and leaves the state it leaves,
// transient storage included. It ports one implementation (ImplementationCodehash); a pair running another one must not
// be simulated with it.
//
// Each file ports the part of one Solidity library a swap runs (fees.go UniPoolPairFees, sweep.go UniPoolPairSweep, …),
// and each function names its counterpart and keeps its order, rounding and reverts. What no swap of a route reads or
// reaches is left out: the events, the exact-out walk, the pair's own flash loans. The pure libraries are packages of
// their own: curve (CryptoSwapMath and UniPoolPairEffectiveState), tickmath, execmath, supplyindex and fixedpoint (solady
// and checked arithmetic). tracker reads the state from a node.
package unipoolv3
