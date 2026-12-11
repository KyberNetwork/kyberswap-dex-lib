package tidefiprop

// StaticExtra is stored in entity.Pool.StaticExtra, once per pool. Address
// is fixed at discovery time -- TideFi has a single swapper contract shared
// by every pool on a chain, and is where quote()/swap() are called. Vault
// is the TideFi interface contract behind Address; its getEngine() holds the
// funds and is resolved by the tracker (see Config.Vault).
type StaticExtra struct {
	Address string `json:"a"`
	Vault   string `json:"v"`
}
