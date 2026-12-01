package baibaiv2

import "github.com/goccy/go-json"

type Config struct {
	DexID   string `json:"dexID"`
	Factory string `json:"factory"`
	// Router curates vaults per base. Leave it empty only with an approval-enabled factory.
	Router string   `json:"router"`
	Bases  []string `json:"bases"`
	// Executor is the msg.sender of the direct PropVault.swap call.
	Executor string `json:"executor"`
	// PriorityTipWei is a fixed effective tip guaranteed by the execution path, or zero if unknown.
	PriorityTipWei uint64 `json:"priorityTipWei"`
	// ExecutionLagBlocks is the quote age projection. Config files default to two blocks.
	ExecutionLagBlocks uint64 `json:"executionLagBlocks"`
}

func (c *Config) UnmarshalJSON(data []byte) error {
	type config Config
	*c = Config{ExecutionLagBlocks: defaultExecutionLagBlocks}
	return json.Unmarshal(data, (*config)(c))
}
