package efficientprop

import (
	"bytes"
	"context"
	"io"
	"maps"
	"math/big"
	"net/http"
	"net/http/httptest"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"github.com/KyberNetwork/ethrpc"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/ethereum/go-ethereum/core/types"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/goccy/go-json"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool/poolfactory"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/eth"
)

var (
	// the desk contracts of desks 7 and 9 (builder build and storage build)
	testCellA    = cellOf(7)
	testCellB    = cellOf(9)
	storageCellA = storageCellOf(7)
	storageCellB = storageCellOf(9)
)

func door(id uint32) string {
	d := fakeDoorOf(testFactory, id)
	return hexutil.Encode(d[:])
}

func id(n uint32) common.Hash { return common.BigToHash(big.NewInt(int64(n))) }

// The tracker asks to be refreshed a second after the state's block time, where no read of it is named.
func TestTrackerSchedulesARefreshEverySecond(t *testing.T) {
	var _ pool.IPoolTrackerWithSchedule = (*PoolTracker)(nil)
	tr, err := NewPoolTracker(testConfig(), nil)
	require.NoError(t, err)
	at := func(ts int64, validUntil uint64) int64 {
		b, err := json.Marshal(Extra{ValidUntil: validUntil})
		require.NoError(t, err)
		return tr.NextUpdateAt(entity.Pool{Timestamp: ts, Extra: string(b)})
	}
	assert.Equal(t, int64(1001), at(1000, 1030))
	assert.Equal(t, int64(1001), at(1000, 0), "no word: still every second")
	assert.Equal(t, int64(1001), at(1000, 1001))
}

// A chain that makes a block only when a transaction comes (Arbitrum One, Robinhood Chain), or a node that is behind,
// leaves the head's second behind the clock, and so does every block of a chain whose blocks are two seconds apart (Base)
// in its last second. The refresh after a read is asked for its interval after the later of the head's second and that
// read: were it due at the read's own second, every tick of the service would refresh again until the next.
func TestTrackerPacesARefreshOfAnOldHead(t *testing.T) {
	n := trackedChain().node(t, 1234)
	p := listed(t, n)
	unapproved := testConfig()
	unapproved.ApprovedDesks = nil
	for _, c := range []struct {
		name     string
		cfg      *Config
		age, due int64
	}{
		{"the head's second", testConfig(), 0, 1},
		{"a second behind", testConfig(), 1, 2},
		{"two seconds behind", testConfig(), 2, 3},
		{"half a minute behind", testConfig(), 30, 31},
		{"idle, four seconds behind", unapproved, 4, 9},
		{"idle, half a minute behind", unapproved, 30, 35},
	} {
		tr, err := NewPoolTracker(c.cfg, n.client())
		require.NoError(t, err)
		tr.now = func() time.Time { return time.Unix(int64(n.time)+c.age, 0) }
		got, err := tr.GetNewPoolState(context.Background(), p, pool.GetNewPoolStateParams{})
		require.NoError(t, err)
		require.Equal(t, c.cfg == unapproved, extraOf(t, got).Idle, c.name)
		assert.Equal(t, int64(n.time)+c.due, tr.NextUpdateAt(got), c.name)
	}
}

// The parser maps each front log naming a listing to that listing's door, computed from the configured factory and
// the door codehash it answers, as the factory computes it; other logs of the front, and logs of another front, map to
// nothing.
func TestEventParserMapsTheFrontsLogsToTheDoor(t *testing.T) {
	var _ poolfactory.IPoolFactoryDecoder = (*EventParser)(nil)
	p := NewPoolFactory(testConfig(), testChain().node(t, 900).client())
	log := func(event string, topics ...common.Hash) types.Log {
		return types.Log{Address: testFront, Topics: append([]common.Hash{frontABI.Events[event].ID}, topics...)}
	}
	pair := common.BigToHash(big.NewInt(1))
	logs := []types.Log{
		log("PoolFill", pair, id(1)),
		log("DepthPosted", id(1)),
		log("ControlsPosted", id(4)),
		log("SettingsSet", id(4)),
		log("PoolStatus", id(1)),
		log("PoolRetired", id(4)),
		log("ListingDelisted", id(4)),
		log("ListingRelisted", id(4)),
		log("ListingBound", id(1), id(1)),
		log("SourceDarkened", id(1)),
		log("LeaseSet", id(1)),
		log("PoolRegistered", pair, id(7)),
		log("PoolReserved", pair, id(7)),
		log("PairAdded"),
		{Address: testPoolB, Topics: []common.Hash{frontABI.Events["PoolFill"].ID, pair, id(1)}},
	}
	got, err := p.Decode(context.Background(), logs)
	require.NoError(t, err)
	assert.Len(t, got, 3)
	assert.Len(t, got[door(1)], 6)
	assert.Len(t, got[door(4)], 5)
	assert.Len(t, got[door(7)], 2)
}

// A fill moves the tokens and the loans that every listing of its pool is quoted from: once the parser has learned them, a
// PoolFill maps to each of their doors, the filled listing's own first. No other log of the front does, and a fill never
// makes the parser learn.
func TestEventParserMapsAFillToEveryListingOfItsPool(t *testing.T) {
	chain := testChain()
	chain.listings[4].view.Pool = testPoolA
	chain.listings[4].view.Desk = chain.listings[1].view.Desk
	n := chain.node(t, 900)
	p := NewPoolFactory(testConfig(), n.client())
	log := func(event string, topics ...common.Hash) types.Log {
		return types.Log{Address: testFront, Topics: append([]common.Hash{frontABI.Events[event].ID}, topics...)}
	}
	fill, post := log("PoolFill", id(1), id(1)), log("DepthPosted", id(1))
	got, err := p.Decode(context.Background(), []types.Log{fill})
	require.NoError(t, err)
	assert.Equal(t, map[string][]types.Log{door(1): {fill}}, got, "none learned yet")

	_, err = p.Decode(context.Background(), []types.Log{{Address: storageCellOf(chain.listings[1].view.Desk),
		Topics: []common.Hash{cellABI.Events["DeskPush"].ID}}})
	require.NoError(t, err)
	before := len(n.calls())
	got, err = p.Decode(context.Background(), []types.Log{fill, post})
	require.NoError(t, err)
	want := map[string][]types.Log{door(1): {fill, post}}
	for k, l := range chain.listings {
		if k != 1 && l.view.Pool == testPoolA {
			want[door(k)] = []types.Log{fill}
		}
	}
	require.Contains(t, want, door(4))
	assert.Equal(t, want, got)
	assert.Equal(t, before, len(n.calls()))
}

