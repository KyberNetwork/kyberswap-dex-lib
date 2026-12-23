package nativeob

import (
	"encoding/binary"
	"os"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/core/types"
	"github.com/goccy/go-json"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const testCore = "0xbf6ff6396d192a8e34f986203e745a95cf34b780"

// testdata/logs.json holds mainnet logs of the core; the keys expected of them were checked against orderOf and batchOf.
func testLogs(t *testing.T) map[string]types.Log {
	data, err := os.ReadFile("testdata/logs.json")
	require.NoError(t, err)
	var logs map[string]types.Log
	require.NoError(t, json.Unmarshal(data, &logs))
	return logs
}

// An event the tracker stops decoding, or stops asking getLogs for, leaves its orders off the book for good.
func TestAddKeys(t *testing.T) {
	t.Parallel()
	batchMaker := common.HexToAddress("0x28510f11471258c225f9c80148c8287658cbf690")
	for name, tc := range map[string]struct {
		market uint32
		want   []orderKey
	}{
		"Placed":        {9, []orderKey{{pos: 42}}},
		"Modified":      {4, []orderKey{{pos: 1744}}},
		"BatchUpdated":  {1, []orderKey{{maker: batchMaker}}},
		"OpsPlace":      {1, []orderKey{{pos: 6}}},
		"OpsCancelOnly": {9, nil},
		"Cancelled":     {0, nil},
		"Take":          {0, nil},
	} {
		log, ok := testLogs(t)[name]
		require.True(t, ok, name)
		events, err := decodeLog(log)
		require.NoError(t, err, name)
		require.NotEmpty(t, events, name)
		market := tc.market
		if market == 0 {
			market = events[0].marketID
		}
		keys := map[orderKey]uint64{}
		require.NoError(t, addKeys(keys, StaticExtra{Core: testCore, MarketID: market}, []types.Log{log}), name)
		assert.ElementsMatch(t, tc.want, sortedKeys(keys), name)
		if len(tc.want) > 0 {
			assert.Contains(t, keyTopics, log.Topics[0], "%s is not asked of getLogs", name)
		}
	}
}

// A multicall's MODIFY logs no event of its own, and may rest again an order that was filled.
func TestDecodeOps_Modify(t *testing.T) {
	t.Parallel()
	data := append([]byte{1}, make([]byte, 32)...)
	binary.BigEndian.PutUint32(data[1:], 7)
	take := make([]byte, takeHeadLen+3)
	take[0], take[takeListLenAt+1] = opTake, 3
	modify := make([]byte, opLengths[opModify])
	modify[0] = opModify
	binary.BigEndian.PutUint32(modify[modifyPosAt:], 99)
	deposit := make([]byte, opLengths[5])
	deposit[0] = 5

	events, err := decodeOps(append(append(append(data, take...), modify...), deposit...))
	require.NoError(t, err)
	assert.Equal(t, []marketEvent{{marketID: 7}, {marketID: 7, hasKey: true, key: orderKey{pos: 99}}}, events)

	_, err = decodeOps(append(data, opModify))
	assert.Error(t, err, "truncated op")
}

func TestPoolFactory_DecodePoolAddresses(t *testing.T) {
	t.Parallel()
	factory := NewPoolFactory(&Config{Core: testCore})
	for name, want := range map[string]string{
		"Placed": testCore + "-9", "Modified": testCore + "-4", "BatchUpdated": testCore + "-1",
		"OpsPlace": testCore + "-1", "OpsCancelOnly": testCore + "-9", "Cancelled": "", "Take": "",
	} {
		log := testLogs(t)[name]
		addresses, err := factory.DecodePoolAddressesFromFactoryLog(t.Context(), log)
		require.NoError(t, err, name)
		require.Len(t, addresses, 1, name)
		if want != "" {
			assert.Equal(t, want, addresses[0], name)
		}
		log.Address = common.Address{1}
		addresses, err = factory.DecodePoolAddressesFromFactoryLog(t.Context(), log)
		require.NoError(t, err)
		assert.Empty(t, addresses, "another contract's log")
	}
}

func TestNextExtra(t *testing.T) {
	t.Parallel()
	live, gone := orderKey{pos: 1}, orderKey{pos: 2}
	orders := [2][]Order{{{Pos: 1, Units: 1}}}

	// behind the head: nothing is quoted, and every key is kept
	e := nextExtra(0, 10_000, 5_000, map[orderKey]uint64{live: 0, gone: 0}, orders, nil)
	assert.Empty(t, e.Orders[0])
	assert.EqualValues(t, 5_000, e.Synced)
	assert.Equal(t, []IdleOrder{{Pos: 1}, {Pos: 2, Gone: 10_000}}, e.Idle)
	assert.Len(t, knownKeys(e), 2)

	// caught up: the book is quoted, and the order found empty stays known while its death can be reorged out
	e = nextExtra(e.Synced, 10_100, 10_100, knownKeys(e), orders, nil)
	assert.Equal(t, orders, e.Orders)
	assert.EqualValues(t, 10_100-reorgDepth, e.Synced)
	assert.Equal(t, []IdleOrder{{Pos: 2, Gone: 10_000}}, e.Idle)

	// the cursor stays put within reorgDepth blocks, so an unchanged market keeps an unchanged Extra
	next := nextExtra(e.Synced, 10_101, 10_101, knownKeys(e), orders, nil)
	assert.Equal(t, e, next)

	// past it the empty order is forgotten
	e = nextExtra(e.Synced, 10_500, 10_500, knownKeys(e), orders, nil)
	assert.Empty(t, e.Idle)
	assert.Len(t, knownKeys(e), 1)
}
