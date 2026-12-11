package shared

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/require"

	graphqlpkg "github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/graphql"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/valueobject"
)

func boolPtr(v bool) *bool { return &v }

func TestRequireReviewedRateProvider(t *testing.T) {
	newUpdater := func(cfg *Config) *PoolsListUpdater {
		return NewPoolsListUpdater(cfg, nil, nil)
	}

	require.True(t, newUpdater(&Config{DexID: valueobject.ExchangeFrontierECLP}).requireReviewedRateProvider())
	require.True(t, newUpdater(&Config{DexID: valueobject.ExchangeFrontierStable}).requireReviewedRateProvider())
	require.True(t, newUpdater(&Config{DexID: valueobject.ExchangeFrontierWeighted}).requireReviewedRateProvider())

	require.False(t, newUpdater(&Config{DexID: "coinhane-v3-weighted"}).requireReviewedRateProvider())
	require.False(t, newUpdater(&Config{DexID: "bush-v3-stable"}).requireReviewedRateProvider())
	require.False(t, newUpdater(&Config{DexID: "range-v3-weighted"}).requireReviewedRateProvider())

	require.False(t, newUpdater(&Config{
		DexID:                       valueobject.ExchangeFrontierECLP,
		RequireReviewedRateProvider: boolPtr(false),
	}).requireReviewedRateProvider())
	require.True(t, newUpdater(&Config{
		DexID:                       "coinhane-v3-weighted",
		RequireReviewedRateProvider: boolPtr(true),
	}).requireReviewedRateProvider())
}

