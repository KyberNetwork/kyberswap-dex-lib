package uniswapv4

import (
	"time"

	"github.com/ethereum/go-ethereum/common"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/ephemeral"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/tokentax"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/valueobject"
)

type Config struct {
	ChainID                valueobject.ChainID `json:"chainID"`
	DexID                  string              `json:"dexID"`
	SubgraphAPI            string              `json:"subgraphAPI"`
	UniversalRouterAddress string              `json:"universalRouterAddress"`
	Permit2Address         string              `json:"permit2Address"`
	Multicall3Address      string              `json:"multicall3Address"`
	StateViewAddress       string              `json:"stateViewAddress"`
	// PoolManagerAddress is the dex's own PoolManager; empty means the official PoolManager[chainID].
	PoolManagerAddress string `json:"poolManagerAddress"`
	// QuoterAddress is the fork's own V4 Quoter, bound to its PoolManager; empty means Quoter[chainID].
	QuoterAddress      string `json:"quoterAddress"`
	NewPoolLimit       int    `json:"newPoolLimit"`
	AllowSubgraphError bool   `json:"allowSubgraphError"`

	TimeThresholdByPool map[string]time.Duration `json:"timeThreshold"` // blocks swap after any event

	FetchTickFromStateView bool // instead of fetching from subgraph

	// UseLens reads pools through V4Lens: their price, liquidity and every
	// tick from one block in one eth_call, or a few when the ticks do not fit. A bootstrap then asks
	// no subgraph, and ticks accumulated from logs that turn out invalid are replaced by the lens'
	// set, which finds a tick the stored set lacked, rather than refetched index by index.
	ephemeral.LensConfig

	HookConfigs map[common.Address]any `json:"hookConfigs" mapstructure:"hookConfigs"`

	// TokenTax tracks each pool's token transfer tax (tokentax.Track) against its PoolManager and
	// has the simulator price it: the sell tax off the input before the swap, the buy tax off the
	// output after it. That is how a swap runs through the executor's V4 batch, which settles a
	// taxed input before swapping (PoolMetaInfo.InputTaxed). Pools of hooks the executor runs another way (hyfiprop, angstrom) are
	// never taxed; a dex with an executor function of its own (euler) should not enable it. Off by
	// default: no probe; a refresh drops the stored tax, and the simulator applies none.
	TokenTax tokentax.Config `json:"tokenTax" mapstructure:"tokenTax"`

	// Executor is the contract that swaps, for hooks whose tokens only move through listed contracts
	// (nftstrat). Empty means it is listed nowhere.
	Executor string `json:"executor"`
}

func (c *Config) poolManager() *common.Address {
	if !common.IsHexAddress(c.PoolManagerAddress) {
		return nil
	}
	a := common.HexToAddress(c.PoolManagerAddress)
	return &a
}

func (c *Config) IsAllowSubgraphError() bool {
	return c.AllowSubgraphError
}
