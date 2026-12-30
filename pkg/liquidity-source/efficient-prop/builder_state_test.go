package efficientprop

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"math/big"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/KyberNetwork/ethrpc"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/ethereum/go-ethereum/core/types"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/ethereum/go-ethereum/ethclient"
	"github.com/ethereum/go-ethereum/rpc"
	"github.com/goccy/go-json"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/titan"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/test"
)

// create3Child is the account a CREATE3 deployment of salt id by deployer lands at: the proxy at CREATE2(deployer, id,
// the proxy's creation code hash), then that proxy's first CREATE. A builder build's price contract of source id is
// its front's child (the front's own address for the fill's call).
func create3Child(deployer common.Address, id uint32) common.Address {
	h := common.HexToHash("0x21c35dbe1b344a2488cf3321d6ce542f8e9f305544ff09e4993a62319a497c1f")
	proxy := crypto.CreateAddress2(deployer, common.BigToHash(big.NewInt(int64(id))), h[:])
	return crypto.CreateAddress(proxy, 1)
}

// stateEntry is one /state entry: each account's slots its update writes.
type stateEntry map[common.Address]map[common.Hash]common.Hash

// setEntries makes the map's target block number at slot's second (no slot where slot is 0), with the entries named.
func (s *stateServer) setEntries(slot, number uint64, entries map[string]stateEntry) {
	m := map[string]any{"blockNumber": hexutil.EncodeUint64(number)}
	if slot != 0 {
		m["slot"] = slot
	}
	for key, e := range entries {
		so := map[string]any{}
		for a, slots := range e {
			sd := map[string]string{}
			for k, v := range slots {
				sd[k.Hex()] = v.Hex()
			}
			so[a.Hex()] = map[string]any{"stateDiff": sd, "balance": "0x0", "nonce": "0x1"}
		}
		m[key] = map[string]any{"stateOverride": so}
	}
	s.mu.Lock()
	s.m = m
	s.mu.Unlock()
}

// printIDs are the print listing's primary and backup source ids, each a builder build's price contract.
var printIDs = [2]uint32{9, 10}

// printSlots are a price contract's two slots as its update writes them.
var printSlots = map[common.Hash]common.Hash{{}: common.HexToHash("0x4001"),
	common.BigToHash(big.NewInt(1)): common.HexToHash("0x4002")}

// cellSlots is the listing's quote contract's pair slot 0 quote word as its update for block target writes it, with
// extra set in its
// unused bits so two answers' entries can be told apart.
func cellSlots(target uint64, carry bool, extra uint) map[common.Hash]common.Hash {
	w := deskSlot0(target, carry)
	if extra != 0 {
		w.SetBit(w, int(extra), 1)
	}
	return map[common.Hash]common.Hash{quoteKey(0): common.BigToHash(w)}
}

// printChain is ethChain's listing 1 bound PRINT to a primary and a backup price contract of the builder build, reading
// its backup where onBackup, the source it reads guarded where guarded.
func printChain(onBackup, guarded bool) *fakeChain {
	chain := ethChain()
	l := chain.listings[1]
	l.view.Scopes = 0 // PRINT
	l.sourceIds = new(big.Int).SetUint64(uint64(printIDs[0]) | uint64(printIDs[1])<<32)
	for k, id := range printIDs {
		e := new(big.Int).SetBytes(create3Child(testFront, id).Bytes())
		e.Or(e, new(big.Int).Lsh(big.NewInt(8), 240))
		if guarded && k == 0 {
			e.SetBit(e, 247, 1)
		}
		chain.sources[id] = e
	}
	// a builder build's live source word: the id it reads (bits 0-31), its window and, on the backup, bit 244
	live := new(big.Int).SetUint64(uint64(printIDs[0]))
	if onBackup {
		live.SetUint64(uint64(printIDs[1])).SetBit(live, 244, 1)
	}
	live.Or(live, new(big.Int).Lsh(big.NewInt(8), 240))
	if guarded {
		live.SetBit(live, 247, 1)
	}
	l.price = live
	return chain
}

// printConfig is ethConfig approving both of printChain's price contracts.
func printConfig(urls ...string) *Config {
	cfg := ethConfig(urls[0])
	cfg.Fronts[0].Titan.URLs = urls
	for _, id := range printIDs {
		a := create3Child(testFront, id)
		cfg.Fronts[0].ApprovedSources = append(cfg.Fronts[0].ApprovedSources, hexutil.Encode(a[:]))
	}
	return cfg
}

// targetCalls are the calls the node ran in block number under a state override.
func targetCalls(n *node, number uint64) []sent {
	var out []sent
	for _, c := range n.calls() {
		if c.number == number && c.state != nil {
			out = append(out, c)
		}
	}
	return out
}

// A builder build's price contract of a source is the front's CREATE3 child of the source's id, as the front calls it.
// Verifies the landed Ethereum front's Stork Fast ID 1 source contract plus multi-ID vectors on a synthetic front.
func TestPriceContractIsTheFrontsCreate3Child(t *testing.T) {
	const storkFastID1 = "0xa9cf6aE895ADf960fc890cA6D1F6A61f339D9E5E"
	assert.Equal(t, common.HexToAddress(storkFastID1), priceContract(testFront, 1), "landed Ethereum Stork Fast source 1")
	assert.Equal(t, common.HexToAddress(storkFastID1), create3Child(testFront, 1), "landed Ethereum Stork Fast source 1")

	synthFront := common.HexToAddress("0x1000000000000000000000000000000000000001")
	for id, want := range map[uint32]string{
		1:  "0x8F8AC3d5949b67dF67773534AfFEa941B160394c",
		2:  "0xbA59bfE0D969e841F7e97c727442254842071703",
		7:  "0x4E648D09Fc633AAFD829DC1A7DF2c2A4aA163433",
		42: "0x15e5D71119a3E36D898d3b3FD870240BbDfBCb02",
	} {
		assert.Equal(t, common.HexToAddress(want), priceContract(synthFront, id), "synthetic source %d", id)
		assert.Equal(t, common.HexToAddress(want), create3Child(synthFront, id), "synthetic source %d", id)
	}
}

// A listing that reads a print (PRINT or SESSION) is quoted only where the answer holds the entry of the price contract
// it reads in the target block, its live source (the primary, or the backup once the primary is darkened): without
// it the door would be sampled on the head's print, which is not the one the fill reads.
func TestBuilderPrintListingNeedsItsPriceContractsEntry(t *testing.T) {
	for _, c := range []struct {
		name     string
		onBackup bool
		holds    []uint32
		quoted   bool
	}{
		{"the primary's entry, on the primary", false, []uint32{9}, true},
		{"both entries, on the primary", false, []uint32{9, 10}, true},
		{"no price contract's entry", false, nil, false},
		{"the backup's alone, on the primary", false, []uint32{10}, false},
		{"the backup's, on the backup", true, []uint32{10}, true},
		{"the primary's alone, on the backup", true, []uint32{9}, false},
	} {
		chain := printChain(c.onBackup, false)
		n := builderNode(t, chain, 1234)
		st := newStateServer(t)
		e := stateEntry{testCellA: cellSlots(1235, false, 0)}
		for _, id := range c.holds {
			e[create3Child(testFront, id)] = printSlots
		}
		st.setEntries(slotAfter(n.time), 1235, map[string]stateEntry{"a": e})
		cfg := printConfig(st.URL)
		got := ethTrack(t, n, cfg, ethListed(t, n, cfg))
		if !c.quoted {
			unserved(t, got, c.name)
			continue
		}
		ex := extraOf(t, got)
		assert.NotEmpty(t, ex.Ladders[0], c.name)
		assert.NotEmpty(t, ex.Ladders[1], c.name)
	}
}

// Only the accounts a listing reads ride on its calls: its quote contract and its bound price contracts. Every other
// account of the answer, another listing's quote contract, the front or a token among them, is dropped.
func TestBuilderAppliesOnlyTheAccountsItReads(t *testing.T) {
	chain := printChain(false, false)
	n := builderNode(t, chain, 1234)
	st := newStateServer(t)
	stranger := map[common.Hash]common.Hash{{}: common.HexToHash("0x1")}
	st.setEntries(slotAfter(n.time), 1235, map[string]stateEntry{
		"a": {testCellA: cellSlots(1235, false, 0), create3Child(testFront, 9): printSlots, testFront: stranger},
		"b": {testCellB: cellSlots(1235, false, 0), testUSDC: stranger, create3Child(testFront, 3): printSlots},
	})
	cfg := printConfig(st.URL)
	got := ethTrack(t, n, cfg, ethListed(t, n, cfg))
	require.NotEmpty(t, extraOf(t, got).Ladders[0])
	calls := targetCalls(n, 1235)
	require.NotEmpty(t, calls)
	read := map[common.Address]bool{testCellA: true, create3Child(testFront, 9): true, create3Child(testFront, 10): true}
	for _, c := range calls {
		assert.Contains(t, c.state, testCellA)
		assert.Contains(t, c.state, create3Child(testFront, 9))
		for a := range c.state {
			assert.True(t, read[a], "an account the listing does not read rides on its call: %s", a.Hex())
		}
	}
}

// A quote contract's entry and its price contracts' come from one answer: of the answers for the highest block that hold
// them all, the one whose word would stand, the first in the configured url order among equals. Slots of one account are
// never mixed across answers.
func TestBuilderTakesAListingsEntriesFromOneAnswer(t *testing.T) {
	pc := create3Child(testFront, 9)
	full := func(extra uint) stateEntry {
		return stateEntry{testCellA: cellSlots(1235, false, extra), pc: printSlots}
	}

	// the first url answers last, within the merge window: its answer is still the one read
	chain := printChain(false, false)
	n := builderNode(t, chain, 1234)
	first, second := newStateServer(t), newStateServer(t)
	first.delay = 100 * time.Millisecond
	first.setEntries(slotAfter(n.time), 1235, map[string]stateEntry{"x": full(100)})
	second.setEntries(slotAfter(n.time), 1235, map[string]stateEntry{"x": full(101)})
	cfg := printConfig(first.URL, second.URL)
	got := ethTrack(t, n, cfg, ethListed(t, n, cfg))
	require.NotEmpty(t, extraOf(t, got).Ladders[0])
	want := cellSlots(1235, false, 100)[quoteKey(0)]
	for _, c := range targetCalls(n, 1235) {
		assert.Equal(t, want, c.state[testCellA][quoteKey(0)], "the first url's entry")
	}

	// the first url's answer lacks the price contract's entry: the second url's is read whole, never the first's quote
	// contract beside the second's price contract
	chain = printChain(false, false)
	n = builderNode(t, chain, 1234)
	first, second = newStateServer(t), newStateServer(t)
	first.setEntries(slotAfter(n.time), 1235, map[string]stateEntry{"x": {testCellA: cellSlots(1235, false, 100)}})
	first.delay = 100 * time.Millisecond // url 0 answers last: the window is still open for the second url's answer
	second.delay = 50 * time.Millisecond
	second.setEntries(slotAfter(n.time), 1235, map[string]stateEntry{"x": full(101)})
	cfg = printConfig(first.URL, second.URL)
	got = ethTrack(t, n, cfg, ethListed(t, n, cfg))
	require.NotEmpty(t, extraOf(t, got).Ladders[0])
	want = cellSlots(1235, false, 101)[quoteKey(0)]
	for _, c := range targetCalls(n, 1235) {
		assert.Equal(t, want, c.state[testCellA][quoteKey(0)], "the second url's entry, whole")
		assert.Contains(t, c.state, pc)
	}

	// two entries of one answer that give the quote contract's slot two values: the account is left out, and the
	// listing with it
	chain = printChain(false, false)
	n = builderNode(t, chain, 1234)
	st := newStateServer(t)
	st.setEntries(slotAfter(n.time), 1235, map[string]stateEntry{"x": full(100), "y": full(101)})
	cfg = printConfig(st.URL)
	unserved(t, ethTrack(t, n, cfg, ethListed(t, n, cfg)), "one answer, two values of a slot")
}

// Two entries of one answer that give an account the same slots but a different balance or nonce split it: the
// balance and nonce are left out (the head's stand). A desk contract's listing, whose own words are slots, is still
// served (the contract takes no value and creates nothing, and no fill reads its balance); a price contract a listing
// needs is not taken from a split answer (TestBuilderPrintListingNeedsItsPriceContractsEntry's neighbours).
func TestBuilderDeskContractServedWhereItsBalanceOrNonceSplits(t *testing.T) {
	for name, second := range map[string][2]string{
		"balance": {"0x1", "0x1"},
		"nonce":   {"0x0", "0x2"},
		"neither": {"0x0", "0x1"},
	} {
		chain := ethChain()
		n := builderNode(t, chain, 1234)
		st := newStateServer(t)
		slots := map[string]string{quoteKey(0).Hex(): common.BigToHash(deskSlot0(1235, false)).Hex()}
		entry := func(balance, nonce string) map[string]any {
			return map[string]any{"stateOverride": map[string]any{testCellA.Hex(): map[string]any{
				"stateDiff": slots, "balance": balance, "nonce": nonce}}}
		}
		st.mu.Lock()
		st.m = map[string]any{"slot": slotAfter(n.time), "blockNumber": hexutil.EncodeUint64(1235),
			"x": entry("0x0", "0x1"), "y": entry(second[0], second[1])}
		st.mu.Unlock()
		cfg := ethConfig(st.URL)
		got := ethTrack(t, n, cfg, ethListed(t, n, cfg))
		assert.NotEmpty(t, extraOf(t, got).Ladders[0], "the desk contract's balance or nonce split: %s", name)
	}
}

