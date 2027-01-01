package efficientprop

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"math/big"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/KyberNetwork/ethrpc"
	"github.com/ethereum/go-ethereum/accounts/abi"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/ethereum/go-ethereum/ethclient"
	"github.com/ethereum/go-ethereum/rpc"

	abiutil "github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/abi"
)

var multicall3 = common.HexToAddress("0xcA11bde05977b3631167028862bE2a173976CA11")

// multicallABI holds the Multicall3 methods ethrpc sends.
var multicallABI = func() abi.ABI {
	const calls = `{"name":"calls","type":"tuple[]","components":[{"name":"target","type":"address"},` +
		`{"name":"callData","type":"bytes"}]}`
	const results = `{"name":"returnData","type":"tuple[]","components":[{"name":"success","type":"bool"},` +
		`{"name":"returnData","type":"bytes"}]}`
	a, err := abi.JSON(strings.NewReader(`[
{"name":"aggregate","type":"function","inputs":[` + calls + `],
 "outputs":[{"name":"blockNumber","type":"uint256"},{"name":"returnData","type":"bytes[]"}]},
{"name":"tryAggregate","type":"function","inputs":[{"name":"requireSuccess","type":"bool"},` + calls + `],
 "outputs":[` + results + `]},
{"name":"tryBlockAndAggregate","type":"function","inputs":[{"name":"requireSuccess","type":"bool"},` + calls + `],
 "outputs":[{"name":"blockNumber","type":"uint256"},{"name":"blockHash","type":"bytes32"},` + results + `]}]`))
	if err != nil {
		panic(err)
	}
	return a
}()

type innerCall struct {
	Target   common.Address
	CallData []byte
}

type innerResult struct {
	Success    bool
	ReturnData []byte
}

// sent is one call the node answered (a multicall's calls each), with its block tag, whether the eth_call carrying
// it stated a gas price, the block time and number it ran at (the head's, or a block override's), the sub-second
// BaseTime stores in it, where a state override set it (-1: none), the sub-second a block override's prevRandao set
// (-1: none), and the call's state override (nil: none).
type sent struct {
	to       common.Address
	data     []byte
	tag      string
	gasPrice bool
	at       uint64
	number   uint64
	sub      int64
	randao   int64
	state    stateDiffs
}

// stateDiffs is an eth_call's state override, each account's stateDiff.
type stateDiffs map[common.Address]map[common.Hash]common.Hash

// node is a chain at one block behind JSON-RPC: single and batched requests, eth_call (Multicall3's aggregates
// answered call by call, at the head's time and number or a block override's), eth_getCode, eth_getStorageAt and
// eth_blockNumber. respond answers a call at a block time and number, with BaseTime's stored sub-second set by the
// call's state override (sub, -1 none; ok false: it reverts), code a code read and storage a storage read.
type node struct {
	*httptest.Server
	t       testing.TB
	block   uint64
	time    uint64
	respond func(to common.Address, data []byte, at, number uint64, sub int64) (bool, []byte)
	code    func(common.Address) []byte
	storage func(common.Address, common.Hash) common.Hash
	// refuseOverrides: the node refuses an eth_call with a block override, as a node without them does
	refuseOverrides bool
	// ignoreOverrides: the node takes an eth_call with a block override and answers at the head's time and number
	ignoreOverrides bool
	// ignoreNumber: the node honours a block override's time but answers at the head's number
	ignoreNumber bool
	// ignoreOverridesIf, where set, makes the node take and ignore the block override of an eth_call whose data it
	// answers true for, as ignoreOverrides does for every call
	ignoreOverridesIf func(data []byte) bool
	// refuseOverridesAfter, where set, refuses an eth_call whose block override's time is after it
	refuseOverridesAfter uint64
	// refuseNumber, where set, refuses an eth_call whose block override names that block number
	refuseNumber uint64
	// refuseSlot, where set, is a storage slot whose read the node answers with an error
	refuseSlot common.Hash
	// ignoreStateOverrides: the node takes an eth_call with a state override and answers on the pinned state
	ignoreStateOverrides bool
	// baseTime is the chain's millisecond-time contract, whose slot 0 a state override sets
	baseTime common.Address
	// respondState, where set, answers every call in place of respond, with the call's state override (nil: none)
	respondState func(to common.Address, data []byte, at, number uint64, sub int64, state stateDiffs) (bool, []byte)
	// respondCall, where set, answers every call in place of respondState and respond, with the call's prevRandao
	// sub-second (-1: none) and state override (nil: none)
	respondCall func(to common.Address, data []byte, at, number uint64, sub, randao int64, state stateDiffs) (bool, []byte)

	mu   sync.Mutex
	sent []sent
	// multis is how many calls each multicall the node answered held
	multis []int
	// reorg salts the head's hash: a node whose head at the same height is another block answers another hash
	reorg uint64
	// noBlocks: the node answers no block by number
	noBlocks bool
	// ms, where set, is the head's milliseconds, which the node's block answer gives beside its second
	// (milliTimestamp, as a BNB Chain node gives it)
	ms uint64
	// parentBlock, where set, is the parent chain's block, which a contract reads as block.number on an Arbitrum
	// chain, so Multicall3 answers it; the node names blocks by the chain's own number, holds no state at the
	// parent's, and answers the chain's own at ArbSys
	parentBlock uint64
	// shortIf, where set, makes the node answer a multicall that calls the method of the selector it holds with one
	// result fewer than its calls
	shortIf []byte
	// requests is how many JSON-RPC requests of each method the node answered, a batch's each counted
	requests map[string]int
	// trips holds the sends (sendOf) whose HTTP requests held an eth_call, and batchMost the most requests one held
	trips     map[string]bool
	batchMost int
	// gasOf, where set, is what a multicall's call costs, and gasCap the gas the node grants an eth_call: one that needs
	// more fails, as at geth's --rpc.gascap. gasMost is the most one took
	gasOf           func(to common.Address, data []byte) uint64
	gasCap, gasMost uint64
}

// callTrips is how many sends that held an eth_call the node has answered: the requests of one send go at once.
func (n *node) callTrips() int {
	n.mu.Lock()
	defer n.mu.Unlock()
	return len(n.trips)
}

// requestCounts is a copy of how many requests of each method the node has answered.
func (n *node) requestCounts() map[string]int {
	n.mu.Lock()
	defer n.mu.Unlock()
	return maps.Clone(n.requests)
}

type rpcMessage struct {
	ID     json.RawMessage   `json:"id"`
	Method string            `json:"method"`
	Params []json.RawMessage `json:"params"`
}

type callArgs struct {
	To       common.Address  `json:"to"`
	Data     *hexutil.Bytes  `json:"data"`
	Input    *hexutil.Bytes  `json:"input"`
	GasPrice *hexutil.Big    `json:"gasPrice"`
	MaxFee   *hexutil.Big    `json:"maxFeePerGas"`
	MaxTip   *hexutil.Big    `json:"maxPriorityFeePerGas"`
	Gas      *hexutil.Uint64 `json:"gas"`
}

var testRPCSequence atomic.Uint64

// The OS can assign the same port to consecutive fixtures. Give every
// endpoint its own path so a request can reach only its original handler.
func newTestRPCServer(t testing.TB, role string, handler http.HandlerFunc) *httptest.Server {
	path := "/" + role + "/" + strconv.FormatUint(testRPCSequence.Add(1), 10)
	mux := http.NewServeMux()
	mux.HandleFunc(path, handler)
	s := httptest.NewServer(mux)
	s.URL += path
	t.Cleanup(s.Close)
	return s
}

func newNode(t testing.TB, block uint64, respond func(common.Address, []byte, uint64, uint64, int64) (bool, []byte),
	code func(common.Address) []byte, storage func(common.Address, common.Hash) common.Hash) *node {
	n := &node{t: t, block: block, time: uint64(time.Now().Unix()), respond: respond, code: code, storage: storage}
	n.Server = newTestRPCServer(t, "node", func(w http.ResponseWriter, r *http.Request) {
		var body json.RawMessage
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Errorf("a request the node cannot read: %v", err)
			return
		}
		if bytes.HasPrefix(bytes.TrimSpace(body), []byte("[")) {
			var msgs []rpcMessage
			if err := json.Unmarshal(body, &msgs); err != nil {
				t.Errorf("a batch the node cannot read: %v", err)
				return
			}
			n.trip(r.Header.Get(sendHeader), msgs...)
			replies := make([]map[string]any, len(msgs))
			for k, m := range msgs {
				replies[k] = n.answer(m)
			}
			_ = json.NewEncoder(w).Encode(replies)
			return
		}
		var m rpcMessage
		if err := json.Unmarshal(body, &m); err != nil {
			t.Errorf("a message the node cannot read: %v", err)
			return
		}
		n.trip(r.Header.Get(sendHeader), m)
		_ = json.NewEncoder(w).Encode(n.answer(m))
	})
	return n
}

