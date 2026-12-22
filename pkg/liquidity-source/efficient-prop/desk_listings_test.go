package efficientprop

import (
	"bytes"
	"context"
	"math/big"
	"net/http"
	"slices"
	"testing"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/ethereum/go-ethereum/core/types"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/valueobject"
)

// ---- the fake front's ids word and slot map, by the front's own layout (PropAMMStore.Layout)

// testIdsSlot is the front's storage slot of its ids word, its Layout's slot 11: the next pair id at bits 0-31, the
// next listing id at 32-55, the last desk id given at 56-87, the last source id given at 88-119, and bit 255 set once
// the front is initialized.
var testIdsSlot = common.BigToHash(new(big.Int).Add(frontStore.Big(), big.NewInt(11)))

// testSlotMapSlot is the front's storage slot of its slot map's word for pair slot i of desk: the Layout's slot 19, a
// mapping keyed (desk << 8) | i, so keccak256(abi.encode(key, namespace + 19)). The word is the listing last bound
// there, 0 for none.
func testSlotMapSlot(desk uint32, i uint8) common.Hash {
	key := new(big.Int).SetUint64(uint64(desk)<<8 | uint64(i))
	base := new(big.Int).Add(frontStore.Big(), big.NewInt(19))
	return crypto.Keccak256Hash(common.BigToHash(key).Bytes(), common.BigToHash(base).Bytes())
}

// lastDesk is the last desk id the front has given: the highest a listing is bound to or has left, or desks where that
// is above it.
func (c *fakeChain) lastDesk() uint32 {
	last := c.desks
	for _, l := range c.listings {
		last = max(last, l.view.Desk)
	}
	for at := range c.held {
		last = max(last, at[0])
	}
	return last
}

// idsWord is the front's ids word.
func (c *fakeChain) idsWord() common.Hash {
	lastListing, lastSource := c.reserved, uint32(0)
	for id := range c.listings {
		lastListing = max(lastListing, id)
	}
	for id := range c.sources {
		lastSource = max(lastSource, id)
	}
	w := new(big.Int).SetBit(big.NewInt(2), 255, 1)
	for at, v := range map[uint]uint32{32: lastListing + 1, 56: c.lastDesk(), 88: lastSource} {
		w.Or(w, new(big.Int).Lsh(new(big.Int).SetUint64(uint64(v)), at))
	}
	return common.BigToHash(w)
}

// slotHolders is desk's slot map as the front holds it: at each pair slot the listing bound there, which is the one
// whose doorView names that desk and that word index, else the listing that left it last (held). A front binds one
// listing a slot (a binding is refused while a live listing holds it), so a fixture with two there is one no front
// can hold: it fails the test.
func (c *fakeChain) slotHolders(desk uint32) (held [256]uint32) {
	bound := [256]bool{}
	for at, id := range c.held {
		if at[0] == desk {
			held[at[1]] = id
		}
	}
	for id, l := range c.listings {
		if l.view.Desk != desk {
			continue
		}
		i := l.view.WordIndex
		if bound[i] {
			c.t.Errorf("the fixture binds listings %d and %d to pair slot %d of desk %d: a front binds one a slot",
				held[i], id, i, desk)
		}
		held[i], bound[i] = id, true
	}
	return held
}

// slotMapOf answers an extSloads of one desk's whole slot map, its 256 words in order, which is how the source reads
// it; not ok for any other slots.
func (c *fakeChain) slotMapOf(slots [][32]byte) ([][32]byte, bool) {
	if len(slots) != 256 {
		return nil, false
	}
	desk := c.deskOfSlot(slots[0])
	if desk == 0 {
		return nil, false
	}
	held := c.slotHolders(desk)
	words := make([][32]byte, len(slots))
	for i := range words {
		if slots[i] != testSlotMapSlot(desk, uint8(i)) {
			return nil, false
		}
		words[i] = common.BigToHash(new(big.Int).SetUint64(uint64(held[i])))
	}
	return words, true
}

