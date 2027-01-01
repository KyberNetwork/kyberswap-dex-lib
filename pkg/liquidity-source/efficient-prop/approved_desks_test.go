package efficientprop

import (
	"context"
	"fmt"
	"math/big"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/test"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/valueobject"
)

// deskListServer is an https server answering a desk list: body where set, else the list of chain, updatedAt and
// desks, with status (200 where 0), each answer after delay.
type deskListServer struct {
	*httptest.Server
	mu        sync.Mutex
	delay     time.Duration
	chain     uint64
	updatedAt uint64
	desks     []common.Address
	status    int
	body      string
	hits      int
}

func newDeskListServer(t *testing.T, chain uint64, desks ...common.Address) *deskListServer {
	s := &deskListServer{chain: chain, updatedAt: 1, desks: desks}
	s.Server = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		s.mu.Lock()
		defer s.mu.Unlock()
		s.hits++
		time.Sleep(s.delay)
		if s.status != 0 {
			if s.status == http.StatusServiceUnavailable {
				w.Header().Set("Retry-After", "30")
			}
			w.WriteHeader(s.status)
			return
		}
		if s.body != "" {
			_, _ = w.Write([]byte(s.body))
			return
		}
		quoted := make([]string, len(s.desks))
		for i, d := range s.desks {
			quoted[i] = `"` + hexutil.Encode(d[:]) + `"`
		}
		_, _ = fmt.Fprintf(w, `{"chainId":%d,"updatedAt":%d,"desks":[%s]}`, s.chain, s.updatedAt,
			strings.Join(quoted, ","))
	}))
	t.Cleanup(s.Close)
	return s
}

// set changes what the server answers, under its lock.
func (s *deskListServer) set(f func(s *deskListServer)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	f(s)
}

// gateOf is the maker gate of a config naming static and, where srv is set, its url, on a clock the test moves.
func gateOf(srv *deskListServer, clock *time.Time, static ...common.Address) *approvedDesks {
	cfg := &Config{ChainID: valueobject.ChainIDEthereum}
	for _, a := range static {
		cfg.ApprovedDesks = append(cfg.ApprovedDesks, hexutil.Encode(a[:]))
	}
	if srv != nil {
		cfg.ApprovedDesksURL = srv.URL
	}
	d := newApprovedDesks(cfg)
	d.now = func() time.Time { return *clock }
	d.warn = func(error) {}
	d.spawn = func(f func()) { f() }
	if srv != nil {
		d.client = srv.Client()
	}
	return d
}

var (
	deskA = common.HexToAddress("0x00000000000000000000000000000000000000a1")
	deskB = common.HexToAddress("0x00000000000000000000000000000000000000b2")
	deskC = common.HexToAddress("0x00000000000000000000000000000000000000c3")
)

// With no url the static set rules, and an empty one approves nothing.
func TestApprovedDesksStaticSet(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	ctx := context.Background()
	none := gateOf(nil, &now)
	assert.False(t, none.approved(ctx, deskA), "nothing is approved by default")
	d := gateOf(nil, &now, deskA)
	assert.True(t, d.approved(ctx, deskA))
	assert.False(t, d.approved(ctx, deskB))
	assert.False(t, d.approved(ctx, common.Address{}))
}

// A fetched list rules while it is fresh: a desk it names is approved though the static set does not name it, and a
// desk of the static set it leaves out is not. Once the list is stale and the url fails, the static set rules, less
// the desks the list had left out: the failure brings no desk in.
func TestApprovedDesksStaleListFallsBackToTheStaticSet(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	ctx := context.Background()
	srv := newDeskListServer(t, 1, deskA, deskB)
	d := gateOf(srv, &now, deskA, deskC)
	assert.True(t, d.approved(ctx, deskA))
	assert.True(t, d.approved(ctx, deskB), "the list names it")
	assert.False(t, d.approved(ctx, deskC), "the fresh list leaves it out")

	// the url fails from here on: the held list rules to its max age
	srv.set(func(s *deskListServer) { s.status = http.StatusInternalServerError })
	now = now.Add(defaultDeskListMaxAge)
	assert.True(t, d.approved(ctx, deskB), "held to its max age")
	now = now.Add(time.Second)
	assert.True(t, d.approved(ctx, deskA), "the static set's, and the list named it")
	assert.False(t, d.approved(ctx, deskB), "the list's alone: gone once the list is stale")
	assert.False(t, d.approved(ctx, deskC), "the list had dropped it: a failing url does not bring it back")

	// a url that never answered: the static set
	down := newDeskListServer(t, 1)
	down.set(func(s *deskListServer) { s.status = http.StatusBadGateway })
	d = gateOf(down, &now, deskA)
	assert.True(t, d.approved(ctx, deskA))
	assert.False(t, d.approved(ctx, deskB))
}

