package efficientprop

import (
	"context"
	"crypto/ecdsa"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"log"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ethereum/go-ethereum/accounts"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/goccy/go-json"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/valueobject"
)

const (
	// testStamp is the stamp of a test server's first list, and where the tests' clocks start.
	testStamp = 1_800_000_000
	// testValidS is how long a test list is valid, seconds: the api's default.
	testValidS = 14 * 86_400
)

// ownerKey signs the test lists and is pinned; secondKey is pinned beside it where a test says so; strangerKey is
// pinned nowhere. Throwaway keys, made for each run.
var ownerKey, secondKey, strangerKey = newTestKey(), newTestKey(), newTestKey()

func newTestKey() *ecdsa.PrivateKey {
	k, err := crypto.GenerateKey()
	if err != nil {
		panic(err)
	}
	return k
}

func addressOf(k *ecdsa.PrivateKey) common.Address { return crypto.PubkeyToAddress(k.PublicKey) }

// testList is a desk list as the api answers it, before it is signed.
type testList struct {
	chain, version, updatedAt, validUntil uint64
	expired                               bool
	desks                                 []common.Address
}

// rows are l's desks as the api writes them: lower case, in order.
func (l testList) rows() []string {
	rows := make([]string, len(l.desks))
	for i, d := range l.desks {
		rows[i] = hexutil.Encode(d[:])
	}
	slices.Sort(rows)
	return rows
}

// textOf is the text the owner signs, made here line by line, apart from the reader's deskListText.
func textOf(chain, version, updatedAt, validUntil uint64, rows []string) string {
	lines := []string{"Efficient approved desks", fmt.Sprintf("chain %d", chain), fmt.Sprintf("version %d", version),
		fmt.Sprintf("updated_at %d", updatedAt), fmt.Sprintf("valid_until %d", validUntil),
		fmt.Sprintf("desks %d", len(rows))}
	for _, r := range rows {
		lines = append(lines, "desk "+r)
	}
	return strings.Join(lines, "\n")
}

// signText is key's EIP-191 personal signature over text: v 27 or 28, lower-case hex.
func signText(key *ecdsa.PrivateKey, text string) string {
	sig, err := crypto.Sign(accounts.TextHash([]byte(text)), key)
	if err != nil {
		panic(err)
	}
	sig[64] += 27
	return hexutil.Encode(sig)
}

// answerOf is l signed by key, its rows as given, as the api answers it: a map a test may edit after signing.
func answerOf(l testList, rows []string, key *ecdsa.PrivateKey) map[string]any {
	desks, expiredDesks := rows, []string{}
	if l.expired {
		desks, expiredDesks = []string{}, rows
	}
	signer := addressOf(key)
	return map[string]any{"chainId": l.chain, "updatedAt": l.updatedAt, "desks": desks, "version": l.version,
		"validUntil": l.validUntil, "expired": l.expired, "expiredDesks": expiredDesks,
		"signer":    hexutil.Encode(signer[:]),
		"signature": signText(key, textOf(l.chain, l.version, l.updatedAt, l.validUntil, rows))}
}

func bodyOf(a map[string]any) string {
	b, err := json.Marshal(a)
	if err != nil {
		panic(err)
	}
	return string(b)
}

// signedBody is l signed by key, as the api answers it.
func signedBody(l testList, key *ecdsa.PrivateKey) string { return bodyOf(answerOf(l, l.rows(), key)) }

// liveList is version v of chain 1's list stamped at, valid testValidS, naming desks.
func liveList(v, at uint64, desks ...common.Address) testList {
	return testList{chain: 1, version: v, updatedAt: at, validUntil: at + testValidS, desks: desks}
}

// deskListServer is an https server answering a desk list: body where set, else list signed by key, with status
// (200 where 0).
type deskListServer struct {
	*httptest.Server
	mu     sync.Mutex
	list   testList
	key    *ecdsa.PrivateKey
	status int
	body   string
	hits   int
}

