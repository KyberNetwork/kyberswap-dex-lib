package efficientprop

import (
	"context"
	"encoding/json"
	"math/big"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/rpc"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/test"
)

// venueJSON is one entry of a titan_getPammVenues answer, as the takers docs show it: its own block, slot and
// stateOverride beside the maker's identity fields.
func venueJSON(cell common.Address, block string, slot uint64, word string) map[string]any {
	return map[string]any{
		"maker": "0x7B5E145257eCb84Aa35c748b9941df564750a1d0", "quoteAddress": cell.Hex(),
		"pricedAddresses": []string{}, "assetPairs": []string{}, "slot": slot, "blockNumber": block,
		"stateOverride": map[string]any{cell.Hex(): map[string]any{
			"stateDiff": map[string]string{quoteKey(0).Hex(): word}, "balance": "0x0", "nonce": "0x1"}},
	}
}

func rawMap(t *testing.T, v any) map[string]json.RawMessage {
	t.Helper()
	b, err := json.Marshal(v)
	require.NoError(t, err)
	var m map[string]json.RawMessage
	require.NoError(t, json.Unmarshal(b, &m))
	return m
}

const w1, w2, w3 = "0x0000000000000000000000000000000000000000000000000000000000000001",
	"0x0000000000000000000000000000000000000000000000000000000000000002",
	"0x0000000000000000000000000000000000000000000000000000000000000003"

// answersOf is parseAnswers with the time it needs.
func answersOf(t *testing.T, rank int, result map[string]json.RawMessage) ([]answer, map[string]int) {
	answers, skipped, err := parseAnswers(t.Context(), rank, result)
	require.NoError(t, err)
	return answers, skipped
}

// parseAnswers reads both shapes of a /state result into answers, the venues shape one answer a block, and counts
// each venue it skips by reason.
func TestParseAnswers(t *testing.T) {
	a, b := cellOf(1), cellOf(2)
	oldShape := rawMap(t, map[string]any{"slot": 7, "blockNumber": "0x4d3",
		"entry": map[string]any{"stateOverride": map[string]any{a.Hex(): map[string]any{
			"stateDiff": map[string]string{quoteKey(0).Hex(): w1}, "balance": "0x0", "nonce": "0x1"}}}})
	for _, c := range []struct {
		name    string
		result  map[string]json.RawMessage
		blocks  []uint64 // the answers' blocks, highest first
		cells   [][]common.Address
		skipped map[string]int
	}{
		{"old shape", oldShape, []uint64{0x4d3}, [][]common.Address{{a}}, nil},
		{"new shape, one block", rawMap(t, map[string]any{"venues": []any{
			venueJSON(a, "0x4d3", 7, w1), venueJSON(b, "0x4d3", 7, w2)}}),
			[]uint64{0x4d3}, [][]common.Address{{a, b}}, nil},
		{"mixed blocks", rawMap(t, map[string]any{"venues": []any{
			venueJSON(a, "0x4d2", 6, w1), venueJSON(b, "0x4d3", 7, w2), venueJSON(a, "0x4d3", 7, w3)}}),
			[]uint64{0x4d3, 0x4d2}, [][]common.Address{{a, b}, {a}}, nil},
		{"an empty venues list", rawMap(t, map[string]any{"venues": []any{}}), nil, nil, nil},
		{"a malformed venue is skipped and counted", rawMap(t, map[string]any{"venues": []any{
			venueJSON(a, "0x4d3", 7, w1), "not an object", 5,
			map[string]any{"slot": 7, "stateOverride": map[string]any{}},
			map[string]any{"slot": 7, "blockNumber": "0x4d3"},
			map[string]any{"slot": 7, "blockNumber": "0x4d3", "stateOverride": "x"},
			map[string]any{"slot": 7, "blockNumber": "zz", "stateOverride": map[string]any{}}}}),
			[]uint64{0x4d3}, [][]common.Address{{a}},
			map[string]int{"venue is not an object": 2, "venue has no block number": 2,
				"venue has no state override": 1, "venue state override unreadable": 1}},
		{"a block number longer than a word is none", rawMap(t, map[string]any{"venues": []any{
			venueJSON(a, "0x4d3", 7, w1), venueJSON(b, "0x"+strings.Repeat("f", 65), 7, w2)}}),
			[]uint64{0x4d3}, [][]common.Address{{a}}, map[string]int{"venue has no block number": 1}},
		{"venues that is not a list is skipped", rawMap(t, map[string]any{"venues": map[string]any{}}), nil, nil,
			map[string]int{"venues is not a list": 1}},
	} {
		got, skipped := answersOf(t, 3, c.result)
		require.Len(t, got, len(c.blocks), c.name)
		assert.Equal(t, c.skipped, skipped, c.name)
		for k, an := range got {
			assert.Equal(t, 3, an.rank, c.name)
			require.NotNil(t, an.number, c.name)
			assert.Equal(t, c.blocks[k], an.number.Uint64(), c.name)
			assert.Len(t, an.accounts, len(c.cells[k]), c.name)
			for _, cell := range c.cells[k] {
				assert.Contains(t, an.accounts, cell, c.name)
			}
			for _, cell := range c.cells[k] {
				assert.True(t, an.whole(cell), c.name)
			}
		}
	}
	// the highest block's answer keeps its venues whatever the list's order
	got, _ := answersOf(t, 0, rawMap(t, map[string]any{"venues": []any{
		venueJSON(a, "0x4d3", 7, w1), venueJSON(b, "0x4d2", 6, w2), venueJSON(b, "0x4d3", 7, w3)}}))
	require.Len(t, got, 2)
	assert.Len(t, got[0].accounts, 2)
	assert.Equal(t, uint64(7), got[0].slot)
	assert.Equal(t, beaconGenesis+slotSeconds*7, int(got[0].time))
}

