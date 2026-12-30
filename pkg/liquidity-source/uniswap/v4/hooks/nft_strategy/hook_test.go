package nftstrat

import (
	"context"
	"math/big"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/KyberNetwork/ethrpc"
	"github.com/ethereum/go-ethereum/accounts/abi"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/goccy/go-json"
	"github.com/holiman/uint256"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	uniswapv4 "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/uniswap/v4"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/valueobject"
)

// apestrPool is WETH/APESTR at block 26740878. Its factory restricts routers.
const apestrPool = `{"address":"0x5f875bfcaa76bfb9f38193dd406a4c084ad2f3a91689769e9ec95fd7a7d7e8a1","exchange":"uniswap-v4-nftstrat","type":"uniswap-v4","timestamp":1798606619,"reserves":["35085701991092125696","416865844457879012861018112"],"tokens":[{"address":"0xc02aaa39b223fe8d0a0e5c4f27ead9083c756cc2","decimals":18,"swappable":true},{"address":"0x9ebf91b8d6ff68aa05545301a3d0984eaee54a03","decimals":18,"swappable":true}],"extra":"{\"liquidity\":158372218983990412488087,\"sqrtPriceX96\":208543613793108379442868373592451,\"tickSpacing\":60,\"tick\":157519,\"ticks\":[{\"index\":-887220,\"liquidityGross\":158372218983990412488087,\"liquidityNet\":158372218983990412488087},{\"index\":175020,\"liquidityGross\":158372218983990412488087,\"liquidityNet\":-158372218983990412488087}],\"sB\":26740878,\"hX\":{\"dT\":1758466778}}","staticExtra":"{\"0x0\":[true,false],\"fee\":0,\"tS\":60,\"hooks\":\"0xe3c63a9813ac03be0e8618b627cb8170cfa468c4\",\"uR\":\"0x66a9893cc07d91d95644aedd05d03f95e1dba8af\",\"pm2\":\"0x000000000022d473030f116ddee9f6b43ac78ba3\",\"mc3\":\"0xca11bde05977b3631167028862be2a173976ca11\"}","blockNumber":26740878}`

var (
	strategy = common.HexToAddress("0x9ebf91b8d6ff68aa05545301a3d0984eaee54a03")
	factory  = common.HexToAddress("0xa1a196b5be89be04a2c1dc71643689ce013c22e5")
	hookAddr = common.HexToAddress("0xe3C63A9813Ac03BE0e8618B627cb8170cfA468c4")
	executor = common.HexToAddress("0x00000000000000000000000000000000000000ee")
)

func apestrSim(t *testing.T, hookExtra string) *uniswapv4.PoolSimulator {
	var p entity.Pool
	require.NoError(t, json.Unmarshal([]byte(apestrPool), &p))
	var extra map[string]json.RawMessage
	require.NoError(t, json.Unmarshal([]byte(p.Extra), &extra))
	extra["hX"] = json.RawMessage(hookExtra)
	b, err := json.Marshal(extra)
	require.NoError(t, err)
	p.Extra = string(b)
	sim, err := uniswapv4.NewPoolSimulator(p, valueobject.ChainIDEthereum)
	require.NoError(t, err)
	return sim
}

func TestRouterRestrictRefusesBothDirections(t *testing.T) {
	t.Parallel()
	const fa = `"fa":"0xa1a196b5be89be04a2c1dc71643689ce013c22e5"`
	amount := uint256.NewInt(1e15)
	for name, tc := range map[string]struct {
		extra   string
		refused bool
	}{
		"restricted":        {`{"dT":1758466778,` + fa + `,"rR":true}`, true},
		"switched off":      {`{"dT":1758466778,` + fa + `}`, false},
		"stored before fix": {`{"dT":1758466778}`, false},
	} {
		t.Run(name, func(t *testing.T) {
			sim := apestrSim(t, tc.extra)
			tokens := sim.GetTokens()
			for in := range tokens {
				tokenIn, tokenOut := tokens[in], tokens[1-in]
				_, errOut := sim.CalcAmtOut(pool.CalcAmtOutParams{
					TokenAmountIn: pool.TokenAmt{Token: tokenIn, Amount: *amount}, TokenOut: tokenOut})
				_, errIn := sim.CalcAmtIn(pool.CalcAmtInParams{
					TokenAmountOut: pool.TokenAmt{Token: tokenOut, Amount: *amount}, TokenIn: tokenIn})
				if tc.refused {
					assert.ErrorIs(t, errOut, ErrRouterRestricted)
					assert.ErrorIs(t, errIn, ErrRouterRestricted)
				} else {
					assert.NoError(t, errOut)
					assert.NoError(t, errIn)
				}
			}
		})
	}
}

