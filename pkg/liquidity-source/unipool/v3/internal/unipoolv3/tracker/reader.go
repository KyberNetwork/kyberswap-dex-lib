// Package tracker reads a pair's exact state (unipoolv3.State) from a node: every storage word a later swap can read
// and the pair's two token balances, all at one block.
package tracker

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/ethereum/go-ethereum/core/types"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/ethereum/go-ethereum/rpc"
	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/unipool/v3/internal/unipoolv3"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/eth"
)

var (
	// ErrImplementation: the pair's own code is not the beacon proxy, or the pair is not served by the implementation
	// the simulator ports, so its state must not be simulated.
	ErrImplementation = errors.New("pair implementation not supported")
	// ErrBehind: the node's latest block is older than the snapshot to resume from.
	ErrBehind = errors.New("node behind the last read")
	// ErrIncomplete: a tick holds storage that no bitmap or log names, so the state would miss ticks.
	ErrIncomplete = errors.New("pair ticks incomplete")
)

const (
	// logOverlap is how many blocks up to the last read the next one queries the logs of again: a node may not have
	// indexed them yet when it answered.
	logOverlap = 64
	// reorgRewind is the same span when a reorg took the last read's block back: deeper than the reorgs expected.
	reorgRewind = 5
	// maxSlotsPerCall keeps a storage call (2,100 gas a slot) far under the gas nodes cap an eth_call at.
	maxSlotsPerCall = 4096
	// maxLogQueries is the most eth_getLogs sent in one batch.
	maxLogQueries = 50
)

// sloadCode returns the storage words its calldata lists. Run at the pair's address by a state override, it reads the
// pair's storage in one eth_call:
//
//	for (i = 0; i < calldatasize; i += 32) mstore(i, sload(calldataload(i))); return(0, calldatasize)
var sloadCode = hexutil.MustDecode("0x5f5b8035548152602001368110600157365ff3")

// Pair is a pair as its creation log names it.
type Pair struct {
	Address       common.Address
	CreationBlock uint64
}

// Snapshot is a pair's state and the hash of the block it was read at (State.ReadAt).
type Snapshot struct {
	State     unipoolv3.State
	BlockHash common.Hash
}

// Reader reads the pairs of one beacon.
type Reader struct {
	client    *rpc.Client
	beacon    common.Address
	codehash  common.Hash
	proxyhash common.Hash
	// checked is the last implementation whose code hash was found to be codehash: an address's code never changes.
	checked atomic.Pointer[common.Address]
	// proxies are the pairs whose own code was found to hash to proxyhash, as keys.
	proxies sync.Map
}

// NewReader returns a reader of the pairs whose own code proxyhash names, proxying through beacon, which must serve the
// code codehash names.
func NewReader(client *rpc.Client, beacon common.Address, codehash, proxyhash common.Hash) *Reader {
	return &Reader{client: client, beacon: beacon, codehash: codehash, proxyhash: proxyhash}
}

type header struct {
	Number    hexutil.Uint64 `json:"number"`
	Hash      common.Hash    `json:"hash"`
	Timestamp hexutil.Uint64 `json:"timestamp"`
}

func headerCall(block string, out **header) rpc.BatchElem {
	return rpc.BatchElem{Method: "eth_getBlockByNumber", Args: []any{block, false}, Result: out}
}