// setVenues makes the server answer the venues shape with vs, in that order.
func (s *stateServer) setVenues(vs ...map[string]any) {
	s.mu.Lock()
	s.m = map[string]any{"venues": vs}
	s.mu.Unlock()
}

// Every maker on a builder's list names its own block, so a block another maker names says nothing of ours: a venue two
// blocks ahead, in the same answer or in another url's, leaves our update for the head's next block quoted. Only a url
// that itself writes the listing's own desk contract for a later block (the node is behind it) is passed over, for the
// next url that covers the listing: no url takes another's answer away.
func TestAnotherMakersLaterBlockHidesNoAnswer(t *testing.T) {
	stranger := common.HexToAddress("0x9999999999999999999999999999999999999999")
	chain := ethChain()
	n := builderNode(t, chain, 1234)
	slot := slotAfter(n.time)
	word := func(target uint64) string { return common.BigToHash(deskSlot0(target, false)).Hex() }
	ours := venueJSON(testCellA, "0x4d3", slot, word(1235))
	for _, c := range []struct {
		name   string
		urls   [][]map[string]any // each url's venues
		quoted bool
	}{
		{"ours alone", [][]map[string]any{{ours}}, true},
		{"another maker's for the block before", [][]map[string]any{
			{ours, venueJSON(stranger, "0x4d2", slot-1, w1)}}, true},
		{"another maker's two ahead, in our answer", [][]map[string]any{
			{ours, venueJSON(stranger, "0x4d4", slot+1, w1)}}, true},
		{"another maker's far ahead, in our answer", [][]map[string]any{
			{venueJSON(stranger, "0xffffffffffffffff", slot+1, w1), ours}}, true},
		{"another maker's two ahead, in another url's answer", [][]map[string]any{
			{ours}, {venueJSON(stranger, "0x4d4", slot+1, w1)}}, true},
		{"our desk contract's two ahead, in our answer", [][]map[string]any{
			{ours, venueJSON(testCellA, "0x4d4", slot+1, word(1236))}}, false},
		{"our desk contract's two ahead, in our answer, and the next url's covers us", [][]map[string]any{
			{ours, venueJSON(testCellA, "0x4d4", slot+1, word(1236))}, {ours}}, true},
		{"our desk contract's two ahead, in another url's answer", [][]map[string]any{
			{ours}, {venueJSON(testCellA, "0x4d4", slot+1, word(1236))}}, true},
		{"our desk contract's far ahead, in the first url's answer", [][]map[string]any{
			{venueJSON(testCellA, "0xffffffffffffffff", slot+1, word(1236))}, {ours}}, true},
	} {
		var urls []string
		for _, vs := range c.urls {
			st := newStateServer(t)
			st.setVenues(vs...)
			urls = append(urls, st.URL)
		}
		cfg := ethConfig(urls[0])
		cfg.Fronts[0].Titan.URLs = urls
		got := ethTrack(t, n, cfg, ethListed(t, n, cfg))
		if c.quoted {
			assert.NotEmpty(t, extraOf(t, got).Ladders[0], c.name)
			assert.NotEmpty(t, extraOf(t, got).Ladders[1], c.name)
		} else {
			unserved(t, got, c.name)
		}
	}
}

