package unipoolv3

const (
	DexType = "unipoolv3"

	// refreshSeconds is the longest a tracked state goes without a re-read. The pair's state also moves without a
	// log of the pair: a token transfer to the pair (balanceOf feeds the wall budgets) and a beacon upgrade (a pair
	// running another implementation must stop being quoted).
	refreshSeconds = 60

	// logOverlapBlocks is how many blocks up to the end of its last log scan the tracker queries again: the blocks
	// whose logs the node had not indexed yet, or served from another fork, at the last read. A reorg that takes the
	// scan's block back changes the hash at its height, and the tracker then reads the pair's logs since its creation.
	logOverlapBlocks = 64

	// maxBatchCalls is the most JSON-RPC calls the tracker sends in one batch.
	maxBatchCalls = 100

	factoryEventPairCreated = "PairCreated"
)