// The merge window starts at the first answer that holds an account, as Kyber's titan client's does, not at the first
// answer: an empty answer from a fast url does not cut off a slower url's answer with the entries, which is kept.
func TestBuilderWaitsPastAnEmptyAnswer(t *testing.T) {
	chain := ethChain()
	n := builderNode(t, chain, 1234)
	empty, slow := newStateServer(t), newStateServer(t)
	empty.set(slotAfter(n.time), 1235, nil)
	slow.delay = titan.DefaultMergeWindow + 150*time.Millisecond
	slow.set(slotAfter(n.time), 1235, map[common.Address]*big.Int{testCellA: deskSlot0(1235, false)})
	cfg := ethConfig(empty.URL)
	cfg.Fronts[0].Titan.URLs = []string{empty.URL, slow.URL}
	got := ethTrack(t, n, cfg, ethListed(t, n, cfg))
	assert.NotEmpty(t, extraOf(t, got).Ladders[0], "the slower url's answer, after the empty one")
	assert.Equal(t, int64(1), slow.hits.Load())
}

// A url that hangs holds the fetch for the merge window at most once another url has answered with an account, and
// for the timeout at most where none has (the one that answered is empty).
func TestBuilderStateFetchBoundsAHangingHost(t *testing.T) {
	test.SkipCI(t)
	chain := ethChain()
	n := builderNode(t, chain, 1234)
	hang := newStateServer(t)
	hang.delay = 3 * time.Second
	hang.set(slotAfter(n.time), 1235, nil)
	for _, c := range []struct {
		name  string
		cells map[common.Address]*big.Int
		limit time.Duration
		held  int
	}{
		{"an answer with an account: the window", map[common.Address]*big.Int{testCellA: deskSlot0(1235, false)},
			titan.DefaultMergeWindow + 200*time.Millisecond, 1},
		{"an empty answer: the timeout", nil, 600*time.Millisecond + 200*time.Millisecond, 1},
	} {
		fast := newStateServer(t)
		fast.set(slotAfter(n.time), 1235, c.cells)
		cfg := ethConfig(fast.URL)
		cfg.Fronts[0].Titan.URLs = []string{hang.URL, fast.URL}
		cfg.Fronts[0].Titan.Timeout = 600 * time.Millisecond
		tr := ethTracker(t, n, cfg, time.Now())
		start := time.Now()
		answers, err := tr.stateAnswers(context.Background(), &cfg.Fronts[0], 0)
		require.NoError(t, err, "%s: one url answered", c.name)
		elapsed := time.Since(start)
		assert.Less(t, elapsed, c.limit, c.name)
		require.Len(t, answers, c.held, c.name)
		assert.Equal(t, 1, answers[0].rank, c.name)
		if c.cells == nil {
			assert.GreaterOrEqual(t, elapsed, 600*time.Millisecond, "%s: waits the timeout", c.name)
			assert.Empty(t, answers[0].accounts)
		}
	}
}

// An answer of 4 MiB is read, and a longer one is a failed read of its url, logged as one, however it fills the bytes.
func TestBuilderStateAnswerIsBounded(t *testing.T) {
	const most = 4 << 20
	n := builderNode(t, ethChain(), 1234)
	for _, c := range []struct {
		name       string
		size, held int
	}{{"the longest read", most, 1}, {"longer", most + 2, 0}} {
		s := newStateServer(t)
		s.set(slotAfter(n.time), 1235, map[common.Address]*big.Int{testCellA: deskSlot0(1235, false)})
		s.m["pad"] = ""
		body, err := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "result": s.m})
		require.NoError(t, err)
		// the server ends its body with a new line
		s.m["pad"] = strings.Repeat("0", c.size-len(body)-1)
		cfg := ethConfig(s.URL)
		tr := ethTracker(t, n, cfg, time.Now())
		unhurried(cfg)
		var mu sync.Mutex
		var logged []string
		tr.warn = func(_ string, err error) {
			mu.Lock()
			defer mu.Unlock()
			logged = append(logged, err.Error())
		}
		answers, err := tr.stateAnswers(context.Background(), &cfg.Fronts[0], 0)
		assert.Len(t, answers, c.held, c.name)
		assert.Equal(t, c.held == 1, err == nil, c.name)
		mu.Lock()
		if c.held == 1 {
			assert.Empty(t, logged, c.name)
		} else {
			assert.Len(t, logged, 1, c.name)
			assert.Contains(t, strings.Join(logged, ""), "the answer is above 4194304 bytes", c.name)
		}
		mu.Unlock()
	}
}

// The bound is of the whole answer, not of the JSON it starts with: whatever stands behind that JSON counts, and a host
// that stalls once it is past the bound is not waited for.
func TestBuilderStateAnswerIsBoundedPastItsJSON(t *testing.T) {
	const most = 4 << 20
	n := builderNode(t, ethChain(), 1234)
	for _, c := range []struct {
		name         string
		size, behind int
		stalls       bool
	}{
		{"the longest JSON, then a new line", most, 1, false},
		{"a short JSON, then 5 MiB", 0, 5 << 20, false},
		{"a JSON a byte longer, then a stall", most + 1, 0, true},
	} {
		m := newStateServer(t)
		m.set(slotAfter(n.time), 1235, map[common.Address]*big.Int{testCellA: deskSlot0(1235, false)})
		m.m["pad"] = ""
		body, err := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "result": m.m})
		require.NoError(t, err)
		m.m["pad"] = strings.Repeat("0", max(c.size-len(body), 0))
		body, err = json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "result": m.m})
		require.NoError(t, err)
		s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = io.Copy(io.Discard, r.Body)
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write(body)
			_ = http.NewResponseController(w).Flush()
			time.Sleep(50 * time.Millisecond) // the JSON is read before what stands behind it arrives
			_, _ = w.Write(bytes.Repeat([]byte("\n"), c.behind))
			if c.stalls {
				_ = http.NewResponseController(w).Flush()
				<-r.Context().Done()
			}
		}))
		t.Cleanup(s.Close)
		cfg := ethConfig(s.URL)
		tr := ethTracker(t, n, cfg, time.Now())
		unhurried(cfg)
		logged := make(chan string, 1)
		tr.warn = func(_ string, err error) { logged <- err.Error() }
		start := time.Now()
		_, err = tr.stateAnswers(context.Background(), &cfg.Fronts[0], 0)
		assert.ErrorContains(t, err, "the answer is above 4194304 bytes", c.name)
		assert.Less(t, time.Since(start), 3*time.Second, c.name)
		select {
		case text := <-logged:
			assert.Contains(t, text, "the answer is above 4194304 bytes", c.name)
		default:
			assert.Fail(t, "the failed read is not logged", c.name)
		}
	}
}

// An answer whose entries take longer to read than the timeout holds the front for the timeout alone; its read ends
// there, and is logged as its url's failure.
func TestBuilderAReadPastTheTimeoutEndsThere(t *testing.T) {
	test.SkipCI(t)
	n := builderNode(t, ethChain(), 1234)
	s := newStateServer(t)
	const venues = 100_000
	s.m = map[string]any{"venues": make([]struct{}, venues)}
	logged := make(chan string, 1)
	fetch := func(timeout time.Duration) time.Duration {
		cfg := ethConfig(s.URL)
		tr := ethTracker(t, n, cfg, time.Now())
		cfg.Fronts[0].Titan.Timeout = timeout
		tr.warn = func(_ string, err error) { logged <- err.Error() }
		start := time.Now()
		answers, _ := tr.stateAnswers(context.Background(), &cfg.Fronts[0], 0)
		assert.Empty(t, answers)
		return time.Since(start)
	}
	// a quarter of the shortest of three: a first read is cold, and a machine that falls idle reads the next faster
	whole := time.Hour
	for range 3 {
		whole = min(whole, fetch(time.Hour))
		assert.Contains(t, <-logged, fmt.Sprintf("venue has no block number x%d", venues), "read whole")
	}
	assert.Less(t, fetch(whole/4), whole, "the front's lock")
	select {
	case text := <-logged:
		assert.Contains(t, text, context.DeadlineExceeded.Error())
	case <-time.After(2 * whole):
		assert.Fail(t, "the read that did not end in time is not logged")
	}
}

// A url that answers with a redirect is a failed read, and what it names is never asked.
func TestBuilderStateRedirectIsNotFollowed(t *testing.T) {
	n := builderNode(t, ethChain(), 1234)
	named := newStateServer(t)
	named.set(slotAfter(n.time), 1235, map[common.Address]*big.Int{testCellA: deskSlot0(1235, false)})
	asked := httptest.NewServer(http.RedirectHandler(named.URL, http.StatusTemporaryRedirect))
	t.Cleanup(asked.Close)
	cfg := ethConfig(asked.URL)
	tr := ethTracker(t, n, cfg, time.Now())
	logged := make(chan string, 1)
	tr.warn = func(_ string, err error) { logged <- err.Error() }
	_, err := tr.stateAnswers(context.Background(), &cfg.Fronts[0], 0)
	assert.ErrorContains(t, err, "307")
	assert.Zero(t, named.hits.Load(), "the host the redirect names")
	select {
	case text := <-logged:
		assert.Contains(t, text, "307")
	default:
		assert.Fail(t, "the redirect is not logged")
	}
}

// manySlots is a /state result of n venues that write nothing, each in a slot of its own where apart.
func manySlots(n int, apart bool) map[string]any {
	venues := make([]any, n)
	for k := range venues {
		slot := 1
		if apart {
			slot += k
		}
		venues[k] = map[string]any{"blockNumber": "0x4d3", "slot": slot, "stateOverride": map[string]any{}}
	}
	return map[string]any{"venues": venues}
}

// An answer of many venues holds the front's lock for the timeout at most, and is read in a time that grows with its
// length, not with its square: as many venues in a slot each take a few times what they take in one slot.
func TestBuilderManyVenuesDoNotHoldTheFront(t *testing.T) {
	test.SkipCI(t)
	const n = 60_000
	nd := builderNode(t, ethChain(), 1234)
	s := newStateServer(t)
	s.m = manySlots(n, true)
	cfg := ethConfig(s.URL)
	cfg.Fronts[0].Titan.Timeout = 600 * time.Millisecond
	tr := ethTracker(t, nd, cfg, time.Now())
	start := time.Now()
	_, _ = tr.stateAnswers(context.Background(), &cfg.Fronts[0], 0)
	assert.Less(t, time.Since(start), 600*time.Millisecond+time.Second, "the front's lock")

	took := func(apart bool, blocks int) time.Duration {
		result := rawMap(t, manySlots(n, apart))
		start := time.Now()
		answers, skipped := answersOf(t, 0, result)
		elapsed := time.Since(start)
		assert.Len(t, answers, blocks)
		assert.Empty(t, skipped)
		return elapsed
	}
	together, apart := took(false, 1), took(true, n)
	assert.Less(t, apart, 12*together, "a slot each, against one slot")
}

// deadServer is the url of a server that drops every request, until the test ends. A closed server's would not do:
// another server may take its port.
func deadServer(t *testing.T) string {
	s := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { panic(http.ErrAbortHandler) }))
	t.Cleanup(s.Close)
	return s.URL
}

// A /state url that fails is logged, at most once a minute per url, its key-bearing parts (userinfo and query) left
// out of every field, the error's text included; a url whose call the merge window cancels has not failed and is not
// logged, nor is a url that answers. The listing is still read from the answers that came.
func TestBuilderLogsAFailedURLOnceAMinute(t *testing.T) {
	test.SkipCI(t)
	chain := ethChain()
	n := builderNode(t, chain, 1234)
	good, slow := newStateServer(t), newStateServer(t)
	good.set(slotAfter(n.time), 1235, map[common.Address]*big.Int{testCellA: deskSlot0(1235, false)})
	slow.delay = titan.DefaultMergeWindow + 500*time.Millisecond
	slow.set(slotAfter(n.time), 1235, map[common.Address]*big.Int{testCellA: deskSlot0(1235, false)})
	dead := deadServer(t)
	deadURL := strings.Replace(dead, "http://", "http://keyuser:keypass@", 1) + "/v1/SECRETKEY/state?key=SECRETKEY"
	cfg := ethConfig(good.URL)
	cfg.Fronts[0].Titan.URLs = []string{deadURL, good.URL, slow.URL}
	p := ethListed(t, n, cfg)

	var mu sync.Mutex
	logged := map[string]int{}
	tr := ethTracker(t, n, cfg, time.Unix(1_800_000_000, 0))
	tr.warn = func(url string, err error) {
		require.Error(t, err)
		keyless(t, url, err)
		mu.Lock()
		logged[url]++
		mu.Unlock()
	}
	count := func() map[string]int {
		mu.Lock()
		defer mu.Unlock()
		return maps.Clone(logged)
	}
	shown := strings.TrimPrefix(dead, "http://")
	for k, at := range []int64{0, 30, 59, 60, 90, 125} {
		tr.now = func() time.Time { return time.Unix(1_800_000_000+at, 0) }
		got, err := tr.GetNewPoolState(context.Background(), p, pool.GetNewPoolStateParams{})
		require.NoError(t, err)
		require.NotEmpty(t, extraOf(t, got).Ladders[0], "read from the url that answered")
		want := map[int]int{0: 1, 1: 1, 2: 1, 3: 2, 4: 2, 5: 3}[k]
		assert.Equal(t, map[string]int{"http://" + shown + " (titan.urls[0])": want}, count(), "after %d s", at)
	}
	time.Sleep(slow.delay)
	assert.Len(t, count(), 1, "the url the window cancelled is not logged")
}

