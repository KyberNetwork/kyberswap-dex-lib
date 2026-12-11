package dexT1

import (
	"context"
	"fmt"
	"math/big"
	"net/http"
	"net/http/httptest"
	"os"
	"sync"
	"testing"

	"github.com/KyberNetwork/ethrpc"
	"github.com/KyberNetwork/logger"
	"github.com/ethereum/go-ethereum/common"
	"github.com/goccy/go-json"
	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/valueobject"
)

func TestPoolTracker(t *testing.T) {
	t.Parallel()
	_ = logger.SetLogLevel("debug")

	if os.Getenv("CI") != "" {
		t.Skip()
	}

	var (
		config = Config{
			DexReservesResolver: "0xC93876C0EEd99645DD53937b25433e311881A27C",
		}
	)

	logger.Debugf("Starting TestPoolTracker with config: %+v", config)

	client := ethrpc.New("https://ethereum-rpc.kyberswap.com")
	client.SetMulticallContract(common.HexToAddress("0x5ba1e12693dc8f9c48aad8770482f4739beed696"))

	poolTracker := NewPoolTracker(&config, client)
	require.NotNil(t, poolTracker)
	logger.Debugf("PoolTracker initialized: %+v", poolTracker)

	t.Run("wstETH_ETH_Pool", func(t *testing.T) {
		poolAddr := "0x0B1a513ee24972DAEf112bC777a5610d4325C9e7"

		staticExtraBytes, _ := json.Marshal(&StaticExtra{
			DexReservesResolver: config.DexReservesResolver,
		})

		testPool := entity.Pool{
			Address:  poolAddr,
			Exchange: string(valueobject.ExchangeFluidDexT1),
			Type:     DexType,
			Reserves: entity.PoolReserves{"0", "0"},
			Tokens: []*entity.PoolToken{
				{
					Address:   "0x7f39C581F595B53c5cb19bD0b3f8dA6c935E2Ca0",
					Swappable: true,
					Decimals:  18,
				},
				{
					Address:   "0xEeeeeEeeeEeEeeEeEeEeeEEEeeeeEeeeeeeeEEeE",
					Swappable: true,
					Decimals:  18,
				},
			},
			StaticExtra: string(staticExtraBytes),
		}

		logger.Debugf("Testing wstETH_ETH_Pool with address: %s", poolAddr)

		newPool, err := poolTracker.GetNewPoolState(context.Background(), testPool, pool.GetNewPoolStateParams{})
		require.NoError(t, err)
		logger.Debugf("GetNewPoolState completed for wstETH_ETH_Pool, new pool: %+v", newPool)

		var extra PoolExtra
		err = json.Unmarshal([]byte(newPool.Extra), &extra)
		require.NoError(t, err)
		require.Equal(t, poolAddr, newPool.Address)

		require.Equal(t, true, newPool.Tokens[0].Swappable)
		require.Equal(t, true, newPool.Tokens[1].Swappable)
		require.Equal(t, 0.01, newPool.SwapFee)

		reserve0, _ := new(big.Int).SetString(newPool.Reserves[0], 10)
		reserve1, _ := new(big.Int).SetString(newPool.Reserves[1], 10)

		require.True(t, reserve0.Sign() > 0)
		require.True(t, reserve1.Sign() > 0)

		require.True(t, extra.CollateralReserves.Token0RealReserves.Sign() > 0)
		require.True(t, extra.CollateralReserves.Token1RealReserves.Sign() > 0)
		require.True(t, extra.CollateralReserves.Token0ImaginaryReserves.Sign() > 0)
		require.True(t, extra.CollateralReserves.Token1ImaginaryReserves.Sign() > 0)
		require.True(t, extra.DebtReserves.Token0Debt.Sign() > 0)
		require.True(t, extra.DebtReserves.Token1Debt.Sign() > 0)
		require.True(t, extra.DebtReserves.Token0RealReserves.Sign() > 0)
		require.True(t, extra.DebtReserves.Token1RealReserves.Sign() > 0)
		require.True(t, extra.DebtReserves.Token0ImaginaryReserves.Sign() > 0)
		require.True(t, extra.CenterPrice.Sign() > 0)

		require.NotNil(t, extra.ChainState)
		require.True(t, extra.ChainState.Timestamp > 0)
		require.True(t, extra.ChainState.LiquidityBalance0.Sign() > 0)
		require.True(t, extra.ChainState.LiquidityBalance1.Sign() > 0)

		logger.Debugf("Reserve0: %s", newPool.Reserves[0])
		logger.Debugf("Reserve1: %s", newPool.Reserves[1])

		logger.Debugf("CenterPrice: %s", extra.CenterPrice.String())

		logger.Debugf("Debt Reserves: Token0Debt: %s", extra.DebtReserves.Token0Debt.String())
		logger.Debugf("Debt Reserves: Token1Debt: %s", extra.DebtReserves.Token1Debt.String())
		logger.Debugf("Debt Reserves: Token0RealReserves: %s", extra.DebtReserves.Token0RealReserves.String())
		logger.Debugf("Debt Reserves: Token1RealReserves: %s", extra.DebtReserves.Token1RealReserves.String())
		logger.Debugf("Debt Reserves: Token0ImaginaryReserves: %s", extra.DebtReserves.Token0ImaginaryReserves.String())
		logger.Debugf("Debt Reserves: Token1ImaginaryReserves: %s", extra.DebtReserves.Token1ImaginaryReserves.String())

		logger.Debugf("Collateral Reserves: Token0RealReserves: %s", extra.CollateralReserves.Token0RealReserves.String())
		logger.Debugf("Collateral Reserves: Token1RealReserves: %s", extra.CollateralReserves.Token1RealReserves.String())
		logger.Debugf("Collateral Reserves: Token0ImaginaryReserves: %s", extra.CollateralReserves.Token0ImaginaryReserves.String())
		logger.Debugf("Collateral Reserves: Token1ImaginaryReserves: %s", extra.CollateralReserves.Token1ImaginaryReserves.String())

		jsonEncoded, _ := json.MarshalIndent(newPool, "", "  ")
		t.Logf("Updated wstETH-ETH Pool: %s\n", string(jsonEncoded))
	})

	// Same pool with the constants cached in StaticExtra: the whole refresh is one aggregate.
	t.Run("wstETH_ETH_Pool_cached_constants", func(t *testing.T) {
		staticExtraBytes, _ := json.Marshal(&StaticExtra{
			DexReservesResolver: config.DexReservesResolver,
			HasNative:           true,
			Constants: &PoolConstants{
				Liquidity:               "0x52aa899454998be5b000ad077a46bbe360f4e497",
				Token0:                  "0x7f39c581f595b53c5cb19bd0b3f8da6c935e2ca0",
				Token1:                  "0xeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeee",
				SupplyToken0Slot:        "0xa893c3ab5c5189a9bd276b29d25998250798d4f72dbb029d43e23884b0119a5a",
				BorrowToken0Slot:        "0x2cd14670f8a9e59d7c072449b534cc4ec6d89953cf20c518ba36d7fbdd468baf",
				SupplyToken1Slot:        "0x236696efd8534ce144b358082d303ba190cad0c8d37e9f4802b2a5198019379b",
				BorrowToken1Slot:        "0xd943cec1dfc617bf9515058376abfab0217f98cce018735f02efd4abd3453ad8",
				ExchangePriceToken0Slot: "0xc24eaceff5753c99066a839532d708a8661af7a9b01d44d0cd915c53969eb725",
				ExchangePriceToken1Slot: "0xa1829a9003092132f585b6ccdd167c19fe9774dbdea4260287e8a8e8ca8185d7",
			},
		})
		testPool := entity.Pool{
			Address:     "0x0B1a513ee24972DAEf112bC777a5610d4325C9e7",
			Exchange:    string(valueobject.ExchangeFluidDexT1),
			Type:        DexType,
			Reserves:    entity.PoolReserves{"0", "0"},
			StaticExtra: string(staticExtraBytes),
			Tokens: []*entity.PoolToken{
				{Address: "0x7f39C581F595B53c5cb19bD0b3f8dA6c935E2Ca0", Swappable: true, Decimals: 18},
				{Address: "0xEeeeeEeeeEeEeeEeEeEeeEEEeeeeEeeeeeeeEEeE", Swappable: true, Decimals: 18},
			},
		}
		newPool, err := poolTracker.GetNewPoolState(context.Background(), testPool, pool.GetNewPoolStateParams{})
		require.NoError(t, err)
		var extra PoolExtra
		require.NoError(t, json.Unmarshal([]byte(newPool.Extra), &extra))
		require.NotNil(t, extra.ChainState)
		require.True(t, extra.ChainState.Timestamp > 0)
		require.True(t, extra.ChainState.LiquidityBalance0.Sign() > 0)
		require.True(t, extra.ChainState.LiquidityBalance1.Sign() > 0)
		require.True(t, extra.CollateralReserves.Token0RealReserves.Sign() > 0)
	})

}