func newDeskListServer(t *testing.T, chain uint64, desks ...common.Address) *deskListServer {
	s := &deskListServer{list: liveList(1, testStamp, desks...), key: ownerKey}
	s.list.chain = chain
	s.Server = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		s.mu.Lock()
		defer s.mu.Unlock()
		s.hits++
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
		_, _ = w.Write([]byte(signedBody(s.list, s.key)))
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

// renew makes s answer the next version, stamped a second later, naming desks.
func (s *deskListServer) renew(desks ...common.Address) {
	s.list.version++
	s.list.updatedAt++
	s.list.validUntil = s.list.updatedAt + testValidS
	s.list.desks = desks
}

// gateOf is the maker gate of a config naming static and, where srv is set, its url and ownerKey as its signer, on a
// clock the test moves. No fetch is started: the first runs in line at the first approved, on that clock.
func gateOf(srv *deskListServer, clock *time.Time, static ...common.Address) *approvedDesks {
	cfg := &Config{ChainID: valueobject.ChainIDEthereum}
	for _, a := range static {
		cfg.ApprovedDesks = append(cfg.ApprovedDesks, hexutil.Encode(a[:]))
	}
	if srv != nil {
		owner := addressOf(ownerKey)
		cfg.ApprovedDesksURL, cfg.ApprovedDesksSigners = srv.URL, []string{hexutil.Encode(owner[:])}
	}
	d := approvedDesksOf(cfg)
	d.now = func() time.Time { return *clock }
	d.warn = func(deskListFailure, error) {}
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
	now := time.Unix(testStamp, 0)
	ctx := context.Background()
	none := gateOf(nil, &now)
	assert.False(t, none.approved(ctx, deskA), "nothing is approved by default")
	d := gateOf(nil, &now, deskA)
	assert.True(t, d.approved(ctx, deskA))
	assert.False(t, d.approved(ctx, deskB))
	assert.False(t, d.approved(ctx, common.Address{}))
	now = now.Add(365 * 24 * time.Hour)
	assert.True(t, d.approved(ctx, deskA), "a static set never expires")
}

// A fetched list rules while it is fresh: a desk it names is approved though the static set does not name it, and a
// desk of the static set it leaves out is not. Once the list is stale and the url fails, the static set rules, less
// the desks the list had left out: the failure brings no desk in. A url that never answered approves nobody.
func TestApprovedDesksStaleListFallsBackToTheStaticSet(t *testing.T) {
	now := time.Unix(testStamp, 0)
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

	// a url that never answered: nobody, the static set not either
	down := newDeskListServer(t, 1)
	down.set(func(s *deskListServer) { s.status = http.StatusBadGateway })
	d = gateOf(down, &now, deskA)
	assert.False(t, d.approved(ctx, deskA), "no list taken: the static set does not stand in for one")
	assert.False(t, d.approved(ctx, deskB))
}

// The list is fetched every deskListEvery at most, and a desk it drops is approved no more from that fetch on.
func TestApprovedDesksRevokedDeskDropsWithinOneFetch(t *testing.T) {
	now := time.Unix(testStamp, 0)
	ctx := context.Background()
	srv := newDeskListServer(t, 1, deskA, deskB)
	d := gateOf(srv, &now, deskA, deskB)
	require.True(t, d.approved(ctx, deskB))
	srv.set(func(s *deskListServer) { s.renew(deskA) })
	now = now.Add(deskListEvery - time.Second)
	assert.True(t, d.approved(ctx, deskB), "no fetch is due yet")
	assert.Equal(t, 1, srv.hits)
	now = now.Add(time.Second)
	assert.False(t, d.approved(ctx, deskB), "dropped by the next fetch")
	assert.True(t, d.approved(ctx, deskA))
	assert.Equal(t, 2, srv.hits)
	// an empty list approves nothing
	srv.set(func(s *deskListServer) { s.renew() })
	now = now.Add(deskListEvery)
	assert.False(t, d.approved(ctx, deskA))
}

// A list is refused whole, and the one held stands, where it names another chain, is too long, names a bad address or
// no updatedAt, is older than the one held, or is no JSON.
func TestApprovedDesksRefusesABadList(t *testing.T) {
	ctx := context.Background()
	held := liveList(2, testStamp, deskA)
	for name, bad := range map[string]func(s *deskListServer){
		"another chain": func(s *deskListServer) { s.renew(deskB); s.list.chain = 56 },
		"too long": func(s *deskListServer) {
			a := answerOf(liveList(3, testStamp+1, deskB), []string{hexutil.Encode(deskB[:])}, ownerKey)
			a["pad"] = strings.Repeat("x", maxDeskListBytes)
			s.body = bodyOf(a)
		},
		"a bad address": func(s *deskListServer) {
			s.body = bodyOf(answerOf(liveList(3, testStamp+1), []string{hexutil.Encode(deskB[:]), "0x12"}, ownerKey))
		},
		"no updatedAt": func(s *deskListServer) {
			a := answerOf(liveList(3, testStamp+1, deskB), []string{hexutil.Encode(deskB[:])}, ownerKey)
			delete(a, "updatedAt")
			s.body = bodyOf(a)
		},
		"an older list": func(s *deskListServer) { s.list = liveList(1, testStamp-1, deskB) },
		"not json":      func(s *deskListServer) { s.body = "<html>" },
	} {
		kind := failForm
		if name == "an older list" {
			kind = failOrder
		}
		now := time.Unix(testStamp, 0)
		srv := newDeskListServer(t, 1)
		srv.set(func(s *deskListServer) { s.list = held })
		d := gateOf(srv, &now)
		var warned int
		d.warn = func(got deskListFailure, _ error) {
			warned++
			assert.Equal(t, kind, got, name)
		}
		require.True(t, d.approved(ctx, deskA), name)
		srv.set(bad)
		now = now.Add(deskListEvery)
		assert.False(t, d.approved(ctx, deskB), "%s: the bad list's desk", name)
		assert.True(t, d.approved(ctx, deskA), "%s: the held list stands", name)
		assert.Equal(t, 1, warned, name)
	}
}

// The list's answer may carry members this source does not read: they are ignored, and the list is taken.
func TestApprovedDesksIgnoresUnknownFields(t *testing.T) {
	now := time.Unix(testStamp, 0)
	srv := newDeskListServer(t, 1)
	a := answerOf(liveList(1, testStamp, deskB), []string{hexutil.Encode(deskB[:])}, ownerKey)
	a["bundleSha256"], a["next"] = "0x"+strings.Repeat("ab", 32), map[string]any{"any": []int{1, 2}}
	srv.set(func(s *deskListServer) { s.body = bodyOf(a) })
	d := gateOf(srv, &now)
	var warned int
	d.warn = func(deskListFailure, error) { warned++ }
	assert.True(t, d.approved(context.Background(), deskB))
	assert.Zero(t, warned)
}

// A list's desks are in the api's one written form, lower case: a list signed with a checksummed desk is refused.
func TestApprovedDesksTakesLowerCaseDesksOnly(t *testing.T) {
	const checksummed = "0x4f8dd270acE370dE2f6Ac5EBf3230cBE099a0753"
	desk := common.HexToAddress(checksummed)
	for written, taken := range map[string]bool{strings.ToLower(checksummed): true, checksummed: false} {
		now := time.Unix(testStamp, 0)
		srv := newDeskListServer(t, 1)
		srv.set(func(s *deskListServer) {
			s.body = bodyOf(answerOf(liveList(1, testStamp), []string{written}, ownerKey))
		})
		d := gateOf(srv, &now)
		assert.Equal(t, taken, d.approved(context.Background(), desk), written)
		assert.False(t, d.approved(context.Background(), deskA), written)
	}
}

// A 503 (the api with no list to serve, answering Retry-After) is a failed fetch like any other status than 200: with
// no list held nobody is approved, the config's set not either, and with one held it stands to its max age and the
// config's set then rules, less the desks it had left out. The failure approves no desk the config does not name.
func TestApprovedDesksA503IsAFailedFetch(t *testing.T) {
	ctx := context.Background()
	for _, status := range []int{http.StatusServiceUnavailable, http.StatusNoContent, http.StatusNotFound} {
		now := time.Unix(testStamp, 0)
		srv := newDeskListServer(t, 1)
		srv.set(func(s *deskListServer) { s.status = status })
		d := gateOf(srv, &now, deskA)
		var warned int
		d.warn = func(deskListFailure, error) { warned++ }
		assert.False(t, d.approved(ctx, deskA), "%d: no list taken yet: nobody, the config's set not either", status)
		assert.False(t, d.approved(ctx, deskB), "%d: no desk the config does not name", status)
		assert.Equal(t, 1, warned, "%d: the failed fetch is reported once a fetch", status)

		// the api answers a list, then fails again
		srv.set(func(s *deskListServer) { s.status = 0; s.renew(deskB) })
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
	now := time.Unix(testStamp, 0)
	ctx := context.Background()
	srv := newDeskListServer(t, 1)
	d := gateOf(srv, &now, deskA)
	var warned int
	d.warn = func(deskListFailure, error) { warned++ }
	assert.False(t, d.approved(ctx, deskA), "the empty list rules")
	assert.Zero(t, warned, "an empty list is no bad list")
	srv.set(func(s *deskListServer) { s.status = http.StatusServiceUnavailable })
	now = now.Add(defaultDeskListMaxAge + time.Second)
	assert.False(t, d.approved(ctx, deskA), "the last list left it out")
}

// The url is https or the config is refused, and a list never comes over plain http.
func TestApprovedDesksURLIsHTTPS(t *testing.T) {
	owner := addressOf(ownerKey)
	cfg := testConfig()
	cfg.ApprovedDesksURL, cfg.ApprovedDesksSigners = "http://desks.example/list", []string{hexutil.Encode(owner[:])}
	assert.ErrorIs(t, cfg.validate(), ErrInvalidConfig)
	cfg.ApprovedDesksURL = "https://desks.example/list"
	assert.NoError(t, cfg.validate())
	cfg.ApprovedDesks = []string{"0x12"}
	assert.ErrorIs(t, cfg.validate(), ErrInvalidConfig)

	plain := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(signedBody(liveList(1, testStamp, deskB), ownerKey)))
	}))
	defer plain.Close()
	now := time.Unix(testStamp, 0)
	d := gateOf(nil, &now)
	d.url, d.signers = plain.URL, map[common.Address]struct{}{owner: {}}
	assert.False(t, d.approved(context.Background(), deskB))
}