func (n *node) trip(send string, msgs ...rpcMessage) {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.batchMost = max(n.batchMost, len(msgs))
	if slices.ContainsFunc(msgs, func(m rpcMessage) bool { return m.Method == "eth_call" }) {
		if n.trips == nil {
			n.trips = map[string]bool{}
		}
		n.trips[send] = true
	}
}

// sendHeader names the send a request belongs to.
const sendHeader = "X-Send"

// sendOf numbers its requests by the send they belong to: those of one share a context of their own.
type sendOf struct {
	mu    sync.Mutex
	last  int
	sends map[context.Context]int
}

func (s *sendOf) RoundTrip(r *http.Request) (*http.Response, error) {
	s.mu.Lock()
	k, known := s.sends[r.Context()]
	if !known {
		s.last++
		k = s.last
	}
	if r.Context().Done() != nil {
		s.sends[r.Context()] = k
	}
	s.mu.Unlock()
	r = r.Clone(r.Context())
	r.Header.Set(sendHeader, fmt.Sprintf("%p %d", s, k))
	return http.DefaultTransport.RoundTrip(r)
}

func (n *node) client() *ethrpc.Client {
	c, err := rpc.DialOptions(context.Background(), n.URL,
		rpc.WithHTTPClient(&http.Client{Transport: &sendOf{sends: map[context.Context]int{}}}))
	if err != nil {
		n.t.Fatal(err)
	}
	return ethrpc.NewWithClient(ethclient.NewClient(c)).SetMulticallContract(multicall3)
}

func (n *node) calls() []sent {
	n.mu.Lock()
	defer n.mu.Unlock()
	return append([]sent(nil), n.sent...)
}

func (n *node) keep(s sent) {
	n.mu.Lock()
	n.sent = append(n.sent, s)
	n.mu.Unlock()
}

func (n *node) answer(m rpcMessage) map[string]any {
	reply := map[string]any{"jsonrpc": "2.0", "id": m.ID}
	n.mu.Lock()
	if n.requests == nil {
		n.requests = map[string]int{}
	}
	n.requests[m.Method]++
	n.mu.Unlock()
	fail := func(err error) map[string]any {
		n.t.Errorf("%s: %v", m.Method, err)
		reply["error"] = map[string]any{"code": -32602, "message": err.Error()}
		return reply
	}
	tag := "latest"
	if len(m.Params) > 1 && m.Method != "eth_getBlockByNumber" {
		if err := json.Unmarshal(m.Params[1], &tag); err != nil {
			return fail(err)
		}
	}
	if n.parentBlock != 0 && slices.ContainsFunc(m.Params, func(p json.RawMessage) bool {
		return string(p) == strconv.Quote(hexutil.EncodeUint64(n.parentBlock))
	}) {
		reply["error"] = map[string]any{"code": -32000, "message": "missing trie node"}
		return reply
	}
	switch m.Method {
	case "eth_blockNumber":
		reply["result"] = hexutil.EncodeUint64(n.block)
	case "eth_getBlockByNumber":
		n.mu.Lock()
		salt, none, ms := n.reorg, n.noBlocks, n.ms
		n.mu.Unlock()
		if none {
			reply["error"] = map[string]any{"code": -32000, "message": "no block"}
			return reply
		}
		block := map[string]any{"number": hexutil.EncodeUint64(n.block),
			"hash": crypto.Keccak256Hash(common.BigToHash(new(big.Int).SetUint64(n.block)).Bytes(),
				common.BigToHash(new(big.Int).SetUint64(salt)).Bytes()),
			"timestamp": hexutil.EncodeUint64(n.time)}
		if ms != 0 {
			block["timestamp"], block["milliTimestamp"] = hexutil.EncodeUint64(ms/1000), hexutil.EncodeUint64(ms)
		}
		reply["result"] = block
	case "eth_getCode":
		var a common.Address
		if err := json.Unmarshal(m.Params[0], &a); err != nil {
			return fail(err)
		}
		n.keep(sent{to: a, tag: tag, sub: -1, randao: -1})
		reply["result"] = hexutil.Encode(n.code(a))
	case "eth_getStorageAt":
		var a common.Address
		var slot common.Hash
		if len(m.Params) < 3 {
			return fail(errors.New("a storage read with no block"))
		}
		if err := json.Unmarshal(m.Params[0], &a); err != nil {
			return fail(err)
		}
		if err := json.Unmarshal(m.Params[1], &slot); err != nil {
			return fail(err)
		}
		if err := json.Unmarshal(m.Params[2], &tag); err != nil {
			return fail(err)
		}
		n.keep(sent{to: a, data: slot[:], tag: tag, sub: -1, randao: -1})
		if n.refuseSlot != (common.Hash{}) && slot == n.refuseSlot {
			reply["error"] = map[string]any{"code": -32000, "message": "missing trie node"}
			return reply
		}
		var v common.Hash
		if n.storage != nil {
			v = n.storage(a, slot)
		}
		reply["result"] = v
	case "eth_call":
		var c callArgs
		if err := json.Unmarshal(m.Params[0], &c); err != nil {
			return fail(err)
		}
		data := c.Data
		if data == nil {
			data = c.Input
		}
		if data == nil {
			return fail(errors.New("an eth_call with no data"))
		}
		priced := c.GasPrice != nil && c.GasPrice.ToInt().Sign() != 0 ||
			c.MaxFee != nil && c.MaxFee.ToInt().Sign() != 0 || c.MaxTip != nil && c.MaxTip.ToInt().Sign() != 0
		at, number, sub, randao := n.time, n.block, int64(-1), int64(-1)
		var state stateDiffs
		if len(m.Params) > 2 && !n.ignoreStateOverrides {
			// a state override of BaseTime's slot 0, the sub-second it adds to the block's second
			var so map[common.Address]struct {
				StateDiff map[common.Hash]common.Hash `json:"stateDiff"`
			}
			if err := json.Unmarshal(m.Params[2], &so); err != nil {
				return fail(err)
			}
			if v, ok := so[n.baseTime].StateDiff[common.Hash{}]; ok {
				sub = v.Big().Int64()
			}
			state = stateDiffs{}
			for a, acct := range so {
				state[a] = acct.StateDiff
			}
		}
		if len(m.Params) > 3 {
			if n.refuseOverrides {
				reply["error"] = map[string]any{"code": -32602, "message": "block overrides are not supported"}
				return reply
			}
			var o struct {
				Time       *hexutil.Uint64 `json:"time"`
				Number     *hexutil.Big    `json:"number"`
				PrevRandao *common.Hash    `json:"prevRandao"`
			}
			if err := json.Unmarshal(m.Params[3], &o); err != nil {
				return fail(err)
			}
			if o.PrevRandao != nil && (!o.PrevRandao.Big().IsUint64() || o.PrevRandao.Big().Uint64() >= 1000) {
				reply["error"] = map[string]any{"code": -32602,
					"message": "prevRandao on BSC carries the millisecond remainder and must be less than 1000"}
				return reply
			}
			if o.Time != nil && n.refuseOverridesAfter != 0 && uint64(*o.Time) > n.refuseOverridesAfter {
				reply["error"] = map[string]any{"code": -32000, "message": "header not found"}
				return reply
			}
			if o.Number != nil && n.refuseNumber != 0 && o.Number.ToInt().Uint64() == n.refuseNumber {
				reply["error"] = map[string]any{"code": -32000, "message": "header not found"}
				return reply
			}
			ignore := n.ignoreOverrides || n.ignoreOverridesIf != nil && n.ignoreOverridesIf(*data)
			if o.Time != nil && !ignore {
				at = uint64(*o.Time)
			}
			if o.Number != nil && !ignore && !n.ignoreNumber {
				number = o.Number.ToInt().Uint64()
			}
			if o.PrevRandao != nil && !ignore {
				randao = int64(o.PrevRandao.Big().Uint64())
			}
		}
		if c.To != multicall3 {
			n.keep(sent{to: c.To, data: *data, tag: tag, gasPrice: priced, at: at, number: number, sub: sub,
				randao: randao, state: state})
			ok, ret := n.call(c.To, *data, at, number, sub, randao, state)
			if !ok {
				reply["error"] = map[string]any{"code": 3, "message": "execution reverted", "data": hexutil.Encode(ret)}
				return reply
			}
			reply["result"] = hexutil.Encode(ret)
			return reply
		}
		ret, err := n.multicall(*data, tag, priced, at, number, sub, randao, state)
		if errors.Is(err, errOutOfGas) {
			reply["error"] = map[string]any{"code": -32000, "message": err.Error()}
			return reply
		}
		if err != nil {
			return fail(err)
		}
		reply["result"] = hexutil.Encode(ret)
	default:
		return fail(errors.New("unsupported method"))
	}
	return reply
}