// A listing no url covers for the head's next block, whose desk contract a url writes for a later one, is said in the
// log, against that url, with the desk contract and the block, once a minute at most, whatever else the url is logged
// for. Another maker's later block is not.
func TestALaterBlocksWriteOfOurDeskIsLogged(t *testing.T) {
	stranger := common.HexToAddress("0x9999999999999999999999999999999999999999")
	n := builderNode(t, ethChain(), 1234)
	slot := slotAfter(n.time)
	word := func(target uint64) string { return common.BigToHash(deskSlot0(target, false)).Hex() }
	unread := venueJSON(stranger, "0x4d3", slot, w1)
	unread["stateOverride"] = "x"
	for _, c := range []struct {
		later  common.Address
		logged int
	}{{testCellA, 1}, {stranger, 0}} {
		made, ahead := newStateServer(t), newStateServer(t)
		made.setVenues(venueJSON(testCellA, "0x4d2", slot-1, word(1234)))
		ahead.setVenues(unread, venueJSON(c.later, "0x4d4", slot+1, word(1236)))
		cfg := ethConfig(made.URL)
		cfg.Fronts[0].Titan.URLs = []string{made.URL, ahead.URL}
		p := ethListed(t, n, cfg)
		var mu sync.Mutex
		lines := map[string]int{}
		tr, err := newPoolTracker(cfg, n.client(), func(url string, err error) {
			mu.Lock()
			defer mu.Unlock()
			if s := err.Error(); strings.Contains(s, testCellA.Hex()) && strings.Contains(s, "block 1236") {
				lines[url]++
			} else {
				lines["other"]++
			}
		})
		require.NoError(t, err)
		now := time.Now()
		for k, after := range []time.Duration{0, time.Second, 59 * time.Second, time.Minute} {
			tr.now = func() time.Time { return now.Add(after) }
			_, err := tr.GetNewPoolState(context.Background(), p, pool.GetNewPoolStateParams{})
			require.NoError(t, err)
			want := map[string]int{"other": 1 + k/3}
			if c.logged > 0 {
				want["http://"+ahead.Listener.Addr().String()+" (titan.urls[1])"] = 1 + k/3
			}
			mu.Lock()
			assert.Equal(t, want, lines, "%s, after %s", c.later, after)
			mu.Unlock()
		}
	}
}

// Each venue names its own slot too, so a slot another maker's venue names, or none, says nothing of ours: our update is
// read at the slot its own venue names, wherever the other stands in the list. An answer that names no slot, or another
// than the head's next, is passed over for the next url's.
func TestAVenueIsReadAtItsOwnSlot(t *testing.T) {
	stranger := common.HexToAddress("0x9999999999999999999999999999999999999999")
	chain := ethChain()
	n := builderNode(t, chain, 1234)
	slot := slotAfter(n.time)
	venue := func(cell common.Address, at any) map[string]any {
		v := venueJSON(cell, "0x4d3", slot, common.BigToHash(deskSlot0(1235, false)).Hex())
		if v["slot"] = at; at == nil {
			delete(v, "slot")
		}
		return v
	}
	ours := venue(testCellA, slot)
	read := func(name string, quoted bool, urls ...[]map[string]any) {
		var names []string
		for _, vs := range urls {
			st := newStateServer(t)
			st.setVenues(vs...)
			names = append(names, st.URL)
		}
		cfg := ethConfig(names[0])
		cfg.Fronts[0].Titan.URLs = names
		got := ethTrack(t, n, cfg, ethListed(t, n, cfg))
		if quoted {
			assert.NotEmpty(t, extraOf(t, got).Ladders[0], name)
			assert.NotEmpty(t, extraOf(t, got).Ladders[1], name)
		} else {
			unserved(t, got, name)
		}
	}
	for name, at := range map[string]any{"no slot": nil, "slot 0": 0, "a string": "15751079", "a slot later": slot + 1} {
		other := venue(stranger, at)
		read("another maker's with "+name+", after ours", true, []map[string]any{ours, other})
		read("another maker's with "+name+", before ours", true, []map[string]any{other, ours})
		mine := venue(testCellA, at)
		read("ours with "+name, false, []map[string]any{mine})
		read("ours with "+name+", then whole from the next url", true, []map[string]any{mine}, []map[string]any{ours})
	}
}