// deskOfSlot is the desk whose slot map begins at slot, 0 for none: tried among the desks listings are bound to first,
// then among every desk the front has given, in order.
func (c *fakeChain) deskOfSlot(slot [32]byte) uint32 {
	for _, l := range c.listings {
		if d := l.view.Desk; d != 0 && testSlotMapSlot(d, 0) == slot {
			return d
		}
	}
	for d, last := uint32(1), c.lastDesk(); d <= last; d++ {
		if testSlotMapSlot(d, 0) == slot {
			return d
		}
	}
	return 0
}

// strangerView is the doorView of an id a stranger reserved and never bound: its pool and its pair, no desk and no
// live flag.
func strangerView() DoorView {
	l := fakeListing{view: testView(testPoolB)}
	l.view.Desk, l.view.Flags = 0, 0
	return l.answered()
}

// crowded is a front whose first reserved listing ids are strangers', and whose next, reserved + 1, is a live listing
// of desk, at its pair slot 0, its door opened.
func crowded(reserved, desk uint32) *fakeChain {
	chain := testChain()
	v := testView(testPoolA)
	v.Desk = desk
	chain.listings, chain.reserved = map[uint32]*fakeListing{reserved + 1: {view: v, open: true}}, reserved
	return chain
}

// ---- the ids reserved are no bound on what is read

// Anyone may reserve a listing id, for a deposit that comes back, and no id is ever freed, so the ids strangers hold
// are no bound on what the lister reads. An approved desk's live listing is listed whatever ids were reserved before
// it: here 4,096 of them.
func TestListerListsAnApprovedDesksListingBehindStrangersIds(t *testing.T) {
	n := crowded(4_096, testDesk).node(t, 900)
	u, err := NewPoolsListUpdater(testConfig(), n.client())
	require.NoError(t, err)
	pools, _, err := u.GetNewPools(context.Background(), nil)
	require.NoError(t, err)
	require.Len(t, pools, 1, "listing 4,097, an approved desk's, behind 4,096 strangers' ids")
	assert.Equal(t, door(4_097), pools[0].Address)
}

// A poll asks the node the same calls however many ids are reserved: the front's head read, each approved desk's slot
// map, and the view and door of each listing those name.
func TestListerPollCostsTheSameHoweverManyIdsAreReserved(t *testing.T) {
	type cost struct{ calls, requests int }
	var costs []cost
	for _, reserved := range []uint32{10, 4_096, 100_000} {
		n := crowded(reserved, testDesk).node(t, 900)
		u, err := NewPoolsListUpdater(testConfig(), n.client())
		require.NoError(t, err)
		pools, _, err := u.GetNewPools(context.Background(), nil)
		require.NoError(t, err)
		assert.Len(t, pools, 1, "the approved desk's listing behind %d strangers' ids", reserved)
		costs = append(costs, cost{len(n.calls()), n.requestCounts()["eth_call"]})
	}
	assert.Equal(t, costs[0], costs[1], "a poll's node calls at 10 and at 4,096 reserved ids")
	assert.Equal(t, costs[0], costs[2], "a poll's node calls at 10 and at 100,000 reserved ids")
	// the head read's five calls, one desk's slot map, one listing's view and door, and its door's four immutables
	assert.Equal(t, cost{calls: 12, requests: 4}, costs[0])
}

// The parser learns an approved desk's listing whatever ids were reserved before it, so the desk's post reaches its
// door.
func TestEventParserMapsADesksPostToItsListingBehindStrangersIds(t *testing.T) {
	n := crowded(4_096, 7).node(t, 900)
	p := NewPoolFactory(testConfig(), n.client())
	push := types.Log{Address: storageCellA, Topics: []common.Hash{topicDeskPush}}
	got, err := p.Decode(context.Background(), []types.Log{push})
	require.NoError(t, err)
	assert.Equal(t, map[string][]types.Log{door(4_097): {push}}, got,
		"the post of the desk of listing 4,097, behind 4,096 strangers' ids")
}

