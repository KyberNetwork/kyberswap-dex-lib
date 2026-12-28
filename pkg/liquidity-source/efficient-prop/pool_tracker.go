package efficientprop

import (
	"context"
	"errors"
	"fmt"
	"math/big"
	neturl "net/url"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/ethereum/go-ethereum/rpc"
	"github.com/goccy/go-json"

	"github.com/KyberNetwork/ethrpc"
	"github.com/KyberNetwork/logger"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/club48"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/ladder"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	pooltrack "github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool/tracker"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/abi"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/eth"
)

type PoolTracker struct {
	cfg          *Config
	ethrpcClient *ethrpc.Client
	// titan is each front's /state urls and their clients, by its address, on a front read through /state
	// (Front.Titan)
	titan map[string][]stateClient
	// streams are the 48club streams of a front read by methodStream
	streams map[string][]*club48.Stream
	// now is the wall clock the schedule of a front read through /state runs on, and its failed urls' log
	now func() time.Time
	// warn logs a /state url's failure (stateFailed), warned when each url's was last logged
	warn   func(url string, err error)
	warnMu sync.Mutex
	warned map[string]time.Time
	// hashes are the code hashes the fronts and their door factories answer, read once
	hashes *codeHashes
	// feeDoors caches validated fee-door factory codehashes and opened per-listing fee doors
	feeDoors *feeDoorCache
	// desks is the maker gate: the desk contracts whose listings are quoted
	desks *approvedDesks
	// shared is each front's last /state answers, by its address, kept for stateEvery (the chain's shareWindow)
	shared     map[string]*sharedAnswers
	stateEvery time.Duration
	// cache holds, a listing of a front read through /state, its head-fixed reads and its priced result (head_cache.go)
	cache *listingCache
	// heads is each front's last head probe, by its address (headProbe)
	heads map[string]*sharedHead
	// mc is the multicall contract the node's answers name, once one has (mcKnown)
	mcMu    sync.Mutex
	mc      common.Address
	mcKnown bool
	// stepGas holds the execution gas and limit lookup tables for swapSteps-capable pools.
	stepGas stepGasTable
}

// sharedAnswers is one front's /state answers as last fetched. Its lock is held through a fetch, so the refreshes of
// the front's listings that come together wait for one fetch and read its answers, which nothing writes after. due is
// the newest block of any log that has asked for one, err why no url answered it, and failed whether that is set, read
// without the lock.
type sharedAnswers struct {
	mu      sync.Mutex
	at      time.Time
	due     uint64
	answers []answer
	err     error
	held    bool
	failed  atomic.Bool
}

var _ = pooltrack.RegisterFactoryCE(DexType, NewPoolTracker)

func NewPoolTracker(cfg *Config, ethrpcClient *ethrpc.Client) (*PoolTracker, error) {
	return newPoolTracker(cfg, ethrpcClient, nil)
}

// newPoolTracker is NewPoolTracker with warn as the log of a failed /state url, the logger's Warn where nil.
func newPoolTracker(cfg *Config, ethrpcClient *ethrpc.Client, warn func(url string, err error)) (*PoolTracker, error) {
	if err := cfg.validate(); err != nil {
		return nil, err
	}
	t := &PoolTracker{cfg: cfg, ethrpcClient: ethrpcClient, titan: map[string][]stateClient{}, now: time.Now,
		streams: map[string][]*club48.Stream{},
		warned:  map[string]time.Time{}, warn: warn,
		hashes: newCodeHashes(cfg, ethrpcClient), feeDoors: newFeeDoorCache(ethrpcClient), desks: newApprovedDesks(cfg),
		shared: map[string]*sharedAnswers{}, stateEvery: stateShareWindow, cache: newListingCache(),
		heads: map[string]*sharedHead{}, stepGas: defaultStepGasTable}
	if clk := cfg.clock(); clk.shareWindow != 0 {
		t.stateEvery = clk.shareWindow
	}
	if t.warn == nil {
		t.warn = func(url string, err error) {
			logger.WithFields(logger.Fields{"dexId": cfg.dexID(), "url": url, "error": err.Error()}).
				Warn("efficient-prop: /state url failed")
		}
	}
	for _, f := range cfg.Fronts {
		if !f.builder() {
			continue
		}
		t.shared[f.Address] = &sharedAnswers{}
		t.heads[f.Address] = &sharedHead{}
		for k, url := range f.Titan.URLs {
			if f.StateMethod == methodStream {
				t.streams[f.Address] = append(t.streams[f.Address], club48.Shared(club48.Config{URL: url, APIKey: cfg.Club48.APIKey}))
				continue
			}
			// one url at a time, so each client keeps its url. An http dial sends nothing and fails only on a url
			// that does not parse, which validate refuses
			c, err := rpc.DialOptions(context.Background(), url, rpc.WithHTTPClient(stateHTTP))
			if err != nil {
				return nil, shownError(err)
			}
			t.titan[f.Address] = append(t.titan[f.Address], stateClient{client: c, method: f.StateMethod,
				url: namedURL(&f, k)})
		}
	}
	return t, nil
}

// namedURL is front f's titan.urls[k] as a log names it: without its key, with its place in the list.
func namedURL(f *Front, k int) string {
	return fmt.Sprintf("%s (titan.urls[%d])", shownURL(f.Titan.URLs[k]), k)
}

// stateAnswers is front f's /state answers: fetched from its urls (fetchAnswers), or the last fetch's where that is
// under stateEvery old and none of the refresh's logs is of a block past due's then (due: the newest block of the logs
// that asked for it, 0 for none), so the listings of one front refreshed together share one fetch a url. A fetch its
// caller cut short is not kept. One no url answered is an error, kept for refreshEvery where blocks are a second apart
// or more: the refresh it fails leaves the state it had, which is due at once (NextUpdateAt), and asks the urls no more
// often for it.
func (t *PoolTracker) stateAnswers(ctx context.Context, f *Front, due uint64) ([]answer, error) {
	if f.StateMethod == methodStream {
		return streamAnswers(t.streams[f.Address]), nil
	}
	s, every := t.shared[f.Address], t.stateEvery
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.err != nil && t.cfg.clock().blockMs >= 1000 {
		every = refreshEvery
	}
	if age := t.now().Sub(s.at); s.held && age >= 0 && age < every && s.due >= due {
		return s.answers, s.err
	}
	answers, err := fetchAnswers(ctx, t.titan[f.Address], t.stateTimeout(f), t.cfg.clock().mergeWindow, t.stateFailed)
	if err != nil {
		err = fmt.Errorf("efficient-prop: no /state url of front %s answered: %w", f.Address, err)
	}
	if ctx.Err() == nil {
		s.answers, s.err, s.at, s.due, s.held = answers, err, t.now(), max(s.due, due), true
		s.failed.Store(err != nil)
	}
	return answers, err
}

// stateTimeout is front f's /state read timeout: its config's, else its chain's (builderClock.timeout).
func (t *PoolTracker) stateTimeout(f *Front) time.Duration {
	if f.Titan.Timeout != 0 {
		return f.Titan.Timeout
	}
	return t.cfg.clock().timeout
}

// stateWarnEvery is how often a failing /state url is logged at most.
const stateWarnEvery = time.Minute

// stateFailed logs url's failure (err, its text as shownError gives it), once every stateWarnEvery at most per url, by
// the tracker's wall clock.
func (t *PoolTracker) stateFailed(url string, err error) {
	if t.warnDue(url) && t.warn != nil {
		t.warn(url, shownError(err))
	}
}

// stateLater logs, once every stateWarnEvery at most per url and apart from its failures, that url writes desk contract
// desk for block number, past the next of the node's head, and no url covers a listing of the desk for that next block:
// the node is behind the url, or the url is wrong (headPlan.later).
func (t *PoolTracker) stateLater(url string, desk common.Address, number *big.Int, next uint64) {
	if t.warnDue("later "+url) && t.warn != nil {
		t.warn(url, fmt.Errorf("it writes desk contract %s for block %s, past the node's next, %d, which no url covers: "+
			"a listing of the desk is not read", desk, number, next))
	}
}

// warnDue is whether key was last logged stateWarnEvery ago or more, and counts it logged now where so.
func (t *PoolTracker) warnDue(key string) bool {
	now := t.now()
	t.warnMu.Lock()
	defer t.warnMu.Unlock()
	if last, seen := t.warned[key]; seen && now.Sub(last) < stateWarnEvery {
		return false
	}
	if t.warned == nil {
		t.warned = map[string]time.Time{}
	}
	t.warned[key] = now
	return true
}

// urlInText is a url as an error's text names it: a scheme, then everything up to a space or a quote.
var urlInText = regexp.MustCompile(`[A-Za-z][A-Za-z0-9+.-]*://[^\s"'<>]+`)

// maxShownError is the most bytes of an error's text a log gives, the dots that end a longer one included.
const maxShownError = 512

// shownError is err as a log gives it: its text with every url in it shown as shownURL shows it. A failed HTTP call's
// error quotes its request's url, query and username included (net/http hides only the password). That url may hold
// quotes and spaces, where urlInText stops, so it is replaced whole first, by the error's own URL field. Past its first
// maxErrorBytes a text is not looked through, and one still longer than maxShownError then is cut there: it may hold a
// whole page of its host's.
func shownError(err error) error {
	text := err.Error()
	var urlErr *neturl.Error
	if errors.As(err, &urlErr) {
		text = strings.ReplaceAll(text, strconv.Quote(urlErr.URL), strconv.Quote(shownURL(urlErr.URL)))
	}
	if len(text) > maxErrorBytes {
		text = text[:maxErrorBytes] + "@" // a userinfo the cut left open would read as a host without it
	}
	text = urlInText.ReplaceAllStringFunc(text, shownURL)
	if len(text) > maxShownError {
		text = text[:maxShownError-len("...")] + "..."
	}
	return errors.New(strings.ToValidUTF8(text, ""))
}

// shownURL is url as a log names it, its scheme and host alone: a key may ride in its userinfo, its path or its query.
func shownURL(url string) string {
	u, err := neturl.Parse(url)
	if err != nil {
		return "<a /state url that does not parse>"
	}
	return u.Scheme + "://" + u.Host
}

// maxPointInput is the largest size sampled: the front takes no input above 2^128.
var maxPointInput = new(big.Int).Lsh(big.NewInt(1), maxPointBits)