// Read reads the pair's state at the node's latest block: every read names that block's hash, so the state is one
// block's or an error. A tick enters the state by its storage; the ticks to look at are the populated ones, those prev
// holds and those the pair's logs name since prev's block, rewound further when a reorg took that block back (since
// the pair's creation when prev is nil).
func (r *Reader) Read(ctx context.Context, pair Pair, prev *Snapshot) (*Snapshot, error) {
	var head, last *header
	calls := []rpc.BatchElem{headerCall("latest", &head)}
	if prev != nil {
		calls = append(calls, headerCall(hexutil.EncodeUint64(prev.State.ReadAt.Number), &last))
	}
	if err := r.batch(ctx, calls); err != nil {
		return nil, err
	}
	if head == nil {
		return nil, errors.New("eth_getBlockByNumber: no latest block")
	}
	if prev != nil && uint64(head.Number) < prev.State.ReadAt.Number {
		return nil, fmt.Errorf("%w: block %d, read at %d", ErrBehind, head.Number, prev.State.ReadAt.Number)
	}
	from, ticks := pair.CreationBlock, []int32(nil)
	if prev != nil {
		back := uint64(reorgRewind)
		if last != nil && last.Hash == prev.BlockHash {
			back = logOverlap
		}
		next := prev.State.ReadAt.Number + 1
		from, ticks = max(from, next-min(next, back)), heldTicks(&prev.State)
	}
	st := unipoolv3.State{ReadAt: unipoolv3.Block{Number: uint64(head.Number), Timestamp: uint64(head.Timestamp)}}
	w := &words{reader: r, pair: pair.Address, read: map[uint256.Int]uint256.Int{},
		at: map[string]any{"blockHash": head.Hash, "requireCanonical": true}}
	// the pair's own code (once a reader found it to be the proxy, never again: an address's code never changes), the
	// beacon the pair proxies through and the code it serves are checked with the first logs, before any log is looked
	// at: a pair this reader refuses costs that one batch, whatever span of logs the node answers at once
	var implementation, beacon, code hexutil.Bytes
	check := []rpc.BatchElem{w.view(r.beacon, "0x5c60da1b", &implementation), // implementation()
		w.load([]uint256.Int{*beaconSlot}, &beacon)}
	_, proxied := r.proxies.Load(pair.Address)
	if !proxied {
		check = append(check, rpc.BatchElem{Method: "eth_getCode", Args: []any{pair.Address, w.at}, Result: &code})
	}
	named, err := r.namedTicks(ctx, pair.Address, from, head, check, func() error {
		if !proxied {
			if hash := crypto.Keccak256Hash(code); hash != r.proxyhash {
				return fmt.Errorf("%w: pair code hash %s", ErrImplementation, hash)
			}
			r.proxies.Store(pair.Address, struct{}{})
		}
		if len(beacon) != 32 {
			return fmt.Errorf("%d bytes of storage for the beacon slot", len(beacon))
		}
		return r.checkImplementation(ctx, common.BytesToAddress(beacon), common.BytesToAddress(implementation))
	})
	if err != nil {
		return nil, err
	}

	walk := tickWalk{cands: union(ticks, named)}
	if err := w.fetch(ctx, append(scalarSlots(), walk.slots(w)...)); err != nil {
		return nil, err
	}
	decodePair(w.from(storageMain), &st.Pair)
	var balances [2]hexutil.Bytes
	views := make([]rpc.BatchElem, 2)
	for side := range 2 {
		base := tokenBase(side)
		decodeToken(w.from(&base), &st.Token[side])
		data := "0x70a08231" + common.Bytes2Hex(common.LeftPadBytes(pair.Address[:], 32)) // balanceOf(address)
		views[side] = w.view(st.Token[side].TokenAddress, data, &balances[side])
	}
	// the bitmaps are walked down from their roots, then each tick found is read as soon as what it needs is known
	for slots := walk.slots(w); len(slots) > 0 || len(views) > 0; slots = walk.slots(w) {
		if err := w.fetch(ctx, slots, views...); err != nil {
			return nil, err
		}
		views = nil
	}
	for side := range 2 {
		if len(balances[side]) != 32 {
			return nil, fmt.Errorf("balanceOf: %d bytes", len(balances[side]))
		}
		st.Token[side].BalanceOf.SetBytes32(balances[side])
	}
	if err := walk.assemble(w, &st); err != nil {
		return nil, err
	}
	return &Snapshot{State: st, BlockHash: head.Hash}, nil
}

// checkImplementation requires the pair to proxy through the reader's beacon (beacon is the pair's beacon slot), and
// the beacon to serve the code the simulator ports.
func (r *Reader) checkImplementation(ctx context.Context, beacon, implementation common.Address) error {
	if beacon != r.beacon {
		return fmt.Errorf("%w: proxy of beacon %s", ErrImplementation, beacon)
	}
	if known := r.checked.Load(); known != nil && *known == implementation {
		return nil
	}
	var code hexutil.Bytes
	call := rpc.BatchElem{Method: "eth_getCode", Args: []any{implementation, "latest"}, Result: &code}
	if err := r.batch(ctx, []rpc.BatchElem{call}); err != nil {
		return err
	}
	if hash := crypto.Keccak256Hash(code); hash != r.codehash {
		return fmt.Errorf("%w: %s, code hash %s", ErrImplementation, implementation, hash)
	}
	r.checked.Store(&implementation)
	return nil
}

func (r *Reader) batch(ctx context.Context, calls []rpc.BatchElem) error {
	if err := eth.BatchCallWithRetry(ctx, r.client, calls, eth.DefaultBatchRetry); err != nil {
		return err
	}
	for _, c := range calls {
		if c.Error != nil {
			return fmt.Errorf("%s: %w", c.Method, c.Error)
		}
	}
	return nil
}

