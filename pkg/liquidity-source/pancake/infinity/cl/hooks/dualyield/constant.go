package dualyield

// Measured on a BSC fork around 1000 USDT/USDC-sized swaps with 1, 2 and 6 buckets, both directions. Almost all of it
// is the vault moving the two currencies out of and into its yield vaults after the swap; the swap size barely
// changes it. A transaction also needs about vault.yieldMoveGas() (3.5M) unused gas left at each move.
const (
	baseGas   = 4_127_196
	bucketGas = 92_503
)