// GetNewPoolState samples the door's own quote at a ladder of sizes in both directions, every read pinned to one
// block. The front prices a listing from its desk's word and quote and from the side's board, which this source does
// not replicate: the door's quote is what its fill pays at that state, where the listing's price source answers both
// alike (README, Price sources).
//
// The quotes are made by eth_call with no gas price, so at a tip of 0: the door takes the tip from the call
// (tx.gasprice - block.basefee), and the front prices no level by it. Where a front's config names price sources, a
// listing that reads one (PRINT or SESSION) is quoted only where every source it is bound to is one of them
// (sourcesApproved), and where it names implementations, none is quoted while its proxy runs another, read at the
// pinned block (probe). A size the door refuses (it reverts: under the listing's minimum, past its depth or custody,
// the listing dark) is no point. A direction's ladder is the run of passing sizes from the smallest, up to the first
// refusal after it.
//
// A listing with a credit mode fills past its custody through its pool's own swap (its credit route), at the pool's own
// preview and at a route's gas. Every size's class is asked of the front's plan beside its quote, in every block
// sampled (classify): the tip-taking quoteFrom with PLAN_ONLY answers a size it routes tagged ROUTED, and one it fills
// inside custody untagged, equal to the door's quote. A size of no class, or whose class differs between the blocks
// sampled, is no point; a side's ladder is custody points, then routed points (collectClassedRun), kept in Extra.Credit
// alone, and the routed ones only where the pool's lenders are known and give a loan of any size (routable). No listing
// is quoted whose taker tip cap is under the configured floor (Config.MinTipCapWei), nor a SESSION listing whose two
// phases may meet (phasesMeet), nor a tied one, nor any of a front whose block-count clock may read earlier at a later
// block (frontClock.pin), nor one whose pool is of a version not read or screens who swaps (poolRefuses). A listing
// bound to a guarded source is quoted with its hold's blocks sampled too, and not where the front's clock reads
// BaseTime (window).
//
// Each side's top, the door's quoteFillable of the most the front takes, is sampled too, so the depth above the grid's
// last size is quoted. Every size is sampled again at the later block times of the state's window (window,
// sampleWindow), and the least output kept, so the ladder holds for every fill quoted from it while the word, a print
// or the bucket's room moves with time. A listing that reads a price print is quoted only as far as that print lives on the
// sampled state (printLife): no later print is assumed.
//
// The state is valid until the end of the window sampled: the state's age bound plus the inclusion allowance after its
// block, never after the last second in which a fill certainly finds the sampled word standing (validUntil, from
// doorView and the front's clock() read at the same block). Its timestamp is the block's own time, read in the pinned
// probe, so its age runs from the state it holds.
//
// A front on a builder chain (Ethereum, BNB Chain) is read through /state (Front.Titan): there a desk's update lands
// only in a
// block a builder built with it ahead of a fill, so at the head the door refuses every size. Each refresh fetches the
// front's urls' /state answers and reads the listing from one of them (readBuilderHead): of the highest block's, the
// first in the url order that writes the listing's own stamp slot in its desk's quote contract (its front's slot rule)
// with a stamp the front takes in the target block, none of the listing's slots split, and, on a listing that reads a
// print, holds the price contract it reads now. Every call the state is made of, the head read included, is pinned to
// the head's block and runs in the answer's target block (its number and second, as block overrides) on that answer's
// overrides of the quote contract and the listing's bound price contracts alone; the front's storage reads stay plain
// reads at the head, since a desk's update writes only those contracts. A listing is sampled only where the answer's
// block is the head's next (on Ethereum its slot the head's slot plus one, its second the head's plus 12 s; on BNB
// Chain its slot, where it names one, that block's number, its time the head's milliseconds plus 450 ms), and the
// front's clock is either the block's second (SEAL) or BNB Chain's BEP-706 millisecond precompile (mode 3, placed via
// eth_call block override prevRandao and verified at the head and in each overridden block); a listing bound to a
// guarded entry is not quoted there. The window is that block, a second later too on BNB Chain where the block comes
// late, and the next block where the listing and the word both carry and the update is the target block's own
// (builderWindow). Where no answer is such, the state held stands to its end (Extra.validAt) unless the head stops the
// listing. Every other rule above holds there.
func (t *PoolTracker) GetNewPoolState(
	ctx context.Context,
	p entity.Pool,
	params pool.GetNewPoolStateParams,
) (entity.Pool, error) {
	if len(p.Tokens) != 2 {
		return p, ErrInvalidState
	}
	var staticExtra StaticExtra
	if err := json.Unmarshal([]byte(p.StaticExtra), &staticExtra); err != nil {
		return p, err
	}
	tokens := [2]common.Address{common.HexToAddress(p.Tokens[0].Address), common.HexToAddress(p.Tokens[1].Address)}
	custody := common.HexToAddress(staticExtra.Custody)

	// each side's top: the prefix of the most the front takes that the listing fills now
	maxIn := new(big.Int).Sub(maxPointInput, big.NewInt(1))
	// a front read through /state (a builder chain's): its head read runs in the answer's target block, on its
	// state (o0), and the listing is quoted only where its desk's update is in that block (mapped)
	var h headRead
	var o0 override
	mapped := true
	f := t.cfg.front(staticExtra.Front)
	builder := f != nil && f.builder()
	due := eth.GetLatestBlockNumberFromLogs(params.Logs)
	var err error
	if builder {
		h, o0, mapped, err = t.readBuilderHead(ctx, f, p, staticExtra, tokens, maxIn, due, false)
	} else {
		h, err = t.readHead(ctx, p, staticExtra, tokens, custody, maxIn)
	}
	if err != nil {
		return p, err
	}
	// a node behind the logs that asked for this refresh has not seen what they moved
	if h.block != nil && h.block.Uint64() < due {
		return p, fmt.Errorf("efficient-prop: node at block %s, behind block %d of the listing's logs", h.block, due)
	}
	// a node behind the one that answered last: the newer state stands, for as long as route finding takes its age, and
	// where its time is no further ahead than a target block's may be. Past that the pool is read at the head the node has,
	// so a block the chain left (a reorg), or one a node gone wrong named, holds no pool for good
	if h.block != nil && p.BlockNumber > h.block.Uint64() {
		const most = int64(maxAge / time.Second)
		if age := t.now().Unix() - p.Timestamp; -slotSeconds-most <= age && age <= most {
			p.Extra, err = t.readNow(p.Extra)
			return p, err
		}
	}
	// the same head under the same override as a refresh that priced it: its result stands, while its desk's approval
	// is what it was
	if h.held != nil {
		if ok, err := t.deskApproved(ctx, f, h.held.desk); err == nil && ok == h.held.approved {
			p.Reserves, p.BlockNumber, p.Timestamp = slices.Clone(h.held.reserves), h.held.blockNumber,
				h.held.timestamp
			p.Extra, err = t.readNow(h.held.extra)
			return p, err
		}
		// its approval changed: read again, the held result left aside
		if h, o0, mapped, err = t.readBuilderHead(ctx, f, p, staticExtra, tokens, maxIn, due, true); err != nil {
			return p, err
		}
	}
	view, balances, clock, tops := h.view, h.balances, h.clock, h.tops
	if len(h.result) != headReads || !h.result[0] || !h.result[3] || !clock.valid() {
		return p, ErrInvalidState
	}
	block := h.block
	v := view.View
	// a block-count clock reads the chain's millisecond time, the front's configured BaseTime; a front read through
	// /state reads none, and is quoted only on the block's second (below)
	if f := t.cfg.front(staticExtra.Front); f != nil && !builder {
		if clock.ClockMode.Uint64() == clockBlocks && f.BaseTime == "" {
			return p, fmt.Errorf("%w: front %s counts blocks and names no baseTime", ErrInvalidConfig, f.Address)
		}
		clock.baseTime = common.HexToAddress(f.BaseTime)
	}
	if h.multicall == nil {
		return p, ErrInvalidState
	}
	multicall := *h.multicall

	reserves := [2]*big.Int{orZero(balances[0], h.result[1]), orZero(balances[1], h.result[2])}
	extra := Extra{TipCapWei: tipCapWei(v.TipCap), CreditMode: v.CreditMode, Allowance: t.cfg.inclusionAllowance(),
		Gas: &[2]int64{gasCustody, gasCustody}}
	if f != nil && f.FeeDoorFactory != "" {
		if fd := t.feeDoors.resolve(ctx, *f, staticExtra.Listing, tokens[0], tokens[1], block); fd != (common.Address{}) {
			extra.FeeDoor = hexutil.Encode(fd[:])
		}
	}
	// not quoted: credit mode 3, which routes what the custody holds too, at a fraction of a route's gas; and a tied
	// listing. A tokenized stock's pair is quoted as any other: the door's quote runs its asset module's checks, as the
	// fill does
	quoted := v.Pool == custody && v.Token0 == tokens[0] && v.Token1 == tokens[1] &&
		v.CreditMode < creditModeAlways && t.cfg.tipCapOK(extra.TipCapWei) && (v.Scopes>>1)&15 != tiedScopes
	// the maker gate: only a listing whose desk's contract is approved
	if quoted {
		if quoted, err = t.deskApproved(ctx, f, v.Desk); err != nil {
			return p, err
		}
	}
	// a pool that screens who swaps, or of a version this source does not read. A listing quoted up to here is of a
	// front the config names (deskApproved)
	poolKnown := false
	if quoted {
		var refuses bool
		refuses, poolKnown = f.poolRefuses(h.poolViews)
		quoted = !h.ce.poolRefused(refuses, poolKnown)
	}
	// idle: not quoted for a reason no new block or /state answer lifts, or not live
	extra.Idle = !quoted || v.Flags&flagLive == 0
	// nor is it quoted where this refresh cannot tell: its pool's answers missing or not whole. Not idle: the next
	// refresh asks again
	quoted = quoted && poolKnown
	if builder {
		// its allowance is taken off validUntil (builderWindow); its front's clock is the block's second (mode 0) or
		// the 0x70 precompile's millisecond (mode 3), which a time override places
		extra.Builder, extra.Allowance = true, 0
		extra.AllowanceMs = t.cfg.builderAllowanceMs()
		clk := t.cfg.clock()
		mode := clock.ClockMode.Uint64()
		quoted = quoted && mapped && (mode == clockSeconds || mode == clockPrecompile && clk.msPrecompile &&
			h.msOK)
		if !mapped {
			o0 = override{}
		}
	}
	// no answer holds the listing's update for the next block yet, and nothing at the head stops it: the state held
	// stands for as long as route finding quotes it, so the listing isn't dark from each new head to its maker's next word
	if builder && !mapped && !extra.Idle && h.deskLive && v.Flags&flagsDark == 0 {
		var held Extra
		if json.Unmarshal([]byte(p.Extra), &held) == nil && held.standsAt(uint64(t.now().UnixMilli())) {
			p.Extra, err = t.readNow(p.Extra)
			return p, err
		}
	}
	// nothing fills under the listing's dark flags (the controls' verdict among them), and its view is read only where
	// each side's "left" is the chain's own (ladderLefts); a side with nothing left is asked nothing
	var lefts [2]*big.Int
	if quoted {
		var ok bool
		lefts, ok = ladderLefts(v, h.rungs, clock.sightMs())
		quoted = ok && v.Flags&flagsDark == 0
	}
	door := common.HexToAddress(p.Address)
	front := common.HexToAddress(staticExtra.Front)
	var lanes []common.Address
	if quoted && printed(v.Scopes) {
		if ok, held, set := h.ce.getSources(); set {
			quoted, lanes = ok, held
		} else if quoted, lanes, err = t.sourcesApproved(ctx, front, staticExtra.Listing, block, h.sourceIds,
			h.entries); err != nil {
			return p, err
		} else {
			h.ce.setSources(quoted, lanes)
		}
		// a builder build's sources are price contracts, never guarded: a listing bound to a guarded entry there is
		// not quoted
		if builder && len(lanes) > 0 {
			quoted, lanes = false, nil
		}
	}
	// Read the front's fill class even when one direction has no usable step header.
	var plan *planRead
	var caps stepCaps
	var steps *stepRead
	if quoted && v.CreditMode != 0 {
		plan = &planRead{front: front, listing: staticExtra.Listing}
		caps = readStepCaps(h.stepCapViews)
		if !caps.legacy {
			steps = &stepRead{pool: custody, caps: caps}
			for dir := range 2 {
				charge, kinds := routableLenders(h.lenderViews, v.BaseIndex, v.QuoteIndex, steps, dir)
				steps.kinds[dir] = kinds
				if caps.valid[dir] {
					steps.route[dir] = charge
				}
			}
		}
	}
	// the front's words are read by their layout only under an implementation it may run (Front.implements), as read
	// with them in the head read: under any other the grid stays as it was, and the pinned read below then quotes
	// nothing
	layout := f != nil && h.rungs.ok && f.implements(h.rungs.implementation)
	var points [2][]*big.Int
	var ask *askInputs
	if quoted {
		ask = &askInputs{view: v, tops: tops, rungs: h.rungs, reserves: reserves, credit: plan != nil, layout: layout,
			lefts: lefts, maxPoolSteps: caps.maxPoolSteps}
		ask.topsOK[0], ask.topsOK[1] = h.result[4], h.result[5]
		points = h.prefetch.near(ask.sizes(t, sizingPool(p, h.ce.getGuide())))
	}
	session := quoted && (v.Scopes>>1)&3 == fenceSession
	var s pinned
	switch {
	case builder && !quoted && (o0.time != 0 || h.headSec != 0):
		// nothing to sample: the state's block is the target block the head read ran in, else the head's
		s = pinned{time: h.headSec, number: block.Uint64()}
		if o0.time != 0 {
			s.time, s.number = o0.time, o0.number
		}
	default:
		if s, err = t.probe(ctx, multicall, door, front, staticExtra.Listing, tokens, points, block, quoted, session,
			clock, lanes, o0, plan, steps, h.ce, h.rungs, h.prefetch); err != nil {
			return p, err
		}
	}
	if session && phasesMeet(s.session, h.rungs.settings) {
		quoted = false
	}
	// a front that names its implementations is not quoted on another, nor one whose implementation was not read
	if quoted {
		if f := t.cfg.front(staticExtra.Front); f == nil || !f.implements(s.implementation) {
			quoted = false
		}
	}
	// a block-count clock that may read earlier at a later block: no few samples bound the window
	if clock.pin(s.time, s.number, s.baseTimeMs) {
		quoted = false
	}
	var stepBounds [2]*big.Int
	if quoted {
		if steps != nil {
			for dir := range 2 {
				if caps.maxPoolSteps[dir] > 1 {
					stepBounds[dir] = stepBoundFromPlans(s.routed[dir], s.stepPlans[dir], s.stepOK[dir])
				}
			}
			if points, s, err = t.probeStepEdges(ctx, multicall, door, tokens, points, block, o0, plan, steps, ask, s,
				stepBounds); err != nil {
				return p, err
			}
		}
		var w window
		if builder {
			w = builderWindow(v, s, o0, t.cfg.clock(), extra.AllowanceMs, h.targetMs, h.carried)
		} else {
			ends := t.ends(v, s, clock)
			var life printLife
			if printed(v.Scopes) {
				if life, err = t.printLife(ctx, multicall, door, tokens, points, block, s, clock, ends); err != nil {
					return p, err
				}
			}
			w = t.window(s, clock, ends, life)
		}
		outputs, stepFlipped, capsW, err := t.sampleWindow(ctx, multicall, door, tokens, points, block, s, w, plan, steps,
			h.prefetch)
		if err != nil {
			return p, err
		}
		var from [2]int
		if steps != nil {
			gas := [2][2]int64{{gasCustody, steps.route[0]}, {gasCustody, steps.route[1]}}
			var limit [2]int64
			var stepGas [2][]int64
			var stepGaps [2][]int
			for dir := range points {
				route, kinds := steps.route[dir], steps.kinds[dir]
				ceiling := caps.maxPoolSteps[dir]
				if !caps.valid[dir] {
					ceiling = stepMaxCount
				}
				limitKinds := kinds
				if steps.incomplete[dir] {
					limitKinds = nil
				}
				dirLimit := t.stepGas.gasLimitForPool(ceiling, limitKinds)
				limit[dir] = dirLimit
				n := len(points[dir])
				ok := make([]bool, n)
				tiers := make([]uint8, n)
				gases := make([]int64, n)
				for i, out := range outputs[dir] {
					if out == nil {
						continue
					}
					if !s.routed[dir][i] {
						ok[i], tiers[i], gases[i] = true, 0, gasCustody
						continue
					}
					if !s.stepOK[dir][i] {
						continue
					}
					sp := s.stepPlans[dir][i]
					if sp.poolPath == stepPathLender {
						if route == 0 {
							continue
						}
					} else if (route == 0 || steps.incomplete[dir]) && out.Cmp(reserves[1-dir]) > 0 {
						continue
					}
					g := t.stepGas.gasForPlan(sp, kinds)
					if g <= 0 || (dirLimit > 0 && g > dirLimit) {
						continue
					}
					ok[i], gases[i] = true, g
					switch {
					case sp.poolPath <= stepPathOwnSwapRead && g == gasOwnRoute:
						tiers[i] = 1
					case sp.poolPath == stepPathOwnSwapRead:
						tiers[i] = 2
					case sp.stepCount == 1:
						tiers[i] = 3
					default:
						tiers[i] = 4
					}
				}
				var flippedDir []bool
				if route != 0 {
					flippedDir = stepFlipped[dir]
				}
				var sg []int64
				var runTiers []uint8
				var gaps []int
				extra.Ladders[dir], from[dir], sg, runTiers, gaps = collectStepRun(
					points[dir], outputs[dir], ok, s.routed[dir], flippedDir, tiers, gases,
				)
				if len(extra.Ladders[dir]) > 0 && (lefts[dir] == nil ||
					extra.Ladders[dir][len(extra.Ladders[dir])-1][1].ToBig().Cmp(lefts[dir]) > 0) {
					extra.Ladders[dir], from[dir], sg, runTiers, gaps = nil, 0, nil, nil, nil
				}
				// cheap-fill-off side routed whole: advance From past leading own-coins points (path 0..2, tier <= 2) covered by balance
				if from[dir] == 0 && len(extra.Ladders[dir]) > 0 {
					gas[dir][0] = gasOwnRoute
					for from[dir] < len(extra.Ladders[dir]) && runTiers[from[dir]] <= 2 &&
						extra.Ladders[dir][from[dir]][1].ToBig().Cmp(reserves[1-dir]) <= 0 {
						from[dir]++
					}
				}
				if from[dir] > 0 && len(sg) >= from[dir] {
					minOwn := sg[0]
					for _, g := range sg[:from[dir]] {
						minOwn = min(minOwn, g)
					}
					gas[dir][0] = minOwn
				}
				if from[dir] < len(sg) {
					minRouted := sg[from[dir]]
					for _, g := range sg[from[dir]:] {
						minRouted = min(minRouted, g)
					}
					gas[dir][1] = minRouted
				} else if route == 0 {
					gas[dir][1] = 0
				}
				if len(sg) > 0 {
					stepGas[dir] = sg
				}
				if len(gaps) > 0 {
					stepGaps[dir] = gaps
				}
			}
			var sgPtr *[2][]int64
			if len(stepGas[0]) > 0 || len(stepGas[1]) > 0 {
				sgPtr = &stepGas
			}
			var gapsPtr *[2][]int
			if len(stepGaps[0]) > 0 || len(stepGaps[1]) > 0 {
				gapsPtr = &stepGaps
			}
			extra.Credit = &Credit{
				Ladders:  extra.Ladders,
				From:     from,
				Limit:    &limit,
				Gas:      gas,
				StepGas:  sgPtr,
				StepGaps: gapsPtr,
			}
			extra.Ladders = [2][]Point{}
		} else {
			for dir := range points {
				ok := make([]bool, len(outputs[dir]))
				for i, out := range outputs[dir] {
					ok[i] = out != nil
				}
				extra.Ladders[dir], from[dir] = collectClassedRun(points[dir], outputs[dir], ok, s.routed[dir])
			}
			// a fill pays no more than its side has left (its walk's bound): a ladder whose top passes it is not what
			// the chain answered, and is not quoted (on plain and credit listings alike)
			for dir, l := range extra.Ladders {
				if len(l) > 0 && (lefts[dir] == nil || l[len(l)-1][1].ToBig().Cmp(lefts[dir]) > 0) {
					extra.Ladders[dir] = nil
					from[dir] = 0
				}
			}
			if plan != nil {
				route := routable(h.lenderViews, v.BaseIndex, v.QuoteIndex)
				gas := [2][2]int64{{gasCustody, route}, {gasCustody, route}}
				for dir, l := range extra.Ladders {
					if route == 0 {
						extra.Ladders[dir] = l[:from[dir]]
					} else if from[dir] == 0 {
						// routed whole, as where the pool's cheap fill is off: its own swap still pays what its balance covers
						// from it, and borrows for none of that
						gas[dir][0] = gasOwnRoute
						for from[dir] < len(l) && l[from[dir]][1].ToBig().Cmp(reserves[1-dir]) <= 0 {
							from[dir]++
						}
					}
				}
				extra.Credit = &Credit{Ladders: extra.Ladders, From: from, Limit: &[2]int64{gasLimitRoute, gasLimitRoute},
					Gas: gas}
				// a credit listing's ladders ride in Credit alone: a simulator that predates it quotes none
				extra.Ladders = [2][]Point{}
			}
		}
		// valid to the end of the window sampled, never later: route finding checks no other bound once the
		// simulator is built
		for dir, l := range extra.ladders() {
			if len(l) == 0 {
				continue
			}
			until := w.end[dir]
			if capsW[dir] != 0 {
				until = min(until, capsW[dir])
			}
			if extra.ValidUntil == 0 || until < extra.ValidUntil {
				extra.ValidUntil = until
			}
			extra.ValidUntilMs = w.targetMs
		}
	}

	// on a front read at the head (a storage build) a tip cap of 0 stands no word, so its listing quotes nothing until
	// a cap is set, which waits the listing's delay: idle, as a reason no new block lifts
	if l := extra.ladders(); !builder && extra.TipCapWei == 0 && len(l[0]) == 0 && len(l[1]) == 0 {
		extra.Idle = true
	}

	extra.ReadAt = t.now().Unix()
	extraBytes, err := json.Marshal(extra)
	if err != nil {
		return p, err
	}
	p.Extra = string(extraBytes)
	// a side's liquidity is the pool's balance of the token it pays, or on a credit listing its ladder's top where that
	// is more, which its route pays. A direction with no ladder pays nothing: its output side is no liquidity
	p.Reserves = entity.PoolReserves{reserves[0].String(), reserves[1].String()}
	for dir, l := range extra.ladders() {
		if len(l) == 0 {
			p.Reserves[1-dir] = "0"
		} else if top := l[len(l)-1][1].ToBig(); extra.Credit != nil && top.Cmp(reserves[1-dir]) > 0 {
			p.Reserves[1-dir] = top.String()
		}
	}
	p.BlockNumber = block.Uint64()
	// the state's age runs from its block, not from the end of the reads. A retired listing is never live again: it keeps
	// the time of its last live block, by which the service archives it
	if v.Flags&flagLive != 0 {
		p.Timestamp = int64(s.time)
	}
	// kept under the head's hash and the override's bytes, for a refresh that finds both again
	if builder && h.ce != nil {
		if approved, err := t.deskApproved(ctx, f, v.Desk); err == nil {
			h.ce.setPriced(h.key, &pricedOut{extra: p.Extra, reserves: slices.Clone(p.Reserves),
				blockNumber: p.BlockNumber, timestamp: p.Timestamp, desk: v.Desk, approved: approved})
		}
		// the sizes the next refresh will ask on this state, where it is quoted: its head read asks them ahead. Where
		// its answer covered it and a gate refused it, the next refresh asks nothing ahead, as a refresh of a listing a
		// gate refuses asks the door nothing; where no answer covered it, the sizes stand for the refresh that next
		// quotes it
		switch {
		case quoted && ask != nil:
			var guide *sizeGuide
			if l := extra.ladders(); len(l[0]) > 0 || len(l[1]) > 0 {
				guide = &sizeGuide{extra: p.Extra, reserves: slices.Clone(p.Reserves)}
			}
			g := guide
			if g == nil {
				g = h.ce.getGuide()
			}
			ask.stepBounds = stepBounds
			h.ce.setAsked(&nextAsk{sizes: ask.sizes(t, sizingPool(p, g)), plan: ask.credit, steps: steps != nil, view: v}, guide)
		case mapped:
			h.ce.setAsked(nil, nil)
		}
	}
	return p, nil
}