// chain answers the calls Track makes. A nil factory, restrict or listed is a call that reverts.
type chain struct {
	t        *testing.T
	factory  *common.Address
	restrict *bool
	listed   *bool  // whether the factory lists executor
	executor string // Config.Executor
	down     bool
	calls    []string
}

func (c *chain) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if c.down {
		w.WriteHeader(http.StatusServiceUnavailable)
		return
	}
	type call struct {
		Target   common.Address
		CallData []byte
	}
	type result struct {
		Success    bool
		ReturnData []byte
	}
	newType := func(typ string, components ...abi.ArgumentMarshaling) abi.Argument {
		res, err := abi.NewType(typ, "", components)
		require.NoError(c.t, err)
		return abi.Argument{Type: res}
	}
	uintT, boolT, bytes32T := newType("uint256"), newType("bool"), newType("bytes32")
	callsT := newType("tuple[]", abi.ArgumentMarshaling{Name: "target", Type: "address"},
		abi.ArgumentMarshaling{Name: "callData", Type: "bytes"})
	resultsT := newType("tuple[]", abi.ArgumentMarshaling{Name: "success", Type: "bool"},
		abi.ArgumentMarshaling{Name: "returnData", Type: "bytes"})

	var req struct {
		ID     json.RawMessage   `json:"id"`
		Params []json.RawMessage `json:"params"`
	}
	require.NoError(c.t, json.NewDecoder(r.Body).Decode(&req))
	var msg struct{ Data, Input string }
	require.NoError(c.t, json.Unmarshal(req.Params[0], &msg))
	data := hexutil.MustDecode(max(msg.Data, msg.Input))
	args, err := abi.Arguments{boolT, callsT}.Unpack(data[4:])
	require.NoError(c.t, err)

	var results []result
	withBlock := false // only the fee read asks for the block
	for _, cl := range *abi.ConvertType(args[1], new([]call)).(*[]call) {
		var res result
		if m, err := hookABI.MethodById(cl.CallData[:4]); err == nil {
			withBlock = true
			require.Equal(c.t, hookAddr, cl.Target)
			if m.Name == "deploymentBlock" {
				res.Success, res.ReturnData = true, common.BigToHash(big.NewInt(100)).Bytes()
			}
		} else {
			m, err := strategyABI.MethodById(cl.CallData[:4])
			require.NoError(c.t, err)
			c.calls = append(c.calls, m.Name)
			switch {
			case m.Name == "factory" && c.factory != nil:
				require.Equal(c.t, strategy, cl.Target)
				res.Success, res.ReturnData = true, common.LeftPadBytes(c.factory[:], 32)
			case m.Name == "routerRestrict" && c.restrict != nil:
				require.Equal(c.t, *c.factory, cl.Target)
				out, err := m.Outputs.Pack(*c.restrict)
				require.NoError(c.t, err)
				res.Success, res.ReturnData = true, out
			case m.Name == "listOfRouters" && c.listed != nil:
				require.Equal(c.t, *c.factory, cl.Target)
				in, err := m.Inputs.Unpack(cl.CallData[4:])
				require.NoError(c.t, err)
				require.Equal(c.t, executor, in[0])
				out, err := m.Outputs.Pack(*c.listed)
				require.NoError(c.t, err)
				res.Success, res.ReturnData = true, out
			}
		}
		results = append(results, res)
	}
	var out []byte
	if withBlock {
		out, err = abi.Arguments{uintT, bytes32T, resultsT}.Pack(big.NewInt(200), [32]byte{}, results)
	} else {
		out, err = abi.Arguments{resultsT}.Pack(results)
	}
	require.NoError(c.t, err)
	require.NoError(c.t, json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": hexutil.Encode(out)}))
}