// namedTicks are the ticks the pair's logs name from block from to head. first is sent with the first logs, and check
// runs on its answers before any log is looked at. A span the node refuses as too wide, or whose logs it refuses as too
// many, is asked again in halves; any other refusal ends the read.
func (r *Reader) namedTicks(ctx context.Context, pair common.Address, from uint64, head *header, first []rpc.BatchElem,
	check func() error) ([]int32, error) {
	var ticks []int32
	spans := [][2]uint64{{from, uint64(head.Number)}}
	for len(spans) > 0 {
		n := min(len(spans), maxLogQueries)
		asked := slices.Clone(spans[len(spans)-n:])
		spans = spans[:len(spans)-n]
		logs := make([][]types.Log, n)
		calls := make([]rpc.BatchElem, n, n+len(first))
		for i, s := range asked {
			calls[i] = rpc.BatchElem{Method: "eth_getLogs", Result: &logs[i], Args: []any{map[string]any{"address": pair,
				"topics": []any{tickTopics()}, "fromBlock": hexutil.Uint64(s[0]), "toBlock": hexutil.Uint64(s[1])}}}
		}
		calls = append(calls, first...)
		if err := eth.BatchCallWithRetry(ctx, r.client, calls, eth.DefaultBatchRetry); err != nil {
			return nil, err
		}
		if first != nil {
			for _, c := range calls[n:] {
				if c.Error != nil {
					return nil, fmt.Errorf("%s: %w", c.Method, c.Error)
				}
			}
			if err := check(); err != nil {
				return nil, err
			}
			first = nil
		}
		for i, s := range asked {
			if err := calls[i].Error; err != nil {
				if !halvable(err) || s[0] >= s[1] {
					return nil, fmt.Errorf("eth_getLogs: %w", err)
				}
				mid := s[0] + (s[1]-s[0])/2
				spans = append(spans, [2]uint64{s[0], mid}, [2]uint64{mid + 1, s[1]})
				continue
			}
			for _, l := range logs[i] {
				if l.BlockNumber == uint64(head.Number) && l.BlockHash != head.Hash {
					return nil, fmt.Errorf("eth_getLogs: block %d was replaced", l.BlockNumber)
				}
				tick, err := tickOfLog(&l)
				if err != nil {
					return nil, err
				}
				ticks = append(ticks, tick...)
			}
		}
	}
	return union(ticks), nil
}

var (
	// spanRefusals are words of a node's refusal of a span of logs as too wide, or of its logs as too many or too slow to
	// gather: a narrower span gets past it.
	spanRefusals = []string{"range", "limit", "too many", "exceed", "more than", "response size", "query returned",
		"too large", "query timeout"}
	// throttles are words of a refusal the halves of the span would meet too: the node throttles the caller, or ran out
	// of time or capacity for it. A throttle also says "limit", "too many" or "exceeded".
	throttles = []string{"too many requests", "rate limit", "rate-limit", "ratelimit", "throttl", "request limit",
		"request rate", "compute units", "capacity", "quota", "timed out", "deadline exceeded"}
	// tooManyRequests is the HTTP status of a throttle, as a word: a block number in hex ("0x429") is not one.
	tooManyRequests = regexp.MustCompile(`\b429\b`)
)

// halvable is whether a node's error for a span of logs refuses the span's width or its logs' size, the only refusal
// worth asking the span's halves for.
func halvable(err error) bool {
	var refused rpc.Error
	if !errors.As(err, &refused) {
		return false
	}
	msg := strings.ToLower(err.Error())
	has := func(words []string) bool {
		return slices.ContainsFunc(words, func(word string) bool { return strings.Contains(msg, word) })
	}
	return !tooManyRequests.MatchString(msg) && !has(throttles) && has(spanRefusals)
}

// words are the pair's storage words read so far, at one block.
type words struct {
	reader *Reader
	pair   common.Address
	at     map[string]any // the block, by hash
	read   map[uint256.Int]uint256.Int
}

// view is an eth_call at the block.
func (w *words) view(to common.Address, data string, out *hexutil.Bytes) rpc.BatchElem {
	return rpc.BatchElem{Method: "eth_call", Args: []any{map[string]any{"to": to, "data": data}, w.at}, Result: out}
}

// load is the eth_call that reads slots at the block into out, a word each: the storage reader run at the pair's
// address.
func (w *words) load(slots []uint256.Int, out *hexutil.Bytes) rpc.BatchElem {
	data := make(hexutil.Bytes, 0, 32*len(slots))
	for _, s := range slots {
		key := s.Bytes32()
		data = append(data, key[:]...)
	}
	return rpc.BatchElem{Method: "eth_call", Result: out, Args: []any{map[string]any{"to": w.pair, "data": data}, w.at,
		map[common.Address]any{w.pair: map[string]any{"code": hexutil.Bytes(sloadCode)}}}}
}

// fetch reads slots, and runs calls in the same batch.
func (w *words) fetch(ctx context.Context, slots []uint256.Int, calls ...rpc.BatchElem) error {
	chunks := slices.Collect(slices.Chunk(slots, maxSlotsPerCall))
	answers := make([]hexutil.Bytes, len(chunks))
	for i, chunk := range chunks {
		calls = append(calls, w.load(chunk, &answers[i]))
	}
	if err := w.reader.batch(ctx, calls); err != nil {
		return err
	}
	for i, chunk := range chunks {
		if len(answers[i]) != 32*len(chunk) {
			return fmt.Errorf("%d bytes of storage for %d slots", len(answers[i]), len(chunk))
		}
		for j, s := range chunk {
			w.read[s] = *new(uint256.Int).SetBytes32(answers[i][32*j:])
		}
	}
	return nil
}

func (w *words) has(s *uint256.Int) bool {
	_, ok := w.read[*s]
	return ok
}

func (w *words) word(s *uint256.Int) *uint256.Int {
	v := w.read[*s]
	return &v
}

// from gives a struct's words by their offset from its first slot.
func (w *words) from(base *uint256.Int) func(uint64) *uint256.Int {
	return func(k uint64) *uint256.Int {
		s := add(base, k)
		return w.word(&s)
	}
}
