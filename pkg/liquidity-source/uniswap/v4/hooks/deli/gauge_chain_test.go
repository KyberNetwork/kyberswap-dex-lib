package deli

import (
	"encoding/json"
	"errors"
	"math/big"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/KyberNetwork/ethrpc"
	"github.com/ethereum/go-ethereum/accounts/abi"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/ethclient/gethclient"
	"github.com/holiman/uint256"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	uniswapv3 "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/uniswap/v3"
	uniswapv4 "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/uniswap/v4"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
)

// testdata/gauges.json is Base state at one block: pools on DeliHook, the non-zero storage words of their two
// gauges, and V4Quoter exact-input results. A quote with hops > 1 goes back and forth through the same pool in one
// call, so later hops see the gauges the earlier ones left. "out" is the amount, or the hook's revert.
type chainFixture struct {
	Block   int64                        `json:"block"`
	Gauges  map[string][2]string         `json:"gauges"`
	Storage map[string]map[string]string `json:"storage"`
	Pools   []chainPool                  `json:"pools"`
}

type chainPool struct {
	Address      string           `json:"address"`
	Hook         string           `json:"hook"`
	Tokens       [2][2]any        `json:"tokens"`
	TickSpacing  int              `json:"tickSpacing"`
	LpFee        int              `json:"lpFee"`
	Tick         int              `json:"tick"`
	SqrtPriceX96 json.Number      `json:"sqrtPriceX96"`
	Liquidity    json.Number      `json:"liquidity"`
	Ticks        []map[string]any `json:"ticks"`
	Quotes       []chainQuote     `json:"quotes"`
}

type chainQuote struct {
	ZeroForOne bool   `json:"zfo"`
	Hops       int    `json:"hops"`
	In         string `json:"in"`
	Out        string `json:"out"`
}

func loadChainFixture(t *testing.T) chainFixture {
	t.Helper()
	data, err := os.ReadFile("testdata/gauges.json")
	require.NoError(t, err)
	var f chainFixture
	require.NoError(t, json.Unmarshal(data, &f))
	require.NotEmpty(t, f.Pools)
	return f
}

func (f chainFixture) pool(t *testing.T, prefix string) chainPool {
	t.Helper()
	for _, p := range f.Pools {
		if strings.HasPrefix(p.Address, prefix) {
			return p
		}
	}
	require.Fail(t, "no pool "+prefix)
	return chainPool{}
}

func (p chainPool) token(i int) string { return p.Tokens[i][0].(string) }

func (p chainPool) entity(t *testing.T, hookExtra string) entity.Pool {
	t.Helper()
	ticks := make([]map[string]any, 0, len(p.Ticks))
	for _, tick := range p.Ticks {
		ticks = append(ticks, map[string]any{"index": tick["index"],
			"liquidityGross": json.Number(tick["gross"].(string)), "liquidityNet": json.Number(tick["net"].(string))})
	}
	fields := map[string]any{"liquidity": p.Liquidity, "sqrtPriceX96": p.SqrtPriceX96,
		"tickSpacing": p.TickSpacing, "tick": p.Tick, "ticks": ticks}
	if hookExtra != "" {
		fields["hX"] = json.RawMessage(hookExtra)
	}
	extra, err := json.Marshal(fields)
	require.NoError(t, err)
	static, err := json.Marshal(map[string]any{"0x0": []bool{false, false}, "fee": 8388608, "tS": p.TickSpacing,
		"hooks": p.Hook})
	require.NoError(t, err)
	const plenty = "1000000000000000000000000000000000000"
	return entity.Pool{Address: p.Address, SwapFee: float64(p.LpFee), Exchange: "uniswap-v4-deli", Type: "uniswap-v4",
		Reserves: entity.PoolReserves{plenty, plenty},
		Tokens: []*entity.PoolToken{{Address: p.token(0), Decimals: uint8(p.Tokens[0][1].(float64)), Swappable: true},
			{Address: p.token(1), Decimals: uint8(p.Tokens[1][1].(float64)), Swappable: true}},
		Extra: string(extra), StaticExtra: string(static)}
}

func (p chainPool) sim(t *testing.T, hookExtra string) *uniswapv4.PoolSimulator {
	t.Helper()
	sim, err := uniswapv4.NewPoolSimulator(p.entity(t, hookExtra), 8453)
	require.NoError(t, err)
	return sim
}

