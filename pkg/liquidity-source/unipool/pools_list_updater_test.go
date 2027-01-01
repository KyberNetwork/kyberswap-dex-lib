package unipool

import (
	"context"
	"math/big"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/goccy/go-json"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/testutil"
)

// pairAtIndexCall is the recorded-call key of factory.getPairAtIndex(index).
func pairAtIndexCall(t *testing.T, factory string, index int64) string {
	t.Helper()
	data, err := uniPoolFactoryABI.Pack(factoryMethodGetPairAtIndex, big.NewInt(index))
	require.NoError(t, err)
	return strings.ToLower(factory) + " " + hexutil.Encode(data)
}

// arbFactoryAt528996196 is what the arbitrum factory and its pairs answered at block 528996196: two pairs.
func arbFactoryAt528996196(t *testing.T) map[string]string {
	t.Helper()
	word := func(hex string) string { return "0x" + strings.Repeat("0", 64-len(hex)) + hex }
	return map[string]string{
		strings.ToLower(uniPoolArbFactoryAddr) + " 0x9b92f923": word("2"),
		pairAtIndexCall(t, uniPoolArbFactoryAddr, 0):           word("fa896ef9659ea0dcf42c751e2b1f78f626fe8f56"),
		pairAtIndexCall(t, uniPoolArbFactoryAddr, 1):           word("6ce2b09bb578137130e17a0476a6adcf0ac7b0da"),
		uniPoolArbEVUSDTPair + " 0xaa6ca808": word("e7e7e741c23a4767831a56a8c99f522c5ac1e7e7") +
			word("fd086bc7cd5c481dcc9c85ebe478a1c0b69fcbb9")[2:],
		strings.ToLower(uniPoolArbWETHUSDTPair) + " 0xaa6ca808": word("82af49447d8a07e3bd95bd0d56f35241523fbab1") +
			word("fd086bc7cd5c481dcc9c85ebe478a1c0b69fcbb9")[2:],
	}
}

// listPage runs the lister once from offset and returns the pools listed and the offset it stored.
func listPage(t *testing.T, lister *PoolsListUpdater, offset int) ([]string, int, error) {
	t.Helper()
	meta, err := json.Marshal(PoolsListUpdaterMetadata{Offset: offset})
	require.NoError(t, err)
	pools, newMeta, err := lister.GetNewPools(context.Background(), meta)
	var m PoolsListUpdaterMetadata
	require.NoError(t, json.Unmarshal(newMeta, &m))
	var listed []string
	for _, p := range pools {
		listed = append(listed, p.Address+":"+p.Tokens[0].Address+"/"+p.Tokens[1].Address)
	}
	return listed, m.Offset, err
}

// The lister pages through the factory's pairs. A page whose getPairAtIndex fails (a node behind the one that
// answered getAllPairsLength, where the index is past the last pair) fails as a whole: the offset stays, and the
// next run lists the pair instead of skipping it forever.
func TestPoolsListUpdater_FailedIndexKeepsTheOffset(t *testing.T) {
	t.Parallel()
	recorded := testutil.RecordedCalls(t, arbFactoryAt528996196(t))
	pairAt1 := pairAtIndexCall(t, uniPoolArbFactoryAddr, 1)
	var behind atomic.Bool
	stub := testutil.NewMulticallStub(t, func(to common.Address, data []byte) (bool, []byte) {
		if behind.Load() && strings.ToLower(to.Hex())+" "+hexutil.Encode(data) == pairAt1 {
			// what the node answers for an index past the last pair: Panic(0x32)
			return false, common.FromHex("0x4e487b71" + strings.Repeat("0", 62) + "32")
		}
		return recorded(to, data)
	}).At(528996196, 1796080000)
	lister, err := NewPoolsListUpdater(&Config{DexID: DexType, FactoryAddress: uniPoolArbFactoryAddr,
		NewPoolLimit: 1}, stub.Client())
	require.NoError(t, err)

	const (
		evUsdt0   = uniPoolArbEVUSDTPair + ":" + arbEVAddr + "/" + arbUSDTAddr
		wethUsdt0 = "0x6ce2b09bb578137130e17a0476a6adcf0ac7b0da:" + arbWETHAddr + "/" + arbUSDTAddr
	)
	listed, offset, err := listPage(t, lister, 0)
	require.NoError(t, err)
	assert.Equal(t, []string{evUsdt0}, listed)
	assert.Equal(t, 1, offset)

	behind.Store(true)
	listed, offset, err = listPage(t, lister, 1)
	require.Error(t, err)
	assert.Empty(t, listed)
	assert.Equal(t, 1, offset, "the failed page is listed again")

	behind.Store(false)
	listed, offset, err = listPage(t, lister, 1)
	require.NoError(t, err)
	assert.Equal(t, []string{wethUsdt0}, listed)
	assert.Equal(t, 2, offset)

	listed, offset, err = listPage(t, lister, 2)
	require.NoError(t, err)
	assert.Empty(t, listed)
	assert.Equal(t, 2, offset)
}

// A config without a positive newPoolLimit lists the factory's pairs by pages of defaultNewPoolLimit, instead of
// listing nothing.
func TestPoolsListUpdater_DefaultPage(t *testing.T) {
	t.Parallel()
	stub := testutil.NewMulticallStub(t, testutil.RecordedCalls(t, arbFactoryAt528996196(t))).At(528996196, 1796080000)
	for _, limit := range []int{0, -1} {
		lister, err := NewPoolsListUpdater(&Config{DexID: DexType, FactoryAddress: uniPoolArbFactoryAddr,
			NewPoolLimit: limit}, stub.Client())
		require.NoError(t, err)
		listed, offset, err := listPage(t, lister, 0)
		require.NoError(t, err)
		assert.Len(t, listed, 2, "newPoolLimit %d", limit)
		assert.Equal(t, 2, offset, "newPoolLimit %d", limit)
	}
}