// An entry that cannot be read, its stateOverride no object or an account of it named by no address, is the account's it
// stands under: its key in the entries' shape, its quoteAddress in the venues'. Under the listing's desk contract or the
// price contract it reads, the listing is not quoted, though another entry of the answer writes both whole. Under any
// other name it costs the listing nothing.
func TestAnUnreadableEntryIsTheAccountsItStandsUnder(t *testing.T) {
	stranger, pc := common.HexToAddress("0x9999999999999999999999999999999999999999"), create3Child(testFront, 9)
	account := func(slots map[common.Hash]common.Hash) map[string]any {
		diff := map[string]string{}
		for k, v := range slots {
			diff[k.Hex()] = v.Hex()
		}
		return map[string]any{"stateDiff": diff, "balance": "0x0", "nonce": "0x1"}
	}
	whole := map[string]any{testCellA.Hex(): account(cellSlots(1235, false, 0)), pc.Hex(): account(printSlots)}
	noAddress := map[string]any{"not-an-address": account(printSlots)}
	for _, c := range []struct {
		name     string
		under    string
		override any
		quoted   bool
	}{
		{"the desk contract's, no object", testCellA.Hex(), "x", false},
		{"the desk contract's in lower case, a list", strings.ToLower(testCellA.Hex()), []any{1}, false},
		{"the desk contract's, an address that is none", testCellA.Hex(), noAddress, false},
		{"the price contract's, no object", pc.Hex(), "x", false},
		{"another maker's, no object", stranger.Hex(), "x", true},
		{"another maker's, an address that is none", stranger.Hex(), noAddress, true},
		{"nobody's, no object", "a", "x", true},
	} {
		for _, shape := range []string{"entries", "venues"} {
			chain := printChain(false, false)
			n := builderNode(t, chain, 1234)
			slot := slotAfter(n.time)
			st := newStateServer(t)
			if shape == "entries" {
				st.setEntries(slot, 1235, nil)
				st.mu.Lock()
				st.m["ours"], st.m[c.under] = map[string]any{"stateOverride": whole}, map[string]any{"stateOverride": c.override}
				st.mu.Unlock()
			} else {
				ours, bad := venueJSON(testCellA, "0x4d3", slot, w1), venueJSON(testCellA, "0x4d3", slot, w1)
				ours["stateOverride"], bad["quoteAddress"], bad["stateOverride"] = whole, c.under, c.override
				st.setVenues(ours, bad)
			}
			cfg := printConfig(st.URL)
			got := ethTrack(t, n, cfg, ethListed(t, n, cfg))
			if c.quoted {
				assert.NotEmpty(t, extraOf(t, got).Ladders[0], "%s, %s", shape, c.name)
			} else {
				unserved(t, got, shape+", "+c.name)
			}
		}
	}
}