var errOutOfGas = errors.New("out of gas")

// call answers one call, by respondCall where set, else by respondState where set, else by respond.
func (n *node) call(to common.Address, data []byte, at, number uint64, sub, randao int64,
	state stateDiffs) (bool, []byte) {
	// ArbSys, Arbitrum's system precompile
	if to == common.HexToAddress("0x64") {
		return bytes.Equal(data, crypto.Keccak256([]byte("arbBlockNumber()"))[:4]),
			common.BigToHash(new(big.Int).SetUint64(number)).Bytes()
	}
	if n.parentBlock != 0 && to == multicall3 && bytes.Equal(data, abiutil.Multicall3ABI.Methods["getBlockNumber"].ID) {
		return true, common.BigToHash(new(big.Int).SetUint64(n.parentBlock)).Bytes()
	}
	if n.respondCall != nil {
		return n.respondCall(to, data, at, number, sub, randao, state)
	}
	if n.respondState != nil {
		return n.respondState(to, data, at, number, sub, state)
	}
	return n.respond(to, data, at, number, sub)
}

func (n *node) multicall(data []byte, tag string, priced bool, at, number uint64, sub, randao int64,
	state stateDiffs) ([]byte, error) {
	method, err := multicallABI.MethodById(data[:4])
	if err != nil {
		return nil, err
	}
	args, err := method.Inputs.Unpack(data[4:])
	if err != nil {
		return nil, err
	}
	calls := *abi.ConvertType(args[len(args)-1], new([]innerCall)).(*[]innerCall)
	results := make([]innerResult, len(calls))
	n.mu.Lock()
	n.multis = append(n.multis, len(calls))
	if n.gasOf != nil {
		gas := uint64(0)
		for _, c := range calls {
			gas += n.gasOf(c.Target, c.CallData)
		}
		if n.gasMost = max(n.gasMost, gas); gas > n.gasCap {
			n.mu.Unlock()
			return nil, errOutOfGas
		}
	}
	n.mu.Unlock()
	for k, c := range calls {
		n.keep(sent{to: c.Target, data: c.CallData, tag: tag, gasPrice: priced, at: at, number: number, sub: sub,
			randao: randao, state: state})
		ok, ret := n.call(c.Target, c.CallData, at, number, sub, randao, state)
		results[k] = innerResult{Success: ok, ReturnData: ret}
	}
	if n.shortIf != nil && slices.ContainsFunc(calls, func(c innerCall) bool {
		return bytes.HasPrefix(c.CallData, n.shortIf)
	}) {
		results = results[:len(results)-1]
	}
	block := new(big.Int).SetUint64(n.block)
	if n.parentBlock != 0 {
		block.SetUint64(n.parentBlock)
	}
	switch method.Name {
	case "aggregate":
		rets := make([][]byte, len(results))
		for k, r := range results {
			if !r.Success {
				return nil, errors.New("aggregate: a call reverted")
			}
			rets[k] = r.ReturnData
		}
		return method.Outputs.Pack(block, rets)
	case "tryAggregate":
		return method.Outputs.Pack(results)
	default:
		return method.Outputs.Pack(block, common.Hash{}, results)
	}
}

// ---- a fake front, door factory and listing doors behind the node

// fakeRung is one level of a fake listing's side: the input it fills up to (cumulative) and its price, output per
// input as num/den, so the side's output is concave in its input as the front's walk is.
type fakeRung struct {
	upTo     int64
	num, den int64
}

// fakeSide is one direction of a fake listing: its levels, the least output it fills (under it: a revert), and
// whether it is dark (every quote answers NoFill).
type fakeSide struct {
	rungs  []fakeRung
	minOut int64
	dark   bool
}

// quote walks the side like the front: all or nothing past its last level, the output floored once.
func (s fakeSide) quote(amountIn *big.Int) (*big.Int, error) {
	return s.quoteKeeping(amountIn, 1_000_000)
}

// quoteKeeping is quote with every level's price cut to keepPpm of it, the output still floored once, as the front
// prices its levels after its discount.
func (s fakeSide) quoteKeeping(amountIn *big.Int, keepPpm int64) (*big.Int, error) {
	if s.dark || len(s.rungs) == 0 || amountIn.Sign() <= 0 {
		return nil, errNoFill
	}
	if amountIn.Cmp(big.NewInt(s.rungs[len(s.rungs)-1].upTo)) > 0 {
		return nil, errNoFill
	}
	// sum over levels of t * num / den, as one fraction over the product of the dens, floored once
	num := new(big.Rat)
	var prev int64
	left := new(big.Int).Set(amountIn)
	for _, r := range s.rungs {
		if left.Sign() == 0 {
			break
		}
		t := new(big.Int).SetInt64(r.upTo - prev)
		if t.Cmp(left) > 0 {
			t.Set(left)
		}
		num.Add(num, new(big.Rat).SetFrac(new(big.Int).Mul(t, big.NewInt(r.num)), big.NewInt(r.den)))
		left.Sub(left, t)
		prev = r.upTo
	}
	num.Mul(num, big.NewRat(max(keepPpm, 0), 1_000_000))
	out := new(big.Int).Quo(num.Num(), num.Denom())
	if out.Sign() == 0 {
		return nil, errNoFill
	}
	if out.Cmp(big.NewInt(s.minOut)) < 0 {
		return nil, errBelowMinimum
	}
	return out, nil
}

var (
	errNoFill       = errors.New("NoFill")
	errBelowMinimum = errors.New("BelowMinimum")
)

type fakeListing struct {
	view  DoorView
	sides [2]fakeSide // 0: token0 in, 1: token1 in
	open  bool        // its door has been opened
	// wrongFront, where set, is the front the door's immutable names instead
	wrongFront common.Address
	// wrongListing, where set, is the listing id the door's immutable names instead
	wrongListing uint32
	// decayPpmPerS lowers every output by that many ppm a second of the word's age (its maker time to the age clock,
	// ms, the cut rounded up), as a listing whose levels drift or widen with age pays less as its word ages
	decayPpmPerS int64
	// controls is the listing's controls word as the front stores it (record word 7); its premium (bits 156-175, ppm)
	// lowers every output while the clock is under the word's maker time plus its window (bits 176-191, ms)
	controls *big.Int
	// from block time shrinkAt on, where set, the listing fills no input above shrinkTo
	shrinkAt uint64
	shrinkTo int64
	// printMaxAgeMs, where set, is the max age of the price print the listing reads, made at printMs: once the age
	// clock passes printMs + printMaxAgeMs the door refuses every size (NoFill: the front answers 0 to a stale print)
	printMs, printMaxAgeMs uint64
	// gapFromMs and gapToMs, where set, are a stretch of the age clock in which the door refuses every size, filling
	// again after it
	gapFromMs, gapToMs uint64
	// session is the listing's session word as the front stores it (record word 13): where the listing is bound
	// SESSION and its closedAfter (bits 0-15, s) is nonzero, the door fills again once the print, past its max age,
	// is at least that old, the listing's closed phase (closedAt)
	session *big.Int
	// bandCutPpm and bandEasePpmPerS, where set, are the closed phase's band around the stale print: it lowers every
	// output by bandCutPpm once the print is closedAfter old, and by bandEasePpmPerS less for each whole second after
	bandCutPpm, bandEasePpmPerS int64
	// sourceIds is the listing's bound source ids as the front stores them (record word 10): the primary at bits 0-31,
	// the backup at 32-63
	sourceIds *big.Int
	// price, where set, is the listing's record word 2, the live source's copy a fill reads; where unset the front
	// stores the primary's: its address (bits 0-159), window (236-243) and guard (247)
	price *big.Int
	// outCap, where set, is the most a direction pays out: the door refuses a size whose output is above it, as a side
	// bound by its desk's bucket or its pool's room does
	outCap [2]int64
	// fillableUnderCap: the door's quoteFillable answers the largest prefix whose output is within outCap, as the
	// front's does, so the side's top pays its output bound at the block; else it refuses past the bound
	fillableUnderCap bool
	// heldUntilMs and heldCutPpm, where set, are a hold on the listing's guarded source: while the front's clock is
	// under heldUntilMs a direction is priced heldCutPpm ppm lower (the side's worst held print), and once it is not,
	// on the kept print alone
	heldUntilMs uint64
	heldCutPpm  [2]int64
	// carryBit, where set, is the word's carry bit (4-7) a builder chain's doorView sets for a carried update; bit 4
	// where unset
	carryBit int
	// route, where a direction's is set, is that side's credit route (a listing with a credit mode)
	route [2]*fakeRoute
	// boards, where set, are the listing's board words as the front stores them (record words 8 and 9): the fill
	// memory of the side with the base in, and of the side with the quote in
	boards [2]*big.Int
	// settings, where set, is the listing's settings word as the front stores it (record word 1): its minimum fill in
	// bits 160-183
	settings *big.Int
	// minIn, where a direction's is set, is the least input the door fills of it: the minimum fill of the side with
	// the quote in, which the front counts on the input
	minIn [2]int64
	// high, where nonzero, is the quote's high half answered in doorView.Depth[0] in place of fakeHigh.
	high uint64
}