// The once-a-minute limit is per url: two urls failing together are each logged once, so a second dead url is not
// hidden while the first keeps failing.
func TestBuilderLimitsTheFailedURLLogPerURL(t *testing.T) {
	tr := &PoolTracker{now: func() time.Time { return time.Unix(1_800_000_000, 0) }}
	logged := map[string]int{}
	tr.warn = func(url string, _ error) { logged[url]++ }
	for range 3 {
		tr.stateFailed("http://a/v1/1/state", errors.New("down"))
		tr.stateFailed("http://b/v1/1/state", errors.New("down"))
	}
	assert.Equal(t, map[string]int{"http://a/v1/1/state": 1, "http://b/v1/1/state": 1}, logged)
	tr.now = func() time.Time { return time.Unix(1_800_000_060, 0) }
	tr.stateFailed("http://b/v1/1/state", errors.New("down"))
	assert.Equal(t, map[string]int{"http://a/v1/1/state": 1, "http://b/v1/1/state": 2}, logged, "a minute on")
}

// Two urls of one host are told apart by their place in the config, which the log names, so neither's failure hides the
// other's.
func TestBuilderLogsTwoURLsOfOneHostApart(t *testing.T) {
	n := builderNode(t, ethChain(), 1234)
	dead := deadServer(t)
	cfg := ethConfig(dead + "/v1/SECRETKEY/state")
	cfg.Fronts[0].Titan.URLs = append(cfg.Fronts[0].Titan.URLs, dead+"/v2/SECRETKEY/state")
	tr := ethTracker(t, n, cfg, time.Now())
	logged := make(chan string, 2)
	tr.warn = func(url string, err error) {
		keyless(t, url, err)
		logged <- url
	}
	_, err := tr.stateAnswers(context.Background(), &cfg.Fronts[0], 0)
	require.Error(t, err)
	keyless(t, "", err)
	close(logged)
	var urls []string
	for url := range logged {
		urls = append(urls, url)
	}
	assert.ElementsMatch(t, []string{dead + " (titan.urls[0])", dead + " (titan.urls[1])"}, urls)
}

// A failed call's error carries the page its url answered: the log shows the start of it, its urls keyless.
func TestBuilderLogsTheStartOfALongError(t *testing.T) {
	n := builderNode(t, ethChain(), 1234)
	page := "http://keyuser:keypass@host.example/v1/SECRETKEY/state?key=SECRETKEY " + strings.Repeat("\u20ac", 1<<20)
	failing := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, page, http.StatusBadGateway)
	}))
	t.Cleanup(failing.Close)
	cfg := ethConfig(failing.URL)
	tr := ethTracker(t, n, cfg, time.Now())
	unhurried(cfg)
	logged := make(chan error, 1)
	tr.warn = func(url string, err error) {
		keyless(t, url, err)
		logged <- err
	}
	_, err := tr.stateAnswers(context.Background(), &cfg.Fronts[0], 0)
	require.Error(t, err)
	keyless(t, "", err)
	require.Len(t, logged, 1)
	text := (<-logged).Error()
	assert.True(t, strings.HasPrefix(text, "502 Bad Gateway: http://host.example \u20ac"), "%.80s", text)
	assert.LessOrEqual(t, len(text), 512)
	assert.True(t, utf8.ValidString(text))
	assert.Equal(t, "short", shownError(errors.New("short")).Error())
	assert.Equal(t, "https://host.example:8443", shownURL("https://keyuser:keypass@host.example:8443/v1/SECRETKEY?key=SECRETKEY#x"))
	// a url that stands across the cut has lost its key before the text is cut
	for before := 440; before < 512; before++ {
		keyless(t, "", shownError(errors.New(strings.Repeat("a", before)+" http://keyuser:keypass@host.example/state?key=SECRETKEY")))
	}
	// and a text is looked through to its first maxErrorBytes alone, so megabytes of one take no refresh's time
	assert.Equal(t, "http://host.example", shownError(errors.New("http://host.example/"+strings.Repeat("k", maxErrorBytes)+" end")).Error())
	// a url that stands across that end shows nothing of its key either, wherever in it the end falls
	first, url := "http://host.example/", " http://keyuser:keypass@host.example/state?key=SECRETKEY"
	for in := range len(url) {
		text := first + strings.Repeat("k", maxErrorBytes-len(first)-in) + url
		keyless(t, "", shownError(errors.New(text)))
	}
}

// A failed call's error quotes its url, and net/http writes the user name there decoded where a password is set:
// whatever stands before the key, the log leaves the key out.
func TestBuilderLogsAFailedCallOfAnOddURLWithoutItsKey(t *testing.T) {
	n := builderNode(t, ethChain(), 1234)
	dead := deadServer(t)
	host := strings.TrimPrefix(dead, "http://")
	for name, url := range map[string]string{
		"a quote before the key":   "http://" + host + "/v1/1/state?tag='a'&key=SECRETKEY",
		"a quote in the user name": "http://a'keyuser:keypass@" + host + "/v1/1/state?key=SECRETKEY",
		"a %27 in the user name":   "http://a%27keyuser:keypass@" + host + "/v1/1/state?key=SECRETKEY",
		"a space in the user name": "http://a%20keyuser:keypass@" + host + "/v1/1/state?key=SECRETKEY",
	} {
		t.Run(name, func(t *testing.T) {
			cfg := ethConfig(url)
			tr := ethTracker(t, n, cfg, time.Now())
			logged := make(chan error, 1)
			tr.warn = func(url string, err error) {
				keyless(t, url, err)
				logged <- err
			}
			_, err := tr.stateAnswers(context.Background(), &cfg.Fronts[0], 0)
			require.Error(t, err)
			keyless(t, "", err)
			require.Len(t, logged, 1)
			assert.Contains(t, (<-logged).Error(), "Post ", "the failed call's error")
		})
	}
}

// keyless fails t where a logged url or error names a key-bearing part of the tests' urls: their username, password or
// query.
func keyless(t *testing.T, url string, err error) {
	t.Helper()
	for _, secret := range []string{"keyuser", "keypass", "SECRETKEY", "key="} {
		assert.NotContains(t, url, secret, "the logged url")
		assert.NotContains(t, err.Error(), secret, "the logged error")
	}
}

// The tracker does not start on a /state url that does not parse, and its error does not name the url's key.
func TestBuilderRefusesAURLThatDoesNotParseWithoutItsKey(t *testing.T) {
	cfg := ethConfig("http://keyuser:keypass@127.0.0.1:port/v1/1/state?key=SECRETKEY")
	_, err := NewPoolTracker(cfg, nil)
	require.ErrorIs(t, err, ErrInvalidConfig)
	keyless(t, "", err)
}

// Only the target block: a map is read only where its block is the head's next. One further ahead (a node a block or
// more behind the api) quotes nothing, even at the head's next slot, and hides no other url's answer for the head's
// next block. Nor does an answer with no slot, whose time cannot be derived; the next refresh reads the next answer as
// usual.
func TestBuilderQuotesOnlyTheHeadsNextBlock(t *testing.T) {
	chain := printChain(false, false)
	n := builderNode(t, chain, 1234)
	pc := create3Child(testFront, 9)
	entry := func(target uint64) map[string]stateEntry {
		return map[string]stateEntry{"a": {testCellA: cellSlots(target, false, 0), pc: printSlots}}
	}

	st := newStateServer(t)
	st.setEntries(slotAfter(n.time)+1, 1236, entry(1236))
	cfg := printConfig(st.URL)
	p := ethListed(t, n, cfg)
	unserved(t, ethTrack(t, n, cfg, p), "a map two blocks ahead")
	assert.Empty(t, quotesAfter(n, 0), "no door asked")

	lagging := newStateServer(t)
	lagging.setEntries(slotAfter(n.time), 1235, entry(1235))
	for _, urls := range [][]string{{lagging.URL, st.URL}, {st.URL, lagging.URL}} {
		served(t, chain, 1, ethTrack(t, n, printConfig(urls...), p), slotTime(slotAfter(n.time)),
			"a map two blocks ahead beside the next block's")
	}

	// the head's next slot, but a block two ahead: the block is checked on its own, not only through the slot
	misnumbered := newStateServer(t)
	misnumbered.setEntries(slotAfter(n.time), 1236, entry(1236))
	cfg = printConfig(misnumbered.URL)
	unserved(t, ethTrack(t, n, cfg, p), "the head's next slot naming a block two ahead")

	// no slot: the answer's time is not derived from another account's slots
	noSlot := newStateServer(t)
	e := entry(1235)
	stamp := new(big.Int).Lsh(new(big.Int).SetUint64(n.time+5), 224)
	e["other"] = stateEntry{testCellB: {{}: common.BigToHash(stamp)}}
	noSlot.setEntries(0, 1235, e)
	cfg = printConfig(noSlot.URL)
	unserved(t, ethTrack(t, n, cfg, p), "an answer with no slot")

	// the next poll reads the head's next block as usual
	st.setEntries(slotAfter(n.time), 1235, entry(1235))
	cfg = printConfig(st.URL)
	assert.NotEmpty(t, extraOf(t, ethTrack(t, n, cfg, p)).Ladders[0], "the next answer for the head's next block")
}

// A map whose second is the head's own is not ahead of it: nothing is quoted.
func TestBuilderQuotesNothingOnAMapAtTheHeadsSecond(t *testing.T) {
	chain := ethChain()
	n := builderNode(t, chain, 1234)
	slot := slotAfter(n.time)
	n.time = slotTime(slot)
	st := newStateServer(t)
	st.set(slot, 1235, map[common.Address]*big.Int{testCellA: deskSlot0(1235, false)})
	cfg := ethConfig(st.URL)
	unserved(t, ethTrack(t, n, cfg, ethListed(t, n, cfg)), "the map's second is the head's")
}

// The slot must be the next slot: an answer is read only where its slot is the head's slot plus one, so its second is
// the head's plus 12 s. A later slot, whether a missed slot or an answer ahead of the wall clock, quotes nothing for
// that refresh. It does not back off: the next refresh comes a second later as for any unquoted state, and reads the
// next answer as usual.
func TestBuilderQuotesOnlyTheNextSlot(t *testing.T) {
	chain := ethChain()
	n := builderNode(t, chain, 1234)
	head := (n.time - beaconGenesis) / slotSeconds
	require.Equal(t, slotTime(head), n.time, "the head on the beacon grid")
	st := newStateServer(t)
	cfg := ethConfig(st.URL)
	p := ethListed(t, n, cfg)
	for _, later := range []uint64{2, 3, 6} {
		st.set(head+later, 1235, map[common.Address]*big.Int{testCellA: deskSlot0(1235, false)})
		before, now := len(n.calls()), slotTime(head)+3
		got, next := ethRead(t, n, cfg, p, now)
		unserved(t, got, "a slot later than the head's next")
		assert.Empty(t, quotesAfter(n, before), "slot +%d: no door asked", later)
		assert.Equal(t, int64(now), next, "slot +%d: the next refresh at once, no back-off", later)
	}

	// the next poll's answer names the head's next slot: quoted, valid to its second less the allowance
	st.set(head+1, 1235, map[common.Address]*big.Int{testCellA: deskSlot0(1235, false)})
	e := extraOf(t, ethTrack(t, n, cfg, p))
	require.NotEmpty(t, e.Ladders[0], "the head's next slot")
	assert.Equal(t, slotTime(head+1)-1, e.ValidUntil)

	// a carried word from a later slot is no more read: nothing is quoted past the true target block
	carry := carryChain(2 | 8)
	n = builderNode(t, carry, 1234)
	head = (n.time - beaconGenesis) / slotSeconds
	st.set(head+2, 1235, map[common.Address]*big.Int{testCellA: deskSlot0(1235, true)})
	cfg = ethConfig(st.URL)
	unserved(t, ethTrack(t, n, cfg, ethListed(t, n, cfg)), "a carried word, a slot later")
}