// On a storage build the door called logs the fill's Swapped, which maps to the door itself. (On a builder build the
// listing's quote contract logs it: TestEventParserMapsADesksSwappedOnABuilderChain.)
func TestEventParserMapsADoorsSwapped(t *testing.T) {
	p := NewPoolFactory(testConfig(), nil)
	d := fakeDoorOf(testFactory, 1)
	got, err := p.Decode(context.Background(), []types.Log{{Address: d,
		Topics: []common.Hash{doorABI.Events["Swapped"].ID, {}, {}, {}}}})
	require.NoError(t, err)
	assert.Len(t, got[door(1)], 1)
}

// A desk cell's DeskPush and LaneFill map to the doors of every listing bound to its desk, learned from the front;
// the parser learns again after a binding, and when a cell it does not know logs.
func TestEventParserMapsADesksCellToItsListings(t *testing.T) {
	chain := testChain()
	chain.listings[1].view.Desk = 7
	chain.listings[4].view.Desk = 7
	n := chain.node(t, 900)
	p := NewPoolFactory(testConfig(), n.client())
	push := types.Log{Address: storageCellA, Topics: []common.Hash{cellABI.Events["DeskPush"].ID}}
	fill := types.Log{Address: storageCellA, Topics: []common.Hash{cellABI.Events["LaneFill"].ID}}
	got, err := p.Decode(context.Background(), []types.Log{push, fill})
	require.NoError(t, err)
	assert.Len(t, got, 2)
	assert.Len(t, got[door(1)], 2)
	assert.Len(t, got[door(4)], 2)

	// listing 4 rebound to desk 2: the binding's log makes the parser learn again at the next cell log
	chain.listings[4].view.Desk = 9
	bound := types.Log{Address: testFront,
		Topics: []common.Hash{frontABI.Events["ListingBound"].ID, id(4), id(2)}}
	pushB := types.Log{Address: storageCellB, Topics: []common.Hash{cellABI.Events["DeskPush"].ID}}
	aSecondOn(p)
	got, err = p.Decode(context.Background(), []types.Log{bound, push, pushB})
	require.NoError(t, err)
	assert.Equal(t, []types.Log{push}, got[door(1)])
	assert.Equal(t, []types.Log{bound, pushB}, got[door(4)])

	// an approved desk's cell no listing is bound to maps to nothing, and is not learned for again at once
	before := len(n.calls())
	other := types.Log{Address: storageCellOf(8),
		Topics: []common.Hash{cellABI.Events["DeskPush"].ID}}
	got, err = p.Decode(context.Background(), []types.Log{other})
	require.NoError(t, err)
	assert.Empty(t, got)
	assert.Equal(t, before, len(n.calls()), "learned again within relearnAfter")
	p.learnedAt = time.Now().Add(-relearnAfter)
	_, err = p.Decode(context.Background(), []types.Log{other})
	require.NoError(t, err)
	assert.Greater(t, len(n.calls()), before)
}

// Anyone may open a desk, bind listings to it and have them read an approved lane. The lister lists none of them, so no
// log of such a desk is mapped or makes the parser learn, and a front-wide log or a lane's post reaches the doors of
// approved desks alone.
func TestEventParserMapsNoDoorOfADeskNotApproved(t *testing.T) {
	const stranger = 66
	chain := testChain()
	chain.listings[1].view.Scopes = 0 // PRINT, its source on the lane
	for _, k := range []uint32{2, 3, 4} {
		l := chain.listings[k]
		l.view.Desk, l.view.Scopes, l.sourceIds = stranger, 0, big.NewInt(1)
	}
	n := chain.node(t, 900)
	p := NewPoolFactory(testConfig(), n.client())
	post := posted(testSource, 3)
	paused := types.Log{Address: testFront, Topics: []common.Hash{frontABI.Events["AllPaused"].ID}}
	got, err := p.Decode(context.Background(), []types.Log{post, paused})
	require.NoError(t, err)
	assert.Equal(t, map[string][]types.Log{door(1): {post, paused}}, got)

	before := len(n.calls())
	p.learnedAt = time.Now().Add(-relearnAfter)
	got, err = p.Decode(context.Background(), []types.Log{
		{Address: testFront, Topics: []common.Hash{frontABI.Events["DeskStopped"].ID, id(stranger)}},
		{Address: storageCellOf(stranger), Topics: []common.Hash{topicLaneFill}},
		{Address: common.HexToAddress("0xdddddddddddddddddddddddddddddddddddddddd"),
			Topics: []common.Hash{topicDeskPush}},
	})
	require.NoError(t, err)
	assert.Empty(t, got)
	assert.Equal(t, before, len(n.calls()), "a desk not approved makes the parser learn again")
}

// A desk approved after the parser learned is mapped once the parser has learned its listings again, which the next
// log that asks what it learned prompts: its listings' lane and the front-wide logs, and its own logs.
func TestEventParserMapsADeskApprovedLater(t *testing.T) {
	const late = 66
	chain := testChain()
	l := chain.listings[4]
	l.view.Desk, l.view.Scopes, l.sourceIds = late, 0, big.NewInt(1)
	n := chain.node(t, 900)
	p := NewPoolFactory(testConfig(), n.client())
	post, fill := posted(testSource, 3), types.Log{Address: storageCellOf(late), Topics: []common.Hash{topicLaneFill}}
	got, err := p.Decode(context.Background(), []types.Log{post, fill})
	require.NoError(t, err)
	assert.Empty(t, got)

	p.desks.static[storageCellOf(late)] = struct{}{}
	p.learnedAt = time.Now().Add(-relearnAfter)
	got, err = p.Decode(context.Background(), []types.Log{post, fill})
	require.NoError(t, err)
	assert.Equal(t, map[string][]types.Log{door(4): {post, fill}}, got)
}

// A listing not live when the parser learns (delisted, or reserved and not yet live) is learned too: once it is
// relisted, its desk's posts reach its door.
func TestEventParserMapsADesksCellToAListingRelistedLater(t *testing.T) {
	chain := testChain()
	chain.listings[1].view.Desk = 7
	chain.listings[4].view.Desk = 7
	chain.listings[4].view.Flags = 0
	n := chain.node(t, 900)
	p := NewPoolFactory(testConfig(), n.client())
	push := types.Log{Address: storageCellA, Topics: []common.Hash{cellABI.Events["DeskPush"].ID}}
	_, err := p.Decode(context.Background(), []types.Log{push})
	require.NoError(t, err)

	chain.listings[4].view.Flags = 1
	relisted := types.Log{Address: testFront, Topics: []common.Hash{frontABI.Events["ListingRelisted"].ID, id(4)}}
	got, err := p.Decode(context.Background(), []types.Log{relisted, push})
	require.NoError(t, err)
	assert.Equal(t, []types.Log{relisted, push}, got[door(4)])
	assert.Equal(t, []types.Log{push}, got[door(1)])
}

