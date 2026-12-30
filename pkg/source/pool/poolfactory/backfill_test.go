package poolfactory

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/KyberNetwork/ethrpc"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/ethereum/go-ethereum/core/types"
	"github.com/goccy/go-json"
	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
)

// fakeDecoder implements only the base IPoolFactoryDecoder.
type fakeDecoder struct{}

func (fakeDecoder) IsEventSupported(common.Hash) bool                 { return false }
func (fakeDecoder) DecodePoolCreated(types.Log) (*entity.Pool, error) { return nil, nil }

// fakeDecoderWithTopics additionally implements IPoolFactoryDecoderWithTopics.
type fakeDecoderWithTopics struct {
	fakeDecoder
	topics []common.Hash
}

func (f fakeDecoderWithTopics) SupportedEventTopics() []common.Hash { return f.topics }

func TestNewFilterLogsBackfiller_RequiresMaxBlockRangePerScan(t *testing.T) {
	_, err := NewFilterLogsBackfiller(nil, nil, BackfillConfig{MaxBlockRangePerScan: 0})
	require.Error(t, err)

	b, err := NewFilterLogsBackfiller(nil, nil, BackfillConfig{MaxBlockRangePerScan: 1})
	require.NoError(t, err)
	require.NotNil(t, b)
}

// TestNewFilterLogsBackfiller_TopicsDerivedFromDecoder verifies the FilterLogs
// Topics filter is populated from a decoder implementing
// IPoolFactoryDecoderWithTopics, and left nil (fetch-everything, filter
// client-side) for a decoder that doesn't.
func TestNewFilterLogsBackfiller_TopicsDerivedFromDecoder(t *testing.T) {
	hash := common.HexToHash("0x1234")

	withTopics, err := NewFilterLogsBackfiller(
		fakeDecoderWithTopics{topics: []common.Hash{hash}}, nil, BackfillConfig{MaxBlockRangePerScan: 1})
	require.NoError(t, err)
	require.Equal(t, [][]common.Hash{{hash}}, withTopics.topics)

	without, err := NewFilterLogsBackfiller(fakeDecoder{}, nil, BackfillConfig{MaxBlockRangePerScan: 1})
	require.NoError(t, err)
	require.Nil(t, without.topics)
}

func TestFilterLogsBackfiller_ParseMetadata(t *testing.T) {
	b, err := NewFilterLogsBackfiller(nil, nil, BackfillConfig{StartBlock: 100, MaxBlockRangePerScan: 5000})
	require.NoError(t, err)

	// Cold start: empty metadata resumes from cfg.StartBlock.
	meta, err := b.parseMetadata(nil)
	require.NoError(t, err)
	require.EqualValues(t, 100, meta.LastScannedBlock)
	require.False(t, meta.Done)

	// Warm start: persisted cursor is used regardless of StartBlock.
	persisted, err := json.Marshal(backfillMetadata{LastScannedBlock: 999})
	require.NoError(t, err)
	meta, err = b.parseMetadata(persisted)
	require.NoError(t, err)
	require.EqualValues(t, 999, meta.LastScannedBlock)
	require.False(t, meta.Done)
}

// TestFilterLogsBackfiller_Backfill_DoneShortCircuitsWithoutRPC verifies that
// once a prior run's metadata records Done: true, Backfill returns
// immediately without touching ethrpcClient at all -- proven here by giving
// it a nil client: if Backfill tried to call GetBlockNumber/FilterLogs on it,
// this would panic instead of returning cleanly.
func TestFilterLogsBackfiller_Backfill_DoneShortCircuitsWithoutRPC(t *testing.T) {
	b, err := NewFilterLogsBackfiller(nil, nil, BackfillConfig{MaxBlockRangePerScan: 5000})
	require.NoError(t, err)

	doneMetadata, err := json.Marshal(backfillMetadata{LastScannedBlock: 12345, Done: true})
	require.NoError(t, err)

	pools, newMetadata, done, err := b.Backfill(t.Context(), doneMetadata)
	require.NoError(t, err)
	require.True(t, done)
	require.Empty(t, pools)
	require.Equal(t, doneMetadata, newMetadata)
}

type topiclessDecoder struct{}

func (topiclessDecoder) IsEventSupported(topic common.Hash) bool {
	return topic == (common.Hash{})
}

func (topiclessDecoder) DecodePoolCreated(l types.Log) (*entity.Pool, error) {
	if len(l.Topics) != 0 || len(l.Data) == 0 {
		return nil, nil
	}
	return &entity.Pool{Address: hexutil.Encode(l.Data)}, nil
}

// TestFilterLogsBackfiller_TopiclessLogsOptIn verifies that standard decoders continue to skip
// topicless (LOG0) logs while decoders that explicitly opt into topic0 == common.Hash{} receive them.
func TestFilterLogsBackfiller_TopiclessLogsOptIn(t *testing.T) {
	factoryAddr := common.HexToAddress("0x4595274bb18aaa81fefcf9e4dbcb018dd0d4b05a")
	logs := []types.Log{
		{Address: factoryAddr, Topics: []common.Hash{}, Data: []byte{0xaa, 0xbb}, BlockNumber: 105},
		{Address: factoryAddr, Topics: []common.Hash{common.HexToHash("0x9999")}, Data: []byte{0xcc}, BlockNumber: 106},
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
		}
		require.NoError(t, json.NewDecoder(r.Body).Decode(&req))
		reply := map[string]any{"jsonrpc": "2.0", "id": req.ID}
		switch req.Method {
		case "eth_blockNumber":
			reply["result"] = hexutil.EncodeUint64(110)
		case "eth_getLogs":
			reply["result"] = logs
		}
		require.NoError(t, json.NewEncoder(w).Encode(reply))
	}))
	t.Cleanup(srv.Close)

	cfg := BackfillConfig{
		FactoryAddresses:     []common.Address{factoryAddr},
		StartBlock:           100,
		MaxBlockRangePerScan: 100,
	}

	// Standard decoder (IsEventSupported(common.Hash{}) == false) ignores LOG0 logs.
	stdBackfiller, err := NewFilterLogsBackfiller(fakeDecoder{}, ethrpc.New(srv.URL), cfg)
	require.NoError(t, err)
	pools, _, done, err := stdBackfiller.Backfill(t.Context(), nil)
	require.NoError(t, err)
	require.True(t, done)
	require.Empty(t, pools)

	// Opt-in decoder receives LOG0 logs and ignores non-matching topic-bearing logs.
	optInBackfiller, err := NewFilterLogsBackfiller(topiclessDecoder{}, ethrpc.New(srv.URL), cfg)
	require.NoError(t, err)
	pools, _, done, err = optInBackfiller.Backfill(t.Context(), nil)
	require.NoError(t, err)
	require.True(t, done)
	require.Len(t, pools, 1)
	require.Equal(t, "0xaabb", pools[0].Address)
}