// The word carries where any of its carry bits (4-7) is set, not bit 4 alone.
func TestBuilderReadsEveryCarryBitOfTheWord(t *testing.T) {
	chain := carryChain(2 | 8)
	chain.listings[1].carryBit = 6
	n := builderNode(t, chain, 1234)
	st := newStateServer(t)
	slot := slotAfter(n.time)
	st.set(slot, 1235, map[common.Address]*big.Int{testCellA: deskSlot0(1235, true)})
	cfg := ethConfig(st.URL)
	before := len(n.calls())
	e := extraOf(t, ethTrack(t, n, cfg, ethListed(t, n, cfg)))
	next := 0
	for _, q := range quotesAfter(n, before) {
		if q.number == 1236 {
			next++
		}
	}
	assert.Positive(t, next, "the carried block sampled")
	assert.Equal(t, slotTime(slot)+12-1, e.ValidUntil)
}

// The listing's desk is read twice, at the head and in the pinned read: where they differ (the head moved between the
// reads), nothing is quoted.
func TestBuilderQuotesNothingWhereTheDeskMovedBetweenReads(t *testing.T) {
	chain := ethChain()
	n := builderNode(t, chain, 1234)
	st := newStateServer(t)
	st.set(slotAfter(n.time), 1235, map[common.Address]*big.Int{testCellA: deskSlot0(1235, false)})
	cfg := ethConfig(st.URL)
	p := ethListed(t, n, cfg)
	n.respondState = func(to common.Address, data []byte, at, number uint64, sub int64,
		state stateDiffs) (bool, []byte) {
		ok, ret := chain.builderRespond(to, data, at, number, sub, state)
		if m, err := frontABI.MethodById(data[:4]); err == nil && m.Name == "doorView" && number == 1235 && ok {
			vals, err := m.Outputs.Unpack(ret)
			require.NoError(t, err)
			var out doorViewOut
			require.NoError(t, m.Outputs.Copy(&out, vals))
			out.View.Desk = 8
			return true, packOut(frontABI, "doorView", out.View)
		}
		return ok, ret
	}
	unserved(t, ethTrack(t, n, cfg, p), "another desk in the pinned read")
}

// Where the listing and the word both carry but the carried block refuses every size (the word's life ends before it),
// the target block's ladder stands, valid to that block's second less the allowance.
func TestBuilderKeepsTheTargetBlockWhereTheCarriedBlockRefusesAll(t *testing.T) {
	chain := carryChain(2 | 8)
	n := builderNode(t, chain, 1234)
	st := newStateServer(t)
	slot := slotAfter(n.time)
	target := slotTime(slot)
	st.set(slot, 1235, map[common.Address]*big.Int{testCellA: deskSlot0(1235, true)})
	chain.listings[1].shrinkAt, chain.listings[1].shrinkTo = target+12, 0
	cfg := ethConfig(st.URL)
	e := extraOf(t, ethTrack(t, n, cfg, ethListed(t, n, cfg)))
	assert.Equal(t, target-1, e.ValidUntil, "the target block alone")
	for dir := range 2 {
		require.NotEmpty(t, e.Ladders[dir], "direction %d", dir)
		for _, pt := range e.Ladders[dir] {
			want, err := chain.quoteAt(chain.listings[1], dir, pt[0].ToBig(), target, 1235)
			require.NoError(t, err)
			assert.Equal(t, want, pt[1].ToBig(), "the target block's output")
		}
	}
}

// Ethereum's sources are price contracts, never guarded: a listing bound to a guarded entry is not quoted on chain 1.
func TestBuilderQuotesNothingOnAGuardedEntry(t *testing.T) {
	chain := printChain(false, true)
	n := builderNode(t, chain, 1234)
	st := newStateServer(t)
	st.setEntries(slotAfter(n.time), 1235, map[string]stateEntry{
		"a": {testCellA: cellSlots(1235, false, 0), create3Child(testFront, 9): printSlots}})
	cfg := printConfig(st.URL)
	unserved(t, ethTrack(t, n, cfg, ethListed(t, n, cfg)), "a guarded entry on chain 1")
}

// The listings of one front refreshed together share one /state fetch a url: a second listing's refresh inside the
// share window reads the first's answers, and one after it fetches again.
func TestBuilderListingsRefreshedTogetherShareOneStateFetch(t *testing.T) {
	chain := sharedChain()
	n := builderNode(t, chain, 1234)
	st := newStateServer(t)
	a, b := wordsOf(slotA, 1235, 0, false, false), wordsOf(slotB, 1235, 0, false, false)
	st.setEntries(slotAfter(n.time), 1235, map[string]stateEntry{"a": {cellOf(7): a}, "b": {cellOf(7): b}})
	cfg := ethConfig(st.URL)
	u, err := NewPoolsListUpdater(cfg, n.client())
	require.NoError(t, err)
	pools, _, err := u.GetNewPools(context.Background(), nil)
	require.NoError(t, err)
	require.Len(t, pools, 2)
	now := time.Now()
	tr := ethTracker(t, n, cfg, now)
	tr.now = func() time.Time { return now }
	refresh := func() {
		for _, p := range pools {
			p.Tokens[0].Decimals, p.Tokens[1].Decimals = 18, 6
			got, err := tr.GetNewPoolState(context.Background(), p, pool.GetNewPoolStateParams{})
			require.NoError(t, err)
			require.NotEmpty(t, extraOf(t, got).Ladders[0], p.Address)
		}
	}
	probes := func() int { return n.requestCounts()["eth_getBlockByNumber"] }
	refresh()
	assert.Equal(t, int64(1), st.hits.Load(), "both listings read one fetch")
	assert.Equal(t, 1, probes(), "and ask the node for the head once")
	now = now.Add(stateShareWindow - time.Millisecond)
	refresh()
	assert.Equal(t, int64(1), st.hits.Load(), "inside the share window")
	assert.Equal(t, 1, probes(), "the head's probe shared too")
	now = now.Add(time.Millisecond)
	refresh()
	assert.Equal(t, int64(2), st.hits.Load(), "the window over: fetched again")
	assert.Equal(t, 2, probes(), "and probed again, once for both listings")
}

// A refresh a log asks for reads the head and the /state answers past held ones of an earlier block, so the listing is
// quoted for the block after its log's at once, and the next refresh its logs ask for shares both.
func TestBuilderRefreshReadsTheHeadAndTheAnswersOfItsLogs(t *testing.T) {
	r := newHeadRig(t)
	r.answer(0, 1)
	r.refresh()
	require.NotEmpty(t, extraOf(t, r.p).Ladders[0])
	probes := func() int { return r.n.requestCounts()["eth_getBlockByNumber"] }
	probed, fetched := probes(), r.st.hits.Load()
	// refresh is one a log of block asks for: it quotes the listing for the block after, on so many probes and fetches
	// since the first
	refresh := func(block uint64, moreProbes int, moreFetches int64) {
		t.Helper()
		got, err := r.tr.GetNewPoolState(context.Background(), r.p,
			pool.GetNewPoolStateParams{Logs: []types.Log{{BlockNumber: block}}})
		require.NoError(t, err)
		assert.Equal(t, block, got.BlockNumber)
		assert.NotEmpty(t, extraOf(t, got).Ladders[0])
		assert.Equal(t, probed+moreProbes, probes())
		assert.Equal(t, fetched+moreFetches, r.st.hits.Load())
	}
	// inside the share window: the probe of block 1234 is held, and the answers for block 1235
	r.n.block, r.n.time = 1235, r.n.time+slotSeconds
	refresh(1234, 0, 1)
	r.st.setEntries(slotAfter(r.n.time), 1236, map[string]stateEntry{"a": {cellOf(7): cellSlots(1236, false, 0),
		create3Child(testFront, printIDs[0]): printSlots}})
	refresh(1235, 1, 2)
	refresh(1235, 1, 2)
	for range 3 { // a node behind a log is asked once for it, whatever the number of the refreshes it asks for
		_, err := r.tr.GetNewPoolState(context.Background(), r.p,
			pool.GetNewPoolStateParams{Logs: []types.Log{{BlockNumber: 1236}}})
		require.ErrorContains(t, err, "behind block 1236")
		assert.Equal(t, probed+2, probes())
	}
}

// A head probe that fails is not shared: the next caller probes again, and with the node answering it is cached.
func TestBuilderFailedHeadProbeIsNotShared(t *testing.T) {
	chain := ethChain()
	n := builderNode(t, chain, 1234)
	cfg := ethConfig("http://127.0.0.1:1")
	tr := ethTracker(t, n, cfg, time.Now())
	f := &cfg.Fronts[0]
	n.mu.Lock()
	n.noBlocks = true
	n.mu.Unlock()
	_, ok := tr.headProbe(context.Background(), f, 0)
	assert.False(t, ok)
	_, ok = tr.headProbe(context.Background(), f, 0)
	assert.False(t, ok)
	n.mu.Lock()
	n.noBlocks = false
	n.mu.Unlock()
	id, ok := tr.headProbe(context.Background(), f, 0)
	require.True(t, ok, "probed again after the failures")
	assert.Equal(t, uint64(1234), id.number.Uint64())
	_, _ = tr.headProbe(context.Background(), f, 0)
	assert.Equal(t, 3, n.requestCounts()["eth_getBlockByNumber"], "two failures and one probe, the last shared")
}

// roundTrips sends a client's requests through itself.
type roundTrips func(*http.Request) (*http.Response, error)

func (f roundTrips) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// The node reads made under a lock others wait at, a front's head probe and the event parser's learning, end by a time
// limit of their own, whatever their caller's.
func TestNodeReadsUnderALockHaveATimeLimit(t *testing.T) {
	chain := ethChain()
	n := builderNode(t, chain, 1234)
	var limits []time.Duration
	c, err := rpc.DialOptions(context.Background(), n.URL, rpc.WithHTTPClient(&http.Client{
		Transport: roundTrips(func(r *http.Request) (*http.Response, error) {
			until, ok := r.Context().Deadline()
			assert.True(t, ok, "a node read with no time limit")
			limits = append(limits, time.Until(until))
			return http.DefaultTransport.RoundTrip(r)
		})}))
	require.NoError(t, err)
	client := ethrpc.NewWithClient(ethclient.NewClient(c)).SetMulticallContract(multicall3)
	cfg := ethConfig("http://127.0.0.1:1")
	tr := ethTracker(t, n, cfg, time.Now())
	tr.ethrpcClient = client
	f := &cfg.Fronts[0]
	_, ok := tr.headProbe(context.Background(), f, 0)
	require.True(t, ok)
	require.Len(t, limits, 1)
	assert.LessOrEqual(t, limits[0], tr.stateTimeout(f))

	limits = nil
	fill := types.Log{Address: testCellA, Topics: []common.Hash{topicLaneFill}}
	got, err := NewPoolFactory(cfg, client).Decode(context.Background(), []types.Log{fill})
	require.NoError(t, err)
	assert.NotEmpty(t, got)
	require.NotEmpty(t, limits)
	assert.LessOrEqual(t, slices.Max(limits), relearnTimeout)
}

// A listing not quoted for a standing reason (its desk not approved) is idle: its state says so and its next refresh
// is asked for idleRefreshEvery on, on a builder chain and on a chain read at the head. One with no ladder for its
// block alone (no answer yet) is not idle and is read again at once, as a quoted one is.
func TestIdleListingIsRefreshedLessOften(t *testing.T) {
	chain := ethChain()
	n := builderNode(t, chain, 1234)
	st := newStateServer(t)
	st.set(slotAfter(n.time), 1235, map[common.Address]*big.Int{testCellA: deskSlot0(1235, false)})
	cfg := ethConfig(st.URL)
	p := ethListed(t, n, cfg)
	now := time.Unix(int64(n.time)+1, 0)
	next := func(cfg *Config) (Extra, int64) {
		tr := ethTracker(t, n, cfg, now)
		got, err := tr.GetNewPoolState(context.Background(), p, pool.GetNewPoolStateParams{})
		require.NoError(t, err)
		return extraOf(t, got), tr.NextUpdateAt(got) - now.Unix()
	}
	e, in := next(cfg)
	require.NotEmpty(t, e.Ladders[0])
	assert.False(t, e.Idle)
	assert.Zero(t, in, "quoted")

	unapproved := ethConfig(st.URL)
	unapproved.ApprovedDesks = nil
	e, in = next(unapproved)
	assert.Empty(t, e.Ladders[0])
	assert.True(t, e.Idle)
	assert.Equal(t, int64(idleRefreshEvery/time.Second), in, "its desk not approved")

	st.set(slotAfter(n.time), 1235, nil)
	e, in = next(cfg)
	assert.Empty(t, e.Ladders[0])
	assert.False(t, e.Idle, "no answer for the next block yet: its next is a block away")
	assert.Zero(t, in)

	// read at the head
	base := trackedChain()
	bn := base.node(t, 1234)
	bp := listed(t, bn)
	none := testConfig()
	none.ApprovedDesks = nil
	tr, err := NewPoolTracker(none, bn.client())
	require.NoError(t, err)
	got, err := tr.GetNewPoolState(context.Background(), bp, pool.GetNewPoolStateParams{})
	require.NoError(t, err)
	assert.True(t, extraOf(t, got).Idle)
	assert.Equal(t, max(got.Timestamp, extraOf(t, got).ReadAt)+int64(idleRefreshEvery/time.Second), tr.NextUpdateAt(got))
	quoted := track(t, bn, bp)
	assert.False(t, extraOf(t, quoted).Idle)
	assert.Equal(t, max(quoted.Timestamp, extraOf(t, quoted).ReadAt)+int64(refreshEvery/time.Second),
		tr.NextUpdateAt(quoted))
}