// readNow is extra, a state a refresh found standing, as read now: its next refresh is counted from this one.
func (t *PoolTracker) readNow(extra string) (string, error) {
	var e Extra
	if err := json.Unmarshal([]byte(extra), &e); err != nil {
		return extra, err
	}
	e.ReadAt = t.now().Unix()
	b, err := json.Marshal(e)
	if err != nil {
		return extra, err
	}
	return string(b), nil
}

// NextUpdateAt asks for the next refresh refreshEvery after the state's block time, or after its read (Extra.ReadAt)
// where that is later: a desk re-posts its word every few seconds, and the side's board moves with every fill, which
// the logs the parser maps (EventParser) bring sooner where the service follows them. So no state is asked to stand
// past its ValidUntil but one whose word ends in its own block's second, which route finding never quotes (it stops the
// inclusion allowance before ValidUntil); asking for that state's refresh at once would repeat the same block's read.
//
// A state read through /state (Extra.Builder) holds a target block whose second is ahead of the wall clock, and a new
// answer, a higher block, comes with each block: its refresh is asked for refreshEvery from its read (Extra.ReadAt), so
// a new answer is quoted within a second of its publication. On a chain whose blocks are under a second apart (BNB
// Chain), where a second is two blocks and more, a state that is not idle is asked for at once: its block is gone
// within the second, and the front's shared /state fetch and head probe (builderClock.shareWindow) bound what that asks
// of the urls and the node.
//
// The read counts where the head's second is behind it: in the last second of a two-second block, on a chain that makes a
// block only when a transaction comes, or at a node that is behind. Counted from the block's second alone, the refresh
// would be due again at once, on every tick of the service.
//
// An idle state (Extra.Idle), one not quoted for a reason no new block lifts, is asked for idleRefreshEvery on
// instead, on either kind of front. A listing with no ladder for its block alone (no answer for the head's next block
// yet, a word that ended) is not idle, and keeps the schedule above: its next answer is a block away.
func (t *PoolTracker) NextUpdateAt(p entity.Pool) int64 {
	var e Extra
	err := json.Unmarshal([]byte(p.Extra), &e)
	every := refreshEvery
	if err == nil && e.Idle {
		every = idleRefreshEvery
	}
	if err == nil && e.Builder {
		if !e.Idle && t.cfg.clock().blockMs < 1000 {
			return e.ReadAt
		}
		return e.ReadAt + int64(every/time.Second)
	}
	from := p.Timestamp
	if err == nil {
		from = max(from, e.ReadAt)
	}
	return from + int64(every/time.Second)
}