// A builder names a desk contract before its update for the block arrives: an entry with a stateOverride that is empty, or
// that holds another account's balance and nonce alone. It writes nothing of ours and nothing of it is unreadable, so it
// costs nothing, in either shape: at the head's next block, at the same block under another slot or under none, and at a
// later block, in the answer that holds our update or in another url's.
func TestAnEntryOfOurDeskThatWritesNothingCostsNothing(t *testing.T) {
	test.SkipCI(t)
	funder := common.HexToAddress("0x9999999999999999999999999999999999999999")
	n := builderNode(t, ethChain(), 1234)
	slot := slotAfter(n.time)
	paid := map[string]any{"balance": "0x162c", "nonce": "0x1"}
	ours := venueJSON(testCellA, "0x4d3", slot, common.BigToHash(deskSlot0(1235, false)).Hex())
	whole := ours["stateOverride"].(map[string]any)
	whole[funder.Hex()] = paid
	ladders := func(answers ...map[string]any) [2][]Point {
		var urls []string
		for _, m := range answers {
			st := newStateServer(t)
			st.mu.Lock()
			st.m = m
			st.mu.Unlock()
			urls = append(urls, st.URL)
		}
		cfg := ethConfig(urls[0])
		cfg.Fronts[0].Titan.URLs = urls
		return extraOf(t, ethTrack(t, n, cfg, ethListed(t, n, cfg))).Ladders
	}
	venues := func(vs ...map[string]any) map[string]any { return map[string]any{"venues": vs} }
	want := ladders(venues(ours))
	require.NotEmpty(t, want[0])
	require.NotEmpty(t, want[1])
	for name, override := range map[string]map[string]any{
		"no account":                          {},
		"another account's balance and nonce": {funder.Hex(): paid},
	} {
		for _, c := range []struct {
			at    string
			block string
			slot  any // nil: the entry names none
		}{
			{"the next block", "0x4d3", slot},
			{"the next block at another slot", "0x4d3", slot + 1},
			{"the next block at no slot", "0x4d3", nil},
			{"a later block", "0x4d4", slot + 1},
			{"a far later block", "0xffffffffffffffff", slot + 9},
			{"the block before", "0x4d2", slot - 1},
		} {
			empty := map[string]any{"maker": nil, "quoteAddress": testCellA.Hex(), "assetPairs": []string{},
				"pairSequences": []string{}, "blockNumber": c.block, "stateOverride": override}
			entries := map[string]any{"blockNumber": c.block, testCellA.Hex(): map[string]any{"stateOverride": override}}
			if c.slot != nil {
				empty["slot"], entries["slot"] = c.slot, c.slot
			}
			msg := name + ", " + c.at
			assert.Equal(t, want, ladders(venues(empty, ours)), "%s, before ours in one answer", msg)
			assert.Equal(t, want, ladders(venues(ours, empty)), "%s, after ours in one answer", msg)
			assert.Equal(t, want, ladders(venues(empty), venues(ours)), "%s, in the url before", msg)
			assert.Equal(t, want, ladders(venues(ours), venues(empty)), "%s, in the url after", msg)
			assert.Equal(t, want, ladders(entries, venues(ours)), "%s, in the url before, by its key", msg)
			assert.Equal(t, want, ladders(venues(ours), entries), "%s, in the url after, by its key", msg)
		}
		assert.Equal(t, want, ladders(map[string]any{"slot": slot, "blockNumber": "0x4d3",
			testCellA.Hex(): map[string]any{"stateOverride": override}, "ours": map[string]any{"stateOverride": whole}}),
			"%s, beside ours in one answer by key", name)
	}
}

// One answer names a listing's desk contract, and the price contract it reads, at one slot of the head's next block.
// Where a second venue of the same answer writes either for that block at another slot, or at none, or cannot be read
// under its name, which of the two the builder places is unknown (the second may be the maker's stop), so the answer
// does not cover the listing, whichever comes first in the list. The next url's answer still does. A second venue for a
// block already made says nothing.
func TestAnAnswerNamingOurContractAtTwoSlotsCoversNothing(t *testing.T) {
	test.SkipCI(t)
	pc := create3Child(testFront, 9)
	account := func(slots map[common.Hash]common.Hash) map[string]any {
		diff := map[string]string{}
		for k, v := range slots {
			diff[k.Hex()] = v.Hex()
		}
		return map[string]any{"stateDiff": diff, "balance": "0x0", "nonce": "0x1"}
	}
	whole := map[string]any{testCellA.Hex(): account(cellSlots(1235, false, 0)), pc.Hex(): account(printSlots)}
	stop := map[common.Hash]common.Hash{common.BigToHash(big.NewInt(1)): common.HexToHash("0x01")}
	chain := printChain(false, false)
	n := builderNode(t, chain, 1234)
	slot := slotAfter(n.time)
	venue := func(under common.Address, block string, at, override any) map[string]any {
		v := venueJSON(under, block, slot, w1)
		v["stateOverride"] = override
		if v["slot"] = at; at == nil {
			delete(v, "slot")
		}
		return v
	}
	ours := venue(testCellA, "0x4d3", slot, whole)
	read := func(name string, quoted bool, urls ...[]map[string]any) {
		var names []string
		for _, vs := range urls {
			st := newStateServer(t)
			st.setVenues(vs...)
			names = append(names, st.URL)
		}
		cfg := printConfig(names[0])
		cfg.Fronts[0].Titan.URLs = names
		got := ethTrack(t, n, cfg, ethListed(t, n, cfg))
		if quoted {
			assert.NotEmpty(t, extraOf(t, got).Ladders[0], name)
		} else {
			unserved(t, got, name)
		}
	}
	for _, at := range []struct {
		name string
		slot any
	}{{"no slot", nil}, {"slot 0", 0}, {"the slot after", slot + 1}, {"the slot before", slot - 1}} {
		for _, c := range []struct {
			name     string
			under    common.Address
			override any
		}{
			{"the desk's stop", testCellA, map[string]any{testCellA.Hex(): account(stop)}},
			{"the desk's other word", testCellA, map[string]any{testCellA.Hex(): account(cellSlots(1235, false, 100))}},
			{"the desk's, unreadable", testCellA, "x"},
			{"the price contract's", pc, map[string]any{pc.Hex(): account(printSlots)}},
		} {
			name, other := c.name+" at "+at.name, venue(c.under, "0x4d3", at.slot, c.override)
			read(name+", after", false, []map[string]any{ours, other})
			read(name+", before", false, []map[string]any{other, ours})
			read(name+", then the next url's", true, []map[string]any{ours, other}, []map[string]any{ours})
			read(name+", for a block made", true, []map[string]any{ours, venue(c.under, "0x4d2", at.slot, c.override)})
		}
	}
	// on a chain whose slots are not the beacon chain's, where no slot and the block's own both name the block
	holder := testCellA
	l, ok := deskRule{cellHash: testCellHash}.slots(testFront, binding{listing: 1, desk: 7}, &holder)
	require.True(t, ok)
	l.deskKnown = true
	word := func(at any, override map[string]any) map[string]any { return venue(testCellA, "0x4d3", at, override) }
	desk := map[string]any{testCellA.Hex(): account(cellSlots(1235, false, 0))}
	for name, c := range map[string]struct {
		covered bool
		venues  []map[string]any
	}{
		"one": {true, []map[string]any{word(1235, desk)}},
		"two": {false, []map[string]any{word(1235, desk), word(nil, map[string]any{testCellA.Hex(): account(stop)})}},
	} {
		answers, _ := answersOf(t, 0, rawMap(t, map[string]any{"venues": c.venues}))
		a, _ := pick(answers, l, false, nextBlock{number: 1235}, testCellA)
		assert.Equal(t, c.covered, a != nil, name)
	}
}