// swap quotes an exact-input swap and, when it is allowed, applies it.
func (p chainPool) swap(sim pool.IPoolSim, zeroForOne bool, amount *uint256.Int) (*uint256.Int, error) {
	in, out := p.token(1), p.token(0)
	if zeroForOne {
		in, out = out, in
	}
	tokenIn := pool.TokenAmt{Token: in, Amount: *amount}
	res, err := sim.CalcAmtOut(pool.CalcAmtOutParams{TokenAmountIn: tokenIn, TokenOut: out})
	if err != nil {
		return nil, err
	}
	amountOut := new(uint256.Int).Set(&res.TokenAmountOut.Amount)
	sim.UpdateState(pool.UpdateStateParams{TokenAmountIn: tokenIn, TokenAmountOut: *res.TokenAmountOut,
		SwapInfo: res.SwapInfo})
	return amountOut, nil
}

func (p chainPool) run(sim pool.IPoolSim, q chainQuote) (amount *uint256.Int, err error) {
	amount, sim = uint256.MustFromDecimal(q.In), sim.CloneState()
	for hop := range q.Hops {
		if amount, err = p.swap(sim, q.ZeroForOne == (hop%2 == 0), amount); err != nil {
			return nil, err
		}
	}
	return amount, nil
}

// Every tracked pool answers as the V4Quoter does: the same amount, or an error where the hook reverts.
func TestGauges_MatchQuoter(t *testing.T) {
	t.Parallel()
	f := loadChainFixture(t)
	for _, p := range f.Pools {
		hookExtra := track(t, newFakeNode(f), f, p, "", nil)
		if len(p.Ticks) == 0 { // an empty pool has no simulator
			_, err := uniswapv4.NewPoolSimulator(p.entity(t, hookExtra), 8453)
			assert.Error(t, err)
			continue
		}
		sim := p.sim(t, hookExtra)
		for _, q := range p.Quotes {
			got, err := p.run(sim, q)
			switch q.Out {
			case "overflow":
				// The v3 math refuses a quote worth nothing before the hook is asked.
				assert.True(t, errors.Is(err, ErrGaugeLiquidity) || errors.Is(err, uniswapv3.ErrZeroAmount),
					"%s %+v: got %v %v", p.Address, q, got, err)
			case "slippage":
				// The v3 math refuses these partial fills before the hook is asked.
				assert.Error(t, err, "%s %+v: got %v", p.Address, q, got)
			case "negative":
				// The fee, taken at the pre-swap price, exceeds the output: the Quoter wraps it, or cannot
				// transfer it, or fails in a later hop.
				assert.Error(t, err, "%s %+v: got %v", p.Address, q, got)
			default:
				if errors.Is(err, uniswapv3.ErrZeroAmount) && len(q.Out) <= 1 {
					continue
				}
				if assert.NoError(t, err, "%s %+v", p.Address, q) {
					assert.Equal(t, q.Out, got.String(), "%s %+v", p.Address, q)
				}
			}
		}
	}
}

// fakeNode serves the fixture's storage (absent words are zero) and the hooks' gauge getters.
type fakeNode struct {
	storage  map[string]map[string]string
	gauges   map[string][2]string
	failRead bool
	block    string
	http     atomic.Int32
}

func newFakeNode(f chainFixture) *fakeNode {
	storage := make(map[string]map[string]string, len(f.Storage))
	for gauge, words := range f.Storage {
		gauge = strings.ToLower(gauge)
		storage[gauge] = make(map[string]string, len(words))
		for slot, word := range words {
			storage[gauge][slot] = word
		}
	}
	return &fakeNode{storage: storage, gauges: f.Gauges, block: "0x" + big.NewInt(f.Block).Text(16)}
}

func (n *fakeNode) set(gauge, slot, word common.Hash) {
	n.storage[strings.ToLower(common.BytesToAddress(gauge[:]).Hex())][slot.Hex()] = word.Hex()
}