// An EXISTING pool listed before constants were cached has StaticExtra without Constants, so every
// refresh pays constantsView + a pinned second aggregate. After a refresh resolves the constants,
// PersistConstants must cache them into StaticExtra (preserving other fields) so the next refresh is
// a single aggregate. Without the fix the tracker never writes StaticExtra and this fails.
func TestPersistConstants_ExistingPoolConvergesToOneAggregate(t *testing.T) {
	t.Parallel()
	// existing-pool StaticExtra: resolver present, no Constants (the live wstETH_ETH_Pool shape).
	existing := `{"dexReservesResolver":"0xC93876C0EEd99645DD53937b25433e311881A27C","hasNative":true}`
	resolved := &PoolConstants{
		Liquidity:               "0x52aa899454998be5b000ad077a46bbe360f4e497",
		Token0:                  "0x7f39c581f595b53c5cb19bd0b3f8da6c935e2ca0",
		Token1:                  "0xeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeee",
		SupplyToken0Slot:        "0xa893c3ab5c5189a9bd276b29d25998250798d4f72dbb029d43e23884b0119a5a",
		BorrowToken0Slot:        "0x2cd14670f8a9e59d7c072449b534cc4ec6d89953cf20c518ba36d7fbdd468baf",
		SupplyToken1Slot:        "0x236696efd8534ce144b358082d303ba190cad0c8d37e9f4802b2a5198019379b",
		BorrowToken1Slot:        "0xd943cec1dfc617bf9515058376abfab0217f98cce018735f02efd4abd3453ad8",
		ExchangePriceToken0Slot: "0xc24eaceff5753c99066a839532d708a8661af7a9b01d44d0cd915c53969eb725",
		ExchangePriceToken1Slot: "0xa1829a9003092132f585b6ccdd167c19fe9774dbdea4260287e8a8e8ca8185d7",
	}
	out, err := PersistConstants(existing, "0xC93876C0EEd99645DD53937b25433e311881A27C", resolved)
	require.NoError(t, err)
	var se StaticExtra
	require.NoError(t, json.Unmarshal([]byte(out), &se))
	require.NotNil(t, se.Constants, "refresh must cache constants so the next refresh is one aggregate")
	require.Equal(t, resolved, se.Constants)
	require.True(t, se.HasNative, "existing fields preserved")
	require.Equal(t, "0xC93876C0EEd99645DD53937b25433e311881A27C", se.DexReservesResolver)

	// idempotent: a pool that already cached constants is returned byte-for-byte unchanged.
	again, err := PersistConstants(out, "0xC93876C0EEd99645DD53937b25433e311881A27C", resolved)
	require.NoError(t, err)
	require.Equal(t, out, again)
}