// An answer that writes more slots of the price contract a listing reads than maxAccountSlots covers none of its listings,
// so what a url fills it with is not sent to the node. The next url's answer still does.
func TestAnAnswerFillingAPriceContractCoversNothing(t *testing.T) {
	const most = 64 // maxAccountSlots
	n := builderNode(t, printChain(false, false), 1234)
	slot := slotAfter(n.time)
	holding := func(slots int) map[string]any {
		diff := map[string]string{}
		for k, v := range printSlots {
			diff[k.Hex()] = v.Hex()
		}
		for k := int64(1 << 20); len(diff) < slots; k++ {
			diff[common.BigToHash(big.NewInt(k)).Hex()] = common.HexToHash("0x01").Hex()
		}
		v := venueJSON(testCellA, "0x4d3", slot, common.BigToHash(deskSlot0(1235, false)).Hex())
		v["stateOverride"].(map[string]any)[create3Child(testFront, 9).Hex()] = map[string]any{"stateDiff": diff}
		return v
	}
	for _, c := range []struct {
		name   string
		slots  []int // of each url's answer
		quoted bool
	}{
		{"a print's own", []int{len(printSlots)}, true},
		{"the most", []int{most}, true},
		{"one more", []int{most + 1}, false},
		{"one more, then the next url's", []int{most + 1, len(printSlots)}, true},
	} {
		var urls []string
		for _, slots := range c.slots {
			st := newStateServer(t)
			st.setVenues(holding(slots))
			urls = append(urls, st.URL)
		}
		cfg := printConfig(urls...)
		got := ethTrack(t, n, cfg, ethListed(t, n, cfg))
		if c.quoted {
			assert.NotEmpty(t, extraOf(t, got).Ladders[0], c.name)
		} else {
			unserved(t, got, c.name)
		}
	}
}

