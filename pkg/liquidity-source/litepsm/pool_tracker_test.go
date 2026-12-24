package litepsm

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/testutil"

	"github.com/KyberNetwork/ethrpc"
	gethabi "github.com/ethereum/go-ethereum/accounts/abi"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/goccy/go-json"
	"github.com/holiman/uint256"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	sourcePool "github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/abi"
	big256 "github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/big256"
)

const aggregateABI = `[{"name":"aggregate","type":"function","stateMutability":"nonpayable",
"inputs":[{"name":"calls","type":"tuple[]","components":[{"name":"target","type":"address"},
{"name":"callData","type":"bytes"}]}],"outputs":[{"name":"blockNumber","type":"uint256"},
{"name":"returnData","type":"bytes[]"}]}]`

var (
	bscPsm      = common.HexToAddress("0x939d3fb56cd12d68caa1125cc57a8d2391f7ee29")
	bscUsddJoin = common.HexToAddress("0x6b00039d76795fd59baf17e0c9c6d87011e7edac")
	bscGemJoin  = common.HexToAddress("0xe229fda620b8a9b98ef184830ee3063f0f86b790")
	bscVat      = common.HexToAddress("0x41f1402ab4d900115d1f16a14a3cf4bdf2f2705c")
	usdtAddr    = common.HexToAddress(usdt)
	bscPsmIlk   = common.HexToHash("0x50534d2d555344542d4100000000000000000000000000000000000000000000")
)

// bscPsmState is the Vat at block 138100735 behind usddPsmVat in usdd_psm_test.go.
var bscPsmState = struct {
	joinBal, ink, ilkArt, debt, line *big.Int
}{
	amountBig("1707367171985377788200214000000000000000000000000000"),
	amountBig("10858845579392897400908462"),
	amountBig("10858845579392897400908462"),
	amountBig("11881048457295046413089113358278261321483598083486991"),
	amountBig("200000000000000000000000000000000000000000000000000000"),
}

// usddPsmChain answers eth_call for the bsc UsddPsm, its joins and its Vat at block 138100735, by what each call
// asks: a mapping read for another key returns 0, as on chain, and a view on the wrong contract is no call. It
// records every call with the block its request was made at.
type usddPsmChain struct {
	t       *testing.T
	gemLive *big.Int // gemJoin.live()
	calls   []string
	blocks  []string
	tracker *PoolTracker
}

// newUsddPsmChain serves the chain behind an ethrpc client; the config is keyed in checksummed case.
func newUsddPsmChain(t *testing.T, gemLive *big.Int, isUsddPsm bool) *usddPsmChain {
	t.Helper()
	c := &usddPsmChain{t: t, gemLive: gemLive}
	srv := httptest.NewServer(c)
	t.Cleanup(srv.Close)
	c.tracker = NewPoolTracker(&Config{DexID: DexTypeLitePSM, PSMs: map[string]PSMConfig{
		bscPsm.String(): {DaiSelector: 0x0c30bc02, IsMint: true, IsUsddPsm: isUsddPsm},
	}}, ethrpc.New(srv.URL).SetMulticallContract(common.HexToAddress("0xca11bde05977b3631167028862be2a173976ca11")))
	return c
}

var _ http.Handler = (*usddPsmChain)(nil)

func (c *usddPsmChain) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	var req struct {
		ID     json.RawMessage   `json:"id"`
		Method string            `json:"method"`
		Params []json.RawMessage `json:"params"`
	}
	var result any
	err := json.Unmarshal(body, &req)
	switch {
	case err != nil || req.Method != "eth_call" || len(req.Params) < 2:
		err = errors.New("only eth_call")
	default:
		var call struct {
			Input string `json:"input"`
		}
		if err = json.Unmarshal(req.Params[0], &call); err == nil {
			result, err = c.aggregate(common.FromHex(call.Input))
		}
		var block string
		_ = json.Unmarshal(req.Params[1], &block)
		c.blocks = append(c.blocks, block)
	}
	resp := map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": result}
	if err != nil {
		resp["error"] = map[string]any{"code": -32000, "message": err.Error()}
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(resp)
}