// A url is refused without the owner's signer addresses, and signers without a url; a signer is a non-zero address,
// named once, kept in lower case.
func TestApprovedDesksSignersArePinnedWithTheURL(t *testing.T) {
	owner, second := addressOf(ownerKey), addressOf(secondKey)
	for name, c := range map[string]struct {
		url     string
		signers []string
		err     string
	}{
		"a url without signers": {url: "https://desks.example/list",
			err: "approvedDesksURL is set without approvedDesksSigners"},
		"signers without a url": {signers: []string{hexutil.Encode(owner[:])},
			err: "approvedDesksSigners is set without approvedDesksURL"},
		"a signer that is no address": {url: "https://desks.example/list", signers: []string{"0x12"},
			err: "approvedDesksSigners[0]"},
		"the zero address": {url: "https://desks.example/list", signers: []string{"0x" + strings.Repeat("0", 40)},
			err: "approvedDesksSigners[0]"},
		"a signer named twice": {url: "https://desks.example/list",
			signers: []string{owner.Hex(), hexutil.Encode(owner[:])}, err: "approvedDesksSigners[1] names"},
		"two signers":        {url: "https://desks.example/list", signers: []string{owner.Hex(), second.Hex()}},
		"no url, no signers": {},
	} {
		cfg := testConfig()
		cfg.ApprovedDesksURL, cfg.ApprovedDesksSigners = c.url, c.signers
		err := cfg.validate()
		if c.err == "" {
			require.NoError(t, err, name)
			for _, s := range cfg.ApprovedDesksSigners {
				assert.Equal(t, strings.ToLower(s), s, "%s: kept in lower case", name)
			}
			continue
		}
		require.ErrorIs(t, err, ErrInvalidConfig, name)
		assert.Contains(t, err.Error(), c.err, name)
	}
	// both constructors refuse a url without signers
	cfg := testConfig()
	cfg.ApprovedDesksURL = "https://desks.example/list"
	_, err := NewPoolsListUpdater(cfg, nil)
	assert.ErrorIs(t, err, ErrInvalidConfig)
	_, err = NewPoolTracker(cfg, nil)
	assert.ErrorIs(t, err, ErrInvalidConfig)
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
	srv := newDeskListServer(t, uint64(valueobject.ChainIDBase), cellOf(testDesk))
	owner := addressOf(ownerKey)
	cfg := testConfig()
	cfg.ApprovedDesks, cfg.ApprovedDesksURL, cfg.ApprovedDesksSigners = nil, srv.URL, []string{owner.Hex()}
	tr, err := NewPoolTracker(cfg, n.client())
	require.NoError(t, err)
	now := time.Unix(testStamp, 0)
	// the constructor's gate started its first fetch with the default client; this one fetches in line, on the clock
	tr.desks = approvedDesksOf(cfg)
	tr.desks.client, tr.desks.now = srv.Client(), func() time.Time { return now }
	tr.desks.spawn = func(f func()) { f() }
	ladders := func() int {
		got, err := tr.GetNewPoolState(ctx, p, pool.GetNewPoolStateParams{})
		require.NoError(t, err)
		e := extraOf(t, got)
		return len(e.Ladders[0]) + len(e.Ladders[1])
	}
	require.NotZero(t, ladders(), "the list names its desk")
	srv.set(func(s *deskListServer) { s.renew() })
	now = now.Add(deskListEvery)
	assert.Zero(t, ladders(), "revoked: the next refresh quotes nothing")
}

// A config that names a list url the api does not serve yet (a 404, or a host that hangs) approves nobody, its own
// approvedDesks set not either, and the refresh path never waits for the fetch: approved returns at once, the fetch
// runs in the background, and a hanging host is not asked again while that fetch runs.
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

	now := time.Unix(testStamp, 0)
	owner := addressOf(ownerKey)
	cfg := &Config{ChainID: valueobject.ChainIDEthereum, ApprovedDesks: []string{hexutil.Encode(deskA[:])},
		ApprovedDesksURL: srv.URL, ApprovedDesksSigners: []string{owner.Hex()}}
	d := approvedDesksOf(cfg)
	d.client, d.now, d.warn = srv.Client(), func() time.Time { return now }, func(deskListFailure, error) {}

	start := time.Now()
	d.refresh() // the first fetch, as newApprovedDesks starts it
	assert.False(t, d.approved(ctx, deskA), "nobody until a list is taken")
	assert.False(t, d.approved(ctx, deskB))
	assert.Less(t, time.Since(start), deskListTimeout/2, "the hanging host does not hold the caller")
	hits.Wait()
	now = now.Add(deskListEvery)
	assert.False(t, d.approved(ctx, deskA), "still nobody, with the first fetch in flight")
	assert.False(t, d.approved(ctx, deskB))
	d.mu.Lock()
	assert.Nil(t, d.held, "no list taken")
	d.mu.Unlock()
}

// A failed fetch is logged once a minute at most, however often the list is due.
func TestApprovedDesksLogsAFailedFetchOnceAMinute(t *testing.T) {
	ctx := context.Background()
	now := time.Unix(testStamp, 0)
	srv := newDeskListServer(t, 1)
	srv.set(func(s *deskListServer) { s.status = http.StatusNotFound })
	d := gateOf(srv, &now, deskA)
	var warned int
	d.warn = func(deskListFailure, error) { warned++ }
	for k := 0; k < 9; k++ {
		require.False(t, d.approved(ctx, deskA), "no list taken: nobody")
		now = now.Add(deskListEvery)
	}
	// 9 fetches, at 0, 15, ... 120 s: logged at 0, 60 and 120
	assert.Equal(t, 9, srv.hits)
	assert.Equal(t, 3, warned, "at 0, 60 and 120 s")
	now = now.Add(deskListWarnEvery)
	d.approved(ctx, deskA)
	assert.Equal(t, 4, warned, "a minute after the last")
}

// Each kind of failure is logged on a gate of its own (REVIEW.v6 ADR6-01): one of each at one instant is a line each;
// the same again within the minute, none; a minute on, a line each again; and at the held list's validUntil its expiry
// is a line of its own beside the fetch that failed. The signature line names the address recovered, never the
// signature or the body.
func TestApprovedDesksLogsEachKindOnItsOwnGate(t *testing.T) {
	ctx := context.Background()
	now := time.Unix(testStamp, 0)
	srv := newDeskListServer(t, 1)
	held := liveList(2, testStamp, deskA)
	srv.set(func(s *deskListServer) { s.list = held })
	d := gateOf(srv, &now)
	var kinds []deskListFailure
	var lines []string
	d.warn = func(kind deskListFailure, err error) {
		kinds, lines = append(kinds, kind), append(lines, err.Error())
	}
	require.True(t, d.approved(ctx, deskA))
	flagged := held
	flagged.expired = true
	forged := signedBody(liveList(3, testStamp+1, deskA, deskB), strangerKey)
	var forgedAnswer deskListAnswer
	require.NoError(t, json.Unmarshal([]byte(forged), &forgedAnswer))
	answers := []func(s *deskListServer){
		func(s *deskListServer) { s.status = http.StatusServiceUnavailable },
		func(s *deskListServer) { s.body = "<html>" },
		func(s *deskListServer) { s.body = forged },
		func(s *deskListServer) { s.body = signedBody(liveList(1, testStamp-1, deskB), ownerKey) },
		func(s *deskListServer) {
			s.body = signedBody(liveList(3, unixOf(now)+deskListAheadS+1, deskB), ownerKey)
		},
		func(s *deskListServer) { s.body = signedBody(flagged, ownerKey) },
	}
	round := func() []deskListFailure {
		kinds, lines = nil, nil
		for _, answer := range answers {
			srv.set(func(s *deskListServer) {
				s.status, s.body = 0, ""
				answer(s)
			})
			d.fetchAndHold()
		}
		return kinds
	}
	each := []deskListFailure{failFetch, failForm, failSignature, failOrder, failAhead, failEarlyFlag}
	assert.Equal(t, each, round(), "one line each kind")
	stranger := addressOf(strangerKey)
	assert.Equal(t, fmt.Sprintf("the list is signed by %s, which is not one of approvedDesksSigners",
		hexutil.Encode(stranger[:])), lines[2], "the signature line names the signer recovered")
	for _, line := range lines {
		assert.NotContains(t, line, forgedAnswer.Signature[2:], "no line holds a signature")
		assert.NotContains(t, line, "<html>", "no line holds a body")
	}
	assert.Equal(t, "the list is not JSON (at byte 1)", lines[1], "the form line: where, not what")
	digits := strings.Repeat("9", 400)
	for body, want := range map[string]string{
		`{"chainId":1.` + digits + `}`: "the list's chainId is not a uint64",
		`{"chainId":` + digits + `}`:   "the list's chainId is not a uint64",
		`{"desks":"` + digits + `"}`:   "the list's desks is not a []string",
		`{"chainId":1,` + digits:       "the list is not JSON",
	} {
		srv.set(func(s *deskListServer) { s.status, s.body = 0, body })
		_, err := d.fetch(context.Background())
		require.Error(t, err)
		assert.Equal(t, failForm, failureOf(err), want)
		assert.Contains(t, err.Error(), want)
		assert.NotContains(t, err.Error(), digits[:40], "%s: no line quotes the body", want)
	}
	srv.set(func(s *deskListServer) { s.body = "" })
	now = now.Add(deskListWarnEvery - time.Second)
	assert.Empty(t, round(), "each kind again within the minute: none")
	now = now.Add(time.Second)
	assert.Equal(t, each, round(), "a minute on: one line each kind again")
	d.mu.Lock()
	assert.Equal(t, held.version, d.held.version, "the held list stands through all of them")
	d.mu.Unlock()
	now = time.Unix(int64(held.validUntil), 0)
	kinds = nil
	srv.set(func(s *deskListServer) { s.status, s.body = http.StatusServiceUnavailable, "" })
	d.fetchAndHold()
	assert.Equal(t, []deskListFailure{failFetch, failHeldExpired}, kinds, "the expiry beside the failed fetch")
	t.Logf("kinds %v; the last round's lines, then at validUntil: %q", each, lines)
}

