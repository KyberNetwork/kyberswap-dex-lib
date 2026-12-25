package firstintentprop

import (
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/core/types"
	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/testutil"
)

func TestPoolsListUpdater(t *testing.T) {
	t.Parallel()
	c := deployed()
	stub := testutil.NewMulticallStub(t, c.respond(t)).At(c.block, c.timestamp)
	updater, err := NewPoolsListUpdater(testConfig(), stub.Client())
	require.NoError(t, err)

	pools, metadata, err := updater.GetNewPools(t.Context(), nil)
	require.NoError(t, err)
	require.Len(t, pools, 1)
	want := listedPool()
	require.Equal(t, want.Address, pools[0].Address)
	require.Equal(t, want.Reserves, pools[0].Reserves)
	require.JSONEq(t, want.StaticExtra, pools[0].StaticExtra)
	require.Equal(t, []string{testTSLA, testUSDG}, []string{pools[0].Tokens[0].Address, pools[0].Tokens[1].Address})

	pools, _, err = updater.GetNewPools(t.Context(), metadata)
	require.NoError(t, err)
	require.Empty(t, pools)
}

func TestEventParser(t *testing.T) {
	t.Parallel()
	parser, err := NewEventParser(testConfig())
	require.NoError(t, err)
	source, pair, other := common.HexToAddress(testPriceSource), common.HexToAddress(testPair), common.HexToAddress(testVault)
	topic := common.BytesToHash(pair[:])
	price := types.Log{Address: source, Topics: []common.Hash{priceSourceABI.Events["PriceWritten"].ID, topic}}
	swap := types.Log{Address: pair, Topics: []common.Hash{pairABI.Events["Swapped"].ID, topic}}
	logs, err := parser.Decode(t.Context(), []types.Log{
		price,
		{Address: other, Topics: price.Topics},
		{Address: source, Topics: price.Topics[:1]},
		{Address: pair, Topics: []common.Hash{topic, topic}},
		{Address: source},
		swap,
	})
	require.NoError(t, err)
	require.Equal(t, map[string][]types.Log{testPair: {price, swap}}, logs)
}