// Anyone may open a desk, reserve a listing, bind it to a desk of their own and change its source: none of those logs
// makes the parser learn again. The listing bound to an approved desk does, and so does a learned one bound elsewhere.
func TestEventParserLearnsNothingFromAStrangersLogs(t *testing.T) {
	const stranger = 66
	chain := testChain()
	chain.listings[1].view.Desk = 7
	n := chain.node(t, 900)
	p := NewPoolFactory(testConfig(), n.client())
	push := types.Log{Address: storageCellA, Topics: []common.Hash{topicDeskPush}}
	got, err := p.Decode(context.Background(), []types.Log{push})
	require.NoError(t, err)
	assert.Equal(t, map[string][]types.Log{door(1): {push}}, got)

	// listing 5, reserved and bound to a stranger's desk at a pair slot of its own
	v := testView(testPoolA)
	v.Desk, v.WordIndex = stranger, 4
	chain.listings[5] = &fakeListing{view: v}
	frontLog := func(event string, topics ...common.Hash) types.Log {
		return types.Log{Address: testFront, Topics: append([]common.Hash{frontABI.Events[event].ID}, topics...)}
	}
	before := len(n.calls())
	for _, theirs := range []types.Log{frontLog("DeskOpened", id(stranger), common.Hash{}),
		frontLog("PoolReserved", id(1), id(5)), frontLog("ListingBound", id(5), id(stranger)), sourceSet(5, 1)} {
		got, err = p.Decode(context.Background(), []types.Log{theirs, push})
		require.NoError(t, err)
		assert.Equal(t, []types.Log{push}, got[door(1)])
	}
	assert.Equal(t, before, len(n.calls()), "a stranger's logs make the parser learn again")

	chain.listings[5].view.Desk = 7
	aSecondOn(p)
	bound := frontLog("ListingBound", id(5), id(7))
	got, err = p.Decode(context.Background(), []types.Log{bound, push})
	require.NoError(t, err)
	assert.Equal(t, []types.Log{bound, push}, got[door(5)], "the new listing's door")
	assert.Equal(t, []types.Log{push}, got[door(1)])

	chain.listings[5].view.Desk = stranger
	aSecondOn(p)
	left := frontLog("ListingBound", id(5), id(stranger))
	got, err = p.Decode(context.Background(), []types.Log{left, push})
	require.NoError(t, err)
	assert.Equal(t, []types.Log{left}, got[door(5)], "the desk's posts reach it no more")
	assert.Equal(t, []types.Log{push}, got[door(1)])
}

// askers are logs that each ask what the parser learned of desk 7, whose quote contract is cell, no two alike.
func askers(cell common.Address) []types.Log {
	logs := []types.Log{{Address: cell, Topics: []common.Hash{topicLaneFill}}}
	for _, event := range []string{"DeskStopped", "DeskRevived", "DeskKeySet"} {
		logs = append(logs, types.Log{Address: testFront, Topics: []common.Hash{frontABI.Events[event].ID, id(7)}})
	}
	return logs
}

// A batch may hold any number of logs that rebind a listing or change its source, each followed by one that asks what the
// parser learned. The batch learns the fronts once.
func TestEventParserLearnsOnceABatch(t *testing.T) {
	storage := testChain()
	storage.listings[1].view.Desk, storage.listings[4].view.Desk = 7, 7
	for _, c := range []struct {
		name string
		cfg  *Config
		node *node
		cell common.Address
	}{
		{"storage chain", testConfig(), storage.node(t, 900), storageCellA},
		{"builder chain", ethConfig("http://127.0.0.1:1"), builderNode(t, sharedChain(), 900), testCellA},
	} {
		t.Run(c.name, func(t *testing.T) {
			p := NewPoolFactory(c.cfg, c.node.client())
			asks := askers(c.cell)
			var logs []types.Log
			for i, moved := range []types.Log{
				{Address: testFront, Topics: []common.Hash{frontABI.Events["DeskOpened"].ID, id(99), {}}},
				{Address: testFront, Topics: []common.Hash{frontABI.Events["ListingBound"].ID, id(4), id(7)}},
				{Address: testFront, Topics: []common.Hash{frontABI.Events["PoolReserved"].ID, id(1), id(4)}},
				sourceSet(4, 1),
			} {
				logs = append(logs, moved, asks[i])
			}
			got, err := p.Decode(context.Background(), logs)
			require.NoError(t, err)
			assert.Equal(t, 1, c.node.requestCounts()["eth_blockNumber"], "learnings, one block read each")
			assert.Equal(t, map[string][]types.Log{door(1): asks, door(4): logs[1:]}, got)
		})
	}
}

// A learning that fails is not tried again at each log that follows: the doors last learned are kept, and the binding
// that asked for it is learned once the node answers again.
func TestEventParserDoesNotRetryAFailedLearningAtEveryLog(t *testing.T) {
	chain := testChain()
	chain.listings[1].view.Desk = 7
	n := chain.node(t, 900)
	p := NewPoolFactory(testConfig(), n.client())
	push := types.Log{Address: storageCellA, Topics: []common.Hash{topicDeskPush}}
	got, err := p.Decode(context.Background(), []types.Log{push})
	require.NoError(t, err)
	require.Equal(t, map[string][]types.Log{door(1): {push}}, got)

	tries := new(atomic.Int64)
	down := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		tries.Add(1)
		http.Error(w, "down", http.StatusServiceUnavailable)
	}))
	t.Cleanup(down.Close)
	p.ethrpcClient = ethrpc.New(down.URL).SetMulticallContract(multicall3)
	aSecondOn(p)
	chain.listings[4].view.Desk = 7
	bound := types.Log{Address: testFront, Topics: []common.Hash{frontABI.Events["ListingBound"].ID, id(4), id(7)}}
	asks := askers(storageCellA)
	got, err = p.Decode(context.Background(), append([]types.Log{bound}, asks...))
	require.NoError(t, err)
	assert.Equal(t, asks, got[door(1)], "the doors last learned are kept")
	assert.EqualValues(t, 1, tries.Load(), "requests to the failing node")

	p.ethrpcClient = n.client()
	require.Eventually(t, func() bool {
		got, err := p.Decode(context.Background(), []types.Log{push})
		return err == nil && len(got[door(4)]) == 1
	}, 5*time.Second, 50*time.Millisecond, "the binding is learned once the node answers")
}