// deskApproved is whether desk, a listing's desk on front f, is an approved one (approvedDesks): its contract is the
// CREATE2 child of the front under the front's CELL_CODEHASH, which the front's deskCellOf answers for it. A listing
// bound to no desk (desk 0) fills nothing, and is never approved.
func (t *PoolTracker) deskApproved(ctx context.Context, f *Front, desk uint32) (bool, error) {
	if f == nil || desk == 0 {
		return false, nil
	}
	cell, err := t.hashes.cell(ctx, *f)
	if err != nil {
		return false, err
	}
	return t.desks.approved(ctx, deskContractOf(common.HexToAddress(f.Address), cell, desk)), nil
}

// readHead is a listing's head read at the head, in one multicall: its block, the front's clock, the listing as it
// stands there, the words its level ends and each side's "left" are read from, and its pool's version, compliance hook
// and lenders.
func (t *PoolTracker) readHead(ctx context.Context, p entity.Pool, se StaticExtra, tokens [2]common.Address,
	custody common.Address, maxIn *big.Int) (h headRead, err error) {
	req := t.ethrpcClient.NewRequest().SetContext(ctx).AddCall(viewCall(se.Front, se.Listing, &h.view))
	for i, token := range tokens {
		req.AddCall(&ethrpc.Call{ABI: abi.Erc20ABI, Target: token.Hex(), Method: "balanceOf",
			Params: []any{custody}}, []any{&h.balances[i]})
	}
	req.AddCall(&ethrpc.Call{ABI: frontABI, Target: se.Front, Method: "clock"}, []any{&h.clock})
	for dir := range h.tops {
		req.AddCall(&ethrpc.Call{ABI: doorABI, Target: p.Address, Method: "quoteFillable",
			Params: []any{tokens[dir], tokens[1-dir], maxIn}}, []any{&h.tops[dir]})
	}
	var words [][32]byte
	req.AddCall(&ethrpc.Call{ABI: slotsABI, Target: se.Front, Method: "extSloads",
		Params: []any{rungSlots(se.Listing)}}, []any{&words})
	// the pool's version, compliance hook and lenders, in the same multicall: they are judged on the answers' bytes
	// (below), and what ethrpc reads of them here is read by nobody
	req.AddCall(&ethrpc.Call{ABI: poolABI, Target: custody.Hex(), Method: "poolCodeVersion"}, []any{new(uint32)})
	req.AddCall(&ethrpc.Call{ABI: poolABI, Target: custody.Hex(), Method: "complianceConfig"},
		[]any{new(struct {
			Hook           common.Address
			Mask, HookType uint8
		})})
	req.AddCall(&ethrpc.Call{ABI: poolABI, Target: custody.Hex(), Method: "venueCount"}, []any{new(*big.Int)})
	for id := range uint8(maxLenders) {
		req.AddCall(&ethrpc.Call{ABI: poolABI, Target: custody.Hex(), Method: "venueInfo", Params: []any{id}},
			[]any{new([10]any)})
	}
	for dir := range 2 {
		req.AddCall(&ethrpc.Call{ABI: poolABI, Target: custody.Hex(), Method: "swapSteps",
			Params: []any{tokens[dir], tokens[1-dir], new(big.Int)}}, []any{new(*big.Int)})
	}
	resp, err := t.cfg.tryHead(req)
	if err != nil {
		return h, err
	}
	if resp.BlockNumber == nil {
		return h, ErrNoBlockNumber
	}
	h.result, h.block = resp.Result, resp.BlockNumber
	// req.Calls is every call sent, an Arbitrum chain's block number after the head reads (tryHead)
	if rets, bad := unpackResults("tryBlockAndAggregate", resp.RawResponse, len(req.Calls)); bad == nil {
		h.poolViews, h.lenderViews = [2][]byte(rets[7:lendersAt]), rets[lendersAt:stepCapsAt]
		h.stepCapViews = [2][]byte(rets[stepCapsAt:headReads])
	}
	// a view of another layout refuses the front: it is never read as a listing never reserved
	if len(h.result) > 0 && h.result[0] {
		if err := viewOf(h.view.View); err != nil {
			return h, err
		}
	}
	if len(h.result) == headReads && h.result[6] {
		h.rungs = rungReadOf(words)
	}
	if resp.Request != nil && resp.Request.RawCallMsg.To != nil {
		multicall := *resp.Request.RawCallMsg.To
		h.multicall = &multicall
	}
	return h, nil
}