// The list is fetched every deskListEvery at most, and a desk it drops is approved no more from that fetch on.
func TestApprovedDesksRevokedDeskDropsWithinOneFetch(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	ctx := context.Background()
	srv := newDeskListServer(t, 1, deskA, deskB)
	d := gateOf(srv, &now, deskA, deskB)
	require.True(t, d.approved(ctx, deskB))
	srv.set(func(s *deskListServer) { s.desks, s.updatedAt = []common.Address{deskA}, 2 })
	now = now.Add(deskListEvery - time.Second)
	assert.True(t, d.approved(ctx, deskB), "no fetch is due yet")
	assert.Equal(t, 1, srv.hits)
	now = now.Add(time.Second)
	assert.False(t, d.approved(ctx, deskB), "dropped by the next fetch")
	assert.True(t, d.approved(ctx, deskA))
	assert.Equal(t, 2, srv.hits)
	// an empty list approves nothing
	srv.set(func(s *deskListServer) { s.desks, s.updatedAt = nil, 3 })
	now = now.Add(deskListEvery)
	assert.False(t, d.approved(ctx, deskA))
}

// A list is refused whole, and the one held stands, where it names another chain, is too long, names a bad address, no
// desks or no updatedAt.
func TestApprovedDesksRefusesABadList(t *testing.T) {
	ctx := context.Background()
	for name, bad := range map[string]func(s *deskListServer){
		"another chain": func(s *deskListServer) { s.chain, s.updatedAt = 56, 5 },
		"too long": func(s *deskListServer) {
			s.body = `{"chainId":1,"updatedAt":5,"desks":[],"pad":"` + strings.Repeat("x", maxDeskListBytes) + `"}`
		},
		"a bad address": func(s *deskListServer) {
			s.body = `{"chainId":1,"updatedAt":5,"desks":["0x00000000000000000000000000000000000000b2","0x12"]}`
		},
		"no updatedAt": func(s *deskListServer) { s.body = `{"chainId":1,"desks":["` + hexutil.Encode(deskB[:]) + `"]}` },
		"no desks":     func(s *deskListServer) { s.body = `{"chainId":1,"updatedAt":5}` },
		"null desks":   func(s *deskListServer) { s.body = `{"chainId":1,"updatedAt":5,"desks":null}` },
		"not json":     func(s *deskListServer) { s.body = "<html>" },
	} {
		now := time.Unix(1_800_000_000, 0)
		srv := newDeskListServer(t, 1, deskA)
		srv.set(func(s *deskListServer) { s.updatedAt = 2 })
		d := gateOf(srv, &now)
		var warned int
		d.warn = func(error) { warned++ }
		require.True(t, d.approved(ctx, deskA), name)
		srv.set(bad)
		now = now.Add(deskListEvery)
		assert.False(t, d.approved(ctx, deskB), "%s: the bad list's desk", name)
		assert.True(t, d.approved(ctx, deskA), "%s: the held list stands", name)
		assert.Equal(t, 1, warned, name)
	}
}

// A mistaken list is taken back by the list before it, served again with the stamp it had.
func TestApprovedDesksTakesAnOlderList(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	ctx := context.Background()
	srv := newDeskListServer(t, 1, deskA)
	d := gateOf(srv, &now)
	var warned int
	d.warn = func(error) { warned++ }
	for _, c := range []struct {
		updatedAt uint64
		desks     []common.Address
	}{{5, []common.Address{deskA}}, {6, []common.Address{deskA, deskB}}, {5, []common.Address{deskA}}} {
		srv.set(func(s *deskListServer) { s.desks, s.updatedAt = c.desks, c.updatedAt })
		now = now.Add(deskListEvery)
		assert.True(t, d.approved(ctx, deskA))
		assert.Equal(t, len(c.desks) == 2, d.approved(ctx, deskB), "the list stamped %d", c.updatedAt)
	}
	assert.Zero(t, warned)
}