// A listing whose maker's update for the head's next block is not up yet is not idle: its refresh is due as a quoted
// one's.
func TestAListingWaitingForItsUpdateIsNotIdle(t *testing.T) {
	for name, words := range map[string]map[common.Address]*big.Int{
		"covered": {testCellA: deskSlot0(1235, false)},
		"waiting": nil,
	} {
		n := builderNode(t, ethChain(), 1234)
		st := newStateServer(t)
		st.set(slotAfter(n.time), 1235, words)
		cfg := ethConfig(st.URL)
		now := time.Unix(int64(n.time)+3, 0)
		tr := ethTracker(t, n, cfg, now)
		got, err := tr.GetNewPoolState(context.Background(), ethListed(t, n, cfg), pool.GetNewPoolStateParams{})
		require.NoError(t, err)
		assert.Equal(t, words != nil, pointsOf(t, got) > 0, name)
		assert.False(t, extraOf(t, got).Idle, name)
		assert.Equal(t, now.Unix(), tr.NextUpdateAt(got), name)
	}
}

// A service may ask NextUpdateAt once, after a refresh, or again and again of the state it holds. A state read through
// /state names one second to both, its own read's, so it falls due whichever the service does.
func TestBuilderScheduleIsTheStatesOwn(t *testing.T) {
	now := uint64(time.Now().Unix())
	eth, bnb := ethChain(), bnbChain()
	for _, c := range []struct {
		name        string
		n           *node
		cfg         func(url string) *Config
		slot        uint64
		quoted, set int64
	}{
		{"Ethereum", builderNode(t, eth, 1234), ethConfig, 0, 0, 5},
		{"BNB Chain", bnbNode(t, bnb, 1234, now*1000+100, true, nil), bnbConfig, 1235, 0, 5},
	} {
		t.Run(c.name, func(t *testing.T) {
			st, slot, read := newStateServer(t), c.slot, now
			if slot == 0 {
				slot, read = slotAfter(c.n.time), c.n.time+1
			}
			st.set(slot, 1235, map[common.Address]*big.Int{testCellA: deskSlot0(1235, false)})
			cfg := c.cfg(st.URL)
			p := ethListed(t, c.n, cfg)
			due := func(cfg *Config, in int64, state string) Extra {
				t.Helper()
				got, _ := ethRead(t, c.n, cfg, p, read)
				for _, later := range []int64{0, 1, 5, 60} {
					asked := ethTracker(t, c.n, cfg, time.Unix(int64(read)+later, 0)).NextUpdateAt(got)
					assert.Equal(t, int64(read)+in, asked, "%s, asked %d s after its read", state, later)
				}
				return extraOf(t, got)
			}
			require.NotEmpty(t, due(cfg, c.quoted, "quoted").Ladders[0])
			unapproved := c.cfg(st.URL)
			unapproved.ApprovedDesks = nil
			require.True(t, due(unapproved, c.set, "idle").Idle)
			st.set(slot, 1235, nil)
			waiting := due(cfg, c.quoted, "waiting on its next block's answer")
			require.True(t, len(waiting.Ladders[0]) == 0 && !waiting.Idle)
		})
	}
}

// A refresh that finds the head and the answer it priced already, or a node a block behind, hands on the state that
// stands as read now, so its next refresh is due in that second and not in the one the state was priced in.
func TestBuilderStateThatStandsKeepsItsPace(t *testing.T) {
	r := newHeadRig(t)
	r.now = time.Unix(int64(r.n.time)+1, 0)
	r.answer(0, 1)
	r.refresh()
	first := r.p
	require.NotEmpty(t, extraOf(t, first).Ladders[0])
	require.Equal(t, r.now.Unix(), r.tr.NextUpdateAt(r.p))
	stands := func(msg string) {
		t.Helper()
		assert.Equal(t, r.now.Unix(), r.tr.NextUpdateAt(r.p), msg)
		assert.Equal(t, extraOf(t, first).Ladders, extraOf(t, r.p).Ladders, msg)
		assert.Equal(t, first.Timestamp, r.p.Timestamp, msg)
		assert.Equal(t, first.BlockNumber, r.p.BlockNumber, msg)
	}

	r.now = r.now.Add(time.Second)
	assert.Zero(t, r.refresh()["eth_call"], "nothing read again")
	stands("the same head and answer")

	r.now = r.now.Add(time.Second)
	r.n.block, r.n.time = 1233, r.n.time-slotSeconds
	r.refresh()
	stands("a node a block behind")
}

// A service that refreshes a state whenever it is due, looking every 50 ms, sends the url and the node one question each
// a share window, and asks no door while neither moved.
func TestBuilderStateDueAtOnceIsBoundedByTheShareWindow(t *testing.T) {
	r := newHeadRig(t)
	r.now = time.Unix(int64(r.n.time)+1, 0)
	r.answer(0, 1)
	r.refresh()
	urls, before := r.st.hits.Load(), r.n.requestCounts()
	const seconds = 4
	for range seconds * 20 {
		r.now = r.now.Add(50 * time.Millisecond)
		require.LessOrEqual(t, r.tr.NextUpdateAt(r.p), r.now.Unix())
		got, err := r.tr.GetNewPoolState(context.Background(), r.p, pool.GetNewPoolStateParams{})
		require.NoError(t, err)
		r.p = got
	}
	after := r.n.requestCounts()
	assert.Equal(t, int64(seconds*4), r.st.hits.Load()-urls, "the url")
	assert.Equal(t, seconds*4, after["eth_getBlockByNumber"]-before["eth_getBlockByNumber"], "the node's head")
	assert.Equal(t, before["eth_call"], after["eth_call"], "no door asked")
}

// A refresh of one quoted listing that reads a price source, on Ethereum, costs the node a fixed number of requests:
// this pins what the README states, for a listing bound to a primary and a backup price contract. The /state answer
// is read apart (an HTTP POST of its own, not the node's).
func TestBuilderRefreshNodeLoad(t *testing.T) {
	for _, c := range []struct {
		name      string
		carry     bool
		ethCall   int
		storageAt int
	}{{"the word does not carry", false, 5, 7}, {"the word carries", true, 6, 7}} {
		chain := printChain(false, false)
		if c.carry {
			chain.listings[1].view.Scopes |= 8 // a carry life, which the word's carry bit then makes one
		}
		n := builderNode(t, chain, 1234)
		st := newStateServer(t)
		st.setEntries(slotAfter(n.time), 1235, map[string]stateEntry{"a": {
			testCellA: cellSlots(1235, c.carry, 0), create3Child(testFront, printIDs[0]): printSlots}})
		cfg := printConfig(st.URL)
		p := ethListed(t, n, cfg)
		tr := ethTracker(t, n, cfg, time.Now())
		before := n.requestCounts()
		got, err := tr.GetNewPoolState(context.Background(), p, pool.GetNewPoolStateParams{})
		require.NoError(t, err)
		require.NotEmpty(t, extraOf(t, got).Ladders[0], c.name)
		after := n.requestCounts()
		assert.Equal(t, c.ethCall, after["eth_call"]-before["eth_call"], "%s: eth_call", c.name)
		assert.Equal(t, c.storageAt, after["eth_getStorageAt"]-before["eth_getStorageAt"], "%s: eth_getStorageAt",
			c.name)
		assert.Equal(t, before["eth_getCode"], after["eth_getCode"], "%s: eth_getCode", c.name)
	}
}

// A top-level member of a /state answer that is not an object (the builder's `timestamp` number, a string, an array,
// null), or an object naming no stateOverride, is passed over and costs the answer nothing: the listing is still
// covered. So is an object whose stateOverride is no object, which names no account. One that writes the listing's desk
// contract and cannot be read leaves it uncovered.
func TestBuilderPassesOverTopLevelMembersThatAreNoEntry(t *testing.T) {
	for _, c := range []struct {
		name    string
		member  any
		covered bool
	}{
		{"a number timestamp", 1_800_000_000, true},
		{"a string", "x", true},
		{"an array", []any{1, 2}, true},
		{"null", nil, true},
		{"an object with no stateOverride", map[string]any{"other": 1}, true},
		{"a stateOverride that is broken", map[string]any{"stateOverride": "x"}, true},
		{"a stateOverride account that is broken", map[string]any{"stateOverride": map[string]any{
			testCellA.Hex(): map[string]any{"stateDiff": map[string]string{}, "nonce": 1}}}, false},
	} {
		chain := ethChain()
		n := builderNode(t, chain, 1234)
		st := newStateServer(t)
		st.set(slotAfter(n.time), 1235, map[common.Address]*big.Int{testCellA: deskSlot0(1235, false)})
		st.mu.Lock()
		st.m["timestamp"] = c.member
		st.mu.Unlock()
		cfg := ethConfig(st.URL)
		got := ethTrack(t, n, cfg, ethListed(t, n, cfg))
		if c.covered {
			assert.NotEmpty(t, extraOf(t, got).Ladders[0], c.name)
		} else {
			unserved(t, got, c.name)
		}
	}
}

// A top-level member of the entries' shape that stands under an address and is no object is an entry that cannot be read:
// what is lost may be that account's. Under the listing's desk contract the answer leaves it unquoted, though another
// entry writes its update whole. Under another address, or a name that is no address, it costs nothing.
func TestAMemberUnderAnAddressThatIsNoObjectCannotBeRead(t *testing.T) {
	stranger := common.HexToAddress("0x9999999999999999999999999999999999999999")
	for name, member := range map[string]any{"null": nil, "a string": "x", "a number": 7, "a list": []any{1, 2}} {
		for _, c := range []struct {
			key     string
			covered bool
		}{
			{testCellA.Hex(), false},
			{strings.ToLower(testCellA.Hex()), false},
			{stranger.Hex(), true},
			{"timestamp", true},
		} {
			n := builderNode(t, ethChain(), 1234)
			st := newStateServer(t)
			st.set(slotAfter(n.time), 1235, map[common.Address]*big.Int{testCellA: deskSlot0(1235, false)})
			st.mu.Lock()
			st.m[c.key] = member
			st.mu.Unlock()
			cfg := ethConfig(st.URL)
			got := ethTrack(t, n, cfg, ethListed(t, n, cfg))
			if c.covered {
				assert.NotEmpty(t, extraOf(t, got).Ladders[0], "%s under %s", name, c.key)
			} else {
				unserved(t, got, name+" under "+c.key)
			}
		}
	}
}

// One tracker refreshing one listing: at a new head the refresh costs what it did, at the same head under a new
// override the override's calls alone, and at the same head under the same override nothing but the head's hash. A
// head the chain replaced at the same height (another hash) is read again whole.
func TestBuilderHeadCacheSavesTheNodeCalls(t *testing.T) {
	chain := printChain(false, false)
	n := builderNode(t, chain, 1234)
	st := newStateServer(t)
	slot := slotAfter(n.time)
	entries := func(price uint64) map[string]stateEntry {
		slots := map[common.Hash]common.Hash{}
		for k, v := range printSlots {
			slots[k] = v
		}
		slots[common.Hash{}] = common.BigToHash(new(big.Int).SetUint64(price))
		return map[string]stateEntry{"a": {testCellA: cellSlots(1235, false, 0),
			create3Child(testFront, printIDs[0]): slots}}
	}
	st.setEntries(slot, 1235, entries(0x4001))
	cfg := printConfig(st.URL)
	p := ethListed(t, n, cfg)
	now := time.Now()
	tr := ethTracker(t, n, cfg, now)
	tr.now = func() time.Time { return now }
	// each refresh is a share window after the one before, so the head is probed and the /state answers fetched again
	tick := func() { now = now.Add(stateShareWindow) }
	refresh := func() (entity.Pool, map[string]int) {
		before := n.requestCounts()
		got, err := tr.GetNewPoolState(context.Background(), p, pool.GetNewPoolStateParams{})
		require.NoError(t, err)
		after := n.requestCounts()
		d := map[string]int{}
		for _, m := range []string{"eth_call", "eth_getStorageAt", "eth_getBlockByNumber"} {
			d[m] = after[m] - before[m]
		}
		return got, d
	}
	first, d := refresh()
	require.NotEmpty(t, extraOf(t, first).Ladders[0])
	assert.Equal(t, map[string]int{"eth_call": 5, "eth_getStorageAt": 7, "eth_getBlockByNumber": 1}, d,
		"a new head (its first refresh also reads the code hashes)")

	again, d := refresh()
	assert.Equal(t, map[string]int{"eth_call": 0, "eth_getStorageAt": 0, "eth_getBlockByNumber": 0}, d,
		"inside the share window: no node call at all")
	tick()
	_, d = refresh()
	assert.Equal(t, map[string]int{"eth_call": 0, "eth_getStorageAt": 0, "eth_getBlockByNumber": 1}, d,
		"the same head, the same override, a window on")
	assert.Equal(t, first.Extra, again.Extra)
	assert.Equal(t, first.Reserves, again.Reserves)
	assert.Equal(t, first.Timestamp, again.Timestamp)

	// a new override: the maker's word changes at the same head
	st.setEntries(slot, 1235, entries(0x4002))
	tick()
	_, d = refresh()
	assert.Equal(t, map[string]int{"eth_call": 1, "eth_getStorageAt": 0, "eth_getBlockByNumber": 1}, d,
		"the same head, a new override: the pinned read asked ahead in the head read")
	tick()
	_, d = refresh()
	assert.Equal(t, map[string]int{"eth_call": 0, "eth_getStorageAt": 0, "eth_getBlockByNumber": 1}, d,
		"the new override again")

	// the chain's head at the same height is another block: every read again
	n.mu.Lock()
	n.reorg = 1
	n.mu.Unlock()
	_, d = refresh()
	assert.Equal(t, map[string]int{"eth_call": 0, "eth_getStorageAt": 0, "eth_getBlockByNumber": 0}, d,
		"the replaced head not yet seen: the shared probe's")
	tick()
	_, d = refresh()
	assert.Equal(t, map[string]int{"eth_call": 2, "eth_getStorageAt": 3, "eth_getBlockByNumber": 1}, d,
		"a head replaced at the same height, seen by the next probe: its facts in one batch, the binding known, and "+
			"the pinned read asked ahead in the head read")

	// the held result is served only while its desk's approval is what it was
	tick()
	held, d := refresh()
	assert.Equal(t, 0, d["eth_call"])
	require.NotEmpty(t, extraOf(t, held).Ladders[0])
	tr.desks.static = map[common.Address]struct{}{}
	revoked, _ := refresh()
	unserved(t, revoked, "the desk is no longer approved")
}