var _ pool.IPoolTrackerWithSchedule = (*PoolTracker)(nil)

// probeSizes is one direction's sizes: the shared ladder grid (a sweep by the input token's decimals at first,
// then a grid dense at the last ladder's knee), plus twice and four times the last ladder's top, so a listing whose
// depth grew is followed up. The input side's balance is no cap: the input is paid in.
func (t *PoolTracker) probeSizes(p entity.Pool, dir int, outputReserve *big.Int) []*big.Int {
	var prev Extra
	if p.Extra != "" {
		_ = json.Unmarshal([]byte(p.Extra), &prev)
	}
	var guide ladder.Extra
	for d, l := range prev.ladders() {
		for _, point := range l {
			if point[0] == nil || point[1] == nil {
				continue
			}
			guide.Ladders[d] = append(guide.Ladders[d], ladder.Point{point[0].Float64(), point[1].Float64()})
		}
	}
	guideBytes, _ := json.Marshal(guide)
	q := p
	q.Extra = string(guideBytes)
	sizes := ladder.SamplePoints(q, dir, nil, outputReserve)
	if l := prev.ladders()[dir]; len(l) > 0 && l[len(l)-1][0] != nil {
		top := l[len(l)-1][0].ToBig()
		sizes = append(sizes, new(big.Int).Lsh(top, 1), new(big.Int).Lsh(top, 2))
	}

	out := sizes[:0:0]
	for _, s := range sizes {
		if s != nil && s.Sign() > 0 && s.Cmp(maxPointInput) < 0 {
			out = append(out, s)
		}
	}
	sort.Slice(out, func(a, b int) bool { return out[a].Cmp(out[b]) < 0 })
	deduped := out[:0]
	for _, s := range out {
		if len(deduped) == 0 || s.Cmp(deduped[len(deduped)-1]) != 0 {
			deduped = append(deduped, s)
		}
	}
	return deduped
}

// askInputs are what a quoted refresh's sizes are drawn from beside its last state: the listing's doorView, each side's
// top (where its quoteFillable answered: topsOK), the front's words (rungRead), the reserves, whether the listing has a
// credit mode, and whether its front's words are read by their layout.
type askInputs struct {
	view     DoorView
	tops     [2]fillableOut
	topsOK   [2]bool
	rungs    rungRead
	reserves [2]*big.Int
	credit   bool
	layout   bool
	// lefts are each direction's "left" (ladderLefts)
	lefts [2]*big.Int
	// maxPoolSteps comes from the current head, including on a warm refresh.
	maxPoolSteps [2]uint8
	// stepBounds are optional Step-1/Step-2 boundary inputs (step1BoundIn) to bracket in endSizes.
	stepBounds [2]*big.Int
}

// Two one-step operations can cost different amounts on the same side.
func (a *askInputs) stepBound(last *Credit, dir int) *big.Int {
	if a.maxPoolSteps[dir] < 2 {
		return nil
	}
	if bound := a.stepBounds[dir]; bound != nil {
		return bound
	}
	return lastStepBound(last, dir)
}

// sizes are each direction's sizes to ask the door at on p's state: the shared ladder grid (probeSizes) and the
// side's top, and on a front whose words are read by their layout, the listing's minimum fill and a point on every
// level's end, or with a credit mode the sizes about the end of what its pool fills from its own tokens (endSizes).
func (a *askInputs) sizes(t *PoolTracker, p entity.Pool) (points [2][]*big.Int) {
	var last Extra
	if a.layout && p.Extra != "" {
		_ = json.Unmarshal([]byte(p.Extra), &last)
	}
	points = [2][]*big.Int{t.probeSizes(p, 0, gridReserve(p, 1, a.reserves[1], a.credit)),
		t.probeSizes(p, 1, gridReserve(p, 0, a.reserves[0], a.credit))}
	for dir := range points {
		// a side with nothing left (sold, or off by its quote) fills nothing: no size is asked of it
		if a.lefts[dir] == nil || a.lefts[dir].Sign() == 0 {
			points[dir] = nil
			continue
		}
		var depth *big.Int
		if top := a.tops[dir].FillableAmountIn; a.topsOK[dir] && top != nil && top.Sign() > 0 &&
			top.Cmp(maxPointInput) < 0 {
			depth = top
			points[dir] = withSize(points[dir], depth)
		}
		if !a.layout {
			points[dir] = underDepth(points[dir], depth)
			continue
		}
		var first Point
		l := last.ladders()[dir]
		if len(l) > 0 {
			first = l[0]
		}
		var sizes []*big.Int
		// a point on every level's end, read from the quote's high half (ladderEdges): between two neighbouring sizes
		// the walk is then on one level. Not on a listing with a credit mode, where each size costs a plan beside its
		// quote in the one pinned call: once it has a ladder it is asked about the end of what its pool fills from its
		// own tokens, and nothing past the side's last level, which no route fills either
		edges := ladderEdges(a.view, dir, a.rungs)
		if !a.credit {
			points[dir] = withEdges(points[dir], edges)
		} else if last.Credit != nil || a.stepBounds[dir] != nil {
			var fromDir int
			if last.Credit != nil {
				fromDir = last.Credit.From[dir]
			}
			sizes = endSizes(l, fromDir, a.reserves[1-dir], a.stepBound(last.Credit, dir))
		}
		for _, size := range sizes {
			if size.Sign() > 0 && size.Cmp(maxPointInput) < 0 {
				points[dir] = withSize(points[dir], size)
			}
		}
		if a.credit && len(l) > 0 && len(edges) > 0 {
			points[dir] = slices.DeleteFunc(points[dir], func(s *big.Int) bool {
				return s.Cmp(edges[len(edges)-1]) > 0 && (depth == nil || s.Cmp(depth) > 0)
			})
		}
		// and one a little over the listing's minimum fill, credit mode or none, as the least: where the minimum is near
		// the depth, the grid alone finds one passing size and the ladder quotes only it
		points[dir] = underDepth(overMinimum(points[dir], minSize(a.view, dir, a.rungs, first)), depth)
	}
	return points
}

// sizingPool is p, or where p's state holds no ladder (a refresh no answer covers writes none once the last state has
// ended), p with the Extra and reserves of the last state that held one (g), so the sizes of the refresh that next
// quotes it are drawn on the ladder it last had, not the first refresh's sweep. Sizes only: no output is taken from g.
func sizingPool(p entity.Pool, g *sizeGuide) entity.Pool {
	if g == nil {
		return p
	}
	var e Extra
	if p.Extra != "" && json.Unmarshal([]byte(p.Extra), &e) == nil {
		if l := e.ladders(); len(l[0]) > 0 || len(l[1]) > 0 {
			return p
		}
	}
	p.Extra, p.Reserves = g.extra, slices.Clone(g.reserves)
	return p
}

// pinned is the refresh's pinned read: the block's time and number, the moment the front's clock reads in it (ms,
// moment) and BaseTime's reading there, the door's quote at every size of both directions at it (nil where the door
// refused), the front proxy's implementation (where quoted; the zero address where its answer is no word), the
// listing's session word (where asked; nil where its answer is no word) and, where it is bound to a guarded source, the
// longest hold of its lanes, and whether the source it reads now is guarded.
type pinned struct {
	time       uint64
	number     uint64
	ms         uint64
	baseTimeMs *big.Int // BaseTime's answer, on a block-count clock
	outputs    [2][]*big.Int
	// routed is, where the sizes' classes were read (planRead), whether the front's plan routes each size (classify);
	// nil where they were not
	routed [2][]bool
	// stepPlans and stepOK are, where per-size swapSteps plans were read (stepRead), each size's decoded plan and
	// whether it decoded validly.
	stepPlans [2][]swapStepPlan
	stepOK    [2][]bool
	session   *big.Int
	// implementation is the front proxy's ERC-1967 implementation
	implementation common.Address
	// guarded is whether the listing is bound to a guarded source, and holdMs the longest HOLD_MS of those sources'
	// lanes, defaultHoldMs for one that does not answer
	guarded bool
	holdMs  uint64
}