// aggregate answers a multicall aggregate: every call's return data, in order, at block 138100735.
func (c *usddPsmChain) aggregate(data []byte) (any, error) {
	mc, err := gethabi.JSON(strings.NewReader(aggregateABI))
	if err != nil {
		return nil, err
	}
	id := mc.Methods["aggregate"].ID
	if len(data) < 4 || !bytes.Equal(data[:4], id) {
		return nil, fmt.Errorf("not an aggregate")
	}
	args, err := mc.Methods["aggregate"].Inputs.Unpack(data[4:])
	if err != nil {
		return nil, err
	}
	calls, ok := args[0].([]struct {
		Target   common.Address `json:"target"`
		CallData []byte         `json:"callData"`
	})
	if !ok {
		return nil, fmt.Errorf("not calls")
	}
	returnData := make([][]byte, len(calls))
	for i, call := range calls {
		if returnData[i], err = c.view(call.Target, call.CallData); err != nil {
			return nil, err
		}
	}
	out, err := mc.Methods["aggregate"].Outputs.Pack(big.NewInt(138100735), returnData)
	if err != nil {
		return nil, err
	}
	return hexutil.Encode(out), nil
}

func (c *usddPsmChain) view(target common.Address, data []byte) ([]byte, error) {
	if len(data) < 4 {
		return nil, fmt.Errorf("no selector")
	}
	method, m := "balanceOf", abi.Erc20ABI.Methods["balanceOf"]
	if !bytes.Equal(m.ID, data[:4]) {
		method, m = "", gethabi.Method{}
		for name, candidate := range LitePSMABI.Methods {
			if bytes.Equal(candidate.ID, data[:4]) {
				method, m = name, candidate
				break
			}
		}
		if m.ID == nil {
			return nil, fmt.Errorf("unknown selector on %s", target)
		}
	}
	args, err := m.Inputs.Unpack(data[4:])
	if err != nil {
		return nil, err
	}
	return c.answer(target, method, m, args)
}

func (c *usddPsmChain) answer(target common.Address, method string, m gethabi.Method, args []any) ([]byte, error) {
	c.calls = append(c.calls, target.String()+":"+method)
	owner := map[string]common.Address{
		litePSMMethodTIn: bscPsm, litePSMMethodTOut: bscPsm, litePSMMethodSellEnabled: bscPsm,
		litePSMMethodBuyEnabled: bscPsm, litePSMMethodUsddJoin: bscPsm, litePSMMethodVat: bscPsm,
		litePSMMethodIlk: bscPsm, litePSMMethodLive: target, litePSMMethodUsdd: bscVat,
		litePSMMethodUrns: bscVat, litePSMMethodIlks: bscVat, litePSMMethodDebt: bscVat,
		litePSMMethodLine: bscVat, "balanceOf": usdtAddr,
	}[method]
	if target != owner {
		return nil, fmt.Errorf("%s is not called on %s", method, target)
	}
	pack := func(values ...any) ([]byte, error) { return m.Outputs.Pack(values...) }
	isIlk := func(ilk [32]byte) bool { return bytes.Equal(ilk[:], bscPsmIlk[:]) }

	switch method {
	case litePSMMethodTIn, litePSMMethodTOut:
		return pack(big.NewInt(0))
	case litePSMMethodSellEnabled, litePSMMethodBuyEnabled:
		return pack(big.NewInt(1))
	case litePSMMethodUsddJoin:
		return pack(bscUsddJoin)
	case litePSMMethodVat:
		return pack(bscVat)
	case litePSMMethodIlk:
		return pack([32]byte(bscPsmIlk))
	case litePSMMethodLive:
		switch target {
		case bscUsddJoin, bscVat:
			return pack(big.NewInt(1))
		case bscGemJoin:
			return pack(c.gemLive)
		}
	case litePSMMethodUsdd:
		balances := map[common.Address]*big.Int{bscUsddJoin: bscPsmState.joinBal, bscPsm: big.NewInt(0)}
		return pack(balances[args[0].(common.Address)])
	case litePSMMethodUrns:
		if isIlk(args[0].([32]byte)) && args[1].(common.Address) == bscPsm {
			return pack(bscPsmState.ink, bscPsmState.ink)
		}
		return pack(big.NewInt(0), big.NewInt(0))
	case litePSMMethodIlks:
		if isIlk(args[0].([32]byte)) {
			return pack(bscPsmState.ilkArt, big256.TenPow(27).ToBig(), big256.TenPow(27).ToBig(), bscPsmState.line, big.NewInt(0))
		}
		return pack(big.NewInt(0), big.NewInt(0), big.NewInt(0), big.NewInt(0), big.NewInt(0))
	case litePSMMethodDebt:
		return pack(bscPsmState.debt)
	case litePSMMethodLine:
		return pack(bscPsmState.line)
	case "balanceOf":
		return pack(amountBig("10858845582442897400908462"))
	}
	return nil, fmt.Errorf("no answer for %s", method)
}

