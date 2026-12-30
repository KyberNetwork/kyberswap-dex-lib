package upshiftvaultv2

// Config lists the Tokenized Vault V2 addresses; one pool is made per vault, for its reference asset.
type Config struct {
	DexID  string   `json:"dexID"`
	Vaults []string `json:"vaults"`
	// InstantRedeem also quotes instantRedeem (LP token -> asset) on every vault.
	InstantRedeem bool `json:"instantRedeem"`
	// Executor is our caller. When set, a sender whitelist gates quotes only while it is not listed.
	Executor string `json:"executor"`
}