// probe reads the block's time, and on a block-count clock BaseTime's milliseconds, each guarded source's lane's hold
// (lanes, HOLD_MS), and asks the door's quote at every size of both directions, in one multicall pinned to block, and
// where quoted reads the front proxy's implementation at that block beside it, where session the listing's session
// word, and where bound to a guarded source its live source word (record word 2), in one batch. Where plan is set (a
// listing with a credit mode), the front's plan of every size is asked beside its quote in the same multicall, and each
// size classed by it (classify).
func (t *PoolTracker) probe(ctx context.Context, multicall, door, front common.Address, listing uint32,
	tokens [2]common.Address, points [2][]*big.Int, block *big.Int, quoted, session bool,
	c frontClock, lanes []common.Address, o override, plan *planRead, steps *stepRead, ce *headEntry, r rungRead,
	pf *prefetch) (s pinned, err error) {
	calls := []call{{abi: &abi.Multicall3ABI, target: multicall, method: "getCurrentBlockTimestamp"},
		{abi: &baseTimeABI, target: c.baseTime, method: "timestampMs"}}
	if c.ClockMode.Uint64() != clockBlocks || c.baseTime == (common.Address{}) {
		calls = calls[:1]
	}
	timed := len(calls)
	// in a block override's block (o), its number (and BEP-706 precompile where set) too, so a sample run elsewhere is caught
	if o.time != 0 {
		calls = append(calls, blockCalls(multicall, o)[1:]...)
	}
	holds := len(calls)
	for _, lane := range lanes {
		calls = append(calls, call{abi: &laneABI, target: lane, method: "HOLD_MS"})
	}
	head := len(calls)
	calls = append(calls, quoteCalls(door, tokens, points)...)
	planned := len(calls)
	calls = append(calls, plan.calls(door, tokens, points)...)
	stepped := len(calls)
	calls = append(calls, steps.calls(tokens, points)...)
	// the multicall's answers where the head read asked them all ahead (pf): in a block override's block, on the block
	// reads the head read made, with no BaseTime and no lane read
	var rets [][]byte
	if asked, ok := pf.answers(points, plan != nil, steps != nil); ok && o.time != 0 && timed == 1 && len(lanes) == 0 &&
		len(pf.block) == head {
		rets = append(slices.Clone(pf.block), asked...)
	}
	var raw hexutil.Bytes
	var ses, impl hexutil.Bytes
	var batch []rpc.BatchElem
	if rets == nil {
		elem, err := multicallElem(multicall, calls, block, o, &raw)
		if err != nil {
			return s, err
		}
		batch = append(batch, elem)
	}
	// the words the head fixes, read once a head where the refresh keeps them (ce)
	fixed := ce.getFixed(quoted, session)
	if fixed != nil {
		impl, ses = fixed.impl, fixed.ses
	} else {
		// the implementation the head read took from the front's storage at block (r), where the front answered it: the
		// same word
		if quoted && r.ok {
			impl = common.BytesToHash(r.implementation[:]).Bytes()
		} else if quoted {
			batch = append(batch, rpc.BatchElem{Method: "eth_getStorageAt",
				Args: []any{front, implementationSlot, hexutil.EncodeBig(block)}, Result: &impl})
		}
		if session {
			batch = append(batch, rpc.BatchElem{Method: "eth_getStorageAt",
				Args: []any{front, sessionSlot(listing), hexutil.EncodeBig(block)}, Result: &ses})
		}
	}
	if len(batch) > 0 {
		if err := eth.BatchCallWithRetry(ctx, t.ethrpcClient.GetETHClient().Client(), batch,
			eth.DefaultBatchRetry); err != nil {
			return s, err
		}
	}
	for _, b := range batch {
		if b.Error != nil {
			return s, b.Error
		}
	}
	// an implementation not read is the zero address, which no front lists
	if quoted && len(impl) == common.HashLength {
		s.implementation = common.BytesToAddress(impl)
	}
	// a session word not read is nil: the listing is not quoted (phasesMeet)
	if session && len(ses) == common.HashLength {
		s.session = new(big.Int).SetBytes(ses)
	}
	if fixed == nil && ce != nil {
		ce.setFixed(&probeFixed{quoted: quoted, session: session, impl: impl, ses: ses})
	}
	if rets == nil {
		if rets, err = unpackTry(raw, len(calls)); err != nil {
			return s, err
		}
	}
	ts := unpackUint(&abi.Multicall3ABI, "getCurrentBlockTimestamp", rets[0])
	if ts == nil || !ts.IsUint64() || ts.Sign() == 0 {
		return s, ErrInvalidState
	}
	s.time, s.number = ts.Uint64(), block.Uint64()
	if timed > 1 {
		s.baseTimeMs = unpackUint(&baseTimeABI, "timestampMs", rets[1])
	}
	// a node that ran it outside a block override's block (a /state answer's target block, which reads no BaseTime) gave
	// no sample of it
	if o.time != 0 {
		if !readsBlock(rets[:holds], o, o.number) {
			return s, ErrMisplaced
		}
		s.number = o.number
	}
	// a lane whose hold is not read holds for the most any lane does
	s.guarded = len(lanes) > 0
	for _, ret := range rets[holds:head] {
		hold := uint64(defaultHoldMs)
		if v := unpackUint(&laneABI, "HOLD_MS", ret); v != nil && v.IsUint64() {
			hold = v.Uint64()
		}
		s.holdMs = max(s.holdMs, hold)
	}
	s.ms = c.moment(s.time, s.number, s.baseTimeMs)
	s.outputs = readQuotes(rets[head:planned], points)
	if plan != nil {
		s.outputs, s.routed = classify(s.outputs, readPlans(rets[planned:stepped], points))
	}
	if steps != nil {
		s.stepPlans, s.stepOK = steps.readStepPlans(rets[stepped:], points)
	}
	return s, nil
}

// probeStepEdges samples any missing flanking step1BoundIn sizes (step1BoundIn - step1BoundIn/256
// and step1BoundIn + step1BoundIn/256) discovered by the pinned read and merges them in sorted
// order into points and s before sampleWindow runs, so poll 1 and boundary shifts bracket the Step-1/Step-2
// edge immediately without placing exact step1BoundIn on the sampled ladder.
func (t *PoolTracker) probeStepEdges(ctx context.Context, multicall, door common.Address, tokens [2]common.Address,
	points [2][]*big.Int, block *big.Int, o override, plan *planRead, steps *stepRead, ask *askInputs,
	s pinned, bounds [2]*big.Int) ([2][]*big.Int, pinned, error) {
	if steps == nil {
		return points, s, nil
	}
	var missing [2][]*big.Int
	for dir := range 2 {
		cands := stepEdgeSizes(bounds[dir])
		if len(cands) == 0 {
			continue
		}
		var depth, depthTop *big.Int
		if ask != nil && ask.topsOK[dir] {
			if top := ask.tops[dir].FillableAmountIn; top != nil && top.Sign() > 0 && top.Cmp(maxPointInput) < 0 {
				depth = top
				depthTop = new(big.Int).Sub(depth, new(big.Int).Rsh(depth, 10))
			}
		}
		for _, sz := range cands {
			if depth != nil && sz.Cmp(depthTop) > 0 && sz.Cmp(depth) <= 0 {
				continue
			}
			if _, found := slices.BinarySearchFunc(points[dir], sz, (*big.Int).Cmp); found {
				continue
			}
			missing[dir] = withSize(missing[dir], sz)
		}
	}
	if len(missing[0]) == 0 && len(missing[1]) == 0 {
		return points, s, nil
	}
	var calls []call
	if o.time != 0 {
		calls = append(calls, blockCalls(multicall, o)...)
	}
	head := len(calls)
	calls = append(calls, quoteCalls(door, tokens, missing)...)
	planned := len(calls)
	calls = append(calls, plan.calls(door, tokens, missing)...)
	stepped := len(calls)
	calls = append(calls, steps.calls(tokens, missing)...)
	var raw hexutil.Bytes
	elem, err := multicallElem(multicall, calls, block, o, &raw)
	if err != nil {
		return points, s, err
	}
	batch := []rpc.BatchElem{elem}
	if err := eth.BatchCallWithRetry(ctx, t.ethrpcClient.GetETHClient().Client(), batch, eth.DefaultBatchRetry); err != nil {
		return points, s, err
	}
	if batch[0].Error != nil {
		return points, s, batch[0].Error
	}
	rets, err := unpackTry(raw, len(calls))
	if err != nil {
		return points, s, err
	}
	if o.time != 0 && !readsBlock(rets[:head], o, o.number) {
		return points, s, ErrMisplaced
	}
	mOuts := readQuotes(rets[head:planned], missing)
	mOuts, mRouted := classify(mOuts, readPlans(rets[planned:stepped], missing))
	mPlans, mOK := steps.readStepPlans(rets[stepped:], missing)
	for dir := range 2 {
		for k, sz := range missing[dir] {
			idx, found := slices.BinarySearchFunc(points[dir], sz, (*big.Int).Cmp)
			if found {
				continue
			}
			points[dir] = slices.Insert(points[dir], idx, sz)
			s.outputs[dir] = slices.Insert(s.outputs[dir], idx, mOuts[dir][k])
			s.routed[dir] = slices.Insert(s.routed[dir], idx, mRouted[dir][k])
			s.stepPlans[dir] = slices.Insert(s.stepPlans[dir], idx, mPlans[dir][k])
			s.stepOK[dir] = slices.Insert(s.stepOK[dir], idx, mOK[dir][k])
		}
	}
	return points, s, nil
}

// window is the blocks besides the pinned one, each a block override, in which each direction's ladder must hold, the
// last second a fill quoted from it lands (end), and the last second it may be quoted to where those samples cannot
// be read (0: no bound beyond end).
type window struct {
	at  [2][]override
	end [2]uint64
	cap [2]uint64
	// blind marks a direction whose samples no override places (the front's clock is one place does not follow): it
	// is quoted no later than its cap
	blind [2]bool
	// guarded: the listing is bound to a guarded source, and a direction any of whose samples is not read or placed
	// has no ladder
	guarded bool
	// keep are a direction's samples that, where one refuses every size, leave the pinned block's outputs standing,
	// quoted no later than its cap (a carried block on a front read through /state, builderWindow)
	keep [2][]override
	// targetMs is the time of the pinned block on a front read through /state, ms (Extra.ValidUntilMs), and zero on any
	// other
	targetMs uint64
}

// ends is each direction's last second a fill quoted from the state lands in: the state's age bound plus the
// inclusion allowance after its block, never after the listing's word ends (validUntil).
func (t *PoolTracker) ends(v DoorView, s pinned, c frontClock) (ends [2]uint64) {
	until := min(validUntil(v, c.MaxTtlMs.Uint64(), c.AgeSlackMs.Uint64()),
		s.time+uint64(maxAge/time.Second)+t.cfg.inclusionAllowance())
	return [2]uint64{until, until}
}

// sourcesApproved is whether every price source a listing is bound to is one its front may read (Front.approves: any,
// where its config names none), the binding read from the front's storage at block: the listing's source ids (record
// word 10, the primary and the backup where it has one, 32 bits each), each resolved to its entry (an entry is written
// once, never edited): the contract it names (bits 0-159) and its guard (bit 247). lanes are the contracts of the
// guarded entries among them, whose holds the window samples (window). Any source answers the front's call as it likes,
// so the door's quote, sampled by an eth_call, is what a fill pays only on a source that answers every call alike
// (README, Price sources). A listing bound to none, or to a source not approved, is not quoted; a word the node does
// not answer fails the refresh. ids is the listing's source ids word where the refresh has read it at block already
// (nil: it is read here), and entries the entries of source ids it has read at block already, by id (an id not in it is
// read here).
func (t *PoolTracker) sourcesApproved(ctx context.Context, front common.Address, listing uint32,
	block *big.Int, ids *big.Int, entries map[uint32]*big.Int) (approved bool, lanes []common.Address, err error) {
	f := t.cfg.front(hexutil.Encode(front[:]))
	if f == nil {
		return false, nil, nil
	}
	read := func(reads []eth.StorageRead) error {
		return eth.BatchGetStorageAtAtBlock(ctx, t.ethrpcClient.GetETHClient().Client(), front, reads, block,
			eth.DefaultBatchRetry)
	}
	if ids == nil {
		word := []eth.StorageRead{{Slot: sourceIdsSlot(listing)}}
		if err := read(word); err != nil {
			return false, nil, err
		}
		ids = word[0].Result.Big()
	}
	primary, backup := uint32(bits(ids, 0, 32)), uint32(bits(ids, 32, 32))
	if primary == 0 {
		return false, nil, nil
	}
	bound := []uint32{primary}
	if backup != 0 {
		bound = append(bound, backup)
	}
	got := make([]*big.Int, len(bound))
	var reads []eth.StorageRead
	var at []int
	for k, id := range bound {
		if e, ok := entries[id]; ok {
			got[k] = e
			continue
		}
		reads, at = append(reads, eth.StorageRead{Slot: sourceSlot(id)}), append(at, k)
	}
	if err := read(reads); err != nil {
		return false, nil, err
	}
	for k, r := range reads {
		got[at[k]] = r.Result.Big()
	}
	for _, e := range got {
		if !f.approves(common.BigToAddress(e)) {
			return false, nil, nil
		}
		if lane := common.BigToAddress(e); e.Bit(entryGuardBit) == 1 && !slices.Contains(lanes, lane) {
			lanes = append(lanes, lane)
		}
	}
	return true, lanes, nil
}

