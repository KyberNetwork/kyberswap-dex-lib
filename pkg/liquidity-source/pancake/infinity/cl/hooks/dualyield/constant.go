package dualyield

// Pool-hop gas: baseGas from a Tenderly swap each way with 1 bucket, bucketGas per extra bucket from a BSC fork.
// Almost all of it is the vault moving both currencies out of and into its yield vaults, whatever the swap size.
const (
	baseGas   = 4_059_550
	bucketGas = 92_503
)

// The vault reverts before each yield move unless budget*64/63+5000 gas is unused (3.56M at maxYieldMoveGas), so a
// tx through this hook needs a gas limit well above the gas it burns. See GasLimit.
const (
	moveHeadroom    = 3_800_000 // the check, plus room for the first move costing more than it did when simulated
	depthPct        = 116       // (64/63)^9: each of the 9 calls from the tx down to the vault holds back 1/64
	defaultMoveGas  = 3_000_000 // the vault's budget while yieldMoveGas is 0
	maxYieldMoveGas = 3_500_000 // moveHeadroom covers no more: Track rejects a pool above it
)

// GasLimit is the tx gas limit for a route through this hook that burns gasUsed. It applies once per tx, however
// many swaps use the hook. On a BSC fork the lowest limit that passed a swap burning 4.47M was 9.23M.
func GasLimit(gasUsed uint64) uint64 {
	return (gasUsed + moveHeadroom) * depthPct / 100
}