// The lister reads every approved desk, however many: here 100 desks with a listing each, behind 4,096 strangers' ids.
// Their slot maps are read in calls of a bounded size, each desk's once.
func TestListerReadsManyDesksSlotMapsInBoundedCalls(t *testing.T) {
	const desks, reserved = 100, 4_096
	chain := testChain()
	chain.listings, chain.reserved = map[uint32]*fakeListing{}, reserved
	cfg := testConfig()
	cfg.ApprovedDesks = nil
	for d := uint32(1); d <= desks; d++ {
		v := testView(testPoolA)
		v.Desk, v.WordIndex = d, uint8(d)
		chain.listings[reserved+d] = &fakeListing{view: v, open: true}
		c := storageCellOf(d)
		cfg.ApprovedDesks = append(cfg.ApprovedDesks, hexutil.Encode(c[:]))
	}
	n := chain.node(t, 900)
	u, err := NewPoolsListUpdater(cfg, n.client())
	require.NoError(t, err)
	pools, _, err := u.GetNewPools(context.Background(), nil)
	require.NoError(t, err)
	require.Len(t, pools, desks, "a listing of each of %d approved desks, behind %d strangers' ids", desks, reserved)
	for k, p := range pools {
		assert.Equal(t, door(reserved+uint32(k)+1), p.Address)
	}

	// every call of the poll is one of a multicall: no multicall reads more than 2,048 words of the front's storage
	// (8 desks' slot maps), and together they read each desk's 256 words once, and the front's ids word
	n.mu.Lock()
	defer n.mu.Unlock()
	at, read := 0, 0
	for _, size := range n.multis {
		words := 0
		for _, c := range n.sent[at : at+size] {
			if m, err := slotsABI.MethodById(c.data[:4]); err == nil && c.to == testFront {
				args, err := m.Inputs.Unpack(c.data[4:])
				require.NoError(t, err)
				words += len(args[0].([][32]byte))
			}
		}
		assert.LessOrEqual(t, words, 2_048, "the storage words one multicall reads")
		at, read = at+size, read+words
	}
	require.Len(t, n.sent, at, "every call of the poll is one of a multicall")
	assert.Equal(t, desks*256+1, read, "the storage words the poll reads")
}

// A slot map the front does not answer is a read that failed, never a desk with no listing. One refused read of one
// desk's map fails the front's poll: the doors listed stay listed, every desk's, and none is returned again once the
// front answers.
func TestListerKeepsEveryDoorWhereASlotMapIsRefused(t *testing.T) {
	chain := crowded(4_096, testDesk)
	other := testView(testPoolB)
	other.Desk = 7
	chain.listings[4_098] = &fakeListing{view: other, open: true}
	n := chain.node(t, 900)
	u, err := NewPoolsListUpdater(testConfig(), n.client())
	require.NoError(t, err)
	pools, meta, err := u.GetNewPools(context.Background(), nil)
	require.NoError(t, err)
	require.Len(t, pools, 2, "listings 4,097 and 4,098, of two approved desks, behind 4,096 strangers' ids")

	// the front refuses the read of desk 7's slot map, and answers every other call: both listings' doorView too
	refused := [32]byte(testSlotMapSlot(7, 0))
	chain.refuseSloads = func(slots [][32]byte) bool { return slices.Contains(slots, refused) }
	pools, next, err := u.GetNewPools(context.Background(), meta)
	assert.Error(t, err, "a slot map that is not read fails the front's poll")
	assert.Empty(t, pools)
	assert.Equal(t, meta, next, "the doors listed stay listed")

	chain.refuseSloads = nil
	pools, next, err = u.GetNewPools(context.Background(), next)
	require.NoError(t, err)
	assert.Empty(t, pools, "no door was withdrawn, so none is listed again")
	assert.Equal(t, meta, next)
}

