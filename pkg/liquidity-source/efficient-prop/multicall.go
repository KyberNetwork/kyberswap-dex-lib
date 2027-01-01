package efficientprop

import (
	"bytes"
	"context"
	"fmt"
	"math/big"
	"slices"
	"strings"

	"github.com/KyberNetwork/ethrpc"
	"github.com/ethereum/go-ethereum/accounts/abi"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/ethereum/go-ethereum/rpc"
	"golang.org/x/sync/errgroup"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/titan"
	abiutil "github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/abi"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/eth"
)

// call is one call of a multicall the tracker sends itself, as one element of a JSON-RPC batch, so that it can carry
// a block override, which ethrpc's requests cannot.
type call struct {
	abi    *abi.ABI
	target common.Address
	method string
	params []any
}

type mcCall struct {
	Target   common.Address
	CallData []byte
}

type mcResult struct {
	Success    bool
	ReturnData []byte
}

// override is an eth_call block override: the block's unix second and, where not zero, its number; where precompile is
// set, the block's prevRandao carrying precompileMs's sub-second remainder (0..999) for BNB Chain's BEP-706
// millisecond precompile (0x70) and whether 0x70 answered at the head (msAnswered); where baseTimeMs is not zero, a
// state override of BaseTime's slot 0 (BaseTime at baseTime), the sub-second it adds to the block's second, so BaseTime
// answers baseTimeMs (frontClock.place); and, where state is set, a /state answer's overrides, the slots its target
// block's updates write (a front read through /state). The state is otherwise the pinned block's: the chain writes
// BaseTime's sub-second each block, and a block override does not move it.
type override struct {
	time, number uint64
	precompileMs uint64
	precompile   bool
	msAnswered   bool
	baseTimeMs   uint64
	baseTime     common.Address
	state        *titan.State
}

// multicallElem is an eth_call of Multicall3's tryAggregate(false, calls) pinned to block, run in the block o names
// where o.time is not zero (a block override), with BaseTime set as o says, its raw answer into out.
func multicallElem(multicall common.Address, calls []call, block *big.Int, o override,
	out *hexutil.Bytes) (rpc.BatchElem, error) {
	mc := make([]mcCall, len(calls))
	for k, c := range calls {
		data, err := c.abi.Pack(c.method, c.params...)
		if err != nil {
			return rpc.BatchElem{}, err
		}
		mc[k] = mcCall{Target: c.target, CallData: data}
	}
	data, err := abiutil.Multicall3ABI.Pack("tryAggregate", false, mc)
	if err != nil {
		return rpc.BatchElem{}, err
	}
	args := []any{map[string]any{"to": multicall, "data": hexutil.Bytes(data)}, hexutil.EncodeBig(block)}
	return rpc.BatchElem{Method: "eth_call", Args: append(args, overrideArgs(o)...), Result: out}, nil
}

// multiRead is calls asked at one block under one override in as many eth_calls as PoolTracker.calls asks for. The first
// asks lead, which holds the block's own reads (blockCalls, or none) from place on, and its share of asks; each other
// asks the same block reads and its share. The shares are dealt out call by call, so that each holds as many of the
// dear ones as the next.
type multiRead struct {
	at, lead, asks int // its first element's place in the batch; how many calls lead and asks are
	place, reads   int // where in lead the block's own reads begin, and how many they are
	raws           []hexutil.Bytes
}

// askAll adds to batch the eth_calls that read lead and asks.
func (t *PoolTracker) askAll(batch []rpc.BatchElem, multicall common.Address, lead []call, place, reads int,
	asks []call, block *big.Int, o override) (*multiRead, []rpc.BatchElem, error) {
	most := int(t.calls.Load())
	parts := max(1, (len(asks)+most-1)/most)
	r := &multiRead{at: len(batch), lead: len(lead), asks: len(asks), place: place, reads: reads,
		raws: make([]hexutil.Bytes, parts)}
	for k := range parts {
		calls := slices.Clone(lead)
		if k > 0 {
			calls = slices.Clone(lead[place : place+reads])
		}
		for i := k; i < len(asks); i += parts {
			calls = append(calls, asks[i])
		}
		elem, err := multicallElem(multicall, calls, block, o, &r.raws[k])
		if err != nil {
			return nil, nil, err
		}
		batch = append(batch, elem)
	}
	return r, batch, nil
}

// answers are lead's answers, then asks', of the batch asked: each call's return data, nil where it reverted. One
// eth_call the node refused, or ran in another block than the first (ErrMisplaced), fails them all, so no side is read
// with sizes missing.
func (r *multiRead) answers(batch []rpc.BatchElem) ([][]byte, error) {
	out, parts := make([][]byte, r.lead+r.asks), len(r.raws)
	for k, raw := range r.raws {
		if err := batch[r.at+k].Error; err != nil {
			return nil, err
		}
		head := r.reads
		if k == 0 {
			head = r.lead
		}
		rets, err := unpackTry(raw, head+(r.asks-k+parts-1)/parts)
		if err != nil {
			return nil, err
		}
		if k == 0 {
			copy(out, rets[:head])
		} else if !slices.EqualFunc(rets[:head], out[r.place:r.place+r.reads], bytes.Equal) {
			return nil, ErrMisplaced
		}
		for i, ret := range rets[head:] {
			out[r.lead+k+i*parts] = ret
		}
	}
	return out, nil
}