// headRig is one tracker refreshing printChain's listing 1 on a /state server, its clock a share window on at each
// refresh, so each refresh probes the head and fetches the answers again.
type headRig struct {
	t     *testing.T
	chain *fakeChain
	n     *node
	st    *stateServer
	cfg   *Config
	tr    *PoolTracker
	p     entity.Pool
	now   time.Time
}

func newHeadRig(t *testing.T) *headRig {
	chain := printChain(false, false)
	n := builderNode(t, chain, 1234)
	st := newStateServer(t)
	cfg := printConfig(st.URL)
	r := &headRig{t: t, chain: chain, n: n, st: st, cfg: cfg, p: ethListed(t, n, cfg), now: time.Now()}
	r.tr = ethTracker(t, n, cfg, r.now)
	r.tr.now = func() time.Time { return r.now }
	return r
}

// answer makes the /state server's answer for block 1235 write the listing's quote word at pair slot i, the maker's
// post-th post of it (bit 100+post set in its unused bits, so each post is another word).
func (r *headRig) answer(i uint8, post uint) {
	w := quoteWordAt(1235, 0, false, false)
	w.SetBit(w, int(100+post), 1)
	r.st.setEntries(slotAfter(r.n.time), 1235, map[string]stateEntry{"a": {
		cellOf(7): {quoteKey(i): common.BigToHash(w)}, create3Child(testFront, printIDs[0]): printSlots}})
}

// refresh refreshes the listing from its last state and counts the node's requests it made.
func (r *headRig) refresh() map[string]int {
	r.t.Helper()
	r.now = r.now.Add(stateShareWindow)
	before := r.n.requestCounts()
	got, err := r.tr.GetNewPoolState(context.Background(), r.p, pool.GetNewPoolStateParams{})
	require.NoError(r.t, err)
	r.p = got
	after := r.n.requestCounts()
	d := map[string]int{}
	for _, m := range []string{"eth_call", "eth_getStorageAt", "eth_getBlockByNumber"} {
		d[m] = after[m] - before[m]
	}
	return d
}

func (r *headRig) newHead() {
	r.n.mu.Lock()
	r.n.reorg++
	r.n.mu.Unlock()
}

// fresh is the state a tracker that holds nothing of the listing reads from p at the rig's head and answer: no facts,
// no binding and no sizes asked ahead.
func (r *headRig) fresh(p entity.Pool) entity.Pool {
	r.t.Helper()
	tr := ethTracker(r.t, r.n, r.cfg, r.now)
	got, err := tr.GetNewPoolState(context.Background(), p, pool.GetNewPoolStateParams{})
	require.NoError(r.t, err)
	return got
}

// samePriced asserts that got is the state want is: its ladders, reserves, block and time.
func samePriced(t *testing.T, want, got entity.Pool, msg string) {
	t.Helper()
	require.NotEmpty(t, extraOf(t, want).Ladders[0], msg)
	assert.Equal(t, want.Extra, got.Extra, msg)
	assert.Equal(t, want.Reserves, got.Reserves, msg)
	assert.Equal(t, want.BlockNumber, got.BlockNumber, msg)
	assert.Equal(t, want.Timestamp, got.Timestamp, msg)
}

// A refresh whose answer covers the listing asks the door, in its head read, at the sizes the listing's last quoted
// refresh named for it: where every size it then needs was asked there, its pinned read is taken from those answers,
// and the state is the one a tracker that asked nothing ahead reads. Where a size it needs was not asked ahead, it reads
// the pinned read as it would, and the state is the same.
func TestBuilderPrefetchedReadIsTheReadItSaves(t *testing.T) {
	r := newHeadRig(t)
	r.answer(0, 1)
	r.refresh()
	last := r.p
	require.NotEmpty(t, extraOf(t, last).Ladders[0])

	r.answer(0, 2)
	d := r.refresh()
	assert.Equal(t, map[string]int{"eth_call": 1, "eth_getStorageAt": 0, "eth_getBlockByNumber": 1}, d,
		"a new override: the pinned read asked ahead in the head read")
	samePriced(t, r.fresh(last), r.p, "asked ahead, the state a read after the head read gives")

	// a size the refresh needs that was not asked ahead: the pinned read is read
	e := r.tr.cache.m[common.HexToAddress(r.p.Address)]
	e.mu.Lock()
	require.NotNil(t, e.next)
	next := *e.next
	next.first[0][0] = next.first[0][0][1:]
	e.next = &next
	e.mu.Unlock()
	last = r.p
	r.answer(0, 3)
	d = r.refresh()
	assert.Equal(t, map[string]int{"eth_call": 2, "eth_getStorageAt": 0, "eth_getBlockByNumber": 1}, d,
		"a size not asked ahead: the pinned read read after the head read")
	samePriced(t, r.fresh(last), r.p, "not asked ahead, the same state")
}

// A move of the price moves the size at a side's end, so a refresh draws one size or more its head read did not ask.
// Where each is within 1/2048 of the one asked, the refresh takes the sizes asked: no read after the head read, each
// point the door's quote at its size, the top still under what the side fills. Past that it reads the pinned read.
func TestBuilderAsksAheadAcrossASmallPriceMove(t *testing.T) {
	r := newHeadRig(t)
	r.answer(0, 1)
	r.refresh()
	require.NotEmpty(t, extraOf(t, r.p).Ladders[0])
	l := r.chain.listings[1]
	for i, c := range []struct {
		name        string
		part, calls int64
	}{
		{"the price up a little", -4096, 1},
		{"the price down a little", 4096, 1},
		{"the price up by more", -512, 2},
	} {
		// a price up by 1/part: the side fills that much less of its input, each unit at that much more
		r.n.mu.Lock()
		for k := range l.sides[0].rungs {
			g := &l.sides[0].rungs[k]
			g.upTo, g.den = g.upTo+g.upTo/c.part, g.den+g.den/c.part
		}
		r.n.mu.Unlock()
		r.answer(0, uint(2+i))
		assert.Equal(t, int(c.calls), r.refresh()["eth_call"], c.name)
		served(t, r.chain, 1, r.p, slotTime(slotAfter(r.n.time)), c.name)
		bid := extraOf(t, r.p).Ladders[0]
		depth, top := l.sides[0].rungs[len(l.sides[0].rungs)-1].upTo, bid[len(bid)-1][0].ToBig().Int64()
		assert.Less(t, top, depth-depth/2100, c.name)
		assert.Greater(t, top, depth-depth/600, c.name)
	}
}

// A refresh no answer covers, once the state held is past its end, writes no ladder, and the refresh that next quotes the
// listing draws its sizes from the last state that held one: the ladder it last had, not the first refresh's sweep. So
// the sizes its last quoted refresh named are the ones it needs, and its pinned read is asked ahead at a new head too;
// its state is the one read from that last state.
func TestBuilderSizesFollowTheLastLadderAcrossAHeadWithNoAnswer(t *testing.T) {
	r := newHeadRig(t)
	r.answer(0, 1)
	r.refresh()
	last := r.p
	require.NotEmpty(t, extraOf(t, last).Ladders[0])

	r.newHead()
	r.st.setEntries(0, 1234, nil)
	r.now = time.Unix(last.Timestamp, 0).Add(maxAge)
	r.refresh()
	require.Empty(t, extraOf(t, r.p).Ladders[0], "no answer, and the state held past its end: no ladder")

	r.answer(0, 2)
	d := r.refresh()
	assert.Equal(t, map[string]int{"eth_call": 1, "eth_getStorageAt": 0, "eth_getBlockByNumber": 1}, d,
		"the answer at the same head: the facts held, the pinned read asked ahead")
	samePriced(t, r.fresh(last), r.p, "the sizes of the last ladder")
}

// On BNB Chain the window samples the target block a second late too: the head read asks that sample beside it, in
// the same batch, with the pinned read in its multicall, and the state is the one a tracker that asked nothing ahead
// reads.
func TestBNBPrefetchAsksTheLateSampleWithTheHeadRead(t *testing.T) {
	chain := bnbChain()
	now := uint64(time.Now().Unix())
	n := bnbNode(t, chain, 1234, now*1000+700, true, nil)
	st := newStateServer(t)
	st.set(1235, 1235, map[common.Address]*big.Int{testCellA: deskSlot0(1235, false)})
	cfg := bnbConfig(st.URL)
	clock := time.Now()
	tr, blank := ethTracker(t, n, cfg, clock), ethTracker(t, n, cfg, clock)
	listed := ethListed(t, n, cfg)
	unhurried(cfg)
	tr.now = func() time.Time { return clock }
	refresh := func(tr *PoolTracker, p entity.Pool) (entity.Pool, int) {
		t.Helper()
		clock = clock.Add(time.Second)
		before := n.requestCounts()["eth_call"]
		got, err := tr.GetNewPoolState(context.Background(), p, pool.GetNewPoolStateParams{})
		require.NoError(t, err)
		return got, n.requestCounts()["eth_call"] - before
	}
	first, whole := refresh(tr, listed)
	require.NotEmpty(t, extraOf(t, first).Ladders[0])

	w := deskSlot0(1235, false)
	w.SetBit(w, 101, 1)
	st.set(1235, 1235, map[common.Address]*big.Int{testCellA: w})
	before := len(n.calls())
	second, calls := refresh(tr, first)
	assert.Equal(t, 2, calls, "a new override: the head read with the pinned read in it, and the late sample")
	seconds := map[uint64]int{}
	for _, q := range quotesAfter(n, before) {
		seconds[q.at]++
	}
	assert.Positive(t, seconds[now+1], "the target block's second")
	assert.Positive(t, seconds[now+2], "the second after")
	at := clock
	blank.now = func() time.Time { return at }
	fresh, calls := refresh(blank, first)
	assert.Equal(t, whole, calls, "nothing held: the facts, the head read, the pinned read, the late sample")
	samePriced(t, fresh, second, "asked ahead, the state a read after the head read gives")
}

// Where no answer covers the listing's update for the head's next block, a refresh reads the head's facts alone: no
// read under an override and no sample. Once the state held is past its end it quotes nothing. Its standing reasons are
// read from the facts as from the head read: a desk not approved is idle, an approved one is not (its next answer is a
// block away).
func TestBuilderListingNoAnswerCoversReadsTheFactsAlone(t *testing.T) {
	r := newHeadRig(t)
	r.answer(0, 1)
	r.refresh()
	require.NotEmpty(t, extraOf(t, r.p).Ladders[0], "quoted where the answer covers it")

	r.newHead()
	r.st.setEntries(0, 1234, nil)
	r.now = time.Unix(r.p.Timestamp, 0).Add(maxAge)
	assert.Equal(t, map[string]int{"eth_call": 1, "eth_getStorageAt": 3, "eth_getBlockByNumber": 1}, r.refresh(),
		"a new head, no answer: the facts in one batch, its binding known")
	unserved(t, r.p, "no answer")
	e := extraOf(t, r.p)
	assert.False(t, e.Idle, "its desk approved: not idle")
	assert.True(t, e.Builder)
	assert.Equal(t, int64(r.n.time), r.p.Timestamp, "the head's second")
	assert.Equal(t, uint64(1234), r.p.BlockNumber)
	assert.Equal(t, map[string]int{"eth_call": 0, "eth_getStorageAt": 0, "eth_getBlockByNumber": 1}, r.refresh(),
		"the same head, still no answer: held")

	r.tr.desks.static = map[common.Address]struct{}{}
	r.newHead()
	r.refresh()
	assert.True(t, extraOf(t, r.p).Idle, "its desk not approved: idle")
}