// A desk only the url names, whose listing is behind 4,096 strangers' ids, is listed at the first poll: the poll waits
// for a list that rules, and reads the slot maps of the desks that rule once it has, never of the set held before.
func TestListerListsAtItsFirstPollADeskOnlyTheURLNamesBehindStrangersIds(t *testing.T) {
	n := crowded(4_096, testDesk).node(t, 900)
	srv := newDeskListServer(t, uint64(valueobject.ChainIDBase), storageCellOf(testDesk))
	srv.set(func(s *deskListServer) { s.delay = 50 * time.Millisecond })
	cfg := testConfig()
	cfg.ApprovedDesks, cfg.ApprovedDesksURL = nil, srv.URL
	u, err := NewPoolsListUpdater(cfg, n.client())
	require.NoError(t, err)
	u.desks.client = srv.Client()
	pools, _, err := u.GetNewPools(context.Background(), nil)
	require.NoError(t, err)
	require.Len(t, pools, 1, "the first poll lists listing 4,097, of the desk the url alone names")
	assert.Equal(t, door(4_097), pools[0].Address)
}

// ---- what the slot maps say, poll after poll

// polled is the doors a poll of u returns under meta, and the metadata it hands on.
func polled(t *testing.T, u *PoolsListUpdater, meta []byte) ([]string, []byte) {
	t.Helper()
	pools, next, err := u.GetNewPools(context.Background(), meta)
	require.NoError(t, err)
	doors := []string{}
	for _, p := range pools {
		doors = append(doors, p.Address)
	}
	return doors, next
}

// viewsOf is the ids calls asked the front's doorView of, in order.
func viewsOf(calls []sent) []uint32 {
	var ids []uint32
	for _, c := range calls {
		if c.to == testFront && bytes.HasPrefix(c.data, frontABI.Methods["doorView"].ID) {
			ids = append(ids, uint32(new(big.Int).SetBytes(c.data[4:]).Uint64()))
		}
	}
	return ids
}

// A desk approved after a poll is read at the next: its slot map is the front's state, whenever its listings were
// bound.
func TestListerListsADeskApprovedLater(t *testing.T) {
	const late = 66
	n := crowded(4_096, late).node(t, 900)
	u, err := NewPoolsListUpdater(testConfig(), n.client())
	require.NoError(t, err)
	doors, meta := polled(t, u, nil)
	assert.Empty(t, doors, "its desk is not approved")

	u.desks.static[storageCellOf(late)] = struct{}{}
	doors, _ = polled(t, u, meta)
	assert.Equal(t, []string{door(4_097)}, doors, "approved since: listed at the next poll")
}

// A listing rebound from one approved desk to another is named by two slots, the one it left and the one it holds: a
// front never clears a slot. It is read once, and stays listed once.
func TestListerListsOnceAListingReboundToAnotherApprovedDesk(t *testing.T) {
	chain := crowded(4_096, testDesk)
	n := chain.node(t, 900)
	u, err := NewPoolsListUpdater(testConfig(), n.client())
	require.NoError(t, err)
	doors, meta := polled(t, u, nil)
	require.Equal(t, []string{door(4_097)}, doors)

	// rebound to desk 7, at its pair slot 3: desk 1's pair slot 0 still names it
	l := chain.listings[4_097]
	l.view.Desk, l.view.WordIndex = 7, 3
	chain.held = map[[2]uint32]uint32{{testDesk, 0}: 4_097}
	before := len(n.calls())
	doors, next := polled(t, u, meta)
	assert.Empty(t, doors, "listed already")
	assert.Equal(t, meta, next, "and listed once")
	assert.Equal(t, []uint32{4_097}, viewsOf(n.calls()[before:]), "read once, though two slots name it")
}