// track runs the tracker on the pool as pool-service holds it: listed before this change, so StaticExtra has
// no vat data.
func (c *usddPsmChain) track(t *testing.T, staticExtra string) (entity.Pool, error) {
	t.Helper()
	p := entity.Pool{
		Address:  strings.ToLower(bscPsm.String()), // pool-service stores the lister's lowercased address
		Exchange: DexTypeLitePSM,
		Type:     DexTypeLitePSM,
		Reserves: entity.PoolReserves{"0", "0"},
		Tokens: []*entity.PoolToken{
			{Address: usdd, Decimals: 18},
			{Address: usdt, Decimals: 18},
		},
		StaticExtra: staticExtra,
	}
	return c.tracker.GetNewPoolState(context.Background(), p, sourcePool.GetNewPoolStateParams{})
}

// A psm configured as vat-based is tracked with the Vat its swaps are bounded by, from the psm's own views:
// round 1 reads the ilk, vat and usddJoin; round 2 reads the Vat at the block of round 1.
func TestPoolTracker_UsddPsmVatState(t *testing.T) {
	for name, gemLive := range map[string]*big.Int{"live gem join": big.NewInt(1), "caged gem join": big.NewInt(0)} {
		t.Run(name, func(t *testing.T) {
			c := newUsddPsmChain(t, gemLive, true)
			got, err := c.track(t, `{"mint":true,"gJ":"0xe229fda620b8a9b98ef184830ee3063f0f86b790"}`)
			require.NoError(t, err)

			assert.Equal(t, uint64(138100735), got.BlockNumber)
			assert.Equal(t, entity.PoolReserves{"1000000000000000000000000000", "10858845582442897400908462"}, got.Reserves)

			var extra Extra
			require.NoError(t, json.Unmarshal([]byte(got.Extra), &extra))
			require.NotNil(t, extra.Vat)
			expected := map[string]*uint256.Int{
				"jb":    uint256.MustFromDecimal("1707367171985377788200214000000000000000000000000000"),
				"pb":    new(uint256.Int),
				"ink":   uint256.MustFromDecimal("10858845579392897400908462"),
				"art":   uint256.MustFromDecimal("10858845579392897400908462"),
				"iArt":  uint256.MustFromDecimal("10858845579392897400908462"),
				"rate":  big256.TenPow(27),
				"spot":  big256.TenPow(27),
				"line":  uint256.MustFromDecimal("200000000000000000000000000000000000000000000000000000"),
				"dust":  new(uint256.Int),
				"debt":  uint256.MustFromDecimal("11881048457295046413089113358278261321483598083486991"),
				"vLine": uint256.MustFromDecimal("200000000000000000000000000000000000000000000000000000"),
			}
			var raw map[string]json.RawMessage
			require.NoError(t, json.Unmarshal([]byte(got.Extra), &raw))
			var vatRaw map[string]json.RawMessage
			require.NoError(t, json.Unmarshal(raw["vat"], &vatRaw))
			for key, want := range expected {
				var gotValue uint256.Int
				require.NoError(t, json.Unmarshal(vatRaw[key], &gotValue), key)
				assert.Equal(t, 0, gotValue.Cmp(want), key)
			}
			assert.True(t, extra.Vat.SellEnabled)
			assert.True(t, extra.Vat.BuyEnabled)
			assert.Equal(t, gemLive.Sign() > 0, extra.Vat.GemLive)
			assert.True(t, extra.Vat.UsddLive)
			assert.True(t, extra.Vat.VatLive)

			assert.Equal(t, []string{
				// round 1: today's calls and the views that need no address of the same round
				bscPsm.String() + ":" + litePSMMethodTIn,
				bscPsm.String() + ":" + litePSMMethodTOut,
				usdtAddr.String() + ":balanceOf",
				bscPsm.String() + ":" + litePSMMethodSellEnabled,
				bscPsm.String() + ":" + litePSMMethodBuyEnabled,
				bscPsm.String() + ":" + litePSMMethodUsddJoin,
				bscPsm.String() + ":" + litePSMMethodVat,
				bscPsm.String() + ":" + litePSMMethodIlk,
				bscGemJoin.String() + ":" + litePSMMethodLive,
				// round 2, at the block of round 1
				bscUsddJoin.String() + ":" + litePSMMethodLive,
				bscVat.String() + ":" + litePSMMethodLive,
				bscVat.String() + ":" + litePSMMethodUsdd,
				bscVat.String() + ":" + litePSMMethodUsdd,
				bscVat.String() + ":" + litePSMMethodUrns,
				bscVat.String() + ":" + litePSMMethodIlks,
				bscVat.String() + ":" + litePSMMethodDebt,
				bscVat.String() + ":" + litePSMMethodLine,
			}, c.calls)
			assert.Equal(t, []string{"latest", hexutil.EncodeBig(big.NewInt(138100735))}, c.blocks)

			// the tracked pool quotes what the chain does at this state: the join's balance, not more
			p, err := NewPoolSimulator(got)
			require.NoError(t, err)
			joinWad := amountBig("1707367171985377788200214")
			res, err := testutil.LegacySim{IPoolSim: p}.CalcAmountOut(sourcePool.CalcAmountOutParams{
				TokenAmountIn: sourcePool.TokenAmount{Token: usdd, Amount: joinWad},
				TokenOut:      usdt,
			})
			require.NoError(t, err)
			assert.Equal(t, joinWad, res.TokenAmountOut.Amount)
			_, err = testutil.LegacySim{IPoolSim: p}.CalcAmountOut(sourcePool.CalcAmountOutParams{
				TokenAmountIn: sourcePool.TokenAmount{Token: usdd, Amount: new(big.Int).Add(joinWad, big.NewInt(1))},
				TokenOut:      usdt,
			})
			require.ErrorIs(t, err, ErrInsufficientDAIBalance)
		})
	}
}

// A psm not configured as vat-based (the eth LitePSMs, whose usddJoin() reverts) keeps today's calls and output.
func TestPoolTracker_PsmWithoutVat(t *testing.T) {
	c := newUsddPsmChain(t, big.NewInt(1), false)
	got, err := c.track(t, `{"mint":true,"gJ":"0xe229fda620b8a9b98ef184830ee3063f0f86b790"}`)
	require.NoError(t, err)

	assert.Equal(t, uint64(138100735), got.BlockNumber)
	assert.Equal(t, entity.PoolReserves{"1000000000000000000000000000", "10858845582442897400908462"}, got.Reserves)
	assert.Equal(t, []string{
		bscPsm.String() + ":" + litePSMMethodTIn,
		bscPsm.String() + ":" + litePSMMethodTOut,
		usdtAddr.String() + ":balanceOf",
	}, c.calls)
	assert.Equal(t, []string{"latest"}, c.blocks)
	var extra Extra
	require.NoError(t, json.Unmarshal([]byte(got.Extra), &extra))
	assert.Nil(t, extra.Vat)
	assert.Equal(t, Extra{}, extra)
}