// track runs one refresh from the stored hook extra, as the pool tracker does.
func (c *chain) track(stored json.RawMessage) (json.RawMessage, error) {
	srv := httptest.NewServer(c)
	defer srv.Close()
	var p entity.Pool
	require.NoError(c.t, json.Unmarshal([]byte(apestrPool), &p))
	param := &uniswapv4.HookParam{Cfg: &uniswapv4.Config{Executor: c.executor}, RpcClient: ethrpc.New(srv.URL),
		Pool: &p, HookExtra: uniswapv4.HookExtra(stored)}
	hook, ok := uniswapv4.GetHook(hookAddr, param)
	require.True(c.t, ok)
	c.calls = nil
	return hook.Track(context.Background(), param)
}

func (c *chain) mustTrack(stored json.RawMessage) (Hook, json.RawMessage) {
	raw, err := c.track(stored)
	require.NoError(c.t, err)
	var h Hook
	require.NoError(c.t, json.Unmarshal(raw, &h))
	return h, raw
}

func TestTrackFollowsRouterRestrict(t *testing.T) {
	t.Parallel()
	on, off := true, false
	c := &chain{t: t, factory: &factory, restrict: &on}

	// a pool stored before this field existed keeps its fee data and picks the restriction up
	h, raw := c.mustTrack(json.RawMessage(`{"dT":1758466778}`))
	assert.True(t, h.RouterRestrict)
	assert.Equal(t, int64(1758466778), h.DeploymentTime)
	assert.Equal(t, []string{"factory", "routerRestrict"}, c.calls)

	// a failed read fails the refresh, so the stored state stays
	c.down = true
	_, err := c.track(raw)
	require.Error(t, err)
	c.down = false

	// the factory owner lifts the restriction, then restores it
	c.restrict = &off
	h, raw = c.mustTrack(raw)
	assert.False(t, h.RouterRestrict)
	assert.Equal(t, []string{"routerRestrict"}, c.calls)
	c.restrict = &on
	h, raw = c.mustTrack(raw)
	assert.True(t, h.RouterRestrict)

	// one reverted read of a factory known to have the switch doesn't lift it
	c.restrict = nil
	h, _ = c.mustTrack(raw)
	assert.True(t, h.RouterRestrict)
	assert.Equal(t, factory, *h.Factory)

	// a new pool reads the fee data too
	c.restrict = &on
	h, _ = c.mustTrack(nil)
	assert.True(t, h.RouterRestrict)
	assert.NotZero(t, h.DeploymentTime)
}

func TestTrackFollowsExecutorListing(t *testing.T) {
	t.Parallel()
	on, off := true, false
	c := &chain{t: t, factory: &factory, restrict: &on, listed: &off, executor: executor.Hex()}

	h, raw := c.mustTrack(json.RawMessage(`{}`))
	assert.True(t, h.RouterRestrict)
	assert.Equal(t, []string{"factory", "routerRestrict", "listOfRouters"}, c.calls)

	// the factory owner lists the executor, then removes it
	c.listed = &on
	h, raw = c.mustTrack(raw)
	assert.False(t, h.RouterRestrict)
	c.listed = &off
	h, raw = c.mustTrack(raw)
	assert.True(t, h.RouterRestrict)

	// an executor the factory can't be asked about counts as not listed
	c.listed = nil
	h, raw = c.mustTrack(raw)
	assert.True(t, h.RouterRestrict)

	// without the restriction the list doesn't matter
	c.restrict, c.listed = &off, &off
	h, _ = c.mustTrack(raw)
	assert.False(t, h.RouterRestrict)
}

func TestTrackAsksUnrestrictableTokensOnce(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]*chain{
		"no factory":                 {t: t},
		"factory without the switch": {t: t, factory: &factory},
	} {
		t.Run(name, func(t *testing.T) {
			c.t = t
			h, raw := c.mustTrack(json.RawMessage(`{}`))
			assert.False(t, h.RouterRestrict)
			_, again := c.mustTrack(raw)
			assert.Empty(t, c.calls)
			assert.JSONEq(t, string(raw), string(again))
		})
	}
}