// A listing that left an approved desk, for a desk that is not approved or for none, is still named by the slot it
// left. Its doorView names where it is now, so it is listed no more; bound back, it is listed again.
func TestListerDropsAListingThatLeftItsApprovedDesk(t *testing.T) {
	for name, desk := range map[string]uint32{"rebound to a desk not approved": strangerDesk, "unbound": 0} {
		chain := crowded(4_096, testDesk)
		n := chain.node(t, 900)
		u, err := NewPoolsListUpdater(testConfig(), n.client())
		require.NoError(t, err)
		doors, meta := polled(t, u, nil)
		require.Equal(t, []string{door(4_097)}, doors, name)
		require.Contains(t, string(meta), door(4_097), name)

		l := chain.listings[4_097]
		l.view.Desk = desk
		chain.held = map[[2]uint32]uint32{{testDesk, 0}: 4_097}
		before := len(n.calls())
		doors, meta = polled(t, u, meta)
		assert.Empty(t, doors, name)
		assert.Equal(t, []uint32{4_097}, viewsOf(n.calls()[before:]), "%s: the slot it left still names it", name)
		assert.NotContains(t, string(meta), door(4_097), "%s: its door is listed no more", name)

		l.view.Desk = testDesk
		doors, _ = polled(t, u, meta)
		assert.Equal(t, []string{door(4_097)}, doors, "%s: bound back, it is listed again", name)
	}
}

// Nothing read from the chain is kept across a restart: a new lister finds the desks' ids and their listings again.
func TestListerFindsTheListingsAgainAfterARestart(t *testing.T) {
	n := crowded(4_096, 9).node(t, 900)
	for range 2 {
		u, err := NewPoolsListUpdater(testConfig(), n.client())
		require.NoError(t, err)
		doors, _ := polled(t, u, nil)
		assert.Equal(t, []string{door(4_097)}, doors)
	}
}

// Each poll reads one block, its own: the front's ids word with its head, and every slot map, view and door at the
// block the head answered.
func TestListerReadsEachPollAtItsOwnBlock(t *testing.T) {
	n := crowded(4_096, testDesk).node(t, 900)
	u, err := NewPoolsListUpdater(testConfig(), n.client())
	require.NoError(t, err)
	for _, block := range []uint64{900, 907} {
		n.block = block
		before := len(n.calls())
		doors, _ := polled(t, u, nil)
		assert.Equal(t, []string{door(4_097)}, doors)
		calls := n.calls()[before:]
		require.Len(t, calls, 12)
		for _, c := range calls[:5] {
			assert.Equal(t, "latest", c.tag)
		}
		for _, c := range calls[5:] {
			assert.Equal(t, hexutil.EncodeUint64(block), c.tag, "a read at another block: %x", c.data)
		}
	}
}

// doorView never reverts, so one that does not answer fails the front's poll: its listing is not taken for gone, and
// is not returned again once the front answers.
func TestListerKeepsADoorWhoseViewIsNotAnswered(t *testing.T) {
	chain := crowded(4_096, testDesk)
	n := chain.node(t, 900)
	u, err := NewPoolsListUpdater(testConfig(), n.client())
	require.NoError(t, err)
	_, meta := polled(t, u, nil)

	n.respondState = func(to common.Address, data []byte, at, number uint64, sub int64, _ stateDiffs) (bool, []byte) {
		if to == testFront && bytes.HasPrefix(data, frontABI.Methods["doorView"].ID) {
			return false, nil
		}
		return chain.respond(to, data, at, number, sub)
	}
	pools, next, err := u.GetNewPools(context.Background(), meta)
	assert.Error(t, err)
	assert.Empty(t, pools)
	assert.Equal(t, meta, next, "the door listed stays listed")

	n.respondState = nil
	doors, next := polled(t, u, next)
	assert.Empty(t, doors, "it was not withdrawn, so it is not listed again")
	assert.Equal(t, meta, next)
}