// A service that maps logs one at a time, as every other source that decodes logs lets it, gets the doors a batch of
// that log alone gives. There the parser learns the fronts once a second at most, however many of the logs rebind, and
// a binding made within that second is learned after it.
func TestEventParserMapsALogAlone(t *testing.T) {
	chain := testChain()
	chain.listings[1].view.Desk = 7
	n := chain.node(t, 900)
	p := NewPoolFactory(testConfig(), n.client())
	alone, ok := any(p).(interface {
		DecodePoolAddressesFromFactoryLog(context.Context, types.Log) ([]string, error)
	})
	require.True(t, ok, "no method for one log")
	doors := func(log types.Log) []string {
		t.Helper()
		got, err := alone.DecodePoolAddressesFromFactoryLog(context.Background(), log)
		require.NoError(t, err)
		return got
	}
	fill := types.Log{Address: storageCellA, Topics: []common.Hash{topicLaneFill}}
	bound := types.Log{Address: testFront, Topics: []common.Hash{frontABI.Events["ListingBound"].ID, id(4), id(7)}}
	for _, log := range []types.Log{
		fill, bound,
		{Address: testFront, Topics: []common.Hash{frontABI.Events["AllPaused"].ID}},
		{Address: common.HexToAddress(door(1)), Topics: []common.Hash{topicSwapped, {}, {}}},
		{Address: testPoolB, Topics: []common.Hash{topicLaneFill}},
		{Address: testFront},
	} {
		batch, err := NewPoolFactory(testConfig(), n.client()).Decode(context.Background(), []types.Log{log})
		require.NoError(t, err)
		assert.ElementsMatch(t, slices.Collect(maps.Keys(batch)), doors(log))
	}

	before := n.requestCounts()["eth_blockNumber"]
	for range 20 {
		assert.Equal(t, []string{door(4)}, doors(bound))
		assert.Equal(t, []string{door(1)}, doors(fill))
	}
	assert.Equal(t, before, n.requestCounts()["eth_blockNumber"], "learnings within a second of the last")

	chain.listings[4].view.Desk = 7
	aSecondOn(p)
	assert.ElementsMatch(t, []string{door(1), door(4)}, doors(fill), "a second on, the binding is learned")
}

// A node may be behind the block its logs come from, and answers the listings as they stood before a binding. That
// learning leaves the binding owed: it is asked for again a second later, until a node that has the block answers.
func TestEventParserLearnsABindingFromANodeThatHasItsBlock(t *testing.T) {
	storage := testChain()
	storage.listings[1].view.Desk = 7
	builder := sharedChain()
	builder.listings[1].view.Desk, builder.listings[4].view.Desk = 7, 0
	for _, c := range []struct {
		name  string
		cfg   *Config
		chain *fakeChain
		node  *node
		cell  common.Address
	}{
		{"storage chain", testConfig(), storage, storage.node(t, 900), storageCellA},
		{"builder chain", ethConfig("http://127.0.0.1:1"), builder, builderNode(t, builder, 900), testCellA},
	} {
		t.Run(c.name, func(t *testing.T) {
			p := NewPoolFactory(c.cfg, c.node.client())
			fill := types.Log{Address: c.cell, Topics: []common.Hash{topicLaneFill}}
			bound := types.Log{Address: testFront, BlockNumber: 901,
				Topics: []common.Hash{frontABI.Events["ListingBound"].ID, id(4), id(7)}}
			learnings := func() int { return c.node.requestCounts()["eth_blockNumber"] }

			asks := askers(c.cell)
			got, err := p.Decode(context.Background(), append([]types.Log{bound}, asks...))
			require.NoError(t, err)
			assert.Equal(t, asks, got[door(1)])
			assert.Equal(t, []types.Log{bound}, got[door(4)], "the log that names it")
			assert.Equal(t, 1, learnings(), "a node that is behind is asked once a second, not at each log")

			// the node reaches the block of the binding
			c.chain.listings[4].view.Desk = 7
			c.node.block = 901
			aSecondOn(p)
			got, err = p.Decode(context.Background(), []types.Log{fill})
			require.NoError(t, err)
			assert.Len(t, got[door(1)], 1)
			assert.Len(t, got[door(4)], 1, "the listing the binding added to the desk")
			assert.Equal(t, 2, learnings())

			aSecondOn(p)
			_, err = p.Decode(context.Background(), []types.Log{fill})
			require.NoError(t, err)
			assert.Equal(t, 2, learnings(), "learned at its block, the binding is owed no more")
		})
	}
}

// posted is a stored price lane's Posted log, which names no listing: the lane is its address, the feeds it stored
// its data.
func posted(lane common.Address, stored int64) types.Log {
	return types.Log{Address: lane, Topics: []common.Hash{crypto.Keccak256Hash([]byte("Posted(uint256)"))},
		Data: common.BigToHash(big.NewInt(stored)).Bytes()}
}