// A list stamped more than a minute ahead of the clock (in milliseconds, or by a server whose clock is ahead) is refused.
func TestApprovedDesksRefusesAListStampedAhead(t *testing.T) {
	ctx := context.Background()
	now := time.Unix(1_800_000_000, 0)
	srv := newDeskListServer(t, 1, deskA, deskB)
	srv.set(func(s *deskListServer) { s.updatedAt = uint64(now.UnixMilli()) })
	d := gateOf(srv, &now, deskA)
	var warned int
	d.warn = func(error) { warned++ }
	assert.False(t, d.approved(ctx, deskB), "the desk only the refused list names")
	assert.True(t, d.approved(ctx, deskA), "the static set rules")
	assert.Equal(t, 1, warned)

	// the server mends its stamp, a minute ahead at most, and drops deskA for deskC
	srv.set(func(s *deskListServer) {
		s.desks, s.updatedAt = []common.Address{deskC}, uint64(now.Add(deskListEvery+time.Minute).Unix())
	})
	now = now.Add(deskListEvery)
	assert.False(t, d.approved(ctx, deskA), "revoked")
	assert.True(t, d.approved(ctx, deskC), "added")
}

// The list's answer may carry fields this source does not read (the api's version and bundleSha256): they are ignored,
// and the list is taken.
func TestApprovedDesksIgnoresUnknownFields(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	srv := newDeskListServer(t, 1)
	srv.set(func(s *deskListServer) {
		s.body = `{"chainId":1,"updatedAt":1800000000,"version":7,"bundleSha256":"0x` + strings.Repeat("ab", 32) +
			`","desks":["` + hexutil.Encode(deskB[:]) + `"],"next":{"any":[1,2]}}`
	})
	d := gateOf(srv, &now)
	var warned int
	d.warn = func(error) { warned++ }
	assert.True(t, d.approved(context.Background(), deskB))
	assert.Zero(t, warned)
}

// An address of the list is taken in lower case and checksummed alike.
func TestApprovedDesksParsesLowerCaseAndChecksummedAddresses(t *testing.T) {
	const checksummed = "0x7B5E145257eCb84Aa35c748b9941df564750a1d0"
	desk := common.HexToAddress(checksummed)
	require.NotEqual(t, checksummed, strings.ToLower(checksummed))
	for name, written := range map[string]string{"checksummed": checksummed, "lower case": strings.ToLower(checksummed)} {
		now := time.Unix(1_800_000_000, 0)
		srv := newDeskListServer(t, 1)
		srv.set(func(s *deskListServer) { s.body = `{"chainId":1,"updatedAt":1,"desks":["` + written + `"]}` })
		d := gateOf(srv, &now)
		assert.True(t, d.approved(context.Background(), desk), name)
		assert.False(t, d.approved(context.Background(), deskA), name)
	}
}

// A 503 (the api with no valid source, answering Retry-After) is a failed fetch like any other status than 200: with
// no list held the config's set rules, and with one held it stands to its max age and the config's set then rules,
// less the desks it had left out. The failure approves no desk the config does not name.
func TestApprovedDesksA503IsAFailedFetch(t *testing.T) {
	ctx := context.Background()
	for _, status := range []int{http.StatusServiceUnavailable, http.StatusNoContent, http.StatusNotFound} {
		now := time.Unix(1_800_000_000, 0)
		srv := newDeskListServer(t, 1)
		srv.set(func(s *deskListServer) { s.status = status })
		d := gateOf(srv, &now, deskA)
		var warned int
		d.warn = func(error) { warned++ }
		assert.True(t, d.approved(ctx, deskA), "%d: the config's set rules", status)
		assert.False(t, d.approved(ctx, deskB), "%d: no desk the config does not name", status)
		assert.Equal(t, 1, warned, "%d: the failed fetch is reported once a fetch", status)

		// the api answers a list, then fails again
		srv.set(func(s *deskListServer) { s.status, s.desks, s.updatedAt = 0, []common.Address{deskB}, 2 })
		now = now.Add(deskListEvery)
		assert.True(t, d.approved(ctx, deskB), "%d: the list names it", status)
		assert.False(t, d.approved(ctx, deskA), "%d: the list leaves it out", status)
		srv.set(func(s *deskListServer) { s.status = status })
		now = now.Add(deskListEvery)
		assert.True(t, d.approved(ctx, deskB), "%d: the held list stands while it is fresh", status)
		now = now.Add(defaultDeskListMaxAge)
		assert.False(t, d.approved(ctx, deskB), "%d: the list's alone, gone once it is stale", status)
		assert.False(t, d.approved(ctx, deskA), "%d: the list had left it out", status)
	}
}