// fakeRoute is a credit-mode listing's side past its pool's custody: a size above the custody's cut fills through the
// pool's credit route, which the front's plan tags ROUTED with the side's walk, and which the door's quote (the pool's
// preview) pays less feePpm, refusing every size above routeTo where set (the pool's caps). From block number laterAt
// on, where set, the custody fills up to laterTo instead.
type fakeRoute struct {
	custodyTo, routeTo int64
	feePpm             int64
	laterAt            uint64
	laterTo            int64
	// refused, where set, are the bounds of the sizes past the first and up to the second that the door refuses: a loan
	// under its lender's least
	refused [2]int64
	// refuses, where set, is whether the door refuses amountIn in a block of second at
	refuses func(amountIn *big.Int, at uint64) bool
	// planWrong: the plan answers a custody size's output plus one, untagged, which no front state gives
	planWrong bool
	// planOver: the plan names one unit more than the door pays for a size it routes
	planOver bool
	// planReverts: the front's plan call reverts
	planReverts bool
	// planCapOut, where set, is the output token's cap the plan holds a route to (PLAN_ONLY's credit re-walk): it
	// answers 0 for a routed size whose output is above it, which the door's preview still pays
	planCapOut *big.Int
}

// routes is whether the route fills amountIn in block number: it is above the custody's cut there.
func (r *fakeRoute) routes(amountIn *big.Int, number uint64) bool {
	if r == nil {
		return false
	}
	cut := r.custodyTo
	if r.laterAt != 0 && number >= r.laterAt {
		cut = r.laterTo
	}
	return amountIn.Cmp(big.NewInt(cut)) > 0
}

// routedTagTest is the plan answer's tag of a routed size (ROUTED).
var routedTagTest = new(big.Int).Lsh(big.NewInt(1), 255)

// planAtCall is the front's tip-taking quoteFrom of listing l with PLAN_ONLY, direction dir, in a block of second at and
// number on the head's state: a routed size's walk with custody lifted (no pool fee) tagged ROUTED, a custody size the
// door's answer untagged, 0 for a refusal of the block's state.
func (c *fakeChain) planAtCall(l *fakeListing, dir int, amountIn *big.Int, at, number uint64,
	sub, randao int64) (bool, []byte) {
	r := l.route[dir]
	if r != nil && r.planReverts {
		return false, crypto.Keccak256([]byte("PlanReverts()"))[:4]
	}
	if r.routes(amountIn, number) {
		nowMs, ageNow := c.clockAt(at, number, sub, randao)
		out, err := l.sides[dir].quoteKeeping(amountIn, 1_000_000-l.cutAt(dir, nowMs, ageNow))
		if l.stale(ageNow) || err != nil || r.planCapOut != nil && out.Cmp(r.planCapOut) > 0 {
			return true, packOut(frontABI, "quoteFrom", new(big.Int))
		}
		if r.planOver {
			out = new(big.Int).Add(out, big.NewInt(1))
		}
		return true, packOut(frontABI, "quoteFrom", new(big.Int).Or(out, routedTagTest))
	}
	out, err := c.quoteAtCall(l, dir, amountIn, at, number, sub, randao)
	switch {
	case errors.Is(err, errBelowMinimum):
		return false, crypto.Keccak256([]byte("BelowMinimum()"))[:4]
	case err != nil:
		return true, packOut(frontABI, "quoteFrom", new(big.Int))
	case r != nil && r.planWrong:
		out = new(big.Int).Add(out, big.NewInt(1))
	}
	return true, packOut(frontABI, "quoteFrom", out)
}

// aged is whether the listing's print is past its max age at the age clock ageNow.
func (l *fakeListing) aged(ageNow uint64) bool {
	return l.printMaxAgeMs != 0 && ageNow > l.printMs+l.printMaxAgeMs
}

// closedAt is whether the listing is in its closed phase at the age clock ageNow.
func (l *fakeListing) closedAt(ageNow uint64) bool {
	after := bits(l.session, 0, 16)
	return (l.view.Scopes>>1)&3 == 3 && after != 0 && l.aged(ageNow) && ageNow >= l.printMs+after*1000
}

// stale is whether the door refuses every size at the age clock ageNow: the listing's print is past its max age and
// the listing not in its closed phase, or the clock is in its gap.
func (l *fakeListing) stale(ageNow uint64) bool {
	return l.aged(ageNow) && !l.closedAt(ageNow) || ageNow >= l.gapFromMs && ageNow < l.gapToMs
}

// cutAt is direction dir's discount, ppm, at the clock nowMs and the age clock ageNow: its age's decay and its
// premium, which runs from the latest of the word's maker time, the side's depth nonce (its depth word 0, bits 12-59)
// and the controls' nonce (bits 16-63), as the front starts it.
func (l *fakeListing) cutAt(dir int, nowMs, ageNow uint64) int64 {
	makerMs := bits(l.view.Word, 72, 48)
	cut := int64(0)
	if ageNow > makerMs {
		cut += (l.decayPpmPerS*int64(ageNow-makerMs) + 999) / 1000
	}
	// a fill selling the pair's base takes the bid, depth[0]; one buying it the ask, depth[2]
	depth := l.view.Depth[2]
	if (dir == 0) == (l.view.PairWord != nil && l.view.PairWord.Bit(8) == 1) {
		depth = l.view.Depth[0]
	}
	start := max(makerMs, bits(depth, 12, 48), bits(l.controls, 16, 48))
	if l.controls != nil && nowMs < start+bits(l.controls, 176, 16) {
		cut += int64(bits(l.controls, 156, 20))
	}
	if nowMs < l.heldUntilMs {
		cut += l.heldCutPpm[dir]
	}
	if l.closedAt(ageNow) {
		past := int64((ageNow-l.printMs)/1000 - bits(l.session, 0, 16))
		cut += max(0, l.bandCutPpm-l.bandEasePpmPerS*past)
	}
	return cut
}

