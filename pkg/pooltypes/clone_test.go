//go:build clonecheck

package pooltypes

import (
	"encoding/json"
	"math/big"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/swaplimit"
)

// Exercise registered factories that lack a successful quote in their local tests.
// The seed corpus runs with go test -race -tags=clonecheck ./pkg/pooltypes.
func FuzzCloneIsolation(f *testing.F) {
	fixtures := []struct{ dex, extra string }{
		{"aave-v3", "{}"},
		{"tessera", `{"tradingEnabled":true,"isInitialised":true,"b2q":[{"amountIn":"1","rate":"1"},{"amountIn":"10000000000000000000","rate":"10000000000000000000"}]}`},
		{"maker-savingsdai", `{"blockTimestamp":"1","rho":"1","chi":"1000000000000000000000000000","savingsRate":"1000000000000000000000000000"}`},
		{"compound-v2", `{"exchangeRateStored":1000000000000000000}`},
		{"compound-v3", "{}"},
		{"miro-migrator", "{}"},
		{"spendle", "{}"},
		{"usd-ai", "{}"},
		{"fluid-atoken-swap", `{"o":[{"r":"1000000000000000000","l":"100000000000000000000","m":"100000000000000000000"}]}`},
		{"nad-fun", `{"virtualNative":"100000000000000000000","virtualToken":"100000000000000000000",
 "k":"10000000000000000000000000000000000000000","targetToken":"1","protocolFee":"0"}`},
		{"xsolvbtc", `{"DepositAllowed":true,"Nav":1000000000000000000,"MaxMultiplier":10000}`},
	}
	for i := range fixtures {
		f.Add(uint8(i), uint64(999999))
	}
	f.Fuzz(func(t *testing.T, index uint8, n uint64) {
		tc := fixtures[int(index)%len(fixtures)]
		const reserve = "100000000000000000000"
		ep := entity.Pool{Type: tc.dex, Exchange: tc.dex, Extra: tc.extra, StaticExtra: "{}",
			Tokens:   []*entity.PoolToken{{Address: "a", Symbol: "USDC", Decimals: 18, Swappable: true}, {Address: "b", Symbol: "aUSDC", Decimals: 18, Swappable: true}},
			Reserves: entity.PoolReserves{reserve, reserve}}
		sim, err := pool.Factory(tc.dex)(pool.FactoryParams{EntityPool: ep})
		require.NoError(t, err, tc.dex)
		p := pool.CalcAmountOutParams{TokenAmountIn: pool.TokenAmount{Token: "a", Amount: new(big.Int).SetUint64(2 + n%1e18)}, TokenOut: "b"}
		r, err := sim.CalcAmountOut(p)
		require.NoError(t, err, tc.dex)
		require.True(t, r.IsValid(), tc.dex)
		pool.VerifyClone(sim, p, r)
	})
}

// Use Base and Ethereum snapshots plus small synthetic pools for missing fixtures.
func TestSnapshotCloneIsolation(t *testing.T) {
	files, err := filepath.Glob("testdata/*.json")
	require.NoError(t, err)
	require.NotEmpty(t, files)
	for _, file := range files {
		t.Run(filepath.Base(file), func(t *testing.T) {
			data, err := os.ReadFile(file)
			require.NoError(t, err)
			var p pool.FactoryParams
			require.NoError(t, json.Unmarshal(data, &p.EntityPool))
			p.ChainID = 1
			if strings.HasPrefix(filepath.Base(file), "base_") {
				p.ChainID = 8453
			}
			sim, err := pool.Factory(p.EntityPool.Type)(p)
			require.NoError(t, err)
			var limit pool.SwapLimit
			if inv := sim.CalculateLimit(); inv != nil {
				limit = swaplimit.NewInventory(p.EntityPool.Exchange, inv)
			}
			for _, in := range sim.GetTokens() {
				for _, out := range sim.CanSwapFrom(in) {
					for _, amount := range []int64{1000000, 1000000000000000, 1000000000000000000, 100, 10000000000} {
						q := pool.CalcAmountOutParams{TokenAmountIn: pool.TokenAmount{Token: in, Amount: big.NewInt(amount)}, TokenOut: out, Limit: limit}
						r, e := sim.CalcAmountOut(q)
						if e == nil && r != nil && r.IsValid() {
							pool.VerifyClone(sim, q, r)
							return
						}
						err = e
					}
				}
			}
			t.Fatalf("no valid seed quote, last error %v", err)
		})
	}
}
