// Package tracker reads a pair's exact state (unipoolv3.State) from a node: every storage word a later swap can read
// and the pair's two token balances, all at one block.
package tracker

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sync"
	"sync/atomic"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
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
	// ErrBehind: the node's latest block is older than the last read, whose newer state must stay.
	ErrBehind = errors.New("node behind the last read")
)

// maxSlotsPerCall keeps a storage call (2,100 gas a slot) far under the gas nodes cap an eth_call at.
const maxSlotsPerCall = 4096

// maxCallsPerRequest keeps an HTTP request near 1 MB, a slot being 64 hex digits of calldata: nodes refuse a request
// body of a few megabytes (5 MiB on geth by default, less on some providers).
const maxCallsPerRequest = 4

// sloadCode returns the storage words its calldata lists. Run at the pair's address by a state override, it reads the
// pair's storage in one eth_call:
//
//	for (i = 0; i < calldatasize; i += 32) mstore(i, sload(calldataload(i))); return(0, calldatasize)
var sloadCode = hexutil.MustDecode("0x5f5b8035548152602001368110600157365ff3")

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
// block's or an error. The ticks are found in the pair's storage at that block alone: those set in its four bitmaps,
// the only ones a swap walks, and those sharing their version words. No log is read: a read needs no block but the
// latest, after a reorg as on a first read. prev is the last read, whose state a node behind it must not replace and
// whose ticks' slots are read ahead.
func (r *Reader) Read(ctx context.Context, pair common.Address, prev *unipoolv3.State) (*unipoolv3.State, error) {
	var head *header
	if err := r.batch(ctx, []rpc.BatchElem{headerCall("latest", &head)}); err != nil {
		return nil, err
	}
	if head == nil {
		return nil, errors.New("eth_getBlockByNumber: no latest block")
	}
	if prev != nil && uint64(head.Number) < prev.ReadAt.Number {
		return nil, fmt.Errorf("%w: block %d, read at %d", ErrBehind, head.Number, prev.ReadAt.Number)
	}
	st := unipoolv3.State{ReadAt: unipoolv3.Block{Number: uint64(head.Number), Timestamp: uint64(head.Timestamp)}}
	w := &words{reader: r, pair: pair, read: map[uint256.Int]uint256.Int{},
		at: map[string]any{"blockHash": head.Hash, "requireCanonical": true}}
	// the pair's own code (once a reader found it to be the proxy, never again: an address's code never changes), the
	// beacon the pair proxies through and the code it serves are checked with the first words, before any word is looked
	// at: a pair this reader refuses costs that one batch
	var implementation, beacon, code hexutil.Bytes
	check := []rpc.BatchElem{w.view(r.beacon, "0x5c60da1b", &implementation), // implementation()
		w.load([]uint256.Int{*beaconSlot}, &beacon)}
	_, proxied := r.proxies.Load(pair)
	if !proxied {
		check = append(check, rpc.BatchElem{Method: "eth_getCode", Args: []any{pair, w.at}, Result: &code})
	}
	var walk tickWalk
	first := append(scalarSlots(), walk.slots(w)...)
	if prev != nil {
		first = append(first, readAhead(prev)...)
		slices.SortFunc(first, func(a, b uint256.Int) int { return a.Cmp(&b) })
		first = slices.Compact(first)
	}
	if err := w.fetch(ctx, first, check...); err != nil {
		return nil, err
	}
	if !proxied {
		if hash := crypto.Keccak256Hash(code); hash != r.proxyhash {
			return nil, fmt.Errorf("%w: pair code hash %s", ErrImplementation, hash)
		}
		r.proxies.Store(pair, struct{}{})
	}
	if len(beacon) != 32 {
		return nil, fmt.Errorf("%d bytes of storage for the beacon slot", len(beacon))
	}
	err := r.checkImplementation(ctx, common.BytesToAddress(beacon), common.BytesToAddress(implementation))
	if err != nil {
		return nil, err
	}

	decodePair(w.from(storageMain), &st.Pair)
	var balances [2]hexutil.Bytes
	views := make([]rpc.BatchElem, 2)
	for side := range 2 {
		base := tokenBase(side)
		decodeToken(w.from(&base), &st.Token[side])
		data := "0x70a08231" + common.Bytes2Hex(common.LeftPadBytes(pair[:], 32)) // balanceOf(address)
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
	walk.assemble(w, &st)
	return &st, nil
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

// fetch reads slots, at most maxCallsPerRequest storage calls a request, and runs calls with the first.
func (w *words) fetch(ctx context.Context, slots []uint256.Int, calls ...rpc.BatchElem) error {
	chunks := slices.Collect(slices.Chunk(slots, maxSlotsPerCall))
	answers := make([]hexutil.Bytes, len(chunks))
	loads := make([]rpc.BatchElem, len(chunks))
	for i, chunk := range chunks {
		loads[i] = w.load(chunk, &answers[i])
	}
	// every request names the same block: the calls go with the first
	for i := 0; i == 0 || i < len(loads); i += maxCallsPerRequest {
		batch := slices.Concat(calls, loads[i:min(i+maxCallsPerRequest, len(loads))])
		calls = nil
		if len(batch) == 0 {
			break
		}
		if err := w.reader.batch(ctx, batch); err != nil {
			return err
		}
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