// fenceSession is the fence kind SESSION (scopes bits 1-2).
const fenceSession = 3

// phasesMeet is whether a SESSION listing is left out, by its session word (record word 13, read at the state's block)
// and its settings word: its session word was not read (nil), or it has a closed phase that may begin under two seconds
// after its open phase ends. The open phase ends by the listing's max age (settings bits 48-63, ms), and the closed one
// begins where the print is closedAfter old (session bits 0-15, s; 0 for no closed phase). In between the door refuses,
// and inside either phase no output falls as time passes: the closed phase holds each level to a band around the stale
// print that only widens. printLife asks once in every second, its asks under two seconds apart, so over a shorter gap
// two could pass, one in each phase, with fills between them that are refused or, as the closed phase begins, paid
// less. A SESSION listing with no closed phase is quoted as a PRINT listing is.
func phasesMeet(session, settings *big.Int) bool {
	if session == nil {
		return true
	}
	closedAfterMs := bits(session, 0, 16) * 1000
	return closedAfterMs != 0 && closedAfterMs < bits(settings, 48, 16)+2000
}

// printed is whether a listing of binding scopes reads a price print: its fence kind (bits 1-2) PRINT (0) or SESSION
// (3), a tied listing's included (which is not quoted).
func printed(scopes uint8) bool {
	k := (scopes >> 1) & 3
	return k == 0 || k == 3
}

// printLife bounds the window of a listing that reads a price print. read: it was asked.
type printLife struct {
	read bool
	// until is each direction's last second the door still fills in, on the pinned state
	until [2]uint64
	// blind marks a direction whose bound could not be placed: it is quoted no later than the block's own second
	blind [2]bool
}

// printLife asks, for a listing that reads a price print, in which seconds up to each direction's end the door still
// fills the least size it filled at the block, each in the second's last block (place) on the pinned block's state, in
// one batch: on that state no later print lands, so the print ages, and past its source's window or the listing's
// max age the front refuses every size. A direction's bound is the last second of the run from the block's that
// fills, before its first refusal. Each sample reads its block's time and number beside its quotes, as the window's do
// (sampleWindow), and one the node refuses fails the refresh. A SESSION listing with a closed phase fills again once its
// print is old enough for it: a run that begins in the open phase ends in the refusals between the two (phasesMeet).
func (t *PoolTracker) printLife(ctx context.Context, multicall, door common.Address, tokens [2]common.Address,
	points [2][]*big.Int, block *big.Int, s pinned, c frontClock, ends [2]uint64) (life printLife, err error) {
	life.read = true
	var least [2]*big.Int
	for dir := range 2 {
		life.until[dir] = s.time
		for i, out := range s.outputs[dir] {
			if out != nil {
				least[dir] = points[dir][i]
				break
			}
		}
	}
	type probe struct {
		at    uint64
		o     override
		sized [2][]*big.Int
	}
	var probes []probe
	for at := s.time + 1; at <= max(ends[0], ends[1]); at++ {
		o, ok := c.place(at*1000 + 999)
		if !ok {
			// no override places the second's last block: the print's life cannot be read
			life.blind = [2]bool{true, true}
			return life, nil
		}
		pr := probe{at: at, o: o}
		for dir := range 2 {
			if least[dir] != nil && at <= ends[dir] {
				pr.sized[dir] = []*big.Int{least[dir]}
			}
		}
		probes = append(probes, pr)
	}
	if len(probes) == 0 {
		return life, nil
	}
	raws := make([]hexutil.Bytes, len(probes))
	batch := make([]rpc.BatchElem, len(probes))
	for k, pr := range probes {
		calls := append(t.cfg.blockCalls(multicall, pr.o), quoteCalls(door, tokens, pr.sized)...)
		if batch[k], err = multicallElem(multicall, calls, block, pr.o, &raws[k]); err != nil {
			return life, err
		}
	}
	if err := eth.BatchCallWithRetry(ctx, t.ethrpcClient.GetETHClient().Client(), batch,
		eth.DefaultBatchRetry); err != nil {
		return life, err
	}
	var done [2]bool
	for k, pr := range probes {
		if batch[k].Error != nil {
			return life, batch[k].Error
		}
		head := len(blockCalls(multicall, pr.o))
		rets, err := unpackTry(raws[k], head+len(pr.sized[0])+len(pr.sized[1]))
		if err != nil {
			return life, err
		}
		number := pr.o.number
		if number == 0 {
			number = block.Uint64()
		}
		read, outs := readsBlock(rets, pr.o, number), readQuotes(rets[head:], pr.sized)
		for dir := range 2 {
			if done[dir] || len(pr.sized[dir]) == 0 {
				continue
			}
			switch {
			case !read:
				life.blind[dir], done[dir] = true, true
			case outs[dir][0] == nil:
				done[dir] = true
			default:
				life.until[dir] = pr.at
			}
		}
	}
	return life, nil
}

// window plans the samples a direction's ladder needs to hold for every fill quoted from it. A fill quoted from the
// state lands by the state's age bound plus the inclusion allowance after the block, and never after the listing's
// word ends, nor, on a listing that reads a price print, after that print's life (life): that
// second, end. No level moves with age: over [block time, end] a size pays least at the block's time, in end's last
// block (where a word or a print ends), or, on a guarded source, in a block of its hold. Those are
// sampled, each in the block in which the front's clock reads that latest moment (place; where it reads BaseTime, at
// the moment itself, end's at its second's last millisecond), so a sample is never younger than a fill in its second.
// A guarded source prices a side at the worst print its lane still holds, and once the lane's hold (HOLD_MS, read from
// the lane at the state's block; defaultHoldMs where it cannot be read) has passed since the post that replaced a
// print, at the kept print alone, a better price: so every block from the state's to the first at or after the hold's
// end is sampled, the side's top refused there where its output bound binds. A tied listing, whose price may fall as
// its print ages in other ways, is not quoted.
//
// Where the node ignores a block override (its block, or BaseTime's state), or the front's clock is one no override
// places, the direction is blind: quoted no later than the block's time, as one whose print life could not be placed
// is. On a guarded listing a direction any of whose samples is not placed or read is not quoted
// (sampleWindow), nor is any direction where the front's clock reads BaseTime: a block there may store any sub-second,
// so the hold's blocks are not a few steps from the state's.
func (t *PoolTracker) window(s pinned, c frontClock, ends [2]uint64, life printLife) window {
	var w window
	for dir := range 2 {
		end := ends[dir]
		if life.read {
			end = min(end, life.until[dir])
		}
		w.end[dir], w.cap[dir] = end, s.time
		if life.blind[dir] {
			w.blind[dir] = true
			continue
		}
		if end <= s.time {
			continue
		}
		last, ok := c.place(end*1000 + 999)
		if !ok {
			w.blind[dir] = true
		}
		// a guarded source prices the side at the worst print its lane holds, and once the hold ends at the kept print
		// alone, a better price: every block from the state's to the first at or after the hold's end. Where the front
		// reads BaseTime a block may store any sub-second, so a moment just before the hold ends is no step from the
		// state's: the direction is not quoted (blind, on a guarded listing). Nor is it on a lane that answers a longer
		// hold than defaultHoldMs: anyone may register one, and each block of it would cost the node every size again
		if s.guarded && (s.holdMs > defaultHoldMs || c.ClockMode.Uint64() == clockBlocks && c.reads == readsBaseTime) {
			w.blind[dir] = true
		} else if s.guarded {
			step := uint64(1000)
			if c.ClockMode.Uint64() == clockBlocks {
				step = blockMs
			}
			for k := uint64(1); (k-1)*step < s.holdMs; k++ {
				o, ok := c.firstFrom(s.ms + k*step)
				if !ok {
					w.blind[dir] = true
					break
				}
				if o.time > end {
					break
				}
				w.at[dir] = append(w.at[dir], o)
			}
		}
		if !w.blind[dir] {
			w.at[dir] = append(w.at[dir], last)
		}
	}
	w.guarded = s.guarded
	return w
}