func TestGetNewPoolsRateProviderAllowlist(t *testing.T) {
	const (
		tokenWETH      = "0x4200000000000000000000000000000000000006"
		tokenUSDC      = "0x833589fCD6eDb6E08f4c7C32D4f71b54bdA02913"
		safeWETHRP     = "0x7508973423Ee612ffb9c5a29b552d14335a8498f"
		unreviewedRP   = "0x1111111111111111111111111111111111111111"
		unsafeRP       = "0x2222222222222222222222222222222222222222"
		unreviewedFlag = "0x3333333333333333333333333333333333333333"
	)

	standardPool := map[string]any{
		"address":    "0x0000000000000000000000000000000000000001",
		"createTime": 100,
		"poolTokens": []map[string]any{
			{"address": tokenWETH, "priceRateProvider": valueobject.ZeroAddress},
			{"address": tokenUSDC, "priceRateProvider": valueobject.ZeroAddress},
		},
	}
	allPools := []map[string]any{
		standardPool,
		{
			"address":    "0x0000000000000000000000000000000000000002",
			"createTime": 101,
			"poolTokens": []map[string]any{
				{"address": tokenWETH, "priceRateProvider": safeWETHRP},
				{"address": tokenUSDC, "priceRateProvider": valueobject.ZeroAddress},
			},
		},
		{
			"address":    "0x0000000000000000000000000000000000000003",
			"createTime": 102,
			"poolTokens": []map[string]any{
				{"address": tokenWETH, "priceRateProvider": unreviewedRP},
				{"address": tokenUSDC, "priceRateProvider": valueobject.ZeroAddress},
			},
		},
		{
			"address":    "0x0000000000000000000000000000000000000004",
			"createTime": 103,
			"poolTokens": []map[string]any{
				{"address": tokenWETH, "priceRateProvider": unsafeRP},
				{"address": tokenUSDC, "priceRateProvider": valueobject.ZeroAddress},
			},
		},
		{
			"address":    "0x0000000000000000000000000000000000000005",
			"createTime": 104,
			"poolTokens": []map[string]any{
				// Approved WETH rate provider paired with the wrong token (USDC).
				{"address": tokenUSDC, "priceRateProvider": safeWETHRP},
				{"address": tokenWETH, "priceRateProvider": valueobject.ZeroAddress},
			},
		},
		{
			"address":    "0x0000000000000000000000000000000000000006",
			"createTime": 105,
			"poolTokens": []map[string]any{
				{"address": tokenWETH, "priceRateProvider": unreviewedFlag},
				{"address": tokenUSDC, "priceRateProvider": valueobject.ZeroAddress},
			},
		},
	}

	var (
		rpCalls      atomic.Int32
		rpFail       atomic.Bool
		approveNew   atomic.Bool
		revokeWETH   atomic.Bool
		standardOnly atomic.Bool
	)

	gqlServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Query string `json:"query"`
		}
		require.NoError(t, json.NewDecoder(r.Body).Decode(&body))
		w.Header().Set("content-type", "application/json")

		if strings.Contains(body.Query, "tokenGetRateProviders") {
			rpCalls.Add(1)
			if rpFail.Load() {
				w.WriteHeader(http.StatusServiceUnavailable)
				return
			}

			wethSummary := "safe"
			if revokeWETH.Load() {
				wethSummary = "unsafe"
			}
			entries := []map[string]any{
				{
					"chain":        "BASE",
					"tokenAddress": tokenWETH,
					"priceRateProviderData": map[string]any{
						"address":  safeWETHRP,
						"reviewed": true,
						"summary":  wethSummary,
					},
				},
				{
					"chain":        "BASE",
					"tokenAddress": tokenWETH,
					"priceRateProviderData": map[string]any{
						"address":  unsafeRP,
						"reviewed": true,
						"summary":  "unsafe",
					},
				},
				{
					"chain":        "BASE",
					"tokenAddress": tokenWETH,
					"priceRateProviderData": map[string]any{
						"address":  unreviewedFlag,
						"reviewed": false,
						"summary":  "safe",
					},
				},
			}
			if approveNew.Load() {
				entries = append(entries, map[string]any{
					"chain":        "BASE",
					"tokenAddress": tokenWETH,
					"priceRateProviderData": map[string]any{
						"address":  unreviewedRP,
						"reviewed": true,
						"summary":  "safe",
					},
				})
			}
			require.NoError(t, json.NewEncoder(w).Encode(map[string]any{
				"data": map[string]any{"tokenGetRateProviders": entries},
			}))
			return
		}

		pools := allPools
		if standardOnly.Load() {
			pools = []map[string]any{standardPool}
		}
		require.NoError(t, json.NewEncoder(w).Encode(map[string]any{
			"data": map[string]any{"poolGetPools": pools},
		}))
	}))
	t.Cleanup(gqlServer.Close)

	rpcClient := onchainRPC(t, nil, nil)
	gqlClient := graphqlpkg.NewClient(gqlServer.URL)
	ctx := t.Context()

	u := NewPoolsListUpdater(&Config{
		DexID:            valueobject.ExchangeFrontierECLP,
		ChainID:          valueobject.ChainIDBase,
		PoolType:         "balancer-v3-eclp",
		SubgraphChain:    "BASE",
		SubgraphPoolType: "GYROE",
		NewPoolLimit:     100,
	}, rpcClient, gqlClient)

	pools, md, err := u.GetNewPools(ctx, nil)
	require.NoError(t, err)
	require.Len(t, pools, 6)
	require.Equal(t, int32(1), rpCalls.Load())

	wantUnreviewed := map[string]bool{
		"0x0000000000000000000000000000000000000001": false, // standard tokens
		"0x0000000000000000000000000000000000000002": false, // reviewed safe (WETH, safeWETHRP)
		"0x0000000000000000000000000000000000000003": true,  // absent from allowlist
		"0x0000000000000000000000000000000000000004": true,  // summary == unsafe
		"0x0000000000000000000000000000000000000005": true,  // safe RP bound to different token
		"0x0000000000000000000000000000000000000006": true,  // reviewed == false
	}
	for _, p := range pools {
		var se StaticExtra
		require.NoError(t, json.Unmarshal([]byte(p.StaticExtra), &se))
		require.Equal(t, wantUnreviewed[p.Address], se.HasUnreviewedRateProvider, "pool %s", p.Address)
	}

	// Batch with only standard pools skips tokenGetRateProviders.
	standardOnly.Store(true)
	pools, _, err = u.GetNewPools(ctx, md)
	require.NoError(t, err)
	require.Len(t, pools, 1)
	require.Equal(t, int32(1), rpCalls.Load(), "batch without rate providers should skip tokenGetRateProviders")
	standardOnly.Store(false)

	// Relist picks up newly approved and revoked entries immediately.
	approveNew.Store(true)
	revokeWETH.Store(true)
	u.count = RelistInterval
	pools, md, err = u.GetNewPools(ctx, md)
	require.NoError(t, err)
	require.Equal(t, int32(2), rpCalls.Load())
	for _, p := range pools {
		var se StaticExtra
		require.NoError(t, json.Unmarshal([]byte(p.StaticExtra), &se))
		switch p.Address {
		case "0x0000000000000000000000000000000000000002":
			require.True(t, se.HasUnreviewedRateProvider, "revoked provider should be disabled on relist")
		case "0x0000000000000000000000000000000000000003":
			require.False(t, se.HasUnreviewedRateProvider, "newly approved provider should be enabled on relist")
		}
	}

	// GraphQL failure fails closed.
	rpFail.Store(true)
	_, _, err = u.GetNewPools(ctx, md)
	require.Error(t, err)
	rpFail.Store(false)

	// Non-Frontier exchange skips tokenGetRateProviders by default.
	callsBefore := rpCalls.Load()
	uOther := NewPoolsListUpdater(&Config{
		DexID:            "coinhane-v3-weighted",
		ChainID:          valueobject.ChainIDBSC,
		PoolType:         "balancer-v3-weighted",
		SubgraphChain:    "BSC",
		SubgraphPoolType: "WEIGHTED",
		NewPoolLimit:     100,
	}, rpcClient, gqlClient)
	pools, _, err = uOther.GetNewPools(ctx, nil)
	require.NoError(t, err)
	require.Equal(t, callsBefore, rpCalls.Load(), "non-Frontier exchange should not query tokenGetRateProviders")
	for _, p := range pools {
		var se StaticExtra
		require.NoError(t, json.Unmarshal([]byte(p.StaticExtra), &se))
		require.False(t, se.HasUnreviewedRateProvider)
	}
}