// A front whose ids word is not an initialized front's, or is not answered, is not read: the poll fails by name and
// the doors listed stay listed.
func TestListerRefusesAFrontWhoseIdsWordIsNotRead(t *testing.T) {
	chain := crowded(4_096, testDesk)
	n := chain.node(t, 900)
	u, err := NewPoolsListUpdater(testConfig(), n.client())
	require.NoError(t, err)
	_, meta := polled(t, u, nil)

	// nine desks given and the next ids as usual, without the bit an initialized front sets
	chain.headSlots = map[common.Address]map[common.Hash]common.Hash{
		testFront: {testIdsSlot: common.BigToHash(big.NewInt(2 | 4_098<<32 | 9<<56))}}
	pools, next, err := u.GetNewPools(context.Background(), meta)
	assert.ErrorIs(t, err, ErrSlotMap, "an ids word of another layout")
	assert.Empty(t, pools)
	assert.Equal(t, meta, next)

	chain.headSlots, chain.noSloads = nil, true
	pools, next, err = u.GetNewPools(context.Background(), meta)
	assert.ErrorIs(t, err, ErrSlotMap, "an ids word the front does not answer")
	assert.Empty(t, pools)
	assert.Equal(t, meta, next)
}

// A slot map holding a word that is no listing id (above 24 bits) is another layout's: the front's poll fails by name,
// and nothing is taken from it.
func TestListerRefusesASlotMapThatHoldsNoListingId(t *testing.T) {
	chain := crowded(4_096, testDesk)
	chain.held = map[[2]uint32]uint32{{testDesk, 200}: 1 << 24}
	n := chain.node(t, 900)
	u, err := NewPoolsListUpdater(testConfig(), n.client())
	require.NoError(t, err)
	pools, _, err := u.GetNewPools(context.Background(), nil)
	assert.ErrorIs(t, err, ErrSlotMap)
	assert.Empty(t, pools)
}

// The last desk id is the ids word's bits 56 to 87 alone, whatever its other fields hold, and the slots read are the
// front's by its layout: the ids word at the namespace's slot 11, and a desk's slot map hashed under slot 19.
func TestIdsWordAndSlotMapSlots(t *testing.T) {
	w := new(big.Int).SetBit(new(big.Int).Lsh(big.NewInt(0xdeadbeef), 56), 255, 1)
	w.Or(w, new(big.Int).Lsh(big.NewInt(0xffffff), 32))   // the next listing id, under it
	w.Or(w, new(big.Int).Lsh(big.NewInt(0xffffffff), 88)) // the last source id, above it
	last, err := lastDesk(true, [][32]byte{common.BigToHash(w)})
	require.NoError(t, err)
	assert.Equal(t, uint32(0xdeadbeef), last)
	for name, words := range map[string][][32]byte{"no word": nil, "two words": {common.BigToHash(w), {}},
		"not initialized": {common.BigToHash(new(big.Int).SetBit(new(big.Int).Set(w), 255, 0))}} {
		_, err := lastDesk(true, words)
		assert.ErrorIs(t, err, ErrSlotMap, name)
	}
	_, err = lastDesk(false, [][32]byte{common.BigToHash(w)})
	assert.ErrorIs(t, err, ErrSlotMap, "a call that failed")

	assert.Equal(t, testIdsSlot, idsSlot)
	for _, desk := range []uint32{1, 7, 0xffffffff} {
		slots := slotMapSlots(desk)
		require.Len(t, slots, 256)
		for i, slot := range slots {
			require.Equal(t, testSlotMapSlot(desk, uint8(i)), common.Hash(slot), "desk %d, pair slot %d", desk, i)
		}
	}
}

// ---- the desks' ids

