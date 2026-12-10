package uniswapv2

import (
	"context"
	"math/big"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/KyberNetwork/ethrpc"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/ethereum/go-ethereum/core/types"
	"github.com/goccy/go-json"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/tokentax"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/valueobject"
)

func trackedTax(t *testing.T, extra string) *tokentax.TaxInfo {
	t.Helper()
	var e Extra
	require.NoError(t, json.Unmarshal([]byte(extra), &e))
	return e.TaxInfo
}

// A refresh probes a pool whose tax is due and stores the outcome with its next check. The test
// node answers every eth_call with the reserves multicall, so the probe (which must revert) gets
// no answer: the refresh still succeeds, the pool checked again in an hour.
func TestPoolTracker_TaxDueIsProbed(t *testing.T) {
	results := []multicallResult{reservesResult(t, 1000, 2000), balanceResult(t, 1000), balanceResult(t, 2500)}
	before := time.Now().Unix()
	got, err := trackOnChain(t, tokentax.Config{}, `{"fee":30,"feePrecision":10000}`, results)
	require.NoError(t, err)
	assert.Equal(t, entity.PoolReserves{"1000", "2000"}, got.Reserves)

	info := trackedTax(t, got.Extra)
	require.NotNil(t, info)
	assert.False(t, info.Checked, "no answer yet")
	assert.Equal(t, tokentax.CheckVersion, info.TaxCheckVersion)
	assert.Equal(t, tokentax.MinCheckInterval, info.CheckInterval)
	assert.GreaterOrEqual(t, info.NextCheckAt, before+tokentax.MinCheckInterval)
	assert.LessOrEqual(t, info.NextCheckAt, time.Now().Unix()+tokentax.MinCheckInterval)
}

// A pool whose tax is not due is refreshed with no probe, its TaxInfo kept as stored.
func TestPoolTracker_TaxNotDueIsNotProbed(t *testing.T) {
	stored := &tokentax.TaxInfo{Token: "0x2222222222222222222222222222222222222222", Checked: true,
		TaxCheckVersion: tokentax.CheckVersion, NextCheckAt: time.Now().Unix() + 600, CheckInterval: 7200}
	extra, err := json.Marshal(Extra{Fee: 30, FeePrecision: 10000, TaxInfo: stored})
	require.NoError(t, err)
	got, err := trackOnChain(t, tokentax.Config{}, string(extra),
		[]multicallResult{reservesResult(t, 1000, 2000), balanceResult(t, 1000), balanceResult(t, 2500)})
	require.NoError(t, err)
	assert.Equal(t, stored, trackedTax(t, got.Extra))
}

// On the log path the reserves come from the Sync event and only the probe goes to the node: a
// node error there is no tax answer, never a failed refresh.
func TestPoolTracker_TaxProbeErrorOnLogPathKeepsTheRefresh(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "upstream down", http.StatusBadGateway)
	}))
	defer srv.Close()
	tracker := &PoolTracker{
		config:       &Config{Fee: 30, FeePrecision: 10000, ChainID: valueobject.ChainIDEthereum},
		ethrpcClient: ethrpc.New(srv.URL).SetMulticallContract(common.HexToAddress("0xca11bde05977b3631167028862be2a173976ca11")),
		logDecoder:   NewLogDecoder(),
	}
	poolAddr := common.HexToAddress("0x0000000000000000000000000000000000000001")
	data, err := uniswapV2PairABI.Events["Sync"].Inputs.Pack(big.NewInt(1000), big.NewInt(2000))
	require.NoError(t, err)
	p := entity.Pool{
		Address: hexutil.Encode(poolAddr[:]),
		Tokens: []*entity.PoolToken{{Address: "0x1111111111111111111111111111111111111111"},
			{Address: "0x2222222222222222222222222222222222222222"}},
		Reserves: entity.PoolReserves{"900", "1900"}, Extra: `{"fee":30,"feePrecision":10000}`, BlockNumber: 10,
	}
	got, err := tracker.GetNewPoolState(context.Background(), p, pool.GetNewPoolStateParams{Logs: []types.Log{{
		Address: poolAddr, Topics: []common.Hash{uniswapV2PairABI.Events["Sync"].ID}, Data: data, BlockNumber: 20,
	}}})
	require.NoError(t, err)
	assert.Equal(t, entity.PoolReserves{"1000", "2000"}, got.Reserves)
	info := trackedTax(t, got.Extra)
	require.NotNil(t, info)
	assert.False(t, info.Checked, "no answer")
	assert.Equal(t, tokentax.MinCheckInterval, info.CheckInterval, "a node error is transient: an hour")
}