// A post of a stored price lane the front's config approves (Posted, the lane its address) maps to the doors of every
// listing that reads a print bound to a source on that lane, its primary or its backup, learned from the front's
// storage; a listing reading no print, a tied one, one bound to another source, a lane not approved and a post that
// stored nothing map to nothing; a listing whose primary and backup are both on the lane gets its post once. The
// binding is read at the block the parser learns at. A post of an approved lane bound to no listing does not make the
// parser learn again, a source change does.
func TestEventParserMapsALanesPostToItsListings(t *testing.T) {
	chain := testChain()
	ls := chain.listings
	ls[1].view.Scopes, ls[1].sourceIds = 0, new(big.Int).SetUint64(1|65_538<<32) // PRINT, both entries on the lane
	ls[2].view.Scopes, ls[2].sourceIds = 6, new(big.Int).SetUint64(3|4<<32)      // SESSION, its backup guarded on it
	ls[3].view.Scopes, ls[3].sourceIds = 0, big.NewInt(3)                        // PRINT on a lane not approved
	ls[4].view.Scopes, ls[4].sourceIds = 2, big.NewInt(1)                        // WORD: reads no print
	ls[6].view.Scopes, ls[6].sourceIds = 0, big.NewInt(1)                        // a stranger's desk's: never read
	n := chain.node(t, 900)
	p := NewPoolFactory(testConfig(), n.client())

	post := posted(testSource, 3)
	got, err := p.Decode(context.Background(), []types.Log{post})
	require.NoError(t, err)
	assert.Equal(t, map[string][]types.Log{door(1): {post}, door(2): {post}}, got)
	learnedAt := hexutil.EncodeUint64(900)
	for _, slot := range []common.Hash{recordSlot(1, 10), sourceEntrySlot(1), sourceEntrySlot(65_538)} {
		assert.Equal(t, []string{learnedAt}, storageReads(chain, n, slot), "the binding read at the learned block")
	}

	// a lane posts as often as it likes: a batch maps its last post that stored something and none before it, in the
	// batch's order, so a refresh has to reach that post's block. One the chain took back does not stand in for it
	at := func(block uint64, log types.Log) types.Log { log.BlockNumber = block; return log }
	fill := at(898, types.Log{Address: common.HexToAddress(door(1)), Topics: []common.Hash{topicSwapped}})
	last, back := at(899, post), at(900, post)
	back.Removed = true
	got, err = p.Decode(context.Background(), []types.Log{at(897, posted(testSource, 0)), at(897, post), fill,
		at(898, posted(testSource, 1)), last, at(899, posted(testSource, 0)), back})
	require.NoError(t, err)
	assert.Equal(t, map[string][]types.Log{door(1): {fill, last, back}, door(2): {last, back}}, got)
	assert.Equal(t, uint64(899), eth.GetLatestBlockNumberFromLogs(got[door(2)]))

	// a lane not approved, and a post that stored nothing: nothing, and no learning again
	before := len(n.calls())
	got, err = p.Decode(context.Background(), []types.Log{posted(testThird, 2), posted(testSource, 0)})
	require.NoError(t, err)
	assert.Empty(t, got)
	assert.Equal(t, before, len(n.calls()), "no learning for a lane not approved or an empty post")

	// tied on the lane: not quoted, so not mapped
	ls[1].view.Scopes = 16
	bound := types.Log{Address: testFront, Topics: []common.Hash{frontABI.Events["ListingBound"].ID, id(1), id(1)}}
	aSecondOn(p)
	got, err = p.Decode(context.Background(), []types.Log{bound, post})
	require.NoError(t, err)
	assert.Equal(t, map[string][]types.Log{door(1): {bound}, door(2): {post}}, got)

	// listing 2's source moved off the lane, listing 3's onto it: the front's setSource logs a source change
	// (SettingsSet of kind 34) for each, which makes the parser learn again
	ls[2].sourceIds, ls[3].sourceIds = big.NewInt(3), big.NewInt(65_538)
	moved2, moved3 := sourceSet(2, 3), sourceSet(3, 65_538)
	aSecondOn(p)
	got, err = p.Decode(context.Background(), []types.Log{moved2, moved3, post})
	require.NoError(t, err)
	assert.Equal(t, map[string][]types.Log{door(2): {moved2}, door(3): {moved3, post}}, got)

	// an approved lane no listing is bound to maps to nothing, and does not make the parser learn again
	ls[3].sourceIds = big.NewInt(3)
	p.stale = true
	aSecondOn(p)
	_, err = p.Decode(context.Background(), []types.Log{post})
	require.NoError(t, err)
	before = len(n.calls())
	p.learnedAt = time.Now().Add(-relearnAfter)
	got, err = p.Decode(context.Background(), []types.Log{post})
	require.NoError(t, err)
	assert.Empty(t, got)
	assert.Equal(t, before, len(n.calls()), "an approved lane is known though no listing is bound to it")
	// a lane not approved is not looked up, however long ago the parser learned
	got, err = p.Decode(context.Background(), []types.Log{posted(testThird, 2)})
	require.NoError(t, err)
	assert.Empty(t, got)
	assert.Equal(t, before, len(n.calls()), "a lane not approved makes the parser learn again")
}

// aSecondOn puts p's last learning relearnRetry back, so that it may learn again.
func aSecondOn(p *EventParser) {
	p.learnedAt, p.retryAt = p.learnedAt.Add(-relearnRetry), time.Time{}
}

// sourceSet is the front's log of a listing's source change (setSource): SettingsSet(listing, kind 34, the source ids
// as record word 10 holds them).
func sourceSet(listing uint32, ids uint64) types.Log {
	data := append(common.BigToHash(big.NewInt(34)).Bytes(), common.BigToHash(new(big.Int).SetUint64(ids)).Bytes()...)
	return types.Log{Address: testFront, Topics: []common.Hash{frontABI.Events["SettingsSet"].ID, id(listing)},
		Data: data}
}

// A listing's source change (the front's SettingsSet of kind 34, which logs no ListingBound) makes the parser learn
// again, so the new lane's posts reach its door, and the old lane's no longer do: at once, or once the last learning is
// relearnRetry old, however many changes come before. A SettingsSet of another kind maps to the listing's door and does
// not.
func TestEventParserLearnsAgainAfterASourceChange(t *testing.T) {
	chain := testChain()
	ls := chain.listings
	ls[1].view.Scopes, ls[1].sourceIds = 0, big.NewInt(3) // PRINT on testThird, approved below
	n := chain.node(t, 900)
	p := NewPoolFactory(approving(testSource, testThird), n.client())

	onThird, onSource := posted(testThird, 1), posted(testSource, 1)
	got, err := p.Decode(context.Background(), []types.Log{onThird, onSource})
	require.NoError(t, err)
	require.Equal(t, map[string][]types.Log{door(1): {onThird}}, got, "before the change")

	// a change of the listing's settings (kind 0): its door, and no learning again
	before := len(n.calls())
	settings := types.Log{Address: testFront, Topics: []common.Hash{frontABI.Events["SettingsSet"].ID, id(1)},
		Data: append(common.BigToHash(big.NewInt(0)).Bytes(), common.BigToHash(big.NewInt(7)).Bytes()...)}
	got, err = p.Decode(context.Background(), []types.Log{settings, onThird})
	require.NoError(t, err)
	assert.Equal(t, map[string][]types.Log{door(1): {settings, onThird}}, got)
	assert.Equal(t, before, len(n.calls()), "a settings change makes the parser learn again")

	// the operator's setSource(listing 1, source 1, no backup) applies: word 10 names source 1, on testSource
	ls[1].sourceIds = big.NewInt(1)
	set := sourceSet(1, 1)
	before, p.learnedAt = len(n.calls()), time.Now()
	for range 3 {
		got, err = p.Decode(context.Background(), []types.Log{set, onSource, onThird})
		require.NoError(t, err)
		assert.Equal(t, map[string][]types.Log{door(1): {set, onThird}}, got)
	}
	assert.Equal(t, before, len(n.calls()), "learned again within a second of the last learning")
	aSecondOn(p)
	got, err = p.Decode(context.Background(), []types.Log{onSource, onThird})
	require.NoError(t, err)
	assert.Equal(t, map[string][]types.Log{door(1): {onSource}}, got, "the second over")
	aSecondOn(p)
	got, err = p.Decode(context.Background(), []types.Log{set, onSource, onThird})
	require.NoError(t, err)
	assert.Equal(t, map[string][]types.Log{door(1): {set, onSource}}, got, "the new lane's post right after the change")

	// and however long after
	p.mu.Lock()
	p.learnedAt = time.Now().Add(-10 * relearnAfter)
	p.mu.Unlock()
	got, err = p.Decode(context.Background(), []types.Log{onSource, onThird})
	require.NoError(t, err)
	assert.Equal(t, map[string][]types.Log{door(1): {onSource}}, got, "the new lane's post long after the change")
}