// The approved desks' ids are searched a bounded number a poll, on from where the last poll stopped and never again
// from the start. Here the front has given 40,000 desks: a desk in the first stretch is listed at the first poll, one
// near the end at the third, and a desk approved later whose id was searched already is found with no search.
func TestListerSearchesDeskIdsABoundedNumberAPoll(t *testing.T) {
	const far, later, desks = 39_999, 12_345, 40_000
	chain := crowded(4_096, testDesk)
	chain.desks = desks
	for k, desk := range []uint32{far, later} {
		v := testView(testPoolB)
		v.Desk = desk
		chain.listings[4_098+uint32(k)] = &fakeListing{view: v, open: true}
	}
	n := chain.node(t, 900)
	cfg := testConfig()
	farCell := storageCellOf(far)
	cfg.ApprovedDesks = append(cfg.ApprovedDesks, hexutil.Encode(farCell[:]))
	u, err := NewPoolsListUpdater(cfg, n.client())
	require.NoError(t, err)
	searched := func() uint32 { return u.ids.fronts[testFront].searched }

	doors, meta := polled(t, u, nil)
	assert.Equal(t, []string{door(4_097)}, doors, "a desk found is listed while ids are left to search")
	assert.EqualValues(t, deskSearchIds, searched())
	doors, meta = polled(t, u, meta)
	assert.Empty(t, doors)
	assert.EqualValues(t, 2*deskSearchIds, searched())
	doors, meta = polled(t, u, meta)
	assert.Equal(t, []string{door(4_098)}, doors, "the desk near the end, once its id is reached")
	assert.EqualValues(t, desks, searched())

	u.desks.static[storageCellOf(later)] = struct{}{}
	doors, _ = polled(t, u, meta)
	assert.Equal(t, []string{door(4_099)}, doors, "a desk approved later, its id searched already")
	assert.EqualValues(t, desks, searched(), "no id is searched twice")
}

// The parser searches the desks' ids the same bounded number a learning, and learns again while ids are left to
// search: a desk whose id is far is mapped once the search reaches it, and no learning is owed after that.
func TestEventParserSearchesDeskIdsOverLearnings(t *testing.T) {
	const far = 39_999
	chain := crowded(4_096, far)
	chain.desks = 40_000
	n := chain.node(t, 900)
	cfg := testConfig()
	farCell := storageCellOf(far)
	cfg.ApprovedDesks = append(cfg.ApprovedDesks, hexutil.Encode(farCell[:]))
	p := NewPoolFactory(cfg, n.client())
	paused := types.Log{Address: testFront, Topics: []common.Hash{frontABI.Events["AllPaused"].ID}}
	learnings := func() int { return n.requestCounts()["eth_blockNumber"] }
	decode := func() map[string][]types.Log {
		t.Helper()
		got, err := p.Decode(context.Background(), []types.Log{paused})
		require.NoError(t, err)
		p.mu.Lock()
		p.learnedAt = time.Now().Add(-relearnAfter)
		p.mu.Unlock()
		return got
	}
	assert.Empty(t, decode(), "its desk's id is not reached")
	assert.Empty(t, decode(), "nor at the second learning")
	assert.Equal(t, map[string][]types.Log{door(4_097): {paused}}, decode(), "reached at the third")
	assert.Equal(t, 3, learnings())
	assert.Len(t, decode(), 1)
	assert.Equal(t, 3, learnings(), "every id is searched: no learning is owed")
}

// An approved contract that is no desk of a configured front is told once, by its address, once every front's ids are
// searched: until then a later id may give it. The desks found are served all along.
func TestDeskIDsTellAnApprovedContractThatIsNoDeskOnce(t *testing.T) {
	stray := common.HexToAddress("0x00000000000000000000000000000000000057a1")
	approved := []common.Address{storageCellOf(3), stray, storageCellOf(deskSearchIds + 2)}
	fronts := []common.Address{testFront}
	d := newDeskIDs()
	assert.Empty(t, d.unfoundOf(approved, fronts), "the front was never read")

	ids, behind := d.of(testFront, testStorageCellHash, deskSearchIds+2, approved)
	assert.Equal(t, []uint32{3}, ids, "the desk found is served while ids are left")
	assert.True(t, behind)
	assert.Empty(t, d.unfoundOf(approved, fronts), "ids are left, which may give the others")

	ids, behind = d.of(testFront, testStorageCellHash, deskSearchIds+2, approved)
	assert.Equal(t, []uint32{3, deskSearchIds + 2}, ids)
	assert.False(t, behind)
	assert.Equal(t, []common.Address{stray}, d.unfoundOf(approved, fronts))
	assert.Empty(t, d.unfoundOf(approved, fronts), "told once")

	// a read of an earlier block, where fewer desks were given, searches nothing and forgets nothing
	ids, behind = d.of(testFront, testStorageCellHash, 2, approved)
	assert.Equal(t, []uint32{3, deskSearchIds + 2}, ids)
	assert.False(t, behind)

	// it leaves the approved list and comes back: told again, once
	assert.Empty(t, d.unfoundOf(approved[:1], fronts))
	assert.Equal(t, []common.Address{stray}, d.unfoundOf(approved, fronts))
}