type fakeChain struct {
	front, factory common.Address
	listings       map[uint32]*fakeListing
	balances       map[[2]common.Address]*big.Int // token, holder
	// factoryFront, where set, is what the factory answers as its front
	factoryFront common.Address
	// factoryCodehash, where set, is what the factory answers as its doors' creation code hash
	factoryCodehash common.Hash
	// noClock: the front does not answer clock()
	noClock bool
	// cells is each desk's contract (deskCellOf) where it is not the CREATE2 child of the front under testCellHash
	cells map[uint32]common.Address
	// deskWords is each desk contract's slot 1 at the head, the desk word (none: zero, epoch 0 and not stopped)
	deskWords map[uint32]*big.Int
	// headSlots are slots of accounts at the head the fake holds, as the chain's own storage (a desk contract's quote
	// word)
	headSlots map[common.Address]map[common.Hash]common.Hash
	// doorOfs, where an id is set, is what the factory's doorOf answers for it in place of its CREATE2 door
	doorOfs map[uint32]common.Address
	// noDoorHash: the factory's DOOR_CODEHASH() reverts
	noDoorHash bool
	// cellHash, where set, is what the front answers as CELL_CODEHASH(); testCellHash where unset
	cellHash common.Hash
	// laneKind is what the front answers as LANE_KIND(): 0 Ethereum's, 1 a storage build's, 2 BNB Chain's
	laneKind int64
	// sources is each registered price source's entry as the front stores it, by id: its address at bits 0-159
	sources map[uint32]*big.Int
	// impl is the front proxy's implementation (its ERC-1967 slot); testImpl where unset
	impl common.Address
	// viewTail is how many words the front's doorView answers past the ones this source reads, and movedBoards that it
	// stores its boards eight bits higher than this source reads them, as an upgraded front may
	viewTail    int
	movedBoards bool
	// noSloads: the front does not answer extSloads
	noSloads bool
	// baseTime is where the chain's millisecond-time contract (BaseTime) answers; testBaseTime where unset
	baseTime common.Address
	// holdMs is each price lane's HOLD_MS(), by its address; a lane not in it reverts the call
	holdMs map[common.Address]int64
	// the front's clock (clock()): clockMode 2, Base's, reads clockMs0 at block clockBlock0 and 200 ms a block on,
	// where that agrees with the block's second, else BaseTime, the block's second plus the sub-second it stores,
	// subMs on the head's state; mode 0 the block's second, plus ageSlackMs on the age clock. node anchors mode 2 at
	// its head, so the head reads its second plus subMs, a nonzero sub-second unless a test sets it. maxLeadMs defaults
	// to 1000 when zero.
	clockMode, clockBlock0, clockMs0, subMs, ageSlackMs, maxLeadMs uint64
	// poolCodeVersion is what pools answer to poolCodeVersion(); poolCodeVersionCurrent when zero.
	// noPoolCodeVersion makes pools revert poolCodeVersion().
	poolCodeVersion   uint32
	noPoolCodeVersion bool
	// poolAnswers, where it names a pool's view (fakePoolABI), is what that pool answers it with, byte for byte, in
	// place of the chain's own answer; nil: the call reverts (poolAnswer)
	poolAnswers map[common.Address]map[string][]byte
	// lenders are each pool's own, in its order (venueCount, venueInfo)
	lenders map[common.Address][]fakeLender
	// swapStepsAt, where set, answers pool.swapSteps(tokenIn, tokenOut, amountIn) at block (at, number).
	// When unset, swapSteps reverts (modeling a pool without it).
	swapStepsAt func(pool, tokenIn, tokenOut common.Address, amountIn *big.Int, at, number uint64) (bool, *big.Int)
	// precompile, where set, answers BNB Chain's millisecond precompile (0x70) at block time at, number and prevRandao
	// sub-second randao (-1: none).
	precompile func(at, number uint64, randao int64) (bool, []byte)
	// reserved: every listing id up to it that the fixture names no listing for is a stranger's, reserved and bound to
	// no desk (strangerView)
	reserved uint32
	// desks, where above every desk a listing is bound to, is the last desk id the front has given (lastDesk)
	desks uint32
	// held is the listing a desk's pair slot (desk, slot) still names though the listing has left it, for another desk
	// or for none: a front writes a slot at each binding and never clears one (slotHolders)
	held map[[2]uint32]uint32
	// refuseSloads, where set, makes the front revert an extSloads of the slots it answers true for
	refuseSloads func(slots [][32]byte) bool
	// t is the test of the chain's last node, which a fixture no front can hold fails (slotHolders)
	t testing.TB
}

// clockAtSub is the front's clock and age clock in a block of second at and number on the head's state, where
// BaseTime stores the sub-second sub (-1: the head's, subMs) (PropAMMClock.read).
func (c *fakeChain) clockAtSub(at, number uint64, sub int64) (nowMs, ageNow uint64) {
	return c.clockAt(at, number, sub, -1)
}

// clockAt is clockAtSub with the block override's prevRandao sub-second randao (-1: none) for mode-3 clocks.
func (c *fakeChain) clockAt(at, number uint64, sub, randao int64) (nowMs, ageNow uint64) {
	switch c.clockMode {
	case clockSeconds:
		return at * 1000, at*1000 + c.ageSlackMs
	case clockBlocks:
		if number >= c.clockBlock0 {
			if ms := c.clockMs0 + (number-c.clockBlock0)*200; ms/1000 == at {
				return ms, ms
			}
		}
	case clockPrecompile:
		if c.precompile != nil {
			if ok, ret := c.precompile(at, number, randao); ok && len(ret) >= common.HashLength {
				if ms := unpackUint(&baseTimeABI, "timestampMs", ret[:common.HashLength]); ms != nil && ms.IsUint64() &&
					ms.Uint64()/1000 == at {
					return ms.Uint64(), ms.Uint64()
				}
			}
		}
		return at * 1000, at*1000 + c.ageSlackMs
	}
	return at*1000 + c.baseSub(sub), at*1000 + c.baseSub(sub)
}

// baseTimeAt is where the chain's BaseTime answers.
func (c *fakeChain) baseTimeAt() common.Address {
	if c.baseTime != (common.Address{}) {
		return c.baseTime
	}
	return testBaseTime
}

// baseSub is the sub-second BaseTime stores: sub, or the head's (subMs) where sub is -1.
func (c *fakeChain) baseSub(sub int64) uint64 {
	if sub < 0 {
		return c.subMs
	}
	return uint64(sub)
}

// testDoorCodehash is the doors' creation code hash the test config names.
var testDoorCodehash = common.HexToHash("0x4b9c446404a722489fdd14d3dbb84f6bca1f4f94cd6521fba7208aeb9f1fa0b8")

// testCellHash is the builder desk contracts' creation code hash (Ethereum, BNB Chain).
var testCellHash = common.HexToHash("0x531dbe74be7f7326b30d9d2bf030853193a26aadf59185a30b26f4a3c17a9e07")

// testStorageCellHash is a creation code hash of the storage packed desk contracts (Base, Arbitrum One, Robinhood
// Chain), a made-up one: no front of theirs is deployed, so none is fixed.
var testStorageCellHash = common.HexToHash("0x2222222222222222222222222222222222222222222222222222222222222222")

// cellOf is desk's builder contract: the CREATE2 child of the test front at salt (1 << 252) | desk under testCellHash.
func cellOf(desk uint32) common.Address { return deskContractOf(testFront, testCellHash, desk) }

// storageCellOf is desk's storage contract: the CREATE2 child of the test front under testStorageCellHash.
func storageCellOf(desk uint32) common.Address {
	return deskContractOf(testFront, testStorageCellHash, desk)
}

// cellFor is desk's contract as the fake front answers deskCellOf.
func (c *fakeChain) cellFor(desk uint32) common.Address {
	if a, ok := c.cells[desk]; ok {
		return a
	}
	h := testCellHash
	if c.cellHash != (common.Hash{}) {
		h = c.cellHash
	}
	return deskContractOf(c.front, h, desk)
}

// deskWord is the desk word of desk at the head.
func (c *fakeChain) deskWord(desk uint32) *big.Int {
	if w, ok := c.deskWords[desk]; ok {
		return w
	}
	return new(big.Int)
}

// quoteKey is the slot of pair slot i's quote word in a desk contract, and firmKey of its firm word.
func quoteKey(i uint8) common.Hash { return pairSlot(quoteWordBase, i) }
func firmKey(i uint8) common.Hash  { return pairSlot(firmWordBase, i) }

// deskWordOf is a desk word: the pusher bits, desk epoch d and, where stopped, the stop's block.
func deskWordOf(d uint64, stopped bool, stopBlock uint64) *big.Int {
	w := new(big.Int).SetBytes(common.HexToAddress("0x985442e6d7c3da32f2f0c8c65fb8f8c60dcabf03").Bytes())
	w.Or(w, new(big.Int).Lsh(new(big.Int).SetUint64(d&0x7fffffff), 160))
	if stopped {
		w.SetBit(w, 224, 1)
		w.Or(w, new(big.Int).Lsh(new(big.Int).SetUint64(stopBlock&0x7fffffff), 225))
	}
	return w
}

// fakeDoorOf is the factory's doorOf under the default doors' creation code: the CREATE2 address of the listing id.
func fakeDoorOf(factory common.Address, id uint32) common.Address {
	return crypto.CreateAddress2(factory, common.BigToHash(big.NewInt(int64(id))), testDoorCodehash[:])
}