// A head whose block number takes more than 64 bits has no next block to read an answer for: its low 64 bits name
// another block, whose answer would be read as its own.
func TestAHeadPastSixtyFourBitsHasNoNextBlock(t *testing.T) {
	holder := testCellA
	rule := deskRule{cellHash: testCellHash}
	l, ok := rule.slots(testFront, binding{listing: 1, desk: 7}, &holder)
	require.True(t, ok)
	l.deskKnown = true
	const headTime = beaconGenesis + 1000*slotSeconds
	answers, _ := answersOf(t, 0, rawMap(t, map[string]any{"venues": []map[string]any{
		venueJSON(testCellA, "0x4d3", 1001, common.BigToHash(deskSlot0(1235, false)).Hex())}}))
	low := big.NewInt(1234)
	for _, c := range []struct {
		head    *big.Int
		covered bool
	}{{low, true}, {new(big.Int).Add(low, new(big.Int).Lsh(big.NewInt(1), 64)), false}} {
		facts := &builderFacts{atOK: true, block: c.head, headTime: big.NewInt(headTime), slots: l, slotted: true}
		facts.at.View.Desk, facts.at.View.Scopes = 7, 2 // WORD
		hp := planHead(testFront, StaticExtra{Listing: 1}, facts, answers, rule, builderClock{beacon: true})
		assert.Equal(t, c.covered, hp.ahead, "head %s", c.head)
	}
}

// A null where an override is due is an override that cannot be read, not one that writes nothing: a stateOverride, an
// account or a stateDiff that is null under the listing's desk contract leaves it unquoted, in either shape, and under
// another maker's costs it nothing.
func TestANullOverrideCannotBeRead(t *testing.T) {
	stranger := common.HexToAddress("0x9999999999999999999999999999999999999999")
	word := common.BigToHash(deskSlot0(1235, false)).Hex()
	for _, under := range []common.Address{testCellA, stranger} {
		for name, override := range map[string]any{
			"stateOverride": nil,
			"account":       map[string]any{under.Hex(): nil},
			"stateDiff":     map[string]any{under.Hex(): map[string]any{"stateDiff": nil, "nonce": "0x1"}},
			"value":         map[string]any{under.Hex(): map[string]any{"stateDiff": map[string]any{quoteKey(0).Hex(): nil}}},
		} {
			for _, shape := range []string{"entries", "venues"} {
				n := builderNode(t, ethChain(), 1234)
				slot := slotAfter(n.time)
				st := newStateServer(t)
				ours, bad := venueJSON(testCellA, "0x4d3", slot, word), venueJSON(under, "0x4d3", slot, word)
				bad["stateOverride"] = override
				if shape == "entries" {
					st.setEntries(slot, 1235, nil)
					st.mu.Lock()
					st.m["ours"], st.m[under.Hex()] = ours, bad
					st.mu.Unlock()
				} else {
					st.setVenues(ours, bad)
				}
				cfg := ethConfig(st.URL)
				got := ethTrack(t, n, cfg, ethListed(t, n, cfg))
				if under == testCellA {
					unserved(t, got, shape+", a null "+name)
				} else {
					assert.NotEmpty(t, extraOf(t, got).Ladders[0], "%s, another maker's null %s", shape, name)
				}
			}
		}
	}
}

func dialClients(t *testing.T, urls ...string) []stateClient {
	var cs []stateClient
	for _, u := range urls {
		c, err := rpc.DialContext(context.Background(), u)
		require.NoError(t, err)
		t.Cleanup(c.Close)
		cs = append(cs, stateClient{url: u, client: c})
	}
	return cs
}

// With the new method configured the request names it, and its venues answer is read.
func TestFetchAnswersAsksTheConfiguredMethod(t *testing.T) {
	cell := cellOf(1)
	var seen string
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var msg struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
		}
		_ = json.NewDecoder(r.Body).Decode(&msg)
		seen = msg.Method
		_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": msg.ID,
			"result": map[string]any{"venues": []any{venueJSON(cell, "0x4d3", 7, w1)}}})
	}))
	t.Cleanup(s.Close)
	cs := dialClients(t, s.URL)
	cs[0].method = methodVenues
	got, err := fetchAnswers(context.Background(), cs, time.Second, 0, nil)
	require.NoError(t, err)
	assert.Equal(t, methodVenues, seen)
	require.Len(t, got, 1)
	assert.Contains(t, got[0].accounts, cell)
	cs[0].method = ""
	_, _ = fetchAnswers(context.Background(), cs, time.Second, 0, nil)
	assert.Equal(t, stateMethod, seen, "the old method stays the default")
}

func TestConfigValidatesStateMethod(t *testing.T) {
	cfg := ethConfig("http://x")
	for m, ok := range map[string]bool{"": true, stateMethod: true, methodVenues: true, "titan_other": false} {
		cfg.Fronts[0].StateMethod = m
		err := cfg.validate()
		assert.Equal(t, ok, err == nil, "%q: %v", m, err)
	}
}
