package tidefiprop

// StaticExtra stores the configured swapper and vault addresses.
// The tracker calls getEngine() on Vault to resolve the current reserve holder.
type StaticExtra struct {
	Address string `json:"a"`
	Vault   string `json:"v"`
}
