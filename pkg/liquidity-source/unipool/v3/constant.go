package unipoolv3

const (
	DexType = "unipool-v3"

	// refreshSeconds is the longest a tracked state goes without a re-read: the pair's state also moves without a log
	// of the pair (a token sent to it, a new implementation behind its beacon).
	refreshSeconds = 60

	factoryEventPairCreated = "PairCreated"
)