// The review's case K4 (REVIEW.v6 ADR6-01, review-scratch/r6x-go/r6x_kyber_test.go): ten minutes of reads every 15 s,
// a 503 at each minute's due instant and a list a stranger signed at every other read. With one gate for every
// failure, the 30 forgeries were never logged: the 503s took all ten lines. With a gate each kind, the stranger is
// named once a minute beside them. The first forgery read, stamped over 60 s ahead of the clock then, is refused for
// that, a line of its own.
func TestApprovedDesksReviewR6WarnGate(t *testing.T) {
	const S = uint64(1_793_900_000)
	d1 := common.HexToAddress("0x00000000000000000000000000000000ce110001")
	evil := common.HexToAddress("0x000000000000000000000000000000000000e111")
	var now time.Time
	srv := newDeskListServer(t, 1)
	now = time.Unix(int64(S+100), 0)
	d := gateOf(srv, &now, d1)
	type line struct {
		kind deskListFailure
		text string
	}
	var logged []line
	d.warn = func(kind deskListFailure, err error) { logged = append(logged, line{kind, err.Error()}) }
	srv.set(func(s *deskListServer) { s.body = signedBody(liveList(1, S, d1), ownerKey) })
	d.refresh()
	forged := signedBody(liveList(2, S+200, d1, evil), strangerKey)
	stranger := addressOf(strangerKey)
	named := fmt.Sprintf("the list is signed by %s, which is not one of approvedDesksSigners", hexutil.Encode(stranger[:]))
	forgeries := 0
	for k := 1; k <= 40; k++ {
		now = now.Add(deskListEvery)
		if k%4 == 1 {
			srv.set(func(s *deskListServer) { s.status, s.body = http.StatusServiceUnavailable, "" })
		} else {
			srv.set(func(s *deskListServer) { s.status, s.body = 0, forged })
			forgeries++
		}
		d.refresh()
		require.False(t, d.approved(context.Background(), evil), "read %d", k)
	}
	count := map[deskListFailure]int{}
	for _, l := range logged {
		count[l.kind]++
		switch l.kind {
		case failFetch:
			assert.Equal(t, "status 503", l.text)
		case failSignature:
			assert.Equal(t, named, l.text)
		case failAhead:
			assert.Contains(t, l.text, "ahead of the clock")
		default:
			t.Errorf("a line of kind %s: %s", l.kind, l.text)
		}
	}
	t.Logf("10 min: %d forged answers signed by a stranger, %d lines: %d status 503, %d naming the stranger "+
		"(%s), %d ahead", forgeries, len(logged), count[failFetch], count[failSignature], hexutil.Encode(stranger[:]),
		count[failAhead])
	assert.Equal(t, 30, forgeries)
	assert.Equal(t, 10, count[failFetch], "the 503s, once a minute")
	assert.Equal(t, 10, count[failSignature], "the stranger named once a minute")
	assert.Equal(t, 1, count[failAhead], "the first forgery read, stamped over 60 s ahead then")
}

// The review's cases K1, K2 and K5 (REVIEW.v4.md ADR4-01, review-scratch/r4-go/r4_kyber_test.go), with the static set
// {desk1, desk7}: what this reader now does with each.
func TestApprovedDesksReviewR4(t *testing.T) {
	ctx := context.Background()
	d1, d7 := common.HexToAddress("0x00000000000000000000000000000000ce110001"),
		common.HexToAddress("0x00000000000000000000000000000000ce110007")
	evil := common.HexToAddress("0x000000000000000000000000000000000000e111")
	const S = uint64(1_793_900_000)
	until := S + 14*86_400
	var now time.Time
	step := func(d *approvedDesks, srv *deskListServer, status int, body string, by time.Duration) {
		srv.set(func(s *deskListServer) { s.status, s.body = status, body })
		now = now.Add(by)
		d.refresh()
	}
	type seen struct{ d1, d7, evil bool }
	show := func(label string, d *approvedDesks) seen {
		s := seen{d.approved(ctx, d1), d.approved(ctx, d7), d.approved(ctx, evil)}
		d.mu.Lock()
		var v, at uint64
		if d.held != nil {
			v, at = d.held.version, d.held.updatedAt
		}
		d.mu.Unlock()
		t.Logf("%-62s held v%d %d | desk1 %v desk7 %v evil %v", label, v, at, s.d1, s.d7, s.evil)
		return s
	}
	v1 := liveList(1, S, d1, d7)
	v1.validUntil = until
	expired := v1
	expired.expired = true
	start := func() (*approvedDesks, *deskListServer) {
		srv := newDeskListServer(t, 1)
		now = time.Unix(int64(S)+100, 0)
		d := gateOf(srv, &now, d1, d7)
		step(d, srv, 0, signedBody(v1, ownerKey), 0)
		require.Equal(t, seen{true, true, false}, show("v1 live", d))
		return d, srv
	}

	// K2: the same list answered expired, then live again under its stamp. Before validUntil by this reader's clock
	// an answer flagged expired is refused (the flag is not signed, REVIEW.v5 ADR5-01) and the owner's list holds; at
	// and past it, the flagged answer is taken, and nothing brings the list's desks back, whatever is answered.
	d, srv := start()
	step(d, srv, 0, signedBody(expired, ownerKey), deskListEvery)
	assert.Equal(t, seen{true, true, false}, show("K2 v1 answered expired, equal stamp: refused", d))
	now = now.Add(11 * time.Minute)
	assert.Equal(t, seen{true, true, false}, show("K2 +11 min past maxAge (static ∩ v1)", d))
	step(d, srv, 0, signedBody(v1, ownerKey), deskListEvery)
	assert.Equal(t, seen{true, true, false}, show("K2 v1 live again, equal stamp, before validUntil", d))
	now = time.Unix(int64(until)-1, 0)
	step(d, srv, 0, signedBody(expired, ownerKey), deskListEvery)
	assert.Equal(t, seen{}, show("K2 v1 answered expired at validUntil - 1 s + 15 s: taken", d))
	step(d, srv, 0, signedBody(v1, ownerKey), deskListEvery)
	assert.Equal(t, seen{}, show("K2 v1 live again past validUntil (reader's clock)", d))
	now = now.Add(31 * 24 * time.Hour)
	step(d, srv, 0, signedBody(v1, ownerKey), deskListEvery)
	assert.Equal(t, seen{}, show("K2 v1 live again, 31 days on", d))

	// K5: any non-200 after v1 (404 NO_DESK_LIST, 503, a timeout): the static set less what v1 left out, then nobody
	// from v1's validUntil on, however long the url fails.
	d, srv = start()
	step(d, srv, http.StatusNotFound, "", deskListEvery)
	assert.Equal(t, seen{true, true, false}, show("K5 404 after v1", d))
	now = time.Unix(int64(until)-1, 0)
	step(d, srv, http.StatusNotFound, "", 0)
	assert.Equal(t, seen{true, true, false}, show("K5 404, validUntil - 1 s (static ∩ v1)", d))
	now = time.Unix(int64(until), 0)
	assert.Equal(t, seen{}, show("K5 404, at validUntil", d))
	step(d, srv, http.StatusNotFound, "", 31*24*time.Hour-time.Duration(until-S-100)*time.Second)
	assert.Equal(t, seen{}, show("K5 404, 31 days on (v1 expired 17 days ago)", d))

	// K1: a man in the middle. The review's forged body (stamped 2^60, no signature) is refused, as is the owner's
	// list stamped over 60 s ahead and a list signed by a key nobody pinned; the honest next list is taken after them.
	d, srv = start()
	forged := fmt.Sprintf(`{"chainId":1,"updatedAt":%d,"desks":["%s"],"version":1,"validUntil":%d,"expired":false,`+
		`"expiredDesks":[],"signer":"0x01","signature":"0x"}`, uint64(1)<<60, hexutil.Encode(evil[:]), uint64(1)<<61)
	step(d, srv, 0, forged, deskListEvery)
	assert.Equal(t, seen{true, true, false}, show("K1 forged body stamped 2^60: refused", d))
	ahead := liveList(2, unixOf(now)+uint64(deskListEvery/time.Second)+61, evil)
	step(d, srv, 0, signedBody(ahead, ownerKey), deskListEvery)
	assert.Equal(t, seen{true, true, false}, show("K1 owner's list stamped 61 s ahead: refused", d))
	stranger := liveList(2, unixOf(now)+uint64(deskListEvery/time.Second), evil)
	step(d, srv, 0, signedBody(stranger, strangerKey), deskListEvery)
	assert.Equal(t, seen{true, true, false}, show("K1 a stranger's list naming evil: refused", d))
	honest := liveList(2, unixOf(now)+uint64(deskListEvery/time.Second), d1)
	step(d, srv, 0, signedBody(honest, ownerKey), deskListEvery)
	assert.Equal(t, seen{true, false, false}, show("K1 honest v2 after them: taken", d))
	now = now.Add(11 * time.Minute)
	assert.Equal(t, seen{true, false, false}, show("K1 +11 min (static ∩ v2)", d))
}