// limitedNode is a node behind a provider that refuses (HTTP 413) every JSON-RPC batch refuse says no to, and the
// largest batch it was sent.
func limitedNode(t *testing.T, n *node, refuse func([]rpcMessage) bool) (*ethrpc.Client, *atomic.Int64) {
	largest := new(atomic.Int64)
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		require.NoError(t, err)
		var msgs []rpcMessage
		if json.Unmarshal(body, &msgs) == nil {
			if int64(len(msgs)) > largest.Load() {
				largest.Store(int64(len(msgs)))
			}
			if refuse(msgs) {
				http.Error(w, "batch refused", http.StatusRequestEntityTooLarge)
				return
			}
		}
		resp, err := http.Post(n.URL, "application/json", bytes.NewReader(body))
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadGateway)
			return
		}
		defer func() { _ = resp.Body.Close() }()
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.Copy(w, resp.Body)
	}))
	t.Cleanup(proxy.Close)
	return ethrpc.New(proxy.URL).SetMulticallContract(multicall3), largest
}

// manyPrintListings is a chain of count PRINT listings of desk 7 (cell testCellA), 256 at most, a pair slot each, each
// bound to source 1 on the approved lane.
func manyPrintListings(count uint32) *fakeChain {
	chain := testChain()
	chain.listings = map[uint32]*fakeListing{}
	for id := uint32(1); id <= count; id++ {
		v := testView(testPoolA)
		v.Scopes, v.Desk = 0, 7
		chain.listings[id] = &fakeListing{view: v, open: true, sourceIds: big.NewInt(1)}
	}
	atOwnSlots(chain.listings)
	return chain
}

// The lanes' binding is read in batches of scanBatch storage reads, so a provider that refuses a batch of more than
// 100 requests serves it, and every batch is read: with 120 print listings both a desk's post and the lane's reach
// every door.
func TestEventParserReadsTheLanesInBatches(t *testing.T) {
	chain := manyPrintListings(120)
	client, largest := limitedNode(t, chain.node(t, 900), func(msgs []rpcMessage) bool { return len(msgs) > 100 })
	push := types.Log{Address: storageCellA, Topics: []common.Hash{cellABI.Events["DeskPush"].ID}}
	post := posted(testSource, 1)
	got, err := NewPoolFactory(testConfig(), client).Decode(context.Background(), []types.Log{push, post})
	require.NoError(t, err)
	assert.Len(t, got, 120)
	for id := uint32(1); id <= 120; id++ {
		assert.Equal(t, []types.Log{push, post}, got[door(id)], "listing %d", id)
	}
	assert.LessOrEqual(t, largest.Load(), int64(scanBatch), "the largest batch sent")
}

// A desk's push, its key changes and a lane's post move many listings each and cost their maker next to nothing, so one
// transaction may hold thousands of them, each with topics of its contract's own choosing. A log of the front may name
// any pair and move every listing. Of those alike (alikeLogs) a batch maps the last the chain still holds and none before
// it, and of those the chain took back after it one.
func TestEventParserMapsTheLastOfRepeatedLogs(t *testing.T) {
	p := NewPoolFactory(testConfig(), manyPrintListings(3).node(t, 900).client())
	repeated := func(n uint32, block uint64, back bool) (logs []types.Log) {
		post := posted(testSource, 1)
		post.Topics = append(post.Topics, id(n))
		for _, log := range []types.Log{
			post,
			{Address: storageCellA, Topics: []common.Hash{topicDeskPush, id(n)}},
			{Address: testFront, Topics: []common.Hash{frontABI.Events["DeskKeySet"].ID, id(7), id(n)}},
			{Address: testFront, Topics: []common.Hash{frontABI.Events["PairRetired"].ID, id(n)}},
			{Address: testFront, Topics: []common.Hash{frontABI.Events["AssetModuleSet"].ID, id(n), id(0)}},
		} {
			log.BlockNumber, log.Removed = block, back
			logs = append(logs, log)
		}
		return logs
	}
	var logs []types.Log
	for n := range uint32(100) {
		logs = append(logs, repeated(n, 898, false)...)
	}
	logs = slices.Concat(logs, repeated(100, 899, false), repeated(101, 900, true), repeated(102, 900, true))
	got, err := p.Decode(context.Background(), logs)
	require.NoError(t, err)
	want := slices.Concat(repeated(100, 899, false), repeated(102, 900, true))
	assert.Equal(t, map[string][]types.Log{door(1): want, door(2): want, door(3): want}, got)
	assert.Equal(t, uint64(899), eth.GetLatestBlockNumberFromLogs(got[door(1)]))
}

// One at a time too, the logs alike of a block give their doors once, whatever topics of their own they carry: a
// maker's thousand posts or key changes in a transaction ask for one refresh a door. The one that gave them gives them
// again when it is handed over again, and so do the other blocks' logs, in whatever order the blocks' logs come, a
// block's logs a reorg takes back, and logs that name no block. A post that stored nothing does not stand in for one
// after it that did.
func TestEventParserMapsRepeatedLogsAloneOnceABlock(t *testing.T) {
	p := NewPoolFactory(testConfig(), manyPrintListings(3).node(t, 900).client())
	alone := func(log types.Log) []string {
		t.Helper()
		got, err := p.DecodePoolAddressesFromFactoryLog(context.Background(), log)
		require.NoError(t, err)
		return got
	}
	all := []string{door(1), door(2), door(3)}
	blocks := []struct {
		name string
		hash common.Hash
		back bool
	}{{"a block", common.Hash{1}, false}, {"the next", common.Hash{2}, false},
		{"the next, taken back", common.Hash{2}, true}}
	index := uint(0)
	in := func(log types.Log, block common.Hash, back bool) types.Log {
		index++
		log.BlockHash, log.Removed, log.Index = block, back, index
		return log
	}
	post := posted(testSource, 1)
	for _, log := range []types.Log{
		post,
		{Address: storageCellA, Topics: []common.Hash{topicDeskPush}},
		{Address: testFront, Topics: []common.Hash{frontABI.Events["DeskKeySet"].ID, id(7)}},
		{Address: testFront, Topics: []common.Hash{frontABI.Events["PairRetired"].ID}},
		{Address: testFront, Topics: []common.Hash{frontABI.Events["AssetModuleSet"].ID, id(1), id(0)}},
		{Address: testFront, Topics: []common.Hash{frontABI.Events["AllPaused"].ID}},
	} {
		firsts := make([]types.Log, len(blocks))
		for i, b := range blocks {
			if log.Topics[0] == topicPosted {
				assert.Empty(t, alone(in(posted(testSource, 0), b.hash, b.back)), b.name)
			}
			firsts[i] = in(log, b.hash, b.back)
			assert.ElementsMatch(t, all, alone(firsts[i]), b.name)
		}
		for n := range uint32(100) {
			for _, b := range blocks {
				again := in(log, b.hash, b.back)
				again.Topics = append(slices.Clone(log.Topics), id(n))
				assert.Empty(t, alone(again), b.name)
			}
		}
		for i, first := range firsts {
			assert.ElementsMatch(t, all, alone(first), "%s: the first, handed over again", blocks[i].name)
		}
	}
	lease := types.Log{Address: testFront, Topics: []common.Hash{frontABI.Events["LeaseSet"].ID, id(2)}}
	assert.Equal(t, []string{door(2)}, alone(in(lease, blocks[0].hash, false)), "a listing named for the first time")
	for range 3 {
		assert.ElementsMatch(t, all, alone(in(post, common.Hash{}, false)), "no block named")
	}
	for n := range uint32(2 * maxAlone) {
		alone(in(post, common.Hash(id(n+3)), false))
		require.LessOrEqual(t, len(p.alone), maxAlone)
	}
}