// sampleWindow asks the door's quote at every size again in each of the window's blocks, on the pinned block's
// state, in one batch, and keeps per size the least output of every sample (nil where any refused). Each sample reads
// the block's time and number first, beside its quotes: a sample in which they are not the override's, from a node
// that took the override and ignored it, is no sample, and one the node refuses fails the refresh, save the carried
// block's (w.keep, one list for both directions), which is none too. caps[dir] is the direction's quoting bound where a
// sample it needed was not read, or where a direction the window keeps (w.keep) was refused every size there (0: none);
// on a guarded listing such an unread direction has no ladder. Where plan is set (a listing with a credit mode), each
// sample asks the front's plan of every size beside its quote, and a size whose class there is none, or not the pinned
// block's (s.routed), is no point.
func (t *PoolTracker) sampleWindow(ctx context.Context, multicall, door common.Address, tokens [2]common.Address,
	points [2][]*big.Int, block *big.Int, s pinned, w window, plan *planRead, steps *stepRead,
	pf *prefetch) (outputs [2][]*big.Int, stepFlipped [2][]bool, caps [2]uint64, err error) {
	for dir := range 2 {
		outputs[dir] = slices.Clone(s.outputs[dir])
	}
	var pinnedStepGas [2][]int64
	var hardFail [2][]bool
	if steps != nil {
		for dir := range 2 {
			n := len(points[dir])
			stepFlipped[dir] = make([]bool, n)
			pinnedStepGas[dir] = make([]int64, n)
			hardFail[dir] = make([]bool, n)
			for i := range n {
				if i < len(s.outputs[dir]) && s.outputs[dir][i] != nil &&
					i < len(s.routed[dir]) && s.routed[dir][i] &&
					i < len(s.stepOK[dir]) && s.stepOK[dir][i] {
					if g := t.stepGas.gasForPlan(s.stepPlans[dir][i], steps.kinds[dir]); g > 0 {
						pinnedStepGas[dir][i] = g
						continue
					}
				}
				hardFail[dir][i] = true
			}
		}
	}
	var drop [2]bool
	for dir := range 2 {
		if w.blind[dir] {
			caps[dir] = w.cap[dir]
			drop[dir] = w.guarded
		}
	}
	// a guarded listing's direction with a sample unread or unplaced is not quoted
	defer func() {
		for dir := range 2 {
			if drop[dir] {
				outputs[dir] = make([]*big.Int, len(points[dir]))
				stepFlipped[dir] = nil
			}
		}
	}()
	var blocks []override
	for _, os := range w.at {
		for _, o := range os {
			if !slices.Contains(blocks, o) {
				blocks = append(blocks, o)
			}
		}
	}
	if len(blocks) == 0 {
		return outputs, stepFlipped, caps, nil
	}
	raws := make([]hexutil.Bytes, len(blocks))
	masks := make([][2]bool, len(blocks))
	// a sample's answers where the head read asked them all ahead (pf), else asked here: batch[j] is blocks[asked[j]]
	served := make([][][]byte, len(blocks))
	var batch []rpc.BatchElem
	var asked []int
	for k, o := range blocks {
		var sized [2][]*big.Int
		for dir := range 2 {
			if slices.Contains(w.at[dir], o) {
				masks[k][dir], sized[dir] = true, points[dir]
			}
		}
		if rets, ok := pf.sample(multicall, o, sized, plan != nil, steps != nil); ok {
			served[k] = rets
			continue
		}
		calls := append(t.cfg.blockCalls(multicall, o), quoteCalls(door, tokens, sized)...)
		calls = append(calls, plan.calls(door, tokens, sized)...)
		calls = append(calls, steps.calls(tokens, sized)...)
		elem, err := multicallElem(multicall, calls, block, o, &raws[k])
		if err != nil {
			return outputs, stepFlipped, caps, err
		}
		batch, asked = append(batch, elem), append(asked, k)
	}
	if len(batch) > 0 {
		if err := eth.BatchCallWithRetry(ctx, t.ethrpcClient.GetETHClient().Client(), batch,
			eth.DefaultBatchRetry); err != nil {
			return outputs, stepFlipped, caps, err
		}
	}
	failed := make([]bool, len(blocks))
	for j, k := range asked {
		if failed[k] = batch[j].Error != nil; failed[k] && !slices.Contains(w.keep[0], blocks[k]) {
			return outputs, stepFlipped, caps, batch[j].Error
		}
	}
	perSize := prefetchPasses(plan != nil, steps != nil)
	for k := range blocks {
		var sized [2][]*big.Int
		for dir := range 2 {
			if masks[k][dir] {
				sized[dir] = points[dir]
			}
		}
		rets := served[k]
		if rets == nil && !failed[k] {
			head := len(blockCalls(multicall, blocks[k]))
			if rets, err = unpackTry(raws[k], head+perSize*(len(sized[0])+len(sized[1]))); err != nil {
				return outputs, stepFlipped, caps, err
			}
		}
		number := blocks[k].number
		if number == 0 {
			number = block.Uint64()
		}
		if failed[k] || !readsBlock(rets, blocks[k], number) {
			// the node refused the override, or ignored it: no sample, and the direction quoted no later than its cap
			for dir := range 2 {
				if masks[k][dir] {
					caps[dir] = w.cap[dir]
					drop[dir] = drop[dir] || w.guarded
				}
			}
			continue
		}
		head := len(blockCalls(multicall, blocks[k]))
		nSized := len(sized[0]) + len(sized[1])
		quotes := head + nSized
		later := readQuotes(rets[head:quotes], sized)
		// the sizes' classes there: a kept direction's refusal is the door's, before any size is classed
		classed, routed := later, [2][]bool{}
		plannedEnd := quotes
		if plan != nil {
			plannedEnd = quotes + nSized
			classed, routed = classify(later, readPlans(rets[quotes:plannedEnd], sized))
		}
		var laterPlans [2][]swapStepPlan
		var laterOK [2][]bool
		if steps != nil {
			laterPlans, laterOK = steps.readStepPlans(rets[plannedEnd:], sized)
		}
		for dir := range 2 {
			// a kept direction refused every size there: its pinned outputs stand, to its cap
			if masks[k][dir] && slices.Contains(w.keep[dir], blocks[k]) &&
				!slices.ContainsFunc(later[dir], func(o *big.Int) bool { return o != nil }) {
				caps[dir] = w.cap[dir]
				continue
			}
			for i, out := range classed[dir] {
				if plan != nil && out != nil && routed[dir][i] != s.routed[dir][i] {
					out = nil // a size the front routes in one block and fills inside custody in the other
				}
				if steps != nil && s.routed[dir][i] {
					if out == nil || !laterOK[dir][i] {
						hardFail[dir][i] = true
						stepFlipped[dir][i] = false
						out = nil
					} else {
						gLater := t.stepGas.gasForPlan(laterPlans[dir][i], steps.kinds[dir])
						if gLater <= 0 {
							hardFail[dir][i] = true
							stepFlipped[dir][i] = false
							out = nil
						} else if !hardFail[dir][i] &&
							(s.stepPlans[dir][i].stepCount != laterPlans[dir][i].stepCount ||
								pinnedStepGas[dir][i] != gLater) {
							// Routed own-funds paths 0..2 are equivalent at the same charge.
							stepFlipped[dir][i] = true
							out = nil
						}
					}
				}
				if cur := outputs[dir][i]; cur != nil && (out == nil || out.Cmp(cur) < 0) {
					outputs[dir][i] = out
				}
			}
		}
	}
	return outputs, stepFlipped, caps, nil
}

// blockCalls read the block's time and number, the block a sample in o ran in, and where o sets BaseTime or BNB
// Chain's BEP-706 millisecond precompile, that clock's timestampMs.
func blockCalls(multicall common.Address, o override) []call {
	calls := []call{{abi: &abi.Multicall3ABI, target: multicall, method: "getCurrentBlockTimestamp"},
		{abi: &abi.Multicall3ABI, target: multicall, method: "getBlockNumber"}}
	if o.baseTimeMs != 0 {
		calls = append(calls, call{abi: &baseTimeABI, target: o.baseTime, method: "timestampMs"})
	}
	if o.precompile {
		calls = append(calls, call{abi: &baseTimeABI, target: msPrecompile, method: "timestampMs"})
	}
	return calls
}

// readsBlockPlacement is whether blockCalls' time and number answers (and BaseTime's where set) match o.
func readsBlockPlacement(rets [][]byte, o override, number uint64) bool {
	if len(rets) < 2 {
		return false
	}
	ts := unpackUint(&abi.Multicall3ABI, "getCurrentBlockTimestamp", rets[0])
	n := unpackUint(&abi.Multicall3ABI, "getBlockNumber", rets[1])
	if ts == nil || n == nil || !ts.IsUint64() || !n.IsUint64() || ts.Uint64() != o.time || n.Uint64() != number {
		return false
	}
	if o.baseTimeMs == 0 {
		return true
	}
	if len(rets) < 3 {
		return false
	}
	ms := unpackUint(&baseTimeABI, "timestampMs", rets[2])
	return ms != nil && ms.IsUint64() && ms.Uint64() == o.baseTimeMs
}

// readsPrecompile is whether BNB Chain's millisecond precompile (0x70) answered wantMs when active at the head
// (msAnswered), or empty data when inactive.
func readsPrecompile(ret []byte, msAnswered bool, wantMs uint64) bool {
	if !msAnswered {
		return ret != nil && len(ret) == 0
	}
	if len(ret) != common.HashLength {
		return false
	}
	ms := unpackUint(&baseTimeABI, "timestampMs", ret)
	return ms != nil && ms.IsUint64() && ms.Uint64() == wantMs
}

// readsBlock is whether blockCalls' answers, the first of rets, are o's block time, number (the pinned block's where
// o names none) and BaseTime's or BEP-706's millisecond reading: a node that takes an override and ignores it, the
// block's, prevRandao's or the state's, ran the sample elsewhere.
func readsBlock(rets [][]byte, o override, number uint64) bool {
	if len(rets) < len(blockCalls(common.Address{}, o)) || !readsBlockPlacement(rets, o, number) {
		return false
	}
	if !o.precompile {
		return true
	}
	return readsPrecompile(rets[len(blockCalls(common.Address{}, o))-1], o.msAnswered, o.precompileMs)
}

// quoteCalls asks the door's quote at every size of both directions.
func quoteCalls(door common.Address, tokens [2]common.Address, points [2][]*big.Int) []call {
	var calls []call
	for dir := range points {
		for _, size := range points[dir] {
			calls = append(calls, call{abi: &doorABI, target: door, method: "quote",
				params: []any{tokens[dir], tokens[1-dir], size}})
		}
	}
	return calls
}

// readQuotes is quoteCalls' answers by direction and size: nil where the door refused.
func readQuotes(rets [][]byte, points [2][]*big.Int) (outputs [2][]*big.Int) {
	k := 0
	for dir := range points {
		outputs[dir] = make([]*big.Int, len(points[dir]))
		for i := range points[dir] {
			outputs[dir][i] = unpackUint(&doorABI, "quote", rets[k])
			k++
		}
	}
	return outputs
}

// withSize is sizes (ascending, distinct) with size in its place.
func withSize(sizes []*big.Int, size *big.Int) []*big.Int {
	i := sort.Search(len(sizes), func(i int) bool { return sizes[i].Cmp(size) >= 0 })
	if i < len(sizes) && sizes[i].Cmp(size) == 0 {
		return sizes
	}
	return slices.Insert(sizes, i, size)
}

// collectRun is a direction's ladder from its sizes (ascending) and the door's answers: the passing sizes from the
// smallest, up to the first refusal or falling output after it, at most maxLadderPoints. A size under the listing's
// minimum refuses below the run, a size past its depth above it; a refusal inside the run would leave a span the
// door may not fill, so the run ends there. On sizes the front's plan classes, collectClassedRun.
func collectRun(sizes, outputs []*big.Int, ok []bool) []Point {
	run, _ := collectClassedRun(sizes, outputs, ok, nil)
	return run
}

func orZero(v *big.Int, ok bool) *big.Int {
	if !ok || v == nil {
		return new(big.Int)
	}
	return v
}