// The review's round 5 cases (REVIEW.v5.md ADR5-01 and ADR5-02, review-scratch/r5-go/r5_kyber_test.go), with the
// static set {desk1, desk7}: the unsigned expired flag switches no desk off before validUntil by this reader's clock,
// and a reader with a url approves nobody before its first list.
func TestApprovedDesksReviewR5(t *testing.T) {
	ctx := context.Background()
	d1, d7 := common.HexToAddress("0x00000000000000000000000000000000ce110001"),
		common.HexToAddress("0x00000000000000000000000000000000ce110007")
	const S = uint64(1_793_900_000)
	var now time.Time
	srv := newDeskListServer(t, 1)
	step := func(d *approvedDesks, status int, body string, by time.Duration) {
		srv.set(func(s *deskListServer) { s.status, s.body = status, body })
		now = now.Add(by)
		d.refresh()
	}
	type seen struct{ d1, d7 bool }
	show := func(label string, d *approvedDesks) seen {
		s := seen{d.approved(ctx, d1), d.approved(ctx, d7)}
		d.mu.Lock()
		var v, at uint64
		if d.held != nil {
			v, at = d.held.version, d.held.updatedAt
		}
		d.mu.Unlock()
		t.Logf("%-72s held v%d %d | desk1 %v desk7 %v", label, v, at, s.d1, s.d7)
		return s
	}
	v1 := liveList(1, S, d1, d7)
	flagged := v1
	flagged.expired = true
	v2 := liveList(2, S+86_400, d1)

	// ADR5-01: one answer flagged expired (a man in the middle, 13.9 days before validUntil), then the url blocked:
	// the flagged answer is refused, and the owner's list rules as it would under the block alone
	now = time.Unix(int64(S)+100, 0)
	d := gateOf(srv, &now, d1, d7)
	var warned []string
	d.warn = func(_ deskListFailure, err error) { warned = append(warned, err.Error()) }
	step(d, 0, signedBody(v1, ownerKey), 0)
	require.Equal(t, seen{true, true}, show("v1 live", d))
	step(d, 0, signedBody(flagged, ownerKey), deskListEvery)
	assert.Equal(t, seen{true, true}, show("R5-01 v1 answered expired once, 13.9 days early: refused", d))
	assert.Contains(t, warned[len(warned)-1], "answered expired before its validUntil")
	step(d, http.StatusServiceUnavailable, "", time.Hour)
	assert.Equal(t, seen{true, true}, show("R5-01 then 503 for an hour (static ∩ v1)", d))
	step(d, http.StatusServiceUnavailable, "", 10*24*time.Hour)
	assert.Equal(t, seen{true, true}, show("R5-01 then 503 for 10 days (static ∩ v1)", d))
	now = time.Unix(int64(v1.validUntil), 0)
	assert.Equal(t, seen{}, show("R5-01 at v1's validUntil: nobody, by this reader's clock", d))

	// ADR5-01: a restarted reader whose first answer is flagged: refused, so no list is held, and nobody is approved
	// until the honest answer
	now = time.Unix(int64(S)+100, 0)
	d = gateOf(srv, &now, d1, d7)
	step(d, 0, signedBody(flagged, ownerKey), 0)
	assert.Equal(t, seen{}, show("R5-01 restarted, first answer flagged: refused, no list held: nobody", d))
	step(d, 0, signedBody(v1, ownerKey), deskListEvery)
	assert.Equal(t, seen{true, true}, show("R5-01 then the honest answer: v1", d))

	// ADR5-01: two api regions behind a balancer, region A's clock an hour ahead so it answers v1 expired, region B
	// right; the reader is asked of each in turn every 15 s, v1 valid 30 more minutes by its clock: no flip-flop
	edge := liveList(1, S, d1, d7)
	edge.validUntil = S + 100 + 1_800
	edgeFlagged := edge
	edgeFlagged.expired = true
	now = time.Unix(int64(S)+100, 0)
	d = gateOf(srv, &now, d1, d7)
	warned = nil
	d.warn = func(_ deskListFailure, err error) { warned = append(warned, err.Error()) }
	step(d, 0, signedBody(edge, ownerKey), 0)
	var trace []string
	for k := range 8 {
		region, body := "B:live", signedBody(edge, ownerKey)
		if k%2 == 0 {
			region, body = "A:expired", signedBody(edgeFlagged, ownerKey)
		}
		step(d, 0, body, deskListEvery)
		got := show(fmt.Sprintf("R5-01 balancer read %d from %s", k, region), d)
		assert.Equal(t, seen{true, true}, got, "read %d", k)
		trace = append(trace, fmt.Sprintf("%s->%d", region, map[bool]int{true: 2, false: 0}[got.d1 && got.d7]))
	}
	t.Logf("R5-01 balancer, 2 min (region:answer->desks approved): %s; %d warnings (once a minute)",
		strings.Join(trace, " "), len(warned))
	assert.Len(t, warned, 2, "region A's four refusals over two minutes, logged at 0 and 60 s")
	now = time.Unix(int64(edge.validUntil), 0)
	for k := range 2 {
		body := signedBody(edgeFlagged, ownerKey)
		if k == 1 {
			body = signedBody(edge, ownerKey)
		}
		step(d, 0, body, deskListEvery*time.Duration(k))
		assert.Equal(t, seen{}, show(fmt.Sprintf("R5-01 at validUntil + %d s, either region: nobody", 15*k), d))
	}

	// ADR5-02: holding v2 (desk 7 removed), then a restart with the url answering 503 from then on: nobody, the
	// static set not either, however long it lasts
	now = time.Unix(int64(S+86_400+100), 0)
	d = gateOf(srv, &now, d1, d7)
	step(d, 0, signedBody(v1, ownerKey), 0)
	step(d, 0, signedBody(v2, ownerKey), deskListEvery)
	assert.Equal(t, seen{true, false}, show("R5-02 holding v2 (desk 7 removed)", d))
	d = gateOf(srv, &now, d1, d7)
	step(d, http.StatusServiceUnavailable, "", 0)
	assert.Equal(t, seen{}, show("R5-02 restart, url 503: nobody (was the static set)", d))
	step(d, http.StatusServiceUnavailable, "", 31*24*time.Hour)
	assert.Equal(t, seen{}, show("R5-02 restart, url 503, +31 days: nobody", d))

	// ADR5-02: a restarted reader takes any list the owner signed that is still valid: a man in the middle replaying
	// v1 brings desk 7 back until v1's validUntil, and no further (bounded, as the review expects)
	now = time.Unix(int64(S+86_400+100), 0)
	d = gateOf(srv, &now, d1)
	step(d, 0, signedBody(v1, ownerKey), 0)
	assert.Equal(t, seen{true, true}, show("R5-02 restart (static {d1}), v1 replayed: desk 7 to v1's validUntil", d))
	now = time.Unix(int64(v1.validUntil), 0)
	step(d, 0, signedBody(v1, ownerKey), 0)
	assert.Equal(t, seen{}, show("R5-02 at v1's validUntil: nobody", d))
	step(d, 0, signedBody(v2, ownerKey), deskListEvery)
	assert.Equal(t, seen{true, false}, show("R5-02 honest v2 reaches it", d))
}

