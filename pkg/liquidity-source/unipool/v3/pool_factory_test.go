package unipoolv3

import (
	"encoding/json"
	"os"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/core/types"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool/poolfactory"
)

// The deployment the tests read: the factory and beacon have the same addresses on Ethereum and Arbitrum, and the gas
// skews measured on the deployed pairs' tokens.
func testConfig() *Config {
	return &Config{DexID: DexType, FactoryAddress: "0x4bD8A625EcF080Ba815bAeC7107CCc0021A25b85",
		BeaconAddress: "0xFB483815CE5c3eE47D5c0159c4949cB730db8560", TokenGasSkew: map[string][2]int64{
			"0xa0b86991c6218b36c1d19d4a2e9eb0ce3606eb48": {4_725, -3_775}, // USDC, Ethereum
			"0xdac17f958d2ee523a2206206994597c13d831ec7": {8_709, -2_091}, // USDT, Ethereum
			"0xfd086bc7cd5c481dcc9c85ebe478a1c0b69fcbb9": {894, -5_606},   // USD₮0, Arbitrum
			"0x82af49447d8a07e3bd95bd0d56f35241523fbab1": {1_228, -5_272}, // WETH, Arbitrum
			"0xe7e7e741c23a4767831a56a8c99f522c5ac1e7e7": {4_649, -2_651}, // EV, Arbitrum
		}}
}

// pairCreatedLogs are the factory's PairCreated logs on Ethereum and Arbitrum.
func pairCreatedLogs(t *testing.T) (logs []types.Log) {
	raw, err := os.ReadFile("testdata/pair_created_logs.json")
	require.NoError(t, err)
	require.NoError(t, json.Unmarshal(raw, &logs))
	require.Len(t, logs, 3)
	return logs
}

func createdPools(t *testing.T) (pools []entity.Pool) {
	f, err := NewPoolFactory(poolfactory.PoolsDecoderParams[Config]{Cfg: testConfig()})
	require.NoError(t, err)
	for _, log := range pairCreatedLogs(t) {
		p, err := f.DecodePoolCreated(log)
		require.NoError(t, err)
		pools = append(pools, *p)
	}
	return pools
}

func TestPoolFactory_DecodePoolCreated(t *testing.T) {
	t.Parallel()
	logs := pairCreatedLogs(t)
	f, err := NewPoolFactory(poolfactory.PoolsDecoderParams[Config]{Cfg: testConfig()})
	require.NoError(t, err)
	want := []struct {
		pair, token0, token1 string
		block                uint64
	}{
		{"0x61e35fabdd47d136d8684aa7886c435979c5a5f9", "0xa0b86991c6218b36c1d19d4a2e9eb0ce3606eb48",
			"0xdac17f958d2ee523a2206206994597c13d831ec7", 26527061},
		{"0xd3c4fb4c2e5d7b833d1cdd13414bc9ee8b0e2341", "0xfd086bc7cd5c481dcc9c85ebe478a1c0b69fcbb9",
			"0x82af49447d8a07e3bd95bd0d56f35241523fbab1", 529160823},
		{"0x701733b745c5313512331cb5dc42da3db657e625", "0xe7e7e741c23a4767831a56a8c99f522c5ac1e7e7",
			"0x82af49447d8a07e3bd95bd0d56f35241523fbab1", 529163638},
	}
	for i, log := range logs {
		require.True(t, f.IsEventSupported(log.Topics[0]))
		p, err := f.DecodePoolCreated(log)
		require.NoError(t, err)
		assert.Equal(t, want[i].pair, p.Address)
		assert.Equal(t, want[i].token0, p.Tokens[0].Address)
		assert.Equal(t, want[i].token1, p.Tokens[1].Address)
		assert.Equal(t, DexType, p.Type)
		assert.Equal(t, want[i].block, p.BlockNumber)
		var static StaticExtra
		require.NoError(t, json.Unmarshal([]byte(p.StaticExtra), &static))
		assert.Equal(t, want[i].block, static.CreationBlock)
	}
	assert.Equal(t, []common.Hash{logs[0].Topics[0]}, f.SupportedEventTopics())

	// another emitter, another event, a truncated log
	other := logs[0]
	other.Address = common.HexToAddress("0x0000000000000000000000000000000000000001")
	_, err = f.DecodePoolCreated(other)
	assert.Error(t, err)
	other = logs[0]
	other.Topics = []common.Hash{common.HexToHash("0x01"), logs[0].Topics[1], logs[0].Topics[2]}
	_, err = f.DecodePoolCreated(other)
	assert.Error(t, err)
	other = logs[0]
	other.Data = other.Data[:64]
	_, err = f.DecodePoolCreated(other)
	assert.Error(t, err)
}

func TestConfigValidate(t *testing.T) {
	t.Parallel()
	require.NoError(t, testConfig().validate())
	for _, edit := range []func(*Config){
		func(c *Config) { c.FactoryAddress = "" },
		func(c *Config) { c.BeaconAddress = "0x0000000000000000000000000000000000000000" },
		func(c *Config) { c.BeaconAddress = "0x1234" },
		func(c *Config) { c.TokenGasSkew["0x1234"] = [2]int64{} },
		func(c *Config) { c.TokenGasSkew["0xA0B86991C6218B36C1D19D4A2E9EB0CE3606EB48"] = [2]int64{} }, // USDC twice
	} {
		c := testConfig()
		edit(c)
		assert.ErrorIs(t, c.validate(), ErrInvalidConfig)
	}
	_, err := NewPoolFactory(poolfactory.PoolsDecoderParams[Config]{Cfg: &Config{}})
	assert.ErrorIs(t, err, ErrInvalidConfig)
	_, err = NewPoolTracker(&Config{}, nil)
	assert.ErrorIs(t, err, ErrInvalidConfig)
}
