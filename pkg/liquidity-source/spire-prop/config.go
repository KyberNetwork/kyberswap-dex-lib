package spireprop

import "github.com/goccy/go-json"

type Config struct {
	DexID string `json:"dexID"`
	// Entrypoint is the router proxy the executor calls (swapExactAmountIn). It also
	// registers which vault serves each base.
	Entrypoint string `json:"entrypoint"`
	// Factory enumerates vaults (vaults(), isApprovedVault) and their listed bases.
	Factory string `json:"factory"`
	// Executor is the msg.sender the router sees; caller surcharges depend on it.
	Executor string `json:"executor"`
	// ExecutionLagBlocks projects the quote age to the block the swap lands in: the vault
	// charges an age fee past the quote's cliff and rejects an expired quote.
	ExecutionLagBlocks uint64 `json:"executionLagBlocks"`
}

func (c *Config) UnmarshalJSON(data []byte) error {
	type config Config
	*c = Config{ExecutionLagBlocks: defaultExecutionLagBlocks}
	return json.Unmarshal(data, (*config)(c))
}

func (c *Config) validate() error {
	for _, a := range []string{c.Entrypoint, c.Factory, c.Executor} {
		if !validAddress(a) {
			return ErrInvalidState
		}
	}
	return nil
}
