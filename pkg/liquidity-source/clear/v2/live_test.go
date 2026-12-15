package clearv2

import (
	"context"
	"math/big"
	"os"
	"path/filepath"
	"testing"

	"github.com/KyberNetwork/ethrpc"
	"github.com/ethereum/go-ethereum/common"
	"github.com/goccy/go-json"
	"github.com/holiman/uint256"
	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
)

// Live parity: tracker state at block N, simulator vs previewRebalance / maxRebalanceAmountIn at
// block N. Needs CLEAR_RPC (mainnet or a fork); CLEAR_DUMP=dir also writes the fixtures.
const (
	liveFactory = "0x2b2a51bbf9d3794490b9edda1b2b46d5aefd0a95"
	liveBase    = "0xd1b4d7f6f651c13b687a22fc97b718aad3a0e41d"
)

var liveMetas = []string{
	"0x4ff500233d1898ae2ac5ad61296780ba35dcaed4", "0xd09f313a9b6f3136935cebda26178933fd7973cd",
	"0x070f56b62e3352d6d8fa52024bbf4c51d6917317", "0x15954f33c25828156f8d8f1de564e1e48889197f",
	"0x1b7600e5e88fe8de9fa68fcd29f715a0fec21a19",
}

func rpcCall[T any](t *testing.T, c *ethrpc.Client, block uint64, target, method string, params ...any) T {
	var out T
	req := c.NewRequest().SetContext(context.Background())
	if block > 0 {
		req.SetBlockNumber(new(big.Int).SetUint64(block))
	}
	req.AddCall(&ethrpc.Call{ABI: clearABI, Target: target, Method: method, Params: params}, []any{&out})
	_, err := req.Aggregate()
	require.NoError(t, err, method)
	return out
}

func TestLiveParity(t *testing.T) {
	rpc := os.Getenv("CLEAR_RPC")
	if rpc == "" {
		t.Skip("CLEAR_RPC not set")
	}
	c := ethrpc.New(rpc).SetMulticallContract(common.HexToAddress("0xcA11bde05977b3631167028862be2a173976CA11"))
	tr, _ := NewPoolTracker(&Config{DexID: DexType, Factory: liveFactory}, c)
	ctx := context.Background()

	mk := func(addr string, tokens ...string) entity.Pool {
		p := entity.Pool{Address: addr, Exchange: DexType, Type: DexType}
		for _, tk := range tokens {
			p.Tokens = append(p.Tokens, &entity.PoolToken{Address: tk, Swappable: true})
		}
		return p
	}
	var eps []entity.Pool
	var baseTokens []string
	for _, a := range rpcCall[[]common.Address](t, c, 0, liveBase, "getAssets") {
		baseTokens = append(baseTokens, hexAddr(a))
	}
	eps = append(eps, mk(liveBase, baseTokens...))
	for _, m := range liveMetas {
		ep := mk(m, liveBase, hexAddr(rpcCall[common.Address](t, c, 0, m, "nativeToken")))
		ep.StaticExtra = `{"basePool":"` + liveBase + `"}`
		eps = append(eps, ep)
	}
	baseMap := map[string]pool.IPoolSimulator{}
	var dump []entity.Pool
	for _, ep := range eps {
		ep, err := tr.GetNewPoolState(ctx, ep, pool.GetNewPoolStateParams{})
		require.NoError(t, err, ep.Address)
		dump = append(dump, ep)
		sim, err := NewPoolSimulator(pool.FactoryParams{EntityPool: ep, BasePoolMap: baseMap})
		require.NoError(t, err, ep.Address)
		if sim.b != nil {
			baseMap[ep.Address] = sim
		}
		checkParity(t, c, sim, ep)
	}
	if dir := os.Getenv("CLEAR_DUMP"); dir != "" {
		b, _ := json.MarshalIndent(dump, "", " ")
		require.NoError(t, os.WriteFile(filepath.Join(dir, "pools.json"), b, 0o644))
	}
}

func hexAddr(a common.Address) string { return "0x" + common.Bytes2Hex(a[:]) }

func checkParity(t *testing.T, c *ethrpc.Client, sim *PoolSimulator, ep entity.Pool) {
	var static StaticExtra
	require.NoError(t, json.Unmarshal([]byte(ep.StaticExtra), &static))
	toks := sim.Info.Tokens
	for in := range toks {
		for out := range toks {
			if in == out {
				continue
			}
			tIn, tOut := common.HexToAddress(toks[in]), common.HexToAddress(toks[out])
			unit := new(uint256.Int).Div(uint256.NewInt(1e18), static.Scales[in])
			var wantMax uint256.Int
			wantMaxB := rpcCall[*big.Int](t, c, ep.BlockNumber, ep.Address, "maxRebalanceAmountIn", tIn, tOut)
			wantMax.SetFromBig(wantMaxB)
			open := sim.engine().open(in, out)
			var gotMax uint256.Int
			if open {
				require.NoError(t, sim.engine().maxIn(in, out, &gotMax))
			}
			require.Equal(t, wantMax.Dec(), gotMax.Dec(), "%s max %d->%d", ep.Address, in, out)

			amts := []*uint256.Int{
				new(uint256.Int).Div(unit, uint256.NewInt(1e6)), unit,
				new(uint256.Int).Mul(unit, uint256.NewInt(1000)), new(uint256.Int).Mul(unit, uint256.NewInt(1e6)),
			}
			if !wantMax.IsZero() {
				amts = append(amts, new(uint256.Int).Set(&wantMax), new(uint256.Int).AddUint64(&wantMax, 1))
			}
			for _, amt := range amts {
				if amt.IsZero() {
					continue
				}
				res := rpcCall[struct {
					AmountOut *big.Int
					Triggered bool
				}](t, c, ep.BlockNumber, ep.Address, "previewRebalance", tIn, tOut, amt.ToBig())
				var q uint256.Int
				if err := sim.engine().quote(in, out, amt, &q); err == nil {
					require.Equal(t, res.AmountOut.String(), q.Dec(), "%s quote %d->%d in=%s", ep.Address, in, out, amt.Dec())
				}
				_, _, err := sim.calc(in, out, amt)
				if !wantMax.IsZero() && amt.Gt(&wantMax) {
					// maxRebalanceAmountIn rounds down, so the chain may still accept a few units above it;
					// the simulator caps at it (the partner's stated limit).
					require.Error(t, err, "%s %d->%d in=%s", ep.Address, in, out, amt.Dec())
				} else if res.AmountOut.Sign() == 0 && res.Triggered {
					// the chain allows a zero-output swap; repo convention rejects it
					require.ErrorIs(t, err, ErrZeroOut)
				} else {
					require.Equal(t, res.Triggered, err == nil, "%s triggered %d->%d in=%s err=%v", ep.Address, in, out, amt.Dec(), err)
				}
				t.Logf("%s %d->%d in=%s out=%s open=%v triggered=%v max=%s", ep.Address[:8], in, out, amt.Dec(), res.AmountOut, open, res.Triggered, wantMax.Dec())
			}
		}
	}
}