// A 200 answer whose desks are empty is a list, and it approves nobody: not the config's desks while it is fresh, and
// not once it is stale either, since the last list left them out.
func TestApprovedDesksAnEmptyListApprovesNobody(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	ctx := context.Background()
	srv := newDeskListServer(t, 1)
	srv.set(func(s *deskListServer) { s.body = `{"chainId":1,"updatedAt":1,"desks":[]}` })
	d := gateOf(srv, &now, deskA)
	var warned int
	d.warn = func(error) { warned++ }
	assert.False(t, d.approved(ctx, deskA), "the empty list rules")
	assert.Zero(t, warned, "an empty list is no bad list")
	srv.set(func(s *deskListServer) { s.status = http.StatusServiceUnavailable })
	now = now.Add(defaultDeskListMaxAge + time.Second)
	assert.False(t, d.approved(ctx, deskA), "the last list left it out")
}

// The url is https or the config is refused, and a list never comes over plain http.
func TestApprovedDesksURLIsHTTPS(t *testing.T) {
	cfg := testConfig()
	cfg.ApprovedDesksURL = "http://desks.example/list"
	assert.ErrorIs(t, cfg.validate(), ErrInvalidConfig)
	cfg.ApprovedDesksURL = "https://desks.example/list"
	assert.NoError(t, cfg.validate())
	cfg.ApprovedDesks = []string{"0x12"}
	assert.ErrorIs(t, cfg.validate(), ErrInvalidConfig)

	plain := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = fmt.Fprintf(w, `{"chainId":1,"updatedAt":1,"desks":["%s"]}`, hexutil.Encode(deskB[:]))
	}))
	defer plain.Close()
	now := time.Unix(1_800_000_000, 0)
	d := gateOf(nil, &now)
	d.url = plain.URL
	assert.False(t, d.approved(context.Background(), deskB))
}

// A listing is listed and quoted only where its desk's contract is approved: not under a config that approves none,
// not where it approves another desk, and never a listing bound to no desk. On a chain read at the head and on a
// builder chain.
func TestOnlyAnApprovedDesksListingIsListedAndQuoted(t *testing.T) {
	ctx := context.Background()
	other := cellOf(9)
	quoted := func(p entity.Pool) bool {
		e := extraOf(t, p)
		return len(e.Ladders[0])+len(e.Ladders[1]) > 0
	}

	// read at the head
	chain := trackedChain()
	n := chain.node(t, 1234)
	p := listed(t, n)
	require.True(t, quoted(track(t, n, p)), "its desk is approved")
	for name, desks := range map[string][]string{"none approved": nil, "another desk": {hexutil.Encode(other[:])}} {
		cfg := testConfig()
		cfg.ApprovedDesks = desks
		u, err := NewPoolsListUpdater(cfg, n.client())
		require.NoError(t, err)
		pools, _, err := u.GetNewPools(ctx, nil)
		require.NoError(t, err)
		assert.Empty(t, pools, name)
		tr, err := NewPoolTracker(cfg, n.client())
		require.NoError(t, err)
		got, err := tr.GetNewPoolState(ctx, p, pool.GetNewPoolStateParams{})
		require.NoError(t, err)
		assert.False(t, quoted(got), name)
	}
	chain.listings[1].view.Desk = 0
	assert.False(t, quoted(track(t, chain.node(t, 1234), p)), "a listing bound to no desk")

	// a builder chain
	eth := ethChain()
	en := builderNode(t, eth, 1234)
	srv := newStateServer(t)
	srv.set(slotAfter(en.time), 1235, map[common.Address]*big.Int{testCellA: deskSlot0(1235, false)})
	cfg := ethConfig(srv.URL)
	ep := ethListed(t, en, cfg)
	require.True(t, quoted(ethTrack(t, en, cfg, ep)), "its desk is approved")
	for name, desks := range map[string][]string{"none approved": nil, "another desk": {hexutil.Encode(other[:])}} {
		cfg := ethConfig(srv.URL)
		cfg.ApprovedDesks = desks
		u, err := NewPoolsListUpdater(cfg, en.client())
		require.NoError(t, err)
		pools, _, err := u.GetNewPools(ctx, nil)
		require.NoError(t, err)
		assert.Empty(t, pools, name)
		assert.False(t, quoted(ethTrack(t, en, cfg, ep)), name)
	}
}