// doorHash is the doors' creation code hash the factory answers.
func (c *fakeChain) doorHash() common.Hash {
	if c.factoryCodehash != (common.Hash{}) {
		return c.factoryCodehash
	}
	return testDoorCodehash
}

// doorAddr is the factory's doorOf(id) under its own door code hash.
func (c *fakeChain) doorAddr(id uint32) common.Address {
	if a, ok := c.doorOfs[id]; ok {
		return a
	}
	return crypto.CreateAddress2(c.factory, common.BigToHash(big.NewInt(int64(id))), c.doorHash().Bytes())
}

func (c *fakeChain) doorListing(a common.Address) (uint32, *fakeListing) {
	for id, l := range c.listings {
		if l.open && c.doorAddr(id) == a {
			return id, l
		}
	}
	return 0, nil
}

func (c *fakeChain) code(a common.Address) []byte {
	if a == c.front || a == c.factory {
		return []byte{0x60}
	}
	if _, l := c.doorListing(a); l != nil {
		return []byte{0x60}
	}
	return nil
}

// fakePoolABI is a pool's views as the pool contracts declare them: its code version, and on a pool of version 5 its
// compliance hook (the hook, the mask of what it is asked about, its type) and its safety hooks, none to four. A pool
// with no hook answers the zero address, 0 and 0, and an empty list. Then its lenders: how many, and each by its place.
var fakePoolABI = mustABI([]byte(`[
{"type":"function","name":"poolCodeVersion","stateMutability":"pure","inputs":[],
 "outputs":[{"name":"","type":"uint32"}]},
{"type":"function","name":"complianceConfig","stateMutability":"view","inputs":[],
 "outputs":[{"name":"hook","type":"address"},{"name":"mask","type":"uint8"},{"name":"hookType","type":"uint8"}]},
{"type":"function","name":"safetyHooks","stateMutability":"view","inputs":[],
 "outputs":[{"name":"","type":"address[]"}]},
{"type":"function","name":"venueCount","stateMutability":"view","inputs":[],
 "outputs":[{"name":"","type":"uint256"}]},
{"type":"function","name":"venueInfo","stateMutability":"view","inputs":[{"name":"id","type":"uint8"}],
 "outputs":[{"name":"account","type":"address"},{"name":"pairId","type":"uint8"},{"name":"collIdx","type":"uint8"},
 {"name":"debtIdx","type":"uint8"},{"name":"kind","type":"uint8"},{"name":"flags","type":"uint8"},
 {"name":"capabilities","type":"uint32"},{"name":"badDebtMarker","type":"uint8"},{"name":"debtCap","type":"uint128"},
 {"name":"pinLtvWad","type":"uint64"}]},
{"type":"function","name":"swapSteps","stateMutability":"view","inputs":[{"name":"tokenIn","type":"address"},
 {"name":"tokenOut","type":"address"},{"name":"amountIn","type":"uint256"}],
 "outputs":[{"name":"","type":"uint256"}]}]`))

// fakeLender is a lender of a pool: the indexes in the pool of the token it takes and of the one it lends, and its
// kind.
type fakeLender struct{ coll, debt, kind uint8 }

// info is the lender as its pool answers it (venueInfo). Each direction is a pair of its own.
func (l fakeLender) info() []byte {
	pair := uint8(0)
	if l.coll > l.debt {
		pair = 1
	}
	return packOut(fakePoolABI, "venueInfo", common.HexToAddress("0xacc0"), pair, l.coll, l.debt, l.kind, uint8(1),
		uint32(7), uint8(0), big.NewInt(1e18), uint64(9e17))
}

// poolAnswer makes pool answer view with ret, byte for byte, in place of the chain's own answer; nil: the call reverts.
// A lender's view is named with its place (venueInfo0).
func (c *fakeChain) poolAnswer(pool common.Address, view string, ret []byte) {
	if c.poolAnswers == nil {
		c.poolAnswers = map[common.Address]map[string][]byte{}
	}
	if c.poolAnswers[pool] == nil {
		c.poolAnswers[pool] = map[string][]byte{}
	}
	c.poolAnswers[pool][view] = ret
}

func packOut(a abi.ABI, method string, v ...any) []byte {
	b, err := a.Methods[method].Outputs.Pack(v...)
	if err != nil {
		panic(err)
	}
	return b
}

func (c *fakeChain) respond(to common.Address, data []byte, at, number uint64, sub int64) (bool, []byte) {
	return c.respondAt(to, data, at, number, sub, -1)
}