// A storage read the node refuses is no fact of the head. The refresh that meets it fails, and the next one at the same
// head, under the same answer, asks again and quotes the listing: with nothing known of it, and with its binding known
// from an earlier head, where its words are asked ahead.
func TestBuilderAsksARefusedReadAgainAtTheSameHead(t *testing.T) {
	for _, c := range []struct {
		name  string
		slot  common.Hash
		known bool
	}{
		{"the desk word", common.BigToHash(big.NewInt(deskWordSlot)), false},
		{"the desk word, asked ahead", common.BigToHash(big.NewInt(deskWordSlot)), true},
		{"the source ids", sourceIdsSlot(1), false},
		{"the live source", liveSourceSlot(1), false},
		{"a source's entry", sourceSlot(printIDs[1]), false},
	} {
		t.Run(c.name, func(t *testing.T) {
			r := newHeadRig(t)
			r.answer(0, 1)
			if c.known {
				r.refresh()
				require.NotEmpty(t, extraOf(t, r.p).Ladders[0])
				r.newHead()
			}
			r.n.refuseSlot = c.slot
			r.now = r.now.Add(stateShareWindow)
			_, err := r.tr.GetNewPoolState(context.Background(), r.p, pool.GetNewPoolStateParams{})
			require.Error(t, err, "the read refused")
			// it did not wait for its /state fetch, which reads the clock: that ends before the clock moves on
			for _, s := range r.tr.shared {
				require.Eventually(t, func() bool {
					s.mu.Lock()
					defer s.mu.Unlock()
					return s.at.Equal(r.now)
				}, time.Minute, time.Millisecond)
			}
			r.n.refuseSlot = common.Hash{}
			r.refresh()
			assert.NotEmpty(t, extraOf(t, r.p).Ladders[0], "the read answered, at the same head")
			d := r.refresh()
			assert.Equal(t, map[string]int{"eth_call": 0, "eth_getStorageAt": 0, "eth_getBlockByNumber": 1}, d,
				"every read answered: held")
		})
	}
}

// On a builder chain a node a block behind finds no answer for its own next block: the state the newer head gave stands,
// for maxAge after its target block's second and no longer.
func TestBuilderKeepsANewerStateOverAnOlderBlock(t *testing.T) {
	r := newHeadRig(t)
	r.now = time.Unix(int64(r.n.time)+1, 0)
	r.answer(0, 1)
	r.refresh()
	good, head := r.p, r.n.time
	require.NotEmpty(t, extraOf(t, good).Ladders[0])

	r.n.block, r.n.time = 1233, head-slotSeconds
	r.refresh()
	assert.Equal(t, good, r.p, "a block behind")
	r.now = time.Unix(good.Timestamp, 0).Add(maxAge + time.Second)
	r.refresh()
	assert.Equal(t, uint64(1233), r.p.BlockNumber, "past maxAge: read at the head the node has")
}

// A refresh no /state url answers fails, and its error says why: the state held stands to its own end, and the refresh
// after it, at the same head under the same answer, asks the node for nothing.
func TestBuilderKeepsItsStateWhereNoURLAnswers(t *testing.T) {
	r := newHeadRig(t)
	other := newStateServer(t)
	r.cfg = printConfig(r.st.URL, other.URL)
	r.tr = ethTracker(t, r.n, r.cfg, r.now)
	r.tr.now = func() time.Time { return r.now }
	r.answer(0, 1)
	r.refresh()
	held := r.p
	require.NotEmpty(t, extraOf(t, held).Ladders[0])

	r.st.status.Store(http.StatusBadGateway)
	other.status.Store(http.StatusTooManyRequests)
	r.now = r.now.Add(stateShareWindow)
	got, err := r.tr.GetNewPoolState(context.Background(), held, pool.GetNewPoolStateParams{})
	require.ErrorContains(t, err, "no /state url of front "+r.cfg.Fronts[0].Address+" answered: http://127.0.0.1")
	assert.Regexp(t, "502 Bad Gateway|429 Too Many Requests", err)
	assert.Equal(t, held, got)

	r.now = r.now.Add(refreshEvery)
	r.st.status.Store(0)
	r.answer(0, 1)
	assert.Zero(t, r.refresh()["eth_call"], "the state priced before stands")
	assert.Equal(t, extraOf(t, held).Ladders, extraOf(t, r.p).Ladders)
}

// Where no answer holds the listing's update for the head's next block (the maker's next one is not out yet, or this
// url does not carry it), the state held stands, at the same head and at a new one, for as long as route finding quotes
// it. What the head says ends it at once: its desk stopped or no longer approved, the listing frozen, paused by its
// maker, refused for its controls or retired. So does an answer whose update quotes nothing.
func TestBuilderStateStandsUntilTheMakersNextUpdate(t *testing.T) {
	quoted := func(t *testing.T) *headRig {
		r := newHeadRig(t)
		r.now = time.Unix(int64(r.n.time)+1, 0)
		r.answer(0, 1)
		r.refresh()
		require.NotEmpty(t, extraOf(t, r.p).Ladders[0])
		return r
	}
	t.Run("to its own end", func(t *testing.T) {
		r := quoted(t)
		held := r.p
		r.st.setEntries(slotAfter(r.n.time), 1235, nil)
		stands := func(msg string) {
			t.Helper()
			r.refresh()
			assert.Equal(t, r.now.Unix(), extraOf(t, r.p).ReadAt, msg)
			assert.Equal(t, r.now.Unix(), r.tr.NextUpdateAt(r.p), msg)
			want := extraOf(t, held)
			want.ReadAt = r.now.Unix()
			assert.Equal(t, want, extraOf(t, r.p), msg)
			got := r.p
			got.Extra = held.Extra
			assert.Equal(t, held, got, msg)
		}
		stands("the same head")
		r.newHead()
		stands("a new head")
		// its block's time and ten seconds, less the allowance of one
		r.now = time.Unix(int64(slotTime(slotAfter(r.n.time)))+9, 0).Add(-stateShareWindow)
		stands("its last moment")
		r.refresh()
		unserved(t, r.p, "past its end")
		assert.False(t, extraOf(t, r.p).Idle)
	})
	for name, stop := range map[string]func(*headRig){
		"its desk stopped":            func(r *headRig) { r.chain.deskWords = map[uint32]*big.Int{7: deskWordOf(0, true, 1234)} },
		"its desk no longer approved": func(r *headRig) { r.tr.desks.static = map[common.Address]struct{}{} },
		"its controls refused":        func(r *headRig) { r.chain.listings[1].view.Flags |= 1 << 1 },
		"frozen":                      func(r *headRig) { r.chain.listings[1].view.Flags |= 1 << 2 },
		"its maker's pause":           func(r *headRig) { r.chain.listings[1].view.Flags |= 1 << 3 },
		"retired":                     func(r *headRig) { r.chain.listings[1].view.Flags &^= flagLive },
	} {
		t.Run(name, func(t *testing.T) {
			r := quoted(t)
			r.st.setEntries(slotAfter(r.n.time), 1235, nil)
			r.newHead()
			stop(r)
			r.refresh()
			unserved(t, r.p, name)
		})
	}
	t.Run("one whose word carries, no longer", func(t *testing.T) {
		r := newHeadRig(t)
		r.now = time.Unix(int64(r.n.time)+1, 0)
		r.chain.listings[1].view.Scopes |= 8
		slot := slotAfter(r.n.time)
		r.st.setEntries(slot, 1235, map[string]stateEntry{"a": {cellOf(7): cellSlots(1235, true, 1),
			create3Child(testFront, printIDs[0]): printSlots}})
		r.refresh()
		e := extraOf(t, r.p)
		require.NotEmpty(t, e.Ladders[0])
		require.Greater(t, e.ValidUntil, slotTime(slot), "the block it carries into is sampled")
		assert.True(t, e.validAt(slotTime(slot)*1000+9_000))
		assert.False(t, e.validAt(slotTime(slot)*1000+9_001), "ten seconds past its own block, less the allowance")
	})
	t.Run("an update that quotes nothing", func(t *testing.T) {
		r := quoted(t)
		l := r.chain.listings[1]
		l.gapFromMs, l.gapToMs = 1, 1<<62
		r.answer(0, 2)
		r.refresh()
		unserved(t, r.p, "the door fills nothing under it")
	})
}

// A /state url down for minutes: the state held is quoted to its own end and no later, every refresh fails, and a service
// that asks for the state it holds whenever that is due asks the url once a second at most, and the node nothing.
func TestBuilderURLDownForMinutes(t *testing.T) {
	r := newHeadRig(t)
	r.now = time.Unix(int64(r.n.time)+1, 0)
	r.answer(0, 1)
	r.refresh()
	end := slotTime(slotAfter(r.n.time)) * 1000
	require.Equal(t, end, extraOf(t, r.p).ValidUntilMs)
	r.st.status.Store(http.StatusBadGateway)
	// the last good answer is shared for its window
	r.now = r.now.Add(stateShareWindow)
	reads, asked := r.st.hits.Load(), len(r.n.calls())
	probes := r.n.requestCounts()["eth_getBlockByNumber"]
	const down = 120
	for range down * 10 {
		r.now = r.now.Add(100 * time.Millisecond)
		if r.tr.NextUpdateAt(r.p) > r.now.Unix() {
			continue
		}
		got, err := r.tr.GetNewPoolState(context.Background(), r.p, pool.GetNewPoolStateParams{})
		require.ErrorContains(t, err, "502 Bad Gateway")
		r.p = got
	}
	assert.LessOrEqual(t, r.st.hits.Load()-reads, int64(down), "the url")
	assert.Len(t, r.n.calls(), asked, "the node's calls")
	assert.LessOrEqual(t, r.n.requestCounts()["eth_getBlockByNumber"]-probes, 1, "the node's head")
	sim, err := NewPoolSimulator(pool.FactoryParams{EntityPool: r.p})
	require.NoError(t, err)
	assert.True(t, sim.validAtMs(end+9_000))
	assert.False(t, sim.validAtMs(end+9_001), "dark from its own end on")

	r.st.status.Store(0)
	r.n.block, r.n.time = 1235, r.n.time+slotSeconds
	r.st.setEntries(slotAfter(r.n.time), 1236, map[string]stateEntry{"a": {cellOf(7): cellSlots(1236, false, 0),
		create3Child(testFront, printIDs[0]): printSlots}})
	r.now = r.now.Add(refreshEvery)
	r.refresh()
	assert.NotEmpty(t, extraOf(t, r.p).Ladders[0], "quoted again once the url answers")
}

// A listing whose pair slot moved between two heads is read again at the new one: the facts asked ahead under the
// earlier binding are not taken, and the listing is quoted from its new slot.
func TestBuilderFactsReadAgainWhereTheBindingMoved(t *testing.T) {
	r := newHeadRig(t)
	r.answer(0, 1)
	r.refresh()
	require.NotEmpty(t, extraOf(t, r.p).Ladders[0])

	r.chain.listings[1].view.WordIndex = 3
	r.newHead()
	r.answer(3, 2)
	d := r.refresh()
	assert.Equal(t, 1, d["eth_call"]-2, "one more facts read than a head whose binding stood")
	served(t, r.chain, 1, r.p, slotTime(slotAfter(r.n.time)), "quoted from its new pair slot")

	// and a listing bound since to a source not approved is not quoted: its new id's entry is read
	r.chain.listings[1].sourceIds = big.NewInt(3)
	r.chain.sources[3] = new(big.Int).SetBytes(testThird[:])
	r.newHead()
	r.answer(3, 3)
	r.refresh()
	unserved(t, r.p, "a source not approved")
	assert.NotEmpty(t, storageReads(r.chain, r.n, sourceEntrySlot(3)), "the new id's entry is read")
}