// A tracker under a desk list url quotes a listing while the list names its desk, and no more from the refresh after
// the fetch that drops it.
func TestTrackerDropsARevokedDeskWithinOneRefresh(t *testing.T) {
	ctx := context.Background()
	chain := trackedChain()
	n := chain.node(t, 1234)
	p := listed(t, n)
	srv := newDeskListServer(t, uint64(valueobject.ChainIDBase), storageCellOf(testDesk))
	cfg := testConfig()
	cfg.ApprovedDesks, cfg.ApprovedDesksURL = nil, srv.URL
	tr, err := NewPoolTracker(cfg, n.client())
	require.NoError(t, err)
	now := time.Now()
	tr.desks.client, tr.desks.now = srv.Client(), func() time.Time { return now }
	tr.desks.spawn = func(f func()) { f() }
	ladders := func() int {
		got, err := tr.GetNewPoolState(ctx, p, pool.GetNewPoolStateParams{})
		require.NoError(t, err)
		e := extraOf(t, got)
		return len(e.Ladders[0]) + len(e.Ladders[1])
	}
	require.NotZero(t, ladders(), "the list names its desk")
	srv.set(func(s *deskListServer) { s.desks, s.updatedAt = nil, 2 })
	now = now.Add(deskListEvery)
	assert.Zero(t, ladders(), "revoked: the next refresh quotes nothing")
}

// A tracker that has read no list yet, as after a restart, judges no desk: its refresh fails, so the state held stands
// to its age limit, and the lister fails too rather than list nothing. The fetch is asked again within seconds, and the
// first list taken rules: a desk it names is quoted, one it leaves out is not.
func TestNoListReadYetLeavesTheStateHeld(t *testing.T) {
	ctx := context.Background()
	for name, named := range map[string]bool{"the first list names the desk": true, "it leaves the desk out": false} {
		t.Run(name, func(t *testing.T) {
			n := trackedChain().node(t, 1234)
			held := track(t, n, listed(t, n))
			require.NotEmpty(t, extraOf(t, held).Ladders[0])
			srv := newDeskListServer(t, uint64(valueobject.ChainIDBase), deskC)
			srv.set(func(s *deskListServer) { s.status = http.StatusServiceUnavailable })
			now := time.Now()
			under := func(d *approvedDesks) {
				d.client, d.now, d.spawn = srv.Client(), func() time.Time { return now }, func(f func()) { f() }
			}
			cfg := testConfig()
			cfg.ApprovedDesks, cfg.ApprovedDesksURL = nil, srv.URL
			tr, err := NewPoolTracker(cfg, n.client())
			require.NoError(t, err)
			under(tr.desks)
			u, err := NewPoolsListUpdater(cfg, n.client())
			require.NoError(t, err)
			under(u.desks)

			got, err := tr.GetNewPoolState(ctx, held, pool.GetNewPoolStateParams{})
			require.ErrorIs(t, err, ErrNoDeskList)
			assert.Equal(t, held, got, "the state held")
			_, meta, err := u.GetNewPools(ctx, []byte(`{"a":["b"]}`))
			require.ErrorIs(t, err, ErrNoDeskList)
			assert.JSONEq(t, `{"a":["b"]}`, string(meta))

			srv.set(func(s *deskListServer) {
				if s.status = 0; named {
					s.desks = []common.Address{storageCellOf(testDesk)}
				}
			})
			now = now.Add(deskListRetry)
			got, err = tr.GetNewPoolState(ctx, held, pool.GetNewPoolStateParams{})
			require.NoError(t, err)
			pools, _, err := u.GetNewPools(ctx, nil)
			require.NoError(t, err)
			e := extraOf(t, got)
			assert.Equal(t, named, len(e.Ladders[0]) > 0)
			assert.Equal(t, !named, e.Idle)
			assert.Equal(t, named, len(pools) > 0)
		})
	}
}