func (c *fakeChain) respondAt(to common.Address, data []byte, at, number uint64, sub, randao int64) (bool, []byte) {
	if to == msPrecompile && c.precompile != nil {
		return c.precompile(at, number, randao)
	}
	switch to {
	case multicall3:
		m, err := abiutil.Multicall3ABI.MethodById(data[:4])
		switch {
		case err == nil && m.Name == "getCurrentBlockTimestamp":
			return true, packOut(abiutil.Multicall3ABI, m.Name, new(big.Int).SetUint64(at))
		case err == nil && m.Name == "getBlockNumber":
			return true, packOut(abiutil.Multicall3ABI, m.Name, new(big.Int).SetUint64(number))
		}
		return false, nil
	case c.baseTimeAt():
		// BaseTime's timestampMs(): the block's second plus the sub-second it stores
		return true, packOut(baseTimeABI, "timestampMs", new(big.Int).SetUint64(at*1000+c.baseSub(sub)))
	case c.front:
		if sl, err := slotsABI.MethodById(data[:4]); err == nil && sl.Name == "extSloads" {
			args, _ := sl.Inputs.Unpack(data[4:])
			slots := args[0].([][32]byte)
			if c.noSloads || c.refuseSloads != nil && c.refuseSloads(slots) {
				return false, nil
			}
			// a desk's whole slot map, as the lister reads it
			if words, ok := c.slotMapOf(slots); ok {
				return true, packOut(slotsABI, "extSloads", words)
			}
			// the front's own storage, word by word
			words := make([][32]byte, len(slots))
			for k, slot := range slots {
				words[k] = c.storage(c.front, slot)
			}
			return true, packOut(slotsABI, "extSloads", words)
		}
		m, err := frontABI.MethodById(data[:4])

		if err == nil && m.Name == "clock" && !c.noClock {
			// Base's: a 1 s lead (or maxLeadMs where set), a 30 s cap on a word's life, the clock's age slack, mode and anchor
			u := func(v uint64) *big.Int { return new(big.Int).SetUint64(v) }
			lead := c.maxLeadMs
			if lead == 0 {
				lead = 1000
			}
			return true, packOut(frontABI, "clock", u(lead), big.NewInt(30_000), new(big.Int),
				u(c.ageSlackMs), u(c.clockMode), u(c.clockBlock0), u(c.clockMs0))
		}
		if err == nil && m.Name == "deskCellOf" {
			args, _ := m.Inputs.Unpack(data[4:])
			return true, packOut(frontABI, "deskCellOf", c.cellFor(args[0].(uint32)))
		}
		if err == nil && m.Name == "CELL_CODEHASH" {
			h := testCellHash
			if c.cellHash != (common.Hash{}) {
				h = c.cellHash
			}
			return true, packOut(frontABI, "CELL_CODEHASH", h)
		}
		if err == nil && m.Name == "LANE_KIND" {
			return true, packOut(frontABI, "LANE_KIND", big.NewInt(c.laneKind))
		}
		if err == nil && m.Name == "quoteFrom" {
			args, _ := m.Inputs.Unpack(data[4:])
			l, ok := c.listings[uint32(args[3].(*big.Int).Uint64())]
			dir := -1
			if ok && args[0].(common.Address) == l.view.Token0 && args[1].(common.Address) == l.view.Token1 {
				dir = 0
			} else if ok && args[0].(common.Address) == l.view.Token1 && args[1].(common.Address) == l.view.Token0 {
				dir = 1
			}
			if dir < 0 || args[4].(*big.Int).Bit(253) == 0 {
				return false, nil // the fake answers the plan of a listing's own pair alone
			}
			return c.planAtCall(l, dir, args[2].(*big.Int), at, number, sub, randao)
		}
		if err != nil || m.Name != "doorView" {
			return false, nil
		}
		args, _ := m.Inputs.Unpack(data[4:])
		id := uint32(args[0].(*big.Int).Uint64())
		v := zeroView()
		if l, ok := c.listings[id]; ok {
			lead := c.maxLeadMs
			if lead == 0 {
				lead = 1000
			}
			v = l.answeredAt(lead + c.ageSlackMs + 4_096)
		} else if id != 0 && id <= c.reserved {
			v = strangerView()
		}
		return true, append(packOut(frontABI, "doorView", v), bytes.Repeat([]byte{0xab}, 32*c.viewTail)...)
	case c.factory:
		m, err := factoryABI.MethodById(data[:4])
		if err != nil {
			return false, nil
		}
		switch m.Name {
		case "FRONT":
			f := c.front
			if c.factoryFront != (common.Address{}) {
				f = c.factoryFront
			}
			return true, packOut(factoryABI, "FRONT", f)
		case "DOOR_CODEHASH":
			if c.noDoorHash {
				return false, nil
			}
			return true, packOut(factoryABI, "DOOR_CODEHASH", c.doorHash())
		case "doorOf":
			args, _ := m.Inputs.Unpack(data[4:])
			return true, packOut(factoryABI, "doorOf", c.doorAddr(uint32(args[0].(*big.Int).Uint64())))
		}
		return false, nil
	}
	if hold, ok := c.holdMs[to]; ok {
		if m, err := laneABI.MethodById(data[:4]); err == nil && m.Name == "HOLD_MS" {
			return true, packOut(laneABI, "HOLD_MS", big.NewInt(hold))
		}
		return false, nil
	}
	if m, err := abiutil.Erc20ABI.MethodById(data[:4]); err == nil && m.Name == "balanceOf" {
		args, _ := m.Inputs.Unpack(data[4:])
		bal := c.balances[[2]common.Address{to, args[0].(common.Address)}]
		if bal == nil {
			bal = new(big.Int)
		}
		return true, packOut(abiutil.Erc20ABI, "balanceOf", bal)
	}
	if m, err := fakePoolABI.MethodById(data[:4]); err == nil {
		view, lender := m.Name, 0
		if view == "venueInfo" {
			args, _ := m.Inputs.Unpack(data[4:])
			lender = int(args[0].(uint8))
			view += strconv.Itoa(lender)
		}
		if ret, set := c.poolAnswers[to][view]; set {
			return ret != nil, ret
		}
		ver := c.poolCodeVersion
		if ver == 0 {
			ver = poolCodeVersionCurrent
		}
		switch {
		case m.Name == "poolCodeVersion" && !c.noPoolCodeVersion:
			return true, packOut(fakePoolABI, m.Name, ver)
		case m.Name == "poolCodeVersion" || ver < 5:
			return false, nil // a pool before version 5 has none of the other views
		case m.Name == "venueCount":
			return true, packOut(fakePoolABI, m.Name, big.NewInt(int64(len(c.lenders[to]))))
		case m.Name == "venueInfo":
			if lender >= len(c.lenders[to]) {
				return false, nil
			}
			return true, c.lenders[to][lender].info()
		case m.Name == "swapSteps":
			if c.swapStepsAt == nil {
				return false, nil
			}
			args, _ := m.Inputs.Unpack(data[4:])
			ok, word := c.swapStepsAt(to, args[0].(common.Address), args[1].(common.Address), args[2].(*big.Int), at, number)
			if !ok || word == nil {
				return false, nil
			}
			return true, packOut(fakePoolABI, "swapSteps", word)
		case m.Name == "complianceConfig":
			return true, packOut(fakePoolABI, m.Name, common.Address{}, uint8(0), uint8(0))
		}
		return true, packOut(fakePoolABI, m.Name, []common.Address{})
	}
	id, l := c.doorListing(to)
	if l == nil {
		return true, nil // a call to an account with no code succeeds with no data
	}
	m, err := doorABI.MethodById(data[:4])
	if err != nil {
		return false, nil
	}
	switch m.Name {
	case "FRONT":
		f := c.front
		if l.wrongFront != (common.Address{}) {
			f = l.wrongFront
		}
		return true, packOut(doorABI, "FRONT", f)
	case "LISTING":
		if l.wrongListing != 0 {
			id = l.wrongListing
		}
		return true, packOut(doorABI, "LISTING", big.NewInt(int64(id)))
	case "TOKEN0":
		return true, packOut(doorABI, "TOKEN0", l.view.Token0)
	case "TOKEN1":
		return true, packOut(doorABI, "TOKEN1", l.view.Token1)
	case "quote":
		args, _ := m.Inputs.Unpack(data[4:])
		tokenIn, tokenOut, amountIn := args[0].(common.Address), args[1].(common.Address), args[2].(*big.Int)
		dir := -1
		if tokenIn == l.view.Token0 && tokenOut == l.view.Token1 {
			dir = 0
		} else if tokenIn == l.view.Token1 && tokenOut == l.view.Token0 {
			dir = 1
		}
		if dir < 0 {
			return false, crypto.Keccak256([]byte("UnsupportedPair()"))[:4]
		}
		out, err := c.quoteAtCall(l, dir, amountIn, at, number, sub, randao)
		if err != nil {
			return false, crypto.Keccak256([]byte(err.Error() + "()"))[:4]
		}
		return true, packOut(doorABI, "quote", out)
	case "quoteFillable":
		args, _ := m.Inputs.Unpack(data[4:])
		tokenIn, amountIn := args[0].(common.Address), args[2].(*big.Int)
		dir := 0
		if tokenIn == l.view.Token1 {
			dir = 1
		}
		side := l.sides[dir]
		if side.dark || len(side.rungs) == 0 {
			return false, crypto.Keccak256([]byte("NoFill()"))[:4]
		}
		fill := new(big.Int).Set(amountIn)
		if top := big.NewInt(side.rungs[len(side.rungs)-1].upTo); fill.Cmp(top) > 0 {
			fill = top
		}
		nowMs, ageNow := c.clockAt(at, number, sub, randao)
		if l.stale(ageNow) {
			return false, crypto.Keccak256([]byte("NoFill()"))[:4]
		}
		keep := 1_000_000 - l.cutAt(dir, nowMs, ageNow)
		out, err := side.quoteKeeping(fill, keep)
		if err == nil && l.outCap[dir] != 0 && out.Cmp(big.NewInt(l.outCap[dir])) > 0 {
			err = errNoFill // no prefix search: the side's top is not sampled
			if l.fillableUnderCap {
				// the largest prefix whose output is within the bound
				lo, hi := big.NewInt(0), new(big.Int).Set(fill)
				for new(big.Int).Sub(hi, lo).Cmp(big.NewInt(1)) > 0 {
					mid := new(big.Int).Rsh(new(big.Int).Add(lo, hi), 1)
					if o, e := side.quoteKeeping(mid, keep); e == nil && o.Cmp(big.NewInt(l.outCap[dir])) <= 0 {
						lo = mid
					} else {
						hi = mid
					}
				}
				fill = lo
				out, err = side.quoteKeeping(fill, keep)
			}
		}
		if err != nil {
			return false, crypto.Keccak256([]byte(err.Error() + "()"))[:4]
		}
		return true, packOut(doorABI, "quoteFillable", fill, out)
	}
	return false, nil
}

// quoteAt is the door's quote of listing l in direction dir in a block of second at and number, on the head's state.
func (c *fakeChain) quoteAt(l *fakeListing, dir int, amountIn *big.Int, at, number uint64) (*big.Int, error) {
	return c.quoteAtCall(l, dir, amountIn, at, number, -1, -1)
}

// quoteAtMs is the door's quote of listing l in direction dir in block number at exact unix millisecond ms placed via
// prevRandao (BEP-706).
func (c *fakeChain) quoteAtMs(l *fakeListing, dir int, amountIn *big.Int, ms, number uint64) (*big.Int, error) {
	return c.quoteAtCall(l, dir, amountIn, ms/1000, number, -1, int64(ms%1000))
}

// quoteAtSub is quoteAt where BaseTime stores the sub-second sub (-1: the head's).
func (c *fakeChain) quoteAtSub(l *fakeListing, dir int, amountIn *big.Int, at, number uint64,
	sub int64) (*big.Int, error) {
	return c.quoteAtCall(l, dir, amountIn, at, number, sub, -1)
}