// ethCall answers the multicall that reads a hook's two gauges.
func (n *fakeNode) ethCall(t *testing.T, raw json.RawMessage) (string, bool) {
	var call struct {
		To    string `json:"to"`
		Data  string `json:"data"`
		Input string `json:"input"`
	}
	if json.Unmarshal(raw, &call) != nil {
		return "", false
	}
	data := call.Input + call.Data
	for hook, pair := range n.gauges {
		if !strings.Contains(strings.ToLower(data), strings.TrimPrefix(hook, "0x")) {
			continue
		}
		bytesArray, _ := abi.NewType("bytes[]", "", nil)
		uint256Type, _ := abi.NewType("uint256", "", nil)
		block, _ := new(big.Int).SetString(n.block[2:], 16)
		out, err := abi.Arguments{{Type: uint256Type}, {Type: bytesArray}}.Pack(block, [][]byte{
			common.HexToHash(pair[0]).Bytes(), common.HexToHash(pair[1]).Bytes()})
		require.NoError(t, err)
		return "0x" + common.Bytes2Hex(out), true
	}
	return "", false
}

func (n *fakeNode) client(t *testing.T) *ethrpc.Client {
	t.Helper()
	type request struct {
		ID     json.RawMessage   `json:"id"`
		Method string            `json:"method"`
		Params []json.RawMessage `json:"params"`
	}
	answer := func(r request) map[string]any {
		resp := map[string]any{"jsonrpc": "2.0", "id": r.ID}
		fail := func() map[string]any {
			resp["error"] = map[string]any{"code": -32000, "message": "unavailable"}
			return resp
		}
		var block string
		_ = json.Unmarshal(r.Params[len(r.Params)-1], &block)
		if block != n.block {
			return fail()
		}
		switch r.Method {
		case "eth_call":
			result, ok := n.ethCall(t, r.Params[0])
			if !ok {
				return fail()
			}
			resp["result"] = result
		case "eth_getStorageAt":
			var gauge, slot string
			_ = json.Unmarshal(r.Params[0], &gauge)
			_ = json.Unmarshal(r.Params[1], &slot)
			if n.failRead {
				return fail()
			}
			if resp["result"] = n.storage[strings.ToLower(gauge)][slot]; resp["result"] == "" {
				resp["result"] = common.Hash{}.Hex()
			}
		default:
			return fail()
		}
		return resp
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		n.http.Add(1)
		var raw json.RawMessage
		_ = json.NewDecoder(req.Body).Decode(&raw)
		w.Header().Set("Content-Type", "application/json")
		if strings.HasPrefix(string(raw), "[") {
			var batch []request
			_ = json.Unmarshal(raw, &batch)
			out := make([]map[string]any, len(batch))
			for i, r := range batch {
				out[i] = answer(r)
			}
			_ = json.NewEncoder(w).Encode(out)
			return
		}
		var single request
		_ = json.Unmarshal(raw, &single)
		_ = json.NewEncoder(w).Encode(answer(single))
	}))
	t.Cleanup(server.Close)
	return ethrpc.New(server.URL).SetMulticallContract(common.HexToAddress("0xca11bde05977b3631167028862be2a173976ca11"))
}

func track(t *testing.T, n *fakeNode, f chainFixture, p chainPool, stored string,
	overrides map[common.Address]gethclient.OverrideAccount) string {
	t.Helper()
	ent := p.entity(t, stored)
	param := &uniswapv4.HookParam{RpcClient: n.client(t), Pool: &ent, HookExtra: uniswapv4.HookExtra(stored),
		BlockNumber: big.NewInt(f.Block), Overrides: overrides}
	hook, ok := uniswapv4.GetHook(common.HexToAddress(p.Hook), param)
	require.True(t, ok)
	got, err := hook.Track(ctx, param)
	require.NoError(t, err)
	return string(got)
}

// A quote leaves the gauges at its final price for UpdateBalance, and moves none itself.
func TestGauges_QuoteCarriesNextState(t *testing.T) {
	t.Parallel()
	f := loadChainFixture(t)
	p := f.pool(t, "0x02aaacb8")
	sim := p.sim(t, track(t, newFakeNode(f), f, p, "", nil))
	quote := func() gauges {
		res, err := sim.CalcAmtOut(pool.CalcAmtOutParams{TokenOut: p.token(1),
			TokenAmountIn: pool.TokenAmt{Token: p.token(0), Amount: *uint256.MustFromDecimal("100000000000000000000")}})
		require.NoError(t, err)
		return res.SwapInfo.(uniswapv4.SwapInfo).HookSwapInfo.(*swapInfo).gauges
	}
	first := quote()
	require.Len(t, first, 2)
	for _, g := range first {
		assert.Less(t, g.Tick, p.Tick)
	}
	assert.Equal(t, first, quote())
}
