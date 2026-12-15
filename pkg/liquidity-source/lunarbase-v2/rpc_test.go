package lunarbasev2

import (
	"context"
	"os"
	"strconv"
	"strings"
	"testing"

	"github.com/KyberNetwork/ethrpc"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/ethereum/go-ethereum/rpc"
	"github.com/holiman/uint256"
	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/valueobject"
)

func testConfig() *Config {
	return &Config{ChainID: valueobject.ChainIDBSC, Core: coreAddress, Cash: cashToken, Router: router, Origin: origin, Lanes: []LaneConfig{
		{ID: 0, Asset: native, Enabled: true}, {ID: 2, Asset: btcb, Enabled: true}, {ID: 1, Asset: nvdab, Enabled: true},
	}}
}

func TestOracle(t *testing.T) {
	for _, s := range vectors(t) {
		for asset, pair := range s.RawPairs {
			id, err := strconv.ParseUint(pair[1], 10, 64)
			require.NoError(t, err)
			exponent, err := strconv.ParseInt(pair[2], 10, 16)
			require.NoError(t, err)
			delay, err := strconv.ParseUint(pair[3], 10, 8)
			require.NoError(t, err)
			got, err := decodeOracle(*uint256.MustFromDecimal(pair[0]), id, int16(exponent), uint8(delay))
			require.NoError(t, err)
			require.Equal(t, s.Snapshots[asset].Oracle, got, "%s %s", s.Label, asset)
		}
	}
}

func TestConfig(t *testing.T) {
	for _, mutate := range []func(*Config){
		func(c *Config) { c.Router = "" },
		func(c *Config) { c.Origin = valueobject.ZeroAddress },
		func(c *Config) { c.ChainID = valueobject.ChainIDBase },
		func(c *Config) { c.Lanes[2].ID = 0 },
		func(c *Config) { c.Lanes[2].Asset = native },
		func(c *Config) { c.Lanes[0].Asset = cashToken },
	} {
		c := testConfig()
		mutate(c)
		_, err := normalize(c)
		require.Error(t, err)
	}
}

func TestRPCFork(t *testing.T) {
	url := os.Getenv("LUNARBASE_V2_RPC")
	if url == "" {
		t.Skip("set LUNARBASE_V2_RPC to a BSC fork")
	}
	cfg := testConfig()
	if router := os.Getenv("LUNARBASE_V2_ROUTER"); router != "" {
		cfg.Router = router
	}
	if origin := os.Getenv("LUNARBASE_V2_ORIGIN"); origin != "" {
		cfg.Origin = origin
	}
	client := ethrpc.New(url)
	defer client.GetETHClient().Close()
	l, err := NewPoolsListUpdater(cfg, client)
	require.NoError(t, err)
	tr, err := NewPoolTracker(cfg, client)
	require.NoError(t, err)
	ctx := context.Background()
	pools, cursor, err := l.GetNewPools(ctx, nil)
	require.NoError(t, err)
	require.Len(t, pools, 3)
	again, _, err := l.GetNewPools(ctx, cursor)
	require.NoError(t, err)
	require.Empty(t, again)
	for i, p := range pools {
		require.Equal(t, coreAddress+":"+strconv.FormatUint(cfg.Lanes[i].ID, 10), p.Address)
		require.Equal(t, strings.ToLower(cashToken), p.Tokens[1].Address)
		p, err = tr.GetNewPoolState(ctx, p, pool.GetNewPoolStateParams{})
		require.NoError(t, err)
		sim, err := NewPoolSimulator(pool.FactoryParams{EntityPool: p, ChainID: cfg.ChainID})
		require.NoError(t, err)
		t.Log(p.Address, p.BlockNumber, p.Reserves)
		if os.Getenv("LUNARBASE_V2_TEST_SWAPS") == "1" {
			require.Equal(t, cfg.Router, cfg.Origin, "direct EOA eth_call requires identical router and origin")
			checkForkSwaps(t, tr.client, sim)
		}
	}
}

