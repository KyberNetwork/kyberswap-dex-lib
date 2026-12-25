package uniswapv3

import (
	"bytes"
	"context"
	"fmt"
	"math/big"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/KyberNetwork/ethrpc"
	"github.com/KyberNetwork/int256"
	"github.com/ethereum/go-ethereum/common"
	ethtypes "github.com/ethereum/go-ethereum/core/types"
	"github.com/goccy/go-json"
	"github.com/holiman/uint256"
	"github.com/samber/lo"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/uniswap/v3/abis"
	tickspkg "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/uniswap/v3/ticks"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/abi"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/bignumber"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/testutil"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/valueobject"
)

// The aerodrome-cl-3 fixtures are of pool 0x01271a205e3f37cbfc9b353170d726060e193c0d (VVV/DIEM,
// tick spacing 100) of Slipstream factory 0xf8f2eB4940CFE7d13603DDDD87f123820Fc061Ef on Base, at
// block 66268545, taken on 2026-12-05:
//
//	pool-66268545.json  the pool as pool-service stored it, read from its pools API. Its 29 ticks
//	                   carry two positions the pool had burnt long before, at [-45600,-45500] and
//	                   [-43900,-43800]; they sum to zero, so nothing in the stored state shows it.
//	node-66268545.json  every request of the update below, and what a public node answered
//
// The source had run without a lens from 2026-04-13 to 2026-11-18, so the pool's ticks were its
// logs' alone, and were never read whole once useLens was on.
//
// The outputs expected below are the pool's own swap at that block: swap() run with
// debug_traceCall on a node forked at it, the tokens replaced by mocks that pay the callback and
// count what the pool pulls.

const (
	aerodromeBlock = 66268545
	vvv            = "0xacfe6019ed1a7dc6f7b508c02d1b04ec88cc21bf"
	diem           = "0xf4d97f2da56e8c3098f3a8d538db630a2606a024"
)

// recordedExchange is one JSON-RPC request a node was sent, and the body it answered.
type recordedExchange struct {
	Method string          `json:"method"`
	Params json.RawMessage `json:"params"`
	Result string          `json:"result"`
}

// blockTag is aerodromeBlock as a block argument of a request.
var blockTag = fmt.Sprintf("0x%x", aerodromeBlock)

// gasProbe is the input of the call that measures the node's eth_call gas cap, made at "latest".
const gasProbe = "0x5a60005260206000f3"

// requestKey of a request's params, no params at all being the same as none, as a recorded
// eth_chainId lacks the field. Every read but the gas probe names its block: one at "latest"
// is not the recorded one.
func requestKey(raw json.RawMessage) string {
	switch string(raw) {
	case "", "null", "[]":
		return ""
	}
	if !bytes.Contains(raw, []byte(gasProbe)) {
		return string(raw)
	}
	return string(bytes.ReplaceAll(raw, []byte(`"latest"`), []byte(`"`+blockTag+`"`)))
}

func readFixture(t *testing.T, name string) []byte {
	t.Helper()
	b, err := os.ReadFile("testdata/aerodrome-cl-3/" + name)
	require.NoError(t, err)
	return b
}

// replayNode is the node forked at aerodromeBlock: it answers each request with what the recorded
// node answered it, a read at "latest" being one at that block. A request that was never recorded
// fails the test.
func replayNode(t *testing.T) *ethrpc.Client {
	t.Helper()
	var recorded []recordedExchange
	require.NoError(t, json.Unmarshal(readFixture(t, "node-66268545.json"), &recorded))
	answers := make(map[string]string, len(recorded))
	for _, e := range recorded {
		answers[e.Method+" "+requestKey(e.Params)] = e.Result
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Method string          `json:"method"`
			Params json.RawMessage `json:"params"`
		}
		if !assert.NoError(t, json.NewDecoder(r.Body).Decode(&req)) {
			return
		}
		answer, ok := answers[req.Method+" "+requestKey(req.Params)]
		if !assert.True(t, ok, "request not recorded: %s %.80s", req.Method, req.Params) {
			http.Error(w, "not recorded", http.StatusInternalServerError)
			return
		}
		_, _ = w.Write([]byte(answer))
	}))
	t.Cleanup(srv.Close)
	return ethrpc.New(srv.URL).SetMulticallContract(testutil.Multicall3)
}

func storedAerodromePool(t *testing.T) entity.Pool {
	t.Helper()
	var p entity.Pool
	require.NoError(t, json.Unmarshal(readFixture(t, "pool-66268545.json"), &p))
	return p
}