// A refused read of the lanes' binding leaves the lanes unmapped and keeps what the same learning read of the desks:
// a desk's post still reaches its doors, a lane's post reaches none, and the parser learns again at any log, a desk's
// post included, no sooner than relearnAfter.
func TestEventParserKeepsTheCellsWhereTheLanesAreRefused(t *testing.T) {
	chain := manyPrintListings(3)
	n := chain.node(t, 900)
	var refusing atomic.Bool
	refusing.Store(true)
	client, _ := limitedNode(t, n, func(msgs []rpcMessage) bool {
		return refusing.Load() && slices.ContainsFunc(msgs, func(m rpcMessage) bool { return m.Method == "eth_getStorageAt" })
	})
	p := NewPoolFactory(testConfig(), client)
	push := types.Log{Address: storageCellA, Topics: []common.Hash{cellABI.Events["DeskPush"].ID}}
	post := posted(testSource, 1)
	got, err := p.Decode(context.Background(), []types.Log{push, post})
	require.NoError(t, err)
	assert.Equal(t, map[string][]types.Log{door(1): {push}, door(2): {push}, door(3): {push}}, got)

	// the lane's next post within relearnAfter: no learning again
	before := len(n.calls())
	got, err = p.Decode(context.Background(), []types.Log{post})
	require.NoError(t, err)
	assert.Empty(t, got)
	assert.Equal(t, before, len(n.calls()), "learned again within relearnAfter")

	// the provider serves the reads again, and relearnAfter has passed: the desk's next post makes the parser learn
	// again, and the lane's post reaches its doors
	refusing.Store(false)
	p.mu.Lock()
	p.learnedAt = time.Now().Add(-relearnAfter)
	p.mu.Unlock()
	got, err = p.Decode(context.Background(), []types.Log{push})
	require.NoError(t, err)
	assert.Len(t, got, 3)
	assert.Greater(t, len(n.calls()), before, "learned again at the desk's post")
	got, err = p.Decode(context.Background(), []types.Log{post})
	require.NoError(t, err)
	assert.Equal(t, map[string][]types.Log{door(1): {post}, door(2): {post}, door(3): {post}}, got)
}

// A front that cannot be read at the first learning is read at a later one: a lane's posts, which prompt none of their
// own, make the parser learn again once that learning is relearnAfter old.
func TestEventParserLearnsAFrontRefusedAtItsFirstLearning(t *testing.T) {
	chain := manyPrintListings(1)
	chain.refuseSloads = func([][32]byte) bool { return true }
	p := NewPoolFactory(testConfig(), chain.node(t, 900).client())
	post := posted(testSource, 1)
	got, err := p.Decode(context.Background(), []types.Log{post})
	require.NoError(t, err)
	require.Empty(t, got)

	chain.refuseSloads = nil
	p.learnedAt = time.Now().Add(-relearnAfter)
	got, err = p.Decode(context.Background(), []types.Log{post})
	require.NoError(t, err)
	assert.Equal(t, map[string][]types.Log{door(1): {post}}, got)
}

// A later learning whose lane reads are refused, a whole batch or one word of it, keeps the lane's doors as last
// learned: its posts still reach them, and any log makes the parser learn again once that learning is relearnAfter old.
func TestEventParserKeepsTheLanesDoorsWhereTheyAreRefusedLater(t *testing.T) {
	for _, c := range []struct {
		name string
		slot common.Hash // zero: every storage batch
	}{{"every batch", common.Hash{}}, {"a listing's source ids", recordSlot(2, 10)},
		{"a source's entry", sourceEntrySlot(1)}} {
		t.Run(c.name, func(t *testing.T) {
			n := manyPrintListings(3).node(t, 900)
			var refusing atomic.Bool
			client, _ := limitedNode(t, n, func(msgs []rpcMessage) bool {
				return refusing.Load() && c.slot == (common.Hash{}) && slices.ContainsFunc(msgs,
					func(m rpcMessage) bool { return m.Method == "eth_getStorageAt" })
			})
			p := NewPoolFactory(testConfig(), client)
			post := posted(testSource, 1)
			want := map[string][]types.Log{door(1): {post}, door(2): {post}, door(3): {post}}
			got, err := p.Decode(context.Background(), []types.Log{post})
			require.NoError(t, err)
			require.Equal(t, want, got)

			refusing.Store(true)
			n.refuseSlot = c.slot
			p.mu.Lock()
			p.stale = true
			aSecondOn(p)
			p.mu.Unlock()
			before := len(n.calls())
			got, err = p.Decode(context.Background(), []types.Log{post})
			require.NoError(t, err)
			require.Greater(t, len(n.calls()), before, "learned again")
			assert.Equal(t, want, got)
			assert.True(t, p.known.unread, "learned again once it is relearnAfter old")
		})
	}
}