// The gate starts its first fetch when it is made, before any approved: the server sees a connection with nobody
// asking.
func TestApprovedDesksFirstFetchStartsWhenTheGateIsMade(t *testing.T) {
	accepted := make(chan struct{})
	var once sync.Once
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	srv.Config.ErrorLog = log.New(io.Discard, "", 0) // the default client refuses the test certificate
	srv.Config.ConnState = func(_ net.Conn, state http.ConnState) {
		if state == http.StateNew {
			once.Do(func() { close(accepted) })
		}
	}
	srv.StartTLS()
	defer srv.Close()
	owner := addressOf(ownerKey)
	newApprovedDesks(&Config{ChainID: valueobject.ChainIDEthereum, ApprovedDesksURL: srv.URL,
		ApprovedDesksSigners: []string{hexutil.Encode(owner[:])}})
	select {
	case <-accepted:
	case <-time.After(deskListTimeout):
		t.Fatal("no fetch was started when the gate was made")
	}
}

// With a url, the first pass after a start sees nobody until the first list is taken. The first fetch starts when the
// gate is made, so the gap is that one fetch: measured here on a loopback https server, on the real clock, with a new
// connection each start.
func TestApprovedDesksFirstListGap(t *testing.T) {
	ctx := context.Background()
	srv := newDeskListServer(t, 1)
	srv.set(func(s *deskListServer) { s.list = liveList(1, unixOf(time.Now()), deskA) })
	owner := addressOf(ownerKey)
	cfg := &Config{ChainID: valueobject.ChainIDEthereum, ApprovedDesks: []string{hexutil.Encode(deskA[:])},
		ApprovedDesksURL: srv.URL, ApprovedDesksSigners: []string{hexutil.Encode(owner[:])}}
	const starts = 25
	gaps := make([]time.Duration, 0, starts)
	sawNobody := 0
	for range starts {
		d := approvedDesksOf(cfg)
		transport := srv.Client().Transport.(*http.Transport).Clone()
		d.client, d.warn = &http.Client{Timeout: deskListTimeout, Transport: transport}, func(deskListFailure, error) {}
		start := time.Now()
		d.refresh() // the first fetch, as newApprovedDesks starts it
		if !d.approved(ctx, deskA) {
			sawNobody++
		}
		for !d.approved(ctx, deskA) {
			require.Less(t, time.Since(start), deskListTimeout, "the first list is taken within one fetch")
			time.Sleep(20 * time.Microsecond)
		}
		gaps = append(gaps, time.Since(start))
		transport.CloseIdleConnections()
	}
	slices.Sort(gaps)
	t.Logf("first pass right after a start: nobody in %d of %d starts; first list taken after %v min, %v median, "+
		"%v max (loopback https, a new connection each start)", sawNobody, starts, gaps[0], gaps[starts/2],
		gaps[starts-1])
}

// verdictOf is why d refuses body, read at now, or nil where it is a verified list.
func verdictOf(d *approvedDesks, body string, now time.Time) (*deskList, error) {
	var a deskListAnswer
	if err := json.Unmarshal([]byte(body), &a); err != nil {
		return nil, err
	}
	return d.verify(a, now)
}