// At a new head whose answer is already there, the head read under it is asked while the head's facts are read, on
// the plan the facts of the head before draw (the listing's binding, slots and source ids, at the new head's block and
// second): where the facts read name the same plan it stands, and the state is the one a tracker that asked nothing
// ahead reads. Where they name another (the listing bound since to one of the two price contracts the answer holds),
// it is asked again on the plan they name.
func TestBuilderNewHeadAsksTheHeadReadBesideTheFacts(t *testing.T) {
	r := newHeadRig(t)
	r.answer(0, 1)
	r.refresh()
	r.newHead()
	r.answer(0, 2)
	last := r.p
	d := r.refresh()
	assert.Equal(t, map[string]int{"eth_call": 2, "eth_getStorageAt": 3, "eth_getBlockByNumber": 1}, d,
		"the facts in one batch, and beside them the head read with the pinned read in it")
	samePriced(t, r.fresh(last), r.p, "on the plan the head before drew, the state a read after the facts gives")

	r.chain.listings[1].sourceIds = big.NewInt(int64(printIDs[0]))
	r.newHead()
	w := quoteWordAt(1235, 0, false, false)
	w.SetBit(w, 103, 1)
	r.st.setEntries(slotAfter(r.n.time), 1235, map[string]stateEntry{"a": {
		cellOf(7): {quoteKey(0): common.BigToHash(w)}, create3Child(testFront, printIDs[0]): printSlots,
		create3Child(testFront, printIDs[1]): printSlots}})
	last = r.p
	d = r.refresh()
	assert.Equal(t, 3, d["eth_call"], "the head read asked again on the facts' plan")
	samePriced(t, r.fresh(last), r.p, "on the facts' plan, the same state")
}

// A window sample asked ahead in the head read's batch counts only where the node ran it in its block, as one asked
// after the pinned read does. The node here ignores the block override of every multicall that asks the door's quotes
// and not each side's top: the window samples, asked ahead or not. The head read asks both, so it runs where it is
// told, and the pinned read asked inside it stands. A sample run elsewhere is no sample: on Ethereum the direction is
// quoted no later than its cap, the target block's time, and on BNB Chain, where every quote rests on the late second's,
// the refresh fails and the state held stands.
func TestBuilderSampleAskedAheadIsCheckedForItsBlock(t *testing.T) {
	quote, fillable := common.FromHex("0xb6466384"), doorABI.Methods["quoteFillable"].ID
	samples := func(data []byte) bool { return bytes.Contains(data, quote) && !bytes.Contains(data, fillable) }
	for _, bnb := range []bool{true, false} {
		name := "Ethereum, the carried word's next block"
		if bnb {
			name = "BNB Chain, the late sample"
		}
		t.Run(name, func(t *testing.T) {
			var chain *fakeChain
			var n *node
			var cfg *Config
			var targetMs, slot uint64
			st := newStateServer(t)
			if bnb {
				now := uint64(time.Now().Unix()) + 1
				headMs := now*1000 + 610
				targetMs, slot = headMs+450, 1235
				chain = bnbChain()
				n = bnbNode(t, chain, 1234, headMs, true, nil)
				cfg = bnbConfig(st.URL)
			} else {
				chain = printChain(false, false)
				chain.listings[1].view.Scopes |= 8 // a carry life, which the word's carry bit makes one block
				n = builderNode(t, chain, 1234)
				slot = slotAfter(n.time)
				targetMs = slotTime(slot) * 1000
				// the door fills on the answer's state in any block, so only the sample's own block check can tell
				n.respondState = func(to common.Address, data []byte, at, number uint64, sub int64,
					state stateDiffs) (bool, []byte) {
					if _, l := chain.doorListing(to); l != nil {
						number = 1235
					}
					return chain.builderRespond(to, data, at, number, sub, state)
				}
				cfg = printConfig(st.URL)
			}
			// the maker's k-th post of the listing's word for block 1235
			post := func(k int) {
				if !bnb {
					st.setEntries(slot, 1235, map[string]stateEntry{"a": {testCellA: cellSlots(1235, true, uint(100+k)),
						create3Child(testFront, printIDs[0]): printSlots}})
					return
				}
				w := deskSlot0(1235, false)
				w.SetBit(w, 100+k, 1)
				st.set(slot, 1235, map[common.Address]*big.Int{testCellA: w})
			}
			clock := time.Now()
			tr := ethTracker(t, n, cfg, clock)
			tr.now = func() time.Time { return clock }
			refresh := func(p entity.Pool) entity.Pool {
				t.Helper()
				clock = clock.Add(time.Second)
				got, err := tr.GetNewPoolState(context.Background(), p, pool.GetNewPoolStateParams{})
				require.NoError(t, err)
				return got
			}
			post(1)
			first := refresh(ethListed(t, n, cfg))
			require.NotEmpty(t, extraOf(t, first).Ladders[0])
			if !bnb {
				require.Greater(t, extraOf(t, first).ValidUntil, targetMs/1000, "the carried word's block sampled")
			}

			n.ignoreOverridesIf = samples
			post(2)
			if bnb {
				clock = clock.Add(time.Second)
				got, err := tr.GetNewPoolState(context.Background(), first, pool.GetNewPoolStateParams{})
				require.ErrorIs(t, err, ErrMisplaced)
				assert.Equal(t, first, got)
				n.ignoreOverridesIf = nil
				post(3)
				require.NotEmpty(t, extraOf(t, refresh(first)).Ladders[0], "the next refresh stands again")
				return
			}
			e := extraOf(t, refresh(first))
			require.NotEmpty(t, e.Ladders[0], "the pinned read asked ahead ran in the target block")
			assert.Equal(t, cfg.clock().lastSecond(targetMs-cfg.builderAllowanceMs()), e.ValidUntil,
				"the sample run elsewhere is none: to the cap")
		})
	}
}

// A listing that reads a print needs its price contract whole: where that account cannot be read, the listing is not
// quoted on the desk's update alone; where the unread account is another's, it is.
func TestBuilderNeedsAPrintsAccountRead(t *testing.T) {
	pc := create3Child(testFront, 9)
	for _, c := range []struct {
		name   string
		bad    common.Address
		quoted bool
	}{
		{"the price contract", pc, false},
		{"another account", common.HexToAddress("0x9999999999999999999999999999999999999999"), true},
	} {
		chain := printChain(false, false)
		n := builderNode(t, chain, 1234)
		st := newStateServer(t)
		st.setEntries(slotAfter(n.time), 1235,
			map[string]stateEntry{"a": {testCellA: cellSlots(1235, false, 0), pc: printSlots}})
		st.mu.Lock()
		st.m["b"] = rawEntry(c.bad, printSlots, 1)
		st.mu.Unlock()
		cfg := printConfig(st.URL)
		got := ethTrack(t, n, cfg, ethListed(t, n, cfg))
		if c.quoted {
			assert.NotEmpty(t, extraOf(t, got).Ladders[0], c.name)
		} else {
			unserved(t, got, c.name)
		}
	}
}

// An omitted balance or nonce stays omitted in the OverrideAccount (never turned into a non-nil 0x0 balance override);
// merging two entries with omitted balance agrees without panicking; omitted vs explicit 0x0 splits cleanly; and any
// invalid hex or invalid address leaves the account unread rather than silently decoding as zero, and the answer's other
// accounts whole.
func TestParseAnswerOmittedFieldsAndInvalidHex(t *testing.T) {
	slotKey := quoteKey(0).Hex()
	slotVal := common.BigToHash(deskSlot0(1235, false)).Hex()
	rawOf := func(m map[string]any) map[string]json.RawMessage {
		b, err := json.Marshal(m)
		require.NoError(t, err)
		var out map[string]json.RawMessage
		require.NoError(t, json.Unmarshal(b, &out))
		return out
	}

	t.Run("omitted balance stays nil and absent from wire JSON", func(t *testing.T) {
		a := parseAnswer(0, rawOf(map[string]any{
			"blockNumber": "0x4d3",
			"entry": map[string]any{"stateOverride": map[string]any{
				testCellA.Hex(): map[string]any{"stateDiff": map[string]string{slotKey: slotVal}},
			}},
		}))
		require.True(t, a.whole(testCellA))
		acct, ok := a.accounts[testCellA]
		require.True(t, ok)
		assert.Nil(t, acct.Balance, "omitted balance must stay nil")
		assert.Zero(t, acct.Nonce, "omitted nonce must stay 0")
		wire, err := json.Marshal(acct)
		require.NoError(t, err)
		assert.NotContains(t, string(wire), `"balance"`, "omitted balance must not be sent as a state override")
		assert.NotContains(t, string(wire), `"nonce"`, "omitted nonce must not be sent as a state override")
	})

	t.Run("explicit zero balance is preserved as non-nil 0x0", func(t *testing.T) {
		a := parseAnswer(0, rawOf(map[string]any{
			"blockNumber": "0x4d3",
			"entry": map[string]any{"stateOverride": map[string]any{
				testCellA.Hex(): map[string]any{
					"balance":   "0x0",
					"nonce":     "0x0",
					"stateDiff": map[string]string{slotKey: slotVal},
				},
			}},
		}))
		require.True(t, a.whole(testCellA))
		acct, ok := a.accounts[testCellA]
		require.True(t, ok)
		require.NotNil(t, acct.Balance)
		assert.Zero(t, acct.Balance.Sign())
		wire, err := json.Marshal(acct)
		require.NoError(t, err)
		assert.Contains(t, string(wire), `"balance":"0x0"`)
	})

	t.Run("two entries both omitting balance agree without split or panic", func(t *testing.T) {
		entry := map[string]any{"stateOverride": map[string]any{
			testCellA.Hex(): map[string]any{"stateDiff": map[string]string{slotKey: slotVal}},
		}}
		a := parseAnswer(0, rawOf(map[string]any{"blockNumber": "0x4d3", "a": entry, "b": entry}))
		assert.True(t, a.whole(testCellA))
		assert.Nil(t, a.accounts[testCellA].Balance)
	})

	t.Run("omitted balance vs explicit 0x0 splits cleanly without panic", func(t *testing.T) {
		a := parseAnswer(0, rawOf(map[string]any{
			"blockNumber": "0x4d3",
			"a": map[string]any{"stateOverride": map[string]any{
				testCellA.Hex(): map[string]any{"stateDiff": map[string]string{slotKey: slotVal}},
			}},
			"b": map[string]any{"stateOverride": map[string]any{
				testCellA.Hex(): map[string]any{"balance": "0x0", "stateDiff": map[string]string{slotKey: slotVal}},
			}},
		}))
		require.NotNil(t, a.split[testCellA])
		assert.True(t, a.split[testCellA].account)
		assert.Nil(t, a.accounts[testCellA].Balance)
	})

	t.Run("omitted nonce vs explicit 0x0 splits cleanly", func(t *testing.T) {
		a := parseAnswer(0, rawOf(map[string]any{
			"blockNumber": "0x4d3",
			"a": map[string]any{"stateOverride": map[string]any{
				testCellA.Hex(): map[string]any{"stateDiff": map[string]string{slotKey: slotVal}},
			}},
			"b": map[string]any{"stateOverride": map[string]any{
				testCellA.Hex(): map[string]any{"nonce": "0x0", "stateDiff": map[string]string{slotKey: slotVal}},
			}},
		}))
		require.NotNil(t, a.split[testCellA])
		assert.True(t, a.split[testCellA].account)
		assert.Zero(t, a.accounts[testCellA].Nonce)
	})

	for _, tc := range []struct {
		name string
		so   map[string]any
	}{
		{"invalid balance hex", map[string]any{testCellA.Hex(): map[string]any{
			"balance": "not-hex", "stateDiff": map[string]string{slotKey: slotVal}}}},
		{"empty balance string", map[string]any{testCellA.Hex(): map[string]any{
			"balance": "", "stateDiff": map[string]string{slotKey: slotVal}}}},
		{"bare 0x balance", map[string]any{testCellA.Hex(): map[string]any{
			"balance": "0x", "stateDiff": map[string]string{slotKey: slotVal}}}},
		{"balance without 0x prefix", map[string]any{testCellA.Hex(): map[string]any{
			"balance": "10", "stateDiff": map[string]string{slotKey: slotVal}}}},
		{"balance over 256 bits", map[string]any{testCellA.Hex(): map[string]any{
			"balance": "0x1" + strings.Repeat("0", 64), "stateDiff": map[string]string{slotKey: slotVal}}}},
		{"invalid nonce hex", map[string]any{testCellA.Hex(): map[string]any{
			"nonce": "0xzz", "stateDiff": map[string]string{slotKey: slotVal}}}},
		{"nonce overflows uint64", map[string]any{testCellA.Hex(): map[string]any{
			"nonce": "0x10000000000000000", "stateDiff": map[string]string{slotKey: slotVal}}}},
		{"invalid stateDiff slot key", map[string]any{testCellA.Hex(): map[string]any{
			"stateDiff": map[string]string{"not-a-slot": slotVal}}}},
		{"invalid stateDiff value", map[string]any{testCellA.Hex(): map[string]any{
			"stateDiff": map[string]string{slotKey: "0xgg"}}}},
		{"invalid account address", map[string]any{"not-an-address": map[string]any{
			"stateDiff": map[string]string{slotKey: slotVal}}}},
	} {
		t.Run("rejects "+tc.name, func(t *testing.T) {
			a := parseAnswer(0, rawOf(map[string]any{
				"blockNumber": "0x4d3",
				"entry":       map[string]any{"stateOverride": tc.so},
				"other": map[string]any{"stateOverride": map[string]any{
					testCellB.Hex(): map[string]any{"stateDiff": map[string]string{slotKey: slotVal}}}},
			}))
			assert.False(t, a.whole(testCellA), "an unread account is not whole")
			assert.True(t, a.whole(testCellB), "the answer's other accounts are")
		})
	}
}