// A desk's stop, revive and key change map to the doors of every listing bound to that desk, a listing's maker key and
// asset module to its door, and the front's pause and unpause, a pair's retirement, a pair's or the protocol's asset
// module and a lease set for every listing to every door of the front.
func TestEventParserMapsDeskAndFrontWideLogs(t *testing.T) {
	chain := testChain()
	chain.listings[1].view.Desk = 7
	chain.listings[4].view.Desk = 9
	n := chain.node(t, 900)
	p := NewPoolFactory(testConfig(), n.client())
	log := func(event string, topics ...common.Hash) types.Log {
		ev, ok := frontABI.Events[event]
		require.True(t, ok, "%s is not in the front's ABI", event)
		return types.Log{Address: testFront, Topics: append([]common.Hash{ev.ID}, topics...)}
	}
	for _, event := range []string{"DeskStopped", "DeskRevived", "DeskKeySet"} {
		l := log(event, id(9))
		got, err := p.Decode(context.Background(), []types.Log{l})
		require.NoError(t, err)
		assert.Equal(t, map[string][]types.Log{door(4): {l}}, got, event)
	}
	// two desks' stops in one batch: each its own listings
	seven, nine := log("DeskStopped", id(7)), log("DeskStopped", id(9))
	got, err := p.Decode(context.Background(), []types.Log{seven, nine})
	require.NoError(t, err)
	assert.Equal(t, map[string][]types.Log{door(1): {seven}, door(4): {nine}}, got)

	key := log("MakerKeySet", id(1))
	got, err = p.Decode(context.Background(), []types.Log{key})
	require.NoError(t, err)
	assert.Equal(t, map[string][]types.Log{door(1): {key}}, got)

	// a listing's own asset module: its door
	module := log("AssetModuleSet", id(1), id(4))
	got, err = p.Decode(context.Background(), []types.Log{module})
	require.NoError(t, err)
	assert.Equal(t, map[string][]types.Log{door(4): {module}}, got)

	for name, l := range map[string]types.Log{
		"AllPaused":   log("AllPaused"),
		"AllUnpaused": log("AllUnpaused"),
		// a pair retired: its listings fill no more
		"PairRetired": log("PairRetired", id(1)),
		// a pair's module bound or removed for good, or the protocol's (pair 0): every listing of the pair, or later
		"AssetModuleSet of a pair": log("AssetModuleSet", id(1), id(0)),
		"AssetModuleSet of pair 0": log("AssetModuleSet", id(0), id(0)),
		// every lease cut, or that cut lifted
		"LeaseSet of every listing": log("LeaseSet", id(0)),
	} {
		got, err := p.Decode(context.Background(), []types.Log{l})
		require.NoError(t, err)
		// every listing of an approved desk, live or not, its door opened or not: 1 to 4, and not the stranger's 6
		assert.Len(t, got, 4, name)
		for i := uint32(1); i <= 4; i++ {
			assert.Equal(t, []types.Log{l}, got[door(i)], "%s, listing %d", name, i)
		}
	}
}

// The three events' topics are the front's: their signatures as IPropAMMFront declares them.
func TestPairAndModuleEventTopics(t *testing.T) {
	for event, sig := range map[string]string{
		"PairRetired":    "PairRetired(uint32)",
		"AssetModuleSet": "AssetModuleSet(uint32,uint24,address)",
		"LeaseSet":       "LeaseSet(uint24,uint32,address)",
	} {
		ev, ok := frontABI.Events[event]
		require.True(t, ok, "%s is not in the front's ABI", event)
		assert.Equal(t, crypto.Keccak256Hash([]byte(sig)), ev.ID, event)
	}
	assert.Equal(t, 2, listingTopic[frontABI.Events["AssetModuleSet"].ID], "AssetModuleSet names its listing at topic 2")
}

// The offline door address is CREATE2's: EIP-1014's example 5 (deployer 0xdeadbeef, salt 0xcafebabe, creation code
// 0xdeadbeef), the listing id as the salt. The fork test checks it against a deployed factory's doorOf.
func TestDoorOfIsCreate2OfTheListingId(t *testing.T) {
	f := Front{DoorFactory: "0x00000000000000000000000000000000deadbeef"}
	assert.Equal(t, "0x60f3f640a8508fc6a86d45df051962668e1e8ac7",
		doorOf(f, crypto.Keccak256Hash(common.FromHex("0xdeadbeef")), 0xcafebabe))
}

// The topics are the contracts' own: DeskPush as the cell logs it (log1 in its assembly), PoolFill as the front logs
// it on the fork.
func TestEventTopics(t *testing.T) {
	assert.Equal(t, common.HexToHash("0x5f51a2679791c14504a0315e6dd07f842f3b15cc7cea98909f754edea4056eec"), topicDeskPush)
	assert.Equal(t, common.HexToHash("0x9375a6f96e6b8f213540246148c2554d750c4e06a2a0d1a93584ed6f11c66366"),
		frontABI.Events["PoolFill"].ID)
	assert.Equal(t, common.HexToHash("0x1eeaa4acf3c225a4033105c2647625dbb298dec93b14e16253c4231e26c02b1d"), topicSwapped)
	assert.Equal(t, crypto.Keccak256Hash([]byte("Posted(uint256)")), topicPosted, "a stored price lane's post")
}

// On a storage chain (Base), EventParser.learn learns nothing of a front of another lane kind, and requires
// deskCellOf(desk) to match the CREATE2 child under the front's desk code hash rather than mapping arbitrary addresses.
func TestEventParserValidatesLaneKindAndCreate2OnStorageChain(t *testing.T) {
	t.Run("a builder front refused on storage chain", func(t *testing.T) {
		chain := testChain()
		chain.cellHash, chain.laneKind = testCellHash, 0 // Ethereum's build
		chain.listings[1].view.Desk = 7
		n := chain.node(t, 900)
		p := NewPoolFactory(testConfig(), n.client())
		push := types.Log{Address: cellOf(7), Topics: []common.Hash{cellABI.Events["DeskPush"].ID}}
		got, err := p.Decode(context.Background(), []types.Log{push})
		require.NoError(t, err)
		assert.Empty(t, got, "a front of Ethereum's lane kind must not be learned on a storage chain")
	})

	t.Run("non-CREATE2 deskCellOf ignored on storage chain", func(t *testing.T) {
		chain := testChain()
		chain.cellHash = testStorageCellHash
		chain.listings[1].view.Desk = 7
		spoof := common.HexToAddress("0x000000000000000000000000000000000000beef")
		chain.cells = map[uint32]common.Address{7: spoof}
		n := chain.node(t, 900)
		p := NewPoolFactory(testConfig(), n.client())
		push := types.Log{Address: spoof, Topics: []common.Hash{cellABI.Events["DeskPush"].ID}}
		got, err := p.Decode(context.Background(), []types.Log{push})
		require.NoError(t, err)
		assert.Empty(t, got, "non-CREATE2 deskCellOf must not be mapped on storage chain")
	})
}

// A multicall that answers another number of results than it was asked calls, which the client returns with no error and
// no results, fails the poll or the learning it is of, and the service lives.
func TestAShortMulticallAnswerIsAnError(t *testing.T) {
	stopped := types.Log{Address: testFront, Topics: []common.Hash{frontABI.Events["DeskStopped"].ID, id(testDesk)}}
	for name, sel := range map[string][]byte{
		"the front's words": slotsABI.Methods["extSloads"].ID,
		"the listings":      factoryABI.Methods["doorOf"].ID,
		"the doors":         doorABI.Methods["LISTING"].ID,
		"the desks":         frontABI.Methods["deskCellOf"].ID,
	} {
		t.Run(name, func(t *testing.T) {
			n := trackedChain().node(t, 1234)
			n.shortIf = sel
			u, err := NewPoolsListUpdater(testConfig(), n.client())
			require.NoError(t, err)
			require.NotPanics(t, func() {
				pools, _, err := u.GetNewPools(context.Background(), nil)
				if name != "the desks" {
					assert.Error(t, err)
					assert.Empty(t, pools)
				}
			})
			require.NotPanics(t, func() {
				_, err := NewPoolFactory(testConfig(), n.client()).Decode(context.Background(), []types.Log{stopped})
				assert.NoError(t, err)
			})
		})
	}
}