// trigger is the batch that updates the pool at the recorded block: an empty log, as the one a
// task without logs carries, and the header of the block.
func trigger(block uint64) pool.GetNewPoolStateParams {
	return pool.GetNewPoolStateParams{
		Logs:         []ethtypes.Log{{BlockNumber: block}},
		BlockHeaders: map[uint64]entity.BlockHeader{block: {Number: big.NewInt(int64(block))}},
	}
}

// quote is what the simulator of p gives for amount of tokenIn.
func quote(t *testing.T, p entity.Pool, tokenIn, tokenOut, amount string) string {
	t.Helper()
	sim, err := NewPoolSimulator(p, valueobject.ChainIDBase)
	require.NoError(t, err)
	out, err := sim.CloneState().(*PoolSimulator).CalcAmountOut(testutil.CalcAmountOutParams{
		TokenAmountIn: pool.TokenAmount{Token: tokenIn, Amount: bignumber.NewBig10(amount)},
		TokenOut:      tokenOut,
	})
	require.NoError(t, err)
	return out.TokenAmountOut.Amount.String()
}

// TestStoredTicksAreReadWholeThroughTheLens: a pool whose ticks logs built and no lens ever read
// gets them replaced by the pool's at the block of the update, and then quotes what the pool pays.
func TestStoredTicksAreReadWholeThroughTheLens(t *testing.T) {
	stored := storedAerodromePool(t)
	assert.True(t, neverReadByLens(stored), "the stored pool has a state no lens ever read")

	tracker, err := NewTracker(&Config{DexID: DexTypeSlipstream, UseLens: true}, replayNode(t), nil)
	require.NoError(t, err)

	// A mint in the block of the update: the snapshot at that block holds it already, so it is not
	// applied on top. Applying it would also read the pool again, which the node was never asked.
	minted := mint(-45600, -45500, 1e18, aerodromeBlock)
	minted.Address = common.HexToAddress(stored.Address)
	param := trigger(aerodromeBlock)
	param.Logs = []ethtypes.Log{minted}

	got, err := tracker.GetNewPoolState(t.Context(), stored, param)
	require.NoError(t, err)

	var extra ExtraTickU256
	require.NoError(t, json.Unmarshal([]byte(got.Extra), &extra))
	assert.EqualValues(t, aerodromeBlock, extra.LensBlock, "read at the block of the update")
	assert.Len(t, extra.Ticks, 25, "the stored 29 ticks minus the two burnt positions")
	for _, burnt := range []int{-45600, -45500, -43900, -43800} {
		assert.NotContains(t, lo.Map(extra.Ticks, func(tk TickU256, _ int) int { return tk.Index }), burnt)
	}
	assert.False(t, neverReadByLens(got), "read once is enough")

	t.Run("wrong today", func(t *testing.T) {
		assert.Equal(t, "12486408831704881", quote(t, stored, vvv, diem, "1000000000000000000"),
			"the stored state quotes 3.2x what the pool pays")
		assert.Equal(t, "3912817394808474", quote(t, got, vvv, diem, "1000000000000000000"))
	})
	t.Run("control", func(t *testing.T) {
		// the other direction never crossed the phantom ticks, so both states quote it right
		assert.Equal(t, "4435742225331445528", quote(t, stored, diem, vvv, "100000000000000000"))
		assert.Equal(t, "4435742225331445528", quote(t, got, diem, vvv, "100000000000000000"))
	})
}

// lensTracker is a tracker with useLens on a chain at block 500 whose pool has the state of
// stateBlockPool's seed. A lens call, deployless so to no address, fails as one a node cannot serve
// does; with none expected it fails the test.
func lensTracker(t *testing.T, lensDown bool) (*Tracker, *testutil.MethodResponder) {
	t.Helper()
	state := testutil.NewMethodResponder(t, abis.UniswapV3PoolABI, abi.Erc20ABI)
	node := testutil.NewNodeStub(t, 1, 500, func(c testutil.NodeCall) ([]byte, error) {
		if c.To == nil {
			assert.True(t, lensDown, "a lens call was not expected")
			return nil, testutil.Revert("no lens")
		}
		ret, _, err := testutil.Multicall(*c.To, c.Data, c.Block, 1, state.Respond)
		return ret, err
	})
	state.Set("liquidity", big.NewInt(1000)).
		Set("slot0", new(big.Int).Lsh(big.NewInt(1), 96), big.NewInt(0), uint16(0), uint16(0), uint16(0), uint32(0), true).
		Set("tickSpacing", big.NewInt(60)).
		Set("fee", big.NewInt(3000)).
		Set("balanceOf", big.NewInt(1e18))
	tracker, err := NewTracker(&Config{UseLens: true}, node.Client(), nil)
	require.NoError(t, err)
	return tracker, state
}