// A desk only the url names is listed at the first poll, and at each poll however far apart they are: the lister waits
// for a list that rules. The wait lifts no gate: where the url fails, the config's own set rules.
func TestListerListsADeskOnlyTheURLNames(t *testing.T) {
	n := trackedChain().node(t, 1234)
	srv := newDeskListServer(t, uint64(valueobject.ChainIDBase), storageCellOf(testDesk))
	srv.set(func(s *deskListServer) { s.delay = 50 * time.Millisecond })
	cfg := testConfig()
	cfg.ApprovedDesks, cfg.ApprovedDesksURL = nil, srv.URL
	u, err := NewPoolsListUpdater(cfg, n.client())
	require.NoError(t, err)
	now := time.Now()
	u.desks.client, u.desks.now = srv.Client(), func() time.Time { return now }
	poll := func() []entity.Pool {
		pools, _, err := u.GetNewPools(context.Background(), nil)
		require.NoError(t, err)
		return pools
	}
	assert.NotEmpty(t, poll(), "the first poll")
	now = now.Add(2 * defaultDeskListMaxAge)
	assert.NotEmpty(t, poll(), "a poll after the list held grew too old")
	srv.set(func(s *deskListServer) { s.status = http.StatusServiceUnavailable })
	now = now.Add(2 * defaultDeskListMaxAge)
	assert.Empty(t, poll(), "the url fails, and the config names no desk")
}

// A url that hangs holds a poll of the lister for one fetch at most, and the config's own set rules it.
func TestListerWaitsForAHangingURLOnceAPoll(t *testing.T) {
	test.SkipCI(t)
	n := trackedChain().node(t, 1234)
	release := make(chan struct{})
	srv := httptest.NewTLSServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { <-release }))
	defer srv.Close()
	defer close(release)
	cfg := testConfig()
	cfg.ApprovedDesksURL = srv.URL
	u, err := NewPoolsListUpdater(cfg, n.client())
	require.NoError(t, err)
	u.desks.client, u.desks.warn = srv.Client(), func(error) {}
	start := time.Now()
	pools, _, err := u.GetNewPools(context.Background(), nil)
	require.NoError(t, err)
	assert.NotEmpty(t, pools)
	assert.Less(t, time.Since(start), 2*deskListTimeout)
}

// A config that names a list url the api does not serve yet (a 404, or a host that hangs) is ruled by its own
// approvedDesks set, and the refresh path never waits for the fetch: approved returns at once, the fetch runs in the
// background, and a hanging host is not asked again while that fetch runs.
func TestApprovedDesksUnservedURLNeverHoldsTheCaller(t *testing.T) {
	ctx := context.Background()
	release := make(chan struct{})
	var hits sync.WaitGroup
	hits.Add(1)
	var once sync.Once
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		once.Do(hits.Done)
		<-release
	}))
	defer srv.Close()
	defer close(release)

	now := time.Unix(1_800_000_000, 0)
	cfg := &Config{ChainID: valueobject.ChainIDEthereum, ApprovedDesks: []string{hexutil.Encode(deskA[:])},
		ApprovedDesksURL: srv.URL}
	d := newApprovedDesks(cfg)
	d.client, d.now, d.warn = srv.Client(), func() time.Time { return now }, func(error) {}

	start := time.Now()
	assert.True(t, d.approved(ctx, deskA), "the config's set rules until a list is accepted")
	assert.False(t, d.approved(ctx, deskB))
	assert.Less(t, time.Since(start), deskListTimeout/2, "the hanging host does not hold the caller")
	hits.Wait()
	now = now.Add(deskListEvery)
	assert.True(t, d.approved(ctx, deskA), "still the config's set, with the first fetch in flight")
	assert.False(t, d.approved(ctx, deskB))
	d.mu.Lock()
	assert.Nil(t, d.listed, "no list accepted")
	d.mu.Unlock()
}

// A failed fetch is logged once a minute at most, however often the list is due.
func TestApprovedDesksLogsAFailedFetchOnceAMinute(t *testing.T) {
	ctx := context.Background()
	now := time.Unix(1_800_000_000, 0)
	srv := newDeskListServer(t, 1)
	srv.set(func(s *deskListServer) { s.status = http.StatusNotFound })
	d := gateOf(srv, &now, deskA)
	var warned int
	d.warn = func(error) { warned++ }
	for k := 0; k < 9; k++ {
		require.True(t, d.approved(ctx, deskA), "the config's set rules")
		now = now.Add(deskListEvery)
	}
	// 9 fetches, at 0, 15, ... 120 s: logged at 0, 60 and 120
	assert.Equal(t, 9, srv.hits)
	assert.Equal(t, 3, warned, "at 0, 60 and 120 s")
	now = now.Add(deskListWarnEvery)
	d.approved(ctx, deskA)
	assert.Equal(t, 4, warned, "a minute after the last")
}