// rpcHeadMock answers eth_blockNumber with successive heads and records the block tag of every
// eth_call, refusing all call data. It exposes which height a refresh pins its reads to without
// needing full multicall fixtures: on Arbitrum the multicall's Solidity block.number is the L1
// height, so a refresh must only ever use the eth_blockNumber (L2) height as its block tag.
type rpcHeadMock struct {
	mu    sync.Mutex
	heads []string
	n     int
	tags  []string
}

func (m *rpcHeadMock) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Method string            `json:"method"`
		Params []json.RawMessage `json:"params"`
	}
	_ = json.NewDecoder(r.Body).Decode(&req)
	m.mu.Lock()
	defer m.mu.Unlock()
	w.Header().Set("Content-Type", "application/json")
	switch req.Method {
	case "eth_blockNumber":
		h := m.heads[min(m.n, len(m.heads)-1)]
		m.n++
		_, _ = fmt.Fprintf(w, `{"jsonrpc":"2.0","id":1,"result":%q}`, h)
	case "eth_call":
		var tag string
		if len(req.Params) > 1 {
			_ = json.Unmarshal(req.Params[1], &tag)
		}
		m.tags = append(m.tags, tag)
		_, _ = fmt.Fprint(w, `{"jsonrpc":"2.0","id":1,"error":{"code":3,"message":"execution reverted"}}`)
	default:
		_, _ = fmt.Fprint(w, `{"jsonrpc":"2.0","id":1,"error":{"code":-32601,"message":"method not found"}}`)
	}
}