func (c *fakeChain) quoteAtCall(l *fakeListing, dir int, amountIn *big.Int, at, number uint64,
	sub, randao int64) (*big.Int, error) {
	if l.shrinkAt != 0 && at >= l.shrinkAt && amountIn.Cmp(big.NewInt(l.shrinkTo)) > 0 {
		return nil, errNoFill
	}
	if l.minIn[dir] != 0 && amountIn.Cmp(big.NewInt(l.minIn[dir])) < 0 {
		return nil, errBelowMinimum
	}
	nowMs, ageNow := c.clockAt(at, number, sub, randao)
	if l.stale(ageNow) {
		return nil, errNoFill
	}
	keep := 1_000_000 - l.cutAt(dir, nowMs, ageNow)
	if r := l.route[dir]; r.routes(amountIn, number) {
		// the pool's preview: the walk with custody lifted, less its fee, up to its caps
		if r.routeTo != 0 && amountIn.Cmp(big.NewInt(r.routeTo)) > 0 ||
			amountIn.Cmp(big.NewInt(r.refused[0])) > 0 && amountIn.Cmp(big.NewInt(r.refused[1])) <= 0 ||
			r.refuses != nil && r.refuses(amountIn, at) {
			return nil, errNoFill
		}
		return l.sides[dir].quoteKeeping(amountIn, keep-r.feePpm)
	}
	out, err := l.sides[dir].quoteKeeping(amountIn, keep)
	if err == nil && l.outCap[dir] != 0 && out.Cmp(big.NewInt(l.outCap[dir])) > 0 {
		return nil, errNoFill
	}
	return out, err
}

func zeroView() DoorView {
	z := func() *big.Int { return new(big.Int) }
	return DoorView{PairWord: z(), BidFillMs: z(), AskFillMs: z(), Ticket: z(), Word: z(),
		Depth: [4]*big.Int{z(), z(), z(), z()}}
}

// fakeHigh is the quote's high half a fake listing's desk answers for its boards: each side the largest total, 511 x
// 4^15 board units, in one tier, its reference the edge at or ahead of the side's running amount (rounded up), so the
// side offers its whole total (PropAMMWords.hPlace).
func fakeHigh(bid, ask uint64) uint64 {
	const u = 8 << 30 // the reference unit at exponent 15
	side := func(filled uint64) (total13, ladder12, ref uint64) {
		return 511 + 15*512, 7, (filled + u - 1) / u % 128
	}
	tb, lb, rb := side(bid)
	ta, la, ra := side(ask)
	return tb + ta<<13 + lb<<26 + la<<38 + rb<<50 + ra<<57
}

// answered is the listing's doorView as the front answers it: its step base (10 ppm where the fixture names none), the
// pair word's board exponents (16 where the fixture names none, so a side's "left" covers any fixture's output), and
// its depth words, the quote's high half (l.high or fakeHigh) and each side's "left" over the boards the front stores
// (PropAMMLandingCore._left, including PropAMMWords.hCut), so the tracker's reading of them is the chain's.
func (l *fakeListing) answered() DoorView { return l.answeredAt(1000 + 4_096) }

func (l *fakeListing) answeredAt(sightMs uint64) DoorView {
	v := l.view
	if v.Pool == (common.Address{}) {
		return v
	}
	if v.StepPpm == 0 {
		v.StepPpm = 10
	}
	pw := new(big.Int)
	if v.PairWord != nil {
		pw.Set(v.PairWord)
	}
	for _, at := range []uint{112, 120} {
		if bits(pw, at, 8) == 0 {
			pw.Or(pw, new(big.Int).Lsh(big.NewInt(16), at))
		}
	}
	v.PairWord = pw
	filled := [2]uint64{bits(l.boards[0], 52, 40), bits(l.boards[1], 52, 40)}
	h := l.high
	if h == 0 {
		h = fakeHigh(filled[0], filled[1])
	}
	ts := bits(v.Word, 72, 48)
	left := func(bid bool, side int) *big.Int {
		b := l.boards[side]
		sideExp := (h >> 22) & 15
		if bid {
			sideExp = (h >> 9) & 15
		}
		if ts < bits(b, 4, 48)+sightMs && bits(b, 247, 4) > sideExp {
			return new(big.Int)
		}
		exp, _ := boardExp(pw, !bid)
		return new(big.Int).Mul(new(big.Int).SetUint64(highLeft(h, bid, filled[side])), tenTo(uint64(exp)))
	}
	v.Depth = [4]*big.Int{new(big.Int).SetUint64(h), new(big.Int), left(true, 0), left(false, 1)}
	return v
}

// node is the chain behind a node at block, its clock anchored there where no test anchored it.
func (c *fakeChain) node(t testing.TB, block uint64) *node {
	n := newNode(t, block, c.respond, c.code, c.storage)
	n.baseTime, c.t = c.baseTimeAt(), t
	if c.clockBlock0 == 0 {
		c.clockBlock0, c.clockMs0 = block, n.time*1000+c.subMs
	}
	return n
}

// storage answers a storage read: each listing's controls word, source ids, live source word, session word and board
// words at their slots in the front, each source's entry at its slot and the front's ids word at its own, every other
// slot zero. A desk's slot map is answered whole (slotMapOf), never a word of it here.
func (c *fakeChain) storage(a common.Address, slot common.Hash) common.Hash {
	if v, ok := c.headSlots[a][slot]; ok {
		return v
	}
	if slot == common.BigToHash(big.NewInt(deskWordSlot)) {
		for desk := range c.deskWords {
			if c.cellFor(desk) == a {
				return common.BigToHash(c.deskWords[desk])
			}
		}
	}
	if a != c.front {
		return common.Hash{}
	}
	if slot == testImplSlot {
		if c.impl != (common.Address{}) {
			return common.BytesToHash(c.impl[:])
		}
		return common.BytesToHash(testImpl[:])
	}
	if slot == testIdsSlot {
		return c.idsWord()
	}
	for id, l := range c.listings {
		if l.session != nil && recordSlot(id, 13) == slot {
			return common.BigToHash(l.session)
		}
		if l.sourceIds != nil && recordSlot(id, 10) == slot {
			return common.BigToHash(l.sourceIds)
		}
		if recordSlot(id, 2) == slot {
			return common.BigToHash(c.liveWord(l))
		}
		for k, board := range l.boards {
			if board != nil && recordSlot(id, int64(boardBidWord+k)) == slot {
				if c.movedBoards {
					board = new(big.Int).Lsh(board, 26)
				}
				return common.BigToHash(board)
			}
		}
		if l.settings != nil && recordSlot(id, settingsWord) == slot {
			return common.BigToHash(l.settings)
		}
	}
	for id, e := range c.sources {
		if sourceEntrySlot(id) == slot {
			return common.BigToHash(e)
		}
	}
	return common.Hash{}
}

// liveWord is a listing's record word 2: its price where set, else the primary's entry as the front copies it (its
// address, window and guard), zero where it is bound to none.
func (c *fakeChain) liveWord(l *fakeListing) *big.Int {
	if l.price != nil {
		return l.price
	}
	if l.sourceIds == nil {
		return new(big.Int)
	}
	return liveOf(c.sources[uint32(bits(l.sourceIds, 0, 32))], false)
}

// liveOf is the record word 2 the front writes for a listing reading entry e, its backup where onBackup.
func liveOf(e *big.Int, onBackup bool) *big.Int {
	if e == nil {
		return new(big.Int)
	}
	keep := new(big.Int).Sub(new(big.Int).Lsh(big.NewInt(1), 160), big.NewInt(1))
	keep.Or(keep, new(big.Int).Lsh(big.NewInt(0xff), 236))
	keep.SetBit(keep, 247, 1)
	w := new(big.Int).And(e, keep)
	if onBackup {
		w.SetBit(w, 244, 1)
	}
	return w
}

// testImplSlot is the ERC-1967 implementation slot, keccak256("eip1967.proxy.implementation") - 1.
var testImplSlot = common.HexToHash("0x360894a13ba1a3210667c828492db98dca3e2076cc3735a920a3ca505d382bbc")

// sourceEntrySlot is the front's storage slot of a price source's entry: keccak256(abi.encode(id, namespace + 15)).
func sourceEntrySlot(id uint32) common.Hash {
	base := new(big.Int).Add(frontStore.Big(), big.NewInt(15))
	return crypto.Keccak256Hash(common.BigToHash(big.NewInt(int64(id))).Bytes(), common.BigToHash(base).Bytes())
}

// recordSlot is the front's storage slot of word w of a listing's record.
func recordSlot(listing uint32, w int64) common.Hash {
	return listingSlot(listing, w)
}
