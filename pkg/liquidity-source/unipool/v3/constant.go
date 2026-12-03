package unipoolv3

const (
	DexType = "unipool-v3"

	// refreshSeconds is the longest a tracked state goes without a re-read. The pair's state also moves without a
	// log of the pair: a token transfer to the pair (balanceOf feeds the wall budgets) and a beacon upgrade (a pair
	// running another implementation must stop being quoted).
	refreshSeconds = 60

	// maxBatchCalls is the most JSON-RPC calls the tracker sends in one batch.
	maxBatchCalls = 100

	factoryEventPairCreated = "PairCreated"
)
