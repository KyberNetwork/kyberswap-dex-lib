package dualyield

// Pool-hop gas: baseGas from a Tenderly swap each way with 1 bucket, bucketGas per extra bucket from a BSC fork.
// Almost all of it is the vault moving both currencies out of and into its yield vaults, whatever the swap size.
// A transaction also needs vault.yieldMoveGas() (3.5M) unused gas left at each of those moves.
const (
	baseGas   = 4_059_550
	bucketGas = 92_503
)