// mint is a Mint of amount on [lower, upper] at block.
func mint(lower, upper, amount, block int64) ethtypes.Log {
	return ethtypes.Log{
		Address:     common.HexToAddress("0x1111111111111111111111111111111111111111"),
		BlockNumber: uint64(block),
		Topics: []common.Hash{mintEventID,
			addrWord(common.HexToAddress("0x2222222222222222222222222222222222222222")), word(lower), word(upper)},
		Data: append(append(append(addrWord(common.Address{}).Bytes(), word(amount).Bytes()...),
			word(0).Bytes()...), word(0).Bytes()...),
	}
}

func batch(l ethtypes.Log) pool.GetNewPoolStateParams {
	return pool.GetNewPoolStateParams{Logs: []ethtypes.Log{l},
		BlockHeaders: map[uint64]entity.BlockHeader{l.BlockNumber: {}}}
}

// TestTicksNeverReadThroughTheLensAreKeptWhenTheLensIsNotRead: when the lens cannot be read, the
// update is the one it was before, the logs applied to the stored ticks, and the pool stays one to
// read whole.
func TestTicksNeverReadThroughTheLensAreKeptWhenTheLensIsNotRead(t *testing.T) {
	tracker, _ := lensTracker(t, true)

	out, err := tracker.GetNewPoolState(t.Context(), stateBlockPool(100, seedExtra), batch(mint(-40, 40, 500, 110)))
	require.NoError(t, err)
	assert.True(t, neverReadByLens(out))

	var extra ExtraTickU256
	require.NoError(t, json.Unmarshal([]byte(out.Extra), &extra))
	assert.Equal(t, []TickU256{
		{Index: -60, LiquidityGross: newU256(1000), LiquidityNet: newI256(1000)},
		{Index: -40, LiquidityGross: newU256(500), LiquidityNet: newI256(500)},
		{Index: 40, LiquidityGross: newU256(500), LiquidityNet: newI256(-500)},
		{Index: 60, LiquidityGross: newU256(1000), LiquidityNet: newI256(-1000)},
	}, extra.Ticks, "the stored ticks with the mint applied to them")
}

// TestTicksReadThroughTheLensAreNotReadAgain: once a lens read the ticks whole, an update makes
// no lens call and applies its logs to them.
func TestTicksReadThroughTheLensAreNotReadAgain(t *testing.T) {
	tracker, _ := lensTracker(t, false)

	read := strings.Replace(seedExtra, `"ticks":[`, `"lensBlock":100,"ticks":[`, 1)
	out, err := tracker.GetNewPoolState(t.Context(), stateBlockPool(100, read),
		batch(mint(-40, 40, 500, 110)))
	require.NoError(t, err)
	assert.False(t, neverReadByLens(out))
	assert.Contains(t, out.Extra, `"lensBlock":100`)
	assert.Contains(t, out.Extra, `"index":-40`)
}

// TestTicksNeverReadThroughTheLensAreNotReadWithoutUseLens: a tracker without useLens never reads
// the lens, and when the guard declines the read the logs are applied to the stored ticks as before.
func TestTicksNeverReadThroughTheLensAreNotReadWithoutUseLens(t *testing.T) {
	expected := []TickU256{
		{Index: -60, LiquidityGross: newU256(1000), LiquidityNet: newI256(1000)},
		{Index: -40, LiquidityGross: newU256(500), LiquidityNet: newI256(500)},
		{Index: 40, LiquidityGross: newU256(500), LiquidityNet: newI256(-500)},
		{Index: 60, LiquidityGross: newU256(1000), LiquidityNet: newI256(-1000)},
	}
	for name, setup := range map[string]func(*Tracker){
		"useLens off": func(tr *Tracker) { tr.config.UseLens = false },
		"guard declines": func(tr *Tracker) {
			_, _ = tr.lensGuard.Try(t.Context(), stateBlockPool(100, seedExtra).Address,
				func(context.Context) error { return nil })
		},
	} {
		t.Run(name, func(t *testing.T) {
			tracker, _ := lensTracker(t, false)
			setup(tracker)

			out, err := tracker.GetNewPoolState(t.Context(), stateBlockPool(100, seedExtra), batch(mint(-40, 40, 500, 110)))
			require.NoError(t, err)
			assert.True(t, neverReadByLens(out))

			var extra ExtraTickU256
			require.NoError(t, json.Unmarshal([]byte(out.Extra), &extra))
			assert.Equal(t, expected, extra.Ticks, "the stored ticks with the mint applied to them")
		})
	}
}

// neverReadByLens: the pool has a state no lens ever read whole.
func neverReadByLens(p entity.Pool) bool {
	hasState, lensBlock := tickspkg.LensState(p)
	return hasState && lensBlock == 0
}

func newU256(v int64) *uint256.Int { return uint256.NewInt(uint64(v)) }

func newI256(v int64) *int256.Int { return int256.NewInt(v) }