// A list is taken only where its signature is one of the pinned signers' over the text made again from it, in the
// api's one form: each member it signs, the signer it names, the signature's form and the bounds are checked.
func TestApprovedDesksVerifiesTheOwnersSignature(t *testing.T) {
	now := time.Unix(testStamp, 0)
	srv := newDeskListServer(t, 1)
	d := gateOf(srv, &now)
	second := addressOf(secondKey)
	d.signers[second] = struct{}{}
	good := liveList(3, testStamp-100, deskA, deskB)
	rowsOf := func(addrs ...common.Address) []string {
		rows := make([]string, len(addrs))
		for i, a := range addrs {
			rows[i] = hexutil.Encode(a[:])
		}
		return rows
	}
	edited := func(edit func(a map[string]any)) string {
		a := answerOf(good, good.rows(), ownerKey)
		edit(a)
		return bodyOf(a)
	}
	withSignature := func(edit func(sig []byte) []byte) string {
		return edited(func(a map[string]any) {
			sig := hexutil.MustDecode(a["signature"].(string))
			a["signature"] = hexutil.Encode(edit(sig))
		})
	}
	n := crypto.S256().Params().N
	many := make([]common.Address, maxDeskListDesks+1)
	for i := range many {
		many[i] = common.BigToAddress(big.NewInt(int64(0xd000 + i)))
	}
	until := time.Unix(int64(good.validUntil), 0)
	for name, c := range map[string]struct {
		body string
		err  string    // "" where taken
		at   time.Time // the clock where it is not now
	}{
		"signed by the owner":            {body: signedBody(good, ownerKey)},
		"signed by the second pinned":    {body: signedBody(good, secondKey)},
		"signed by a stranger":           {body: signedBody(good, strangerKey), err: "not one of approvedDesksSigners"},
		"answered expired early":         {body: signedBody(testList{1, 3, testStamp - 100, good.validUntil, true, good.desks}, ownerKey), err: "answered expired before its validUntil"},
		"answered expired at validUntil": {body: signedBody(testList{1, 3, testStamp - 100, good.validUntil, true, good.desks}, ownerKey), at: until},
		"its desks edited":               {body: edited(func(a map[string]any) { a["desks"] = rowsOf(deskA, deskC) }), err: "recovers to"},
		"a desk dropped":                 {body: edited(func(a map[string]any) { a["desks"] = rowsOf(deskA) }), err: "recovers to"},
		"its version edited":             {body: edited(func(a map[string]any) { a["version"] = 4 }), err: "recovers to"},
		"its updatedAt edited":           {body: edited(func(a map[string]any) { a["updatedAt"] = good.updatedAt + 1 }), err: "recovers to"},
		"its validUntil edited":          {body: edited(func(a map[string]any) { a["validUntil"] = good.validUntil + 1 }), err: "recovers to"},
		"its chainId edited":             {body: edited(func(a map[string]any) { a["chainId"] = 56 }), err: "chain 56's"},
		"its rows moved to expired":      {body: edited(func(a map[string]any) { a["expired"], a["desks"], a["expiredDesks"] = true, []string{}, rowsOf(deskA) }), err: "recovers to", at: until},
		"its signer member forged":       {body: edited(func(a map[string]any) { a["signer"] = hexutil.Encode(second[:]) }), err: "recovers to"},
		"its signer member checksummed":  {body: edited(func(a map[string]any) { a["signer"] = addressOf(ownerKey).Hex() }), err: "signer is no lower-case address"},
		"the high-s twin": {body: withSignature(func(sig []byte) []byte {
			s := new(big.Int).Sub(n, new(big.Int).SetBytes(sig[32:64]))
			s.FillBytes(sig[32:64])
			sig[64] ^= 27 ^ 28
			return sig
		}), err: "high s"},
		"v 0 or 1":              {body: withSignature(func(sig []byte) []byte { sig[64] -= 27; return sig }), err: "not 27 or 28"},
		"v 29":                  {body: withSignature(func(sig []byte) []byte { sig[64] = 29; return sig }), err: "not 27 or 28"},
		"64 bytes":              {body: withSignature(func(sig []byte) []byte { return sig[:64] }), err: "not 65 bytes"},
		"upper-case hex":        {body: edited(func(a map[string]any) { a["signature"] = "0x" + strings.ToUpper(a["signature"].(string)[2:]) }), err: "lower-case hex"},
		"no signature":          {body: edited(func(a map[string]any) { delete(a, "signature") }), err: "not 65 bytes"},
		"rows in both":          {body: edited(func(a map[string]any) { a["expiredDesks"] = rowsOf(deskC) }), err: "both desks and expiredDesks"},
		"no validUntil":         {body: edited(func(a map[string]any) { delete(a, "validUntil") }), err: "validUntil is not a whole number"},
		"no version":            {body: edited(func(a map[string]any) { delete(a, "version") }), err: "version is not a whole number"},
		"no expired":            {body: edited(func(a map[string]any) { delete(a, "expired") }), err: "names no expired"},
		"no expiredDesks":       {body: edited(func(a map[string]any) { delete(a, "expiredDesks") }), err: "names no expired"},
		"null desks":            {body: edited(func(a map[string]any) { a["desks"] = nil }), err: "names no expired"},
		"version 2^53":          {body: signedBody(testList{1, 1 << 53, testStamp, testStamp + 1, false, nil}, ownerKey), err: "version is not a whole number"},
		"valid until its stamp": {body: signedBody(testList{1, 3, testStamp, testStamp, false, nil}, ownerKey), err: "not after its updatedAt"},
		"valid 30 days":         {body: signedBody(testList{1, 3, testStamp, testStamp + 30*86_400, false, nil}, ownerKey)},
		"valid 30 days and 1 s": {body: signedBody(testList{1, 3, testStamp, testStamp + 30*86_400 + 1, false, nil}, ownerKey), err: "within 30 days"},
		"stamped 60 s ahead":    {body: signedBody(liveList(3, testStamp+60, deskA), ownerKey)},
		"stamped 61 s ahead":    {body: signedBody(liveList(3, testStamp+61, deskA), ownerKey), err: "over 60 s ahead"},
		"a checksummed desk":    {body: bodyOf(answerOf(good, []string{common.HexToAddress("0x4f8dd270ace370de2f6ac5ebf3230cbe099a0753").Hex()}, ownerKey)), err: "no lower-case non-zero address"},
		"the zero address":      {body: bodyOf(answerOf(good, rowsOf(common.Address{}, deskA), ownerKey)), err: "no lower-case non-zero address"},
		"out of order":          {body: bodyOf(answerOf(good, rowsOf(deskB, deskA), ownerKey)), err: "in order, each once"},
		"named twice":           {body: bodyOf(answerOf(good, rowsOf(deskA, deskA), ownerKey)), err: "in order, each once"},
		"1,024 desks":           {body: signedBody(liveList(3, testStamp, many[:maxDeskListDesks]...), ownerKey)},
		"1,025 desks":           {body: signedBody(liveList(3, testStamp, many...), ownerKey), err: "above 1024"},
	} {
		at := now
		if !c.at.IsZero() {
			at = c.at
		}
		l, err := verdictOf(d, c.body, at)
		if c.err == "" {
			require.NoError(t, err, name)
			assert.LessOrEqual(t, len(c.body), maxDeskListBytes, name)
			assert.Equal(t, strings.Contains(name, "expired"), l.expired, name)
			if l.expired {
				assert.Empty(t, l.listed, "%s: an expired answer approves no desk", name)
			} else {
				assert.Len(t, l.listed, len(l.rows), name)
			}
			continue
		}
		require.Error(t, err, name)
		assert.Contains(t, err.Error(), c.err, name)
	}
	// through the url: a stranger's list is refused, and nobody is approved
	srv.set(func(s *deskListServer) { s.list, s.key = good, strangerKey })
	assert.False(t, d.approved(context.Background(), deskA))
}

// The order rule: a later version stamped later, or the same list again; any other answer is refused.
func TestApprovedDesksTakeOnlyALaterVersionStampedLater(t *testing.T) {
	held := &deskList{version: 5, updatedAt: testStamp, validUntil: testStamp + testValidS,
		rows: []string{hexutil.Encode(deskA[:])}}
	again := func(edit func(l *deskList)) *deskList {
		l := *held
		edit(&l)
		return &l
	}
	for name, c := range map[string]struct {
		next  *deskList
		taken bool
	}{
		"a later version stamped later":              {next: again(func(l *deskList) { l.version, l.updatedAt, l.rows = 6, testStamp+1, nil }), taken: true},
		"the same list again":                        {next: again(func(*deskList) {}), taken: true},
		"the same list answered expired":             {next: again(func(l *deskList) { l.expired = true }), taken: true},
		"a later version, the same stamp":            {next: again(func(l *deskList) { l.version++ })},
		"the same version, a later stamp":            {next: again(func(l *deskList) { l.updatedAt++ })},
		"an older version stamped earlier":           {next: again(func(l *deskList) { l.version, l.updatedAt = 4, testStamp-1 })},
		"an older version stamped later":             {next: again(func(l *deskList) { l.version, l.updatedAt = 4, testStamp+1 })},
		"a later version stamped earlier":            {next: again(func(l *deskList) { l.version, l.updatedAt = 6, testStamp-1 })},
		"the same version and stamp, other desks":    {next: again(func(l *deskList) { l.rows = []string{hexutil.Encode(deskB[:])} })},
		"the same version and stamp, another expiry": {next: again(func(l *deskList) { l.validUntil++ })},
	} {
		err := heldRefuses(held, c.next)
		assert.Equal(t, c.taken, err == nil, "%s: %v", name, err)
	}
	assert.NoError(t, heldRefuses(nil, held), "with none held, any verified list")

	// the same list again keeps the held list fresh past maxAge
	ctx := context.Background()
	now := time.Unix(testStamp, 0)
	srv := newDeskListServer(t, 1, deskB)
	d := gateOf(srv, &now, deskA)
	require.True(t, d.approved(ctx, deskB))
	for k := 0; k < 3; k++ {
		now = now.Add(defaultDeskListMaxAge / 2)
		assert.True(t, d.approved(ctx, deskB), "fetched again %d", k)
	}
}