// ---- the approved desks, listed

// list names the desks approved answers true for and no other: under the static set, under a fresh list and under a
// stale one.
func TestApprovedDesksListIsTheDesksApproved(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	agrees := func(d *approvedDesks, want []common.Address, msg string) {
		t.Helper()
		assert.ElementsMatch(t, want, d.list(), msg)
		for _, a := range []common.Address{deskA, deskB, deskC, {}} {
			assert.Equal(t, slices.Contains(want, a), d.approved(context.Background(), a), msg)
		}
	}
	agrees(gateOf(nil, &now), nil, "no desk approved")
	static := gateOf(nil, &now, deskA, deskC)
	static.static[common.Address{}] = struct{}{}
	agrees(static, []common.Address{deskA, deskC}, "the static set, and never the zero address")

	srv := newDeskListServer(t, 1, deskA, deskB)
	d := gateOf(srv, &now, deskA, deskC)
	agrees(d, []common.Address{deskA, deskB}, "a fresh list")
	srv.set(func(s *deskListServer) { s.status = http.StatusInternalServerError })
	now = now.Add(defaultDeskListMaxAge + time.Second)
	agrees(d, []common.Address{deskA}, "a stale list: those of the static set it named")
}

// ---- the parser

// A learning that cannot read a desk's slot map learns nothing of that front and keeps what the last one had: the
// desk's posts still reach its doors, and the parser learns again once the front answers.
func TestEventParserKeepsAFrontsDoorsWhereASlotMapIsRefused(t *testing.T) {
	chain := crowded(4_096, 7)
	n := chain.node(t, 900)
	p := NewPoolFactory(testConfig(), n.client())
	push := types.Log{Address: storageCellA, Topics: []common.Hash{topicDeskPush}}
	decode := func(logs ...types.Log) map[string][]types.Log {
		t.Helper()
		got, err := p.Decode(context.Background(), logs)
		require.NoError(t, err)
		return got
	}
	require.Equal(t, map[string][]types.Log{door(4_097): {push}}, decode(push))

	// a second listing is bound to the desk, and the front refuses the read of the desk's slot map
	v := testView(testPoolB)
	v.Desk, v.WordIndex = 7, 1
	chain.listings[4_098] = &fakeListing{view: v, open: true}
	refused := [32]byte(testSlotMapSlot(7, 0))
	chain.refuseSloads = func(slots [][32]byte) bool { return slices.Contains(slots, refused) }
	bound := types.Log{Address: testFront,
		Topics: []common.Hash{frontABI.Events["ListingBound"].ID, id(4_098), id(7)}}
	assert.Equal(t, map[string][]types.Log{door(4_097): {push}, door(4_098): {bound}}, decode(bound, push),
		"the door last learned is kept, and the new one has the log that names it alone")

	chain.refuseSloads = nil
	p.mu.Lock()
	p.learnedAt = time.Now().Add(-relearnAfter)
	p.mu.Unlock()
	assert.Equal(t, map[string][]types.Log{door(4_097): {push}, door(4_098): {push}}, decode(push),
		"learned once the front answers")
}