// Read-only parity test. The fork account must hold all four assets and
// have approved Core. No transaction is broadcast, even on the fork.
func checkForkSwaps(t *testing.T, c *rpc.Client, s *PoolSimulator) {
	t.Helper()
	block := rpc.BlockNumberOrHashWithHash(common.HexToHash(s.Extra.BlockHash), true)
	call := func(sig string, value string, args ...[32]byte) uint256.Int {
		t.Helper()
		data := crypto.Keccak256([]byte(sig))[:4]
		for _, a := range args {
			data = append(data, a[:]...)
		}
		var raw hexutil.Bytes
		req := map[string]string{"from": s.Extra.Router, "to": s.StaticExtra.Core, "data": hexutil.Encode(data), "value": value}
		require.NoError(t, c.CallContext(t.Context(), &raw, "eth_call", req, block), sig)
		require.Len(t, raw, 32)
		var result uint256.Int
		result.SetBytes(raw)
		return result
	}
	for i, inToken := range s.Info.Tokens {
		outToken := s.Info.Tokens[1-i]
		m := s.GetMetaInfo(inToken, outToken).(PoolMeta)
		a, b := common.HexToHash(m.AssetIn), common.HexToHash(m.AssetOut)
		for _, exactIn := range []bool{true, false} {
			amount := uint256.NewInt(5e18)
			if (i == 0) == exactIn {
				amount.SetUint64(1e14)
			}
			var got uint256.Int
			side := "ExactIn"
			if exactIn {
				q, err := s.CalcAmountOut(pool.CalcAmountOutParams{TokenAmountIn: pool.TokenAmount{Token: inToken, Amount: amount.ToBig()}, TokenOut: outToken})
				require.NoError(t, err)
				got.SetFromBig(q.TokenAmountOut.Amount)
			} else {
				side = "ExactOut"
				q, err := s.CalcAmountIn(pool.CalcAmountInParams{TokenAmountOut: pool.TokenAmount{Token: outToken, Amount: amount.ToBig()}, TokenIn: inToken})
				require.NoError(t, err)
				got.SetFromBig(q.TokenAmountIn.Amount)
			}
			quote := call("quote"+side+"(uint256,address,address)", "0x0", amount.Bytes32(), a, b)
			require.Equal(t, quote, got)
			value := "0x0"
			if valueobject.IsNative(m.AssetIn) {
				if exactIn {
					value = amount.Hex()
				} else {
					value = got.Hex()
				}
			}
			recv := common.HexToHash("0x2000000000000000000000000000000000019573")
			deadline := uint256.NewInt(s.Extra.Timestamp + 60).Bytes32()
			swap := call("swap"+side+"((address,address,address,uint256,uint256,uint256))", value, a, b, recv, amount.Bytes32(), got.Bytes32(), deadline)
			require.Equal(t, swap, got)
			t.Logf("lane %d, token%d in, %s: %s", m.LaneID, i, side, got.Dec())
		}
	}
}

func TestOracleExpiryAndNormalization(t *testing.T) {
	// Update at block 100, raw 90, delay 10, age 7. Negative exponents
	// require exact division and age 255 suppresses a lane entirely.
	var word, age uint256.Int
	word.SetUint64(100 | 90<<40)
	age.SetUint64(7)
	age.Lsh(&age, 140)
	word.Or(&word, &age)
	got, err := decodeOracle(word, 0, -1, 10)
	require.NoError(t, err)
	require.Equal(t, uint64(103), got.ValidThroughBlock)
	require.Equal(t, "9", got.Price.Dec())
	_, err = decodeOracle(word, 0, -2, 10)
	require.Error(t, err)
	age.SetUint64(255)
	age.Lsh(&age, 140)
	word.Or(&word, &age)
	got, err = decodeOracle(word, 0, -1, 255)
	require.NoError(t, err)
	require.Zero(t, got.ValidThroughBlock)
}