// Once this reader's clock is at or past the held list's validUntil, no desk is approved: not the list's, not the
// static set's, whatever the url answers or fails, until a later list is taken. A list already past its validUntil
// when it is answered is taken, for its version, and approves no desk.
func TestApprovedDesksNobodyPastValidUntil(t *testing.T) {
	ctx := context.Background()
	now := time.Unix(testStamp, 0)
	srv := newDeskListServer(t, 1, deskA, deskB)
	d := gateOf(srv, &now, deskA, deskC)
	var warnings []string
	d.warn = func(_ deskListFailure, err error) { warnings = append(warnings, err.Error()) }
	require.True(t, d.approved(ctx, deskB))
	srv.set(func(s *deskListServer) { s.status = http.StatusServiceUnavailable })
	now = time.Unix(testStamp+testValidS-1, 0)
	assert.True(t, d.approved(ctx, deskA), "stale: the static set less what the list left out")
	assert.False(t, d.approved(ctx, deskC))
	now = time.Unix(testStamp+testValidS, 0)
	for _, desk := range []common.Address{deskA, deskB, deskC} {
		assert.False(t, d.approved(ctx, desk), "at validUntil: nobody")
	}
	now = now.Add(365 * 24 * time.Hour)
	assert.False(t, d.approved(ctx, deskA), "a year on: nobody")
	assert.Contains(t, warnings[len(warnings)-1], "expired at")
	// a later list brings desks in again
	srv.set(func(s *deskListServer) { s.status = 0; s.list = liveList(2, unixOf(now), deskC) })
	now = now.Add(deskListEvery)
	assert.True(t, d.approved(ctx, deskC))

	// a list answered already past its validUntil (an api whose clock is behind): taken, and nobody; and answered
	// expired, as the api answers it then: taken too, its rows checked from expiredDesks
	for _, flagged := range []bool{false, true} {
		now = time.Unix(testStamp+testValidS, 0)
		late := newDeskListServer(t, 1, deskA)
		late.set(func(s *deskListServer) { s.list.expired = flagged })
		d = gateOf(late, &now, deskA)
		assert.False(t, d.approved(ctx, deskA), "flagged %v: not the static set either", flagged)
		d.mu.Lock()
		require.NotNil(t, d.held, "flagged %v", flagged)
		assert.Equal(t, flagged, d.held.expired)
		assert.Equal(t, []string{hexutil.Encode(deskA[:])}, d.held.rows)
		d.mu.Unlock()
	}
}

// The api's own bodies (testdata/desk_list: api_live.json and api_expired.json, made by the api's built service at
// f792f85, signed by its test owner) and fresh answers signed with the api's tool (vectors.json, made by
// desk-list-readers-1204/gen/make-vectors.mjs with tools/approved-desks.mjs as committed at
// deskVectorsAPICommit): the text this reader makes again from each is the api's, byte for byte, and its verdict is
// the api's verifyAnswer's on every one, with no exception.
func TestApprovedDesksTakesTheApisOwnBodies(t *testing.T) {
	const apiTestSigner = "0x392a7d36fd4a2641a862f4926e55b7bcb362b745"
	// vectors.json was made from the api's branch approved-desks-signed-list-v4 at this commit, whose
	// tools/approved-desks.mjs has this sha256 (REVIEW.v6 ADR6-05)
	const (
		deskVectorsAPICommit  = "098d7d60ee04fd84e49f73e27b9240414c67b156"
		deskVectorsToolSha256 = "3b8130e3bdf967b8199e9a2082d2e3171a7d3800237129dbc7168d5792f017f5"
	)
	var manifest struct {
		Now        uint64 `json:"now"`
		Signer     string `json:"signer"`
		APIHead    string `json:"apiHead"`
		APIBranch  string `json:"apiBranch"`
		ToolSha256 string `json:"toolSha256"`
		APIBodies  []struct {
			CopiedAs    string   `json:"copiedAs"`
			BytesSha256 string   `json:"bytesSha256"`
			Now         uint64   `json:"now"`
			Rows        int      `json:"rows"`
			TextSha256  string   `json:"textSha256"`
			TextKeccak  string   `json:"textKeccak256"`
			Verify      []string `json:"verifyAnswer"`
		} `json:"apiBodies"`
		Vectors []struct {
			Name       string   `json:"name"`
			Body       string   `json:"body"`
			TextSha256 string   `json:"textSha256"`
			TextKeccak string   `json:"textKeccak256"`
			Verify     []string `json:"verifyAnswer"`
		} `json:"vectors"`
	}
	raw, err := os.ReadFile(filepath.Join("testdata", "desk_list", "vectors.json"))
	require.NoError(t, err)
	require.NoError(t, json.Unmarshal(raw, &manifest))
	require.Equal(t, deskVectorsAPICommit, manifest.APIHead)
	require.Equal(t, "approved-desks-signed-list-v4", manifest.APIBranch)
	require.Equal(t, deskVectorsToolSha256, manifest.ToolSha256)
	textOfAnswer := func(a deskListAnswer) []byte {
		rows := a.Desks
		if a.Expired != nil && *a.Expired {
			rows = a.ExpiredDesks
		}
		return []byte(deskListText(a.ChainID, a.Version, a.UpdatedAt, a.ValidUntil, rows))
	}
	textSha := func(a deskListAnswer) string {
		sum := sha256.Sum256(textOfAnswer(a))
		return hex.EncodeToString(sum[:])
	}
	textKeccak := func(a deskListAnswer) string { return hex.EncodeToString(crypto.Keccak256(textOfAnswer(a))) }
	ctx := context.Background()

	// the api's service bodies, verified and held
	var now time.Time
	srv := newDeskListServer(t, 1)
	d := gateOf(srv, &now)
	d.signers = map[common.Address]struct{}{common.HexToAddress(apiTestSigner): {}}
	require.Len(t, manifest.APIBodies, 2)
	for _, b := range manifest.APIBodies {
		body, err := os.ReadFile(filepath.Join("testdata", "desk_list", b.CopiedAs))
		require.NoError(t, err)
		sum := sha256.Sum256(body)
		require.Equal(t, b.BytesSha256, hex.EncodeToString(sum[:]), b.CopiedAs)
		var a deskListAnswer
		require.NoError(t, json.Unmarshal(body, &a))
		require.Equal(t, b.TextSha256, textSha(a), "%s: the text made again is the api's", b.CopiedAs)
		require.Equal(t, b.TextKeccak, textKeccak(a), "%s: the text made again is the api's", b.CopiedAs)
		now = time.Unix(int64(b.Now), 0)
		l, err := d.verify(a, now)
		require.NoError(t, err, b.CopiedAs)
		require.Empty(t, b.Verify, b.CopiedAs)
		require.Len(t, l.rows, b.Rows)
		srv.set(func(s *deskListServer) { s.body = string(body) })
		d.nextAt = time.Time{}
		approves := d.approved(ctx, common.HexToAddress(l.rows[0]))
		t.Logf("%-17s %5d bytes, v%d updatedAt %d validUntil %d expired %v, %d rows, text sha256 %s = api's, "+
			"recovers to %s (pinned), clock %d: first desk approved %v", b.CopiedAs, len(body), l.version,
			l.updatedAt, l.validUntil, l.expired, len(l.rows), textSha(a), apiTestSigner, b.Now, approves)
		assert.Equal(t, !l.expired, approves, b.CopiedAs)
		if l.expired {
			early := time.Unix(int64(l.validUntil)-1, 0)
			_, err := d.verify(a, early)
			require.Error(t, err, b.CopiedAs)
			assert.Contains(t, err.Error(), "answered expired before its validUntil", b.CopiedAs)
			t.Logf("%-17s the same body at clock %d, a second before its validUntil: refused: %v", b.CopiedAs,
				early.Unix(), err)
		}
	}

	// fresh answers signed with the api's tool, against verifyAnswer's verdict: the same on each
	d = gateOf(srv, &now)
	d.signers = map[common.Address]struct{}{common.HexToAddress(manifest.Signer): {}}
	now = time.Unix(int64(manifest.Now), 0)
	for _, v := range manifest.Vectors {
		var a deskListAnswer
		require.NoError(t, json.Unmarshal([]byte(v.Body), &a), v.Name)
		require.Equal(t, v.TextSha256, textSha(a), "%s: the text made again is the api tool's", v.Name)
		require.Equal(t, v.TextKeccak, textKeccak(a), "%s: the text made again is the api tool's", v.Name)
		_, err := d.verify(a, now)
		verdict := "taken"
		if err != nil {
			verdict = fmt.Sprintf("refused (%s): %v", failureOf(err), err)
		}
		t.Logf("%-20s text sha256 %s… = api's | verifyAnswer %-7s | reader %s", v.Name, v.TextSha256[:12],
			map[bool]string{true: "takes", false: "refuses"}[len(v.Verify) == 0], verdict)
		assert.Equal(t, len(v.Verify) == 0, err == nil, "%s: verifyAnswer %v, reader %v", v.Name, v.Verify, err)
	}
}