func uncachedTestPool() entity.Pool {
	return entity.Pool{
		Address:     "0x0b1a513ee24972daef112bc777a5610d4325c9e7",
		Exchange:    string(valueobject.ExchangeFluidDexT1),
		Type:        DexType,
		Reserves:    entity.PoolReserves{"0", "0"},
		StaticExtra: `{"dexReservesResolver":"0x05Bd8269A20C472b148246De20E6852091BF16Ff"}`,
		Tokens: []*entity.PoolToken{
			{Address: "0x7f39c581f595b53c5cb19bd0b3f8da6c935e2ca0", Swappable: true, Decimals: 18},
			{Address: "0xeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeee", Swappable: true, Decimals: 18},
		},
	}
}

// Every read of a refresh must carry the eth_blockNumber height as its block tag — never "latest"
// and never the multicall's returned Solidity block.number (the L1 height on Arbitrum). Without
// head pinning the first aggregate goes out as "latest" and this fails.
func TestPoolTrackerPinsEveryReadToRPCHead(t *testing.T) {
	t.Parallel()
	const head = "0x1fb95771"
	mock := &rpcHeadMock{heads: []string{head}}
	srv := httptest.NewServer(mock)
	defer srv.Close()
	client := ethrpc.New(srv.URL).SetMulticallContract(common.HexToAddress("0xcA11bde05977b3631167028862bE2a173976CA11"))
	tracker := NewPoolTracker(&Config{DexReservesResolver: "0x05Bd8269A20C472b148246De20E6852091BF16Ff"}, client)

	_, err := tracker.GetNewPoolState(context.Background(), uncachedTestPool(), pool.GetNewPoolStateParams{})
	require.Error(t, err) // the mock refuses call data; this test pins the block tags, not decoding
	mock.mu.Lock()
	defer mock.mu.Unlock()
	require.Positive(t, mock.n, "refresh must read the RPC head")
	require.NotEmpty(t, mock.tags)
	for _, tag := range mock.tags {
		require.Equal(t, head, tag, "every read must be pinned to the RPC head")
	}
}

// A pinned refresh that fails (pruned/lagging block on some node) must rerun the whole refresh once
// at a fresh head. Without the retry loop there is no second head read and this fails.
func TestPoolTrackerRetriesOnceAtFreshHead(t *testing.T) {
	t.Parallel()
	mock := &rpcHeadMock{heads: []string{"0x100", "0x200"}}
	srv := httptest.NewServer(mock)
	defer srv.Close()
	client := ethrpc.New(srv.URL).SetMulticallContract(common.HexToAddress("0xcA11bde05977b3631167028862bE2a173976CA11"))
	tracker := NewPoolTracker(&Config{DexReservesResolver: "0x05Bd8269A20C472b148246De20E6852091BF16Ff"}, client)

	_, err := tracker.GetNewPoolState(context.Background(), uncachedTestPool(), pool.GetNewPoolStateParams{})
	require.Error(t, err)
	mock.mu.Lock()
	defer mock.mu.Unlock()
	require.Equal(t, 2, mock.n, "exactly one retry at a fresh head")
	require.Contains(t, mock.tags, "0x100")
	require.Contains(t, mock.tags, "0x200")
	for _, tag := range mock.tags {
		require.Contains(t, []string{"0x100", "0x200"}, tag, "no unpinned reads on either attempt")
	}
}