// send asks batch of the node as Config.CallsAtOnce says: each eth_call in a request of its own and that many at a
// time, or at most maxRequests in one JSON-RPC batch and several of those at once. Where an eth_call ran out of the gas
// the node grants one, the tracker's next reads ask half as many calls in one, down to minCalls.
func (t *PoolTracker) send(ctx context.Context, batch []rpc.BatchElem) error {
	most := t.calls.Load()
	g, ctx := errgroup.WithContext(ctx)
	size := maxRequests
	if n := t.cfg.callsAtOnce(); n > 1 {
		g.SetLimit(n)
		size = 1
	}
	for part := range slices.Chunk(batch, size) {
		g.Go(func() error {
			return eth.BatchCallWithRetry(ctx, t.ethrpcClient.GetETHClient().Client(), part, eth.DefaultBatchRetry)
		})
	}
	if err := g.Wait(); err != nil {
		return err
	}
	if slices.ContainsFunc(batch, func(b rpc.BatchElem) bool { return outOfGas(b.Error) }) {
		t.calls.CompareAndSwap(most, max(minCalls, most/2)) // reads at once that all ran out halve it once
	}
	return nil
}

// outOfGas is whether a node's error says an eth_call ran out of the gas it grants one: "out of gas" on geth and reth,
// alone or with more beside it, "OutOfGas" elsewhere.
func outOfGas(err error) bool {
	return err != nil && strings.Contains(strings.ToLower(strings.ReplaceAll(err.Error(), " ", "")), "outofgas")
}

// tryAll sends req's calls in one multicall, and refuses an answer that holds another number of results than calls,
// which ethrpc returns with no error and no results.
func tryAll(req *ethrpc.Request) (*ethrpc.Response, error) {
	resp, err := req.TryAggregate()
	if err == nil && len(resp.Result) != len(req.Calls) {
		return nil, fmt.Errorf("%w: a multicall of %d calls answered another number", ErrInvalidState, len(req.Calls))
	}
	return resp, err
}

// tryHead sends req's calls at the head in one multicall. The answer's BlockNumber is the chain's own block they were
// read in, nil where it was not read: on an Arbitrum chain the multicall may answer the parent chain's, so ArbSys is
// asked beside them.
func (c *Config) tryHead(req *ethrpc.Request) (*ethrpc.Response, error) {
	if !arbitrumChains[c.ChainID] {
		return req.TryBlockAndAggregate()
	}
	var own *big.Int
	calls := len(req.Calls)
	resp, err := req.AddCall(&ethrpc.Call{ABI: arbSysABI, Target: hexutil.Encode(arbSys[:]), Method: "arbBlockNumber"},
		[]any{&own}).TryBlockAndAggregate()
	if err != nil {
		return resp, err
	}
	resp.BlockNumber = nil
	if len(resp.Result) == calls+1 {
		if resp.Result[calls] {
			resp.BlockNumber = own
		}
		resp.Result = resp.Result[:calls]
	}
	return resp, nil
}

// blockCalls are blockCalls on the config's chain: on an Arbitrum chain the block's number is ArbSys's.
func (c *Config) blockCalls(multicall common.Address, o override) []call {
	calls := blockCalls(multicall, o)
	if arbitrumChains[c.ChainID] {
		calls[1] = call{abi: &arbSysABI, target: arbSys, method: "arbBlockNumber"}
	}
	return calls
}

// overrideArgs are an eth_call's state and block overrides for o; none where o.time is zero.
func overrideArgs(o override) []any {
	if o.time == 0 {
		return nil
	}
	blockOverride := map[string]any{"time": hexutil.Uint64(o.time)}
	if o.number != 0 {
		blockOverride["number"] = hexutil.Uint64(o.number)
	}
	if o.precompile {
		blockOverride["prevRandao"] = common.BigToHash(new(big.Int).SetUint64(o.precompileMs % 1000)).Hex()
	}
	state := map[string]any{}
	if o.state != nil {
		for a, acct := range o.state.Overrides {
			state[a.Hex()] = acct
		}
	}
	if o.baseTimeMs != 0 {
		state[o.baseTime.Hex()] = map[string]any{"stateDiff": map[string]any{
			common.Hash{}.Hex(): common.BigToHash(new(big.Int).SetUint64(o.baseTimeMs % 1000)).Hex()}}
	}
	return []any{state, blockOverride}
}

// unpackTry is a tryAggregate answer of n calls: each call's return data, nil where it reverted.
func unpackTry(raw []byte, n int) ([][]byte, error) {
	return unpackResults("tryAggregate", raw, n)
}

// unpackResults is the answer of n calls sent by Multicall3's method, tryAggregate or tryBlockAndAggregate, whose last
// output is the calls' results: each call's return data, nil where it reverted.
func unpackResults(method string, raw []byte, n int) ([][]byte, error) {
	vals, err := abiutil.Multicall3ABI.Unpack(method, raw)
	if err != nil || len(vals) == 0 {
		return nil, ErrInvalidState
	}
	res := *abi.ConvertType(vals[len(vals)-1], new([]mcResult)).(*[]mcResult)
	if len(res) != n {
		return nil, ErrInvalidState
	}
	out := make([][]byte, n)
	for k, r := range res {
		if r.Success {
			out[k] = r.ReturnData
			if out[k] == nil {
				out[k] = []byte{}
			}
		}
	}
	return out, nil
}

// unpackUint is a call's one uint256 answer; nil where it reverted or answered something else.
func unpackUint(a *abi.ABI, method string, ret []byte) *big.Int {
	if ret == nil {
		return nil
	}
	vals, err := a.Methods[method].Outputs.Unpack(ret)
	if err != nil || len(vals) == 0 {
		return nil
	}
	v, _ := vals[0].(*big.Int)
	return v
}
