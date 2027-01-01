package efficientprop

import (
	"context"
	"fmt"
	"maps"
	"math/big"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/ethereum/go-ethereum/ethclient/gethclient"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
)

// On a front read through /state a listing's refresh reads, at the chain's head, things that do not change while the
// head stands (the door's view, the facts batch, the source binding), and then
// samples the door under the state override of the answer for the head's next block. The cache holds, a listing, the
// head-fixed reads under the head's hash and the priced result under the hash and the bytes of the listing's own
// override, so a refresh at the same head asks the node for the override's calls alone, and one at the same head
// under the same override for nothing but the head's hash. It is keyed on the hash, never the number: a head the chain
// replaced at the same height reads again. One entry a listing, held in the tracker's process; a refresh that finds
// the hash changed starts a new entry, and a refresh that cannot read the hash is not cached at all.

// headID is the chain's head as the tracker read it: its number and hash, and its milliseconds where the node gives
// them (BNB Chain's milliTimestamp; 0: not given).
type headID struct {
	number *big.Int
	hash   common.Hash
	ms     uint64
	// time is the head's second (0: not given)
	time uint64
}

// sharedHead is one front's head as last probed. Its lock is held through a probe, so the refreshes of the front's
// listings that come together wait for one probe and read its answer, which nothing writes after. A probe that failed
// is not kept: the next caller probes again. A probe has the /state read's time limit (stateTimeout), as that read is
// held under a lock like it.
type sharedHead struct {
	mu   sync.Mutex
	at   time.Time
	id   headID
	due  uint64 // the newest block of the logs the probe was made for (0: none)
	held bool
}

// headProbe is the chain's head, number and hash, for front f: the latest block read from the node, or the last probe's
// where that is under stateEvery old (the window the front's /state read is shared over: 250 ms, 100 ms on BNB Chain)
// and at or past due, the newest block of the logs that asked for the refresh (0: none), or was made for logs of due's
// block or a later one (a node behind them), so the listings of one front refreshed together ask the node once.
// Sharing delays seeing a new head no log names by up to that window, which does no harm: an answer for the new head's
// next block is not the held head's next, so the state of the held head's stands until the new one is read. ok is false
// where the node does not answer a block.
func (t *PoolTracker) headProbe(ctx context.Context, f *Front, due uint64) (id headID, ok bool) {
	s := t.heads[f.Address]
	if s == nil || t.stateEvery <= 0 {
		return t.readHead0(ctx)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if age := t.now().Sub(s.at); s.held && age >= 0 && age < t.stateEvery && max(s.id.number.Uint64(), s.due) >= due {
		return s.id, true
	}
	ctx, cancel := context.WithTimeout(ctx, t.stateTimeout(f))
	defer cancel()
	if id, ok = t.readHead0(ctx); ok && ctx.Err() == nil {
		s.id, s.at, s.due, s.held = id, t.now(), due, true
	}
	return id, ok
}

// readHead0 reads the chain's latest block's number, hash and second from the node, and its milliseconds where it
// gives them (milliTimestamp). They are taken only where they fall in the head's own second, which readBuilderHead
// checks against the second the head read answers (planHead; a plan drawn on the header's second before the facts are
// read stands only where the facts draw the same, headPlan.same).
func (t *PoolTracker) readHead0(ctx context.Context) (id headID, ok bool) {
	var res struct {
		Number *hexutil.Big    `json:"number"`
		Hash   common.Hash     `json:"hash"`
		Time   *hexutil.Uint64 `json:"timestamp"`
		Ms     *hexutil.Uint64 `json:"milliTimestamp"`
	}
	if err := t.ethrpcClient.GetETHClient().Client().CallContext(ctx, &res, "eth_getBlockByNumber", "latest",
		false); err != nil || res.Number == nil || res.Hash == (common.Hash{}) {
		return id, false
	}
	id = headID{number: res.Number.ToInt(), hash: res.Hash}
	if res.Time != nil {
		id.time = uint64(*res.Time)
	}
	if res.Ms != nil {
		id.ms = uint64(*res.Ms)
	}
	return id, true
}

// builderFacts are the head-fixed reads of readBuilderHead: the listing's doorView (and whether it answered), the
// multicall contract, the head's second, the front's clock (and whether it answered), the listing's slots, and its
// source ids and live source words where read, and the entries of its source ids where read with them (entries, by
// id: readFactsAhead).
type builderFacts struct {
	at        doorViewOut
	atOK      bool
	block     *big.Int
	multicall common.Address
	headTime  *big.Int
	clock     frontClock
	clockOK   bool
	// headMs is the head's milliseconds (taken from 0x70 whenever it answers a valid 32-byte reading in headTime's
	// second, else headID.ms; 0: not read)
	headMs uint64
	// msAnswered is whether BNB Chain's millisecond precompile (0x70) answered data at the head, and msOK whether its
	// head answer is valid (empty pre-BEP-706, or an exact 32-byte millisecond timestamp in headTime's second agreeing
	// with milliTimestamp whenever present, even across seconds)
	msAnswered, msOK bool
	slots            listingSlots
	slotted          bool
	ids, live        *big.Int
	entries          map[uint32]*big.Int
}

// factsHint is what a listing's facts named at an earlier head: its desk, its pair slot and its source ids. The next
// head's facts are read with them asked ahead, in one batch with the doorView (readFactsAhead); where the doorView
// names another desk or pair slot they are read again, and where the ids moved their entries are.
type factsHint struct {
	desk      uint32
	wordIndex uint8
	ids       *big.Int
}

// setPrecompile validates BNB Chain's millisecond precompile (0x70) reading ret at the head against headTime and the
// probed block header's milliTimestamp (headerMs; 0 when omitted).
func (f *builderFacts) setPrecompile(ret []byte, headerMs uint64) {
	f.msAnswered, f.msOK = false, false
	if f.headTime == nil || !f.headTime.IsUint64() || ret == nil {
		f.msAnswered = ret == nil
		return
	}
	headSec := f.headTime.Uint64()
	if len(ret) == 0 {
		f.msOK = true
		return
	}
	f.msAnswered = true
	if len(ret) != common.HashLength {
		return
	}
	ms := unpackUint(&baseTimeABI, "timestampMs", ret)
	if ms == nil || !ms.IsUint64() || ms.Uint64()/1000 != headSec {
		return
	}
	v := ms.Uint64()
	if headerMs != 0 && headerMs != v {
		return
	}
	f.headMs = v
	f.msOK = true
}

// guessAt is f as a guess of the facts of head hd, read before they are: f's binding, slots and words, at hd's block and
// second (and its milliseconds where the probe read them). Its plan stands only where the facts read at hd name the
// same (headPlan.same).
func (f *builderFacts) guessAt(hd headID) *builderFacts {
	g := *f
	g.block, g.headTime, g.headMs = hd.number, new(big.Int).SetUint64(hd.time), hd.ms
	return &g
}

// hint is the factsHint of f.
func (f *builderFacts) hint() *factsHint {
	if f == nil || !f.atOK {
		return nil
	}
	return &factsHint{desk: f.at.View.Desk, wordIndex: f.at.View.WordIndex, ids: f.ids}
}

// pricedOut is a refresh's result under one override: the pool's fields the refresh writes, and what the gate that
// stands outside the reads said (the desk's approval). word is the listing's quote word it was priced under, renews
// whether it stands where the maker renews that price (stands), and fullAt the unix second from which every size is to
// be asked for its quote again (0: none is), owed where it was already and this refresh put it off.
type pricedOut struct {
	word        common.Hash
	renews      bool
	fullAt      int64
	owed        bool
	extra       string
	reserves    entity.PoolReserves
	blockNumber uint64
	timestamp   int64
	desk        uint32
	approved    bool
}

// stands is whether p is what the door answers under word too, a quote word that differs from p's in its version and
// its maker's time alone (pricedKey), at the unix second now. Of the two a fill reads the time alone, and a later one
// only lifts a refusal: a word whose life is over, or that is older than the maker's last stop or than a side's last
// fill. So a state with a ladder on both sides stands under a later one, up to the target block's own time, past which a
// front may refuse a word as ahead of its clock, and until every size is due its quote.
func (p *pricedOut) stands(word common.Hash, targetMs uint64, now int64) bool {
	if p == nil || p.owed || word == p.word {
		return p != nil && !p.owed
	}
	at := makerMs(word)
	return p.renews && at >= makerMs(p.word) && at <= targetMs && (p.fullAt == 0 || now < p.fullAt)
}

// renewable is whether a listing's state stands where its maker renews the price: both sides are quoted, no asset module
// reads the maker's time, and no fill reads the word a block later, where its life may be over.
func renewable(v DoorView, ladders [2][]Point) bool {
	return len(ladders[0]) > 0 && len(ladders[1]) > 0 && !assetModule(v) && !carries(v)
}

// headEntry is one listing's cache at one head. hint is the listing's binding as an earlier head's facts named it,
// prev those facts, next and guide what its last quoted refresh named for the next (nextAsk, sizeGuide), and refused
// whether its pool refused it where a refresh last asked the pool (poolRefused), each carried to the entry of the next
// head (listingCache.at).
type headEntry struct {
	id      headID
	hint    *factsHint
	prev    *builderFacts
	next    *nextAsk
	guide   *sizeGuide
	refused bool

	mu       sync.Mutex
	facts    *builderFacts
	srcSet   bool
	srcOK    bool
	srcLanes []common.Address
	key      string
	priced   *pricedOut
}

// listingCache is the tracker's cache, an entry a listing door.
type listingCache struct {
	mu sync.Mutex
	m  map[common.Address]*headEntry
}

func newListingCache() *listingCache { return &listingCache{m: map[common.Address]*headEntry{}} }

// at is door's entry at head id, a new one (replacing any of another head) where it holds none. A new entry keeps the
// binding the entry it replaces named (headEntry.hint).
func (c *listingCache) at(door common.Address, id headID) *headEntry {
	c.mu.Lock()
	defer c.mu.Unlock()
	old := c.m[door]
	if old != nil && old.id.hash == id.hash {
		return old
	}
	e := &headEntry{id: id}
	if old != nil {
		e.hint = old.getHint()
		old.mu.Lock()
		e.prev, e.next, e.guide, e.refused = old.facts, old.next, old.guide, old.refused
		if e.prev == nil {
			e.prev = old.prev
		}
		old.mu.Unlock()
	}
	c.m[door] = e
	return e
}

// getHint is the listing's binding as this entry's facts name it, else as the entry it replaced named it.
func (e *headEntry) getHint() *factsHint {
	if e == nil {
		return nil
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if h := e.facts.hint(); h != nil {
		return h
	}
	return e.hint
}

// nextAsk is what a listing's next refresh will ask of its sizes, as its last quoted refresh names it: at the target
// block (first) and at each later sample of its window (later), and its doorView, whose scopes say which samples it takes.
// A refresh whose answer covers the listing asks them in its head read (prefetch).
type nextAsk struct {
	first, later asks
	view         DoorView
}

// sizeGuide is the last state of the listing that held a ladder, its Extra and reserves: the sizes of a refresh whose
// last state holds none (a refresh no answer covers writes none once the last state has ended) are drawn from it
// (sizingPool). Sizes only, never a price.
type sizeGuide struct {
	extra    string
	reserves entity.PoolReserves
}

// getPrev is the facts of the last head this listing's facts were read at, before this entry's.
func (e *headEntry) getPrev() *builderFacts {
	if e == nil {
		return nil
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.prev
}

func (e *headEntry) getNext() *nextAsk {
	if e == nil {
		return nil
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.next
}

func (e *headEntry) getGuide() *sizeGuide {
	if e == nil {
		return nil
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.guide
}

// setAsked keeps next, and guide where it is set.
func (e *headEntry) setAsked(next *nextAsk, guide *sizeGuide) {
	if e == nil {
		return
	}
	e.mu.Lock()
	e.next = next
	if guide != nil {
		e.guide = guide
	}
	e.mu.Unlock()
}

func (e *headEntry) getFacts() *builderFacts {
	if e == nil {
		return nil
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.facts
}

func (e *headEntry) setFacts(f *builderFacts) {
	if e == nil {
		return
	}
	e.mu.Lock()
	e.facts = f
	e.mu.Unlock()
}

func (e *headEntry) getSources() (ok bool, lanes []common.Address, held bool) {
	if e == nil {
		return false, nil, false
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.srcOK, slices.Clone(e.srcLanes), e.srcSet
}

func (e *headEntry) setSources(ok bool, lanes []common.Address) {
	if e == nil {
		return
	}
	e.mu.Lock()
	e.srcOK, e.srcLanes, e.srcSet = ok, slices.Clone(lanes), true
	e.mu.Unlock()
}

// getPriced is what was priced under key, and whether anything was priced at this head.
func (e *headEntry) getPriced(key string) (out *pricedOut, any bool) {
	if e == nil {
		return nil, false
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.priced != nil && e.key == key {
		return e.priced, true
	}
	return nil, e.priced != nil
}

func (e *headEntry) setPriced(key string, out *pricedOut) {
	if e == nil {
		return
	}
	e.mu.Lock()
	e.key, e.priced = key, out
	e.mu.Unlock()
}

// poolRefused is refuses, whether the listing's pool refuses it, where this refresh asked the pool (known), kept for one
// that does not, as one no answer covers: there it is what was kept.
func (e *headEntry) poolRefused(refuses, known bool) bool {
	if e == nil {
		return refuses
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if known {
		e.refused = refuses
	}
	return e.refused
}

// overrideKey is the bytes of the listing's own override in a form that names it whole: its target block's number and
// second (and its BEP-706 sub-second and precompile mode where set), and each account with its balance, nonce and slots
// in order. "none" where the head is read with no override.
func overrideKey(o override) string {
	if o.time == 0 || o.state == nil {
		return "none"
	}
	var b strings.Builder
	fmt.Fprintf(&b, "%d:%d", o.number, o.time)
	if o.precompile {
		fmt.Fprintf(&b, ".%03d:%t", o.precompileMs%1000, o.msAnswered)
	}
	accounts := make([]common.Address, 0, len(o.state.Overrides))
	for a := range o.state.Overrides {
		accounts = append(accounts, a)
	}
	slices.SortFunc(accounts, common.Address.Cmp)
	for _, a := range accounts {
		acct := o.state.Overrides[a]
		writeAccount(&b, a, acct)
	}
	return b.String()
}

// pricedKey is overrideKey of o but for the version and the maker's time of the listing's own quote word, by which its
// maker renews a price it keeps, and that word (zero where o writes none).
func pricedKey(o override, slots listingSlots) (key string, word common.Hash) {
	if o.state == nil {
		return overrideKey(o), word
	}
	acct := o.state.Overrides[slots.account]
	word, ok := acct.StateDiff[slots.stampAt]
	if !ok {
		return overrideKey(o), word
	}
	acct.StateDiff = maps.Clone(acct.StateDiff)
	acct.StateDiff[slots.stampAt] = common.BigToHash(new(big.Int).AndNot(word.Big(), renewedBits))
	state := *o.state
	state.Overrides = maps.Clone(state.Overrides)
	state.Overrides[slots.account] = acct
	o.state = &state
	return overrideKey(o), word
}

func writeAccount(b *strings.Builder, a common.Address, acct gethclient.OverrideAccount) {
	fmt.Fprintf(b, "|%s,%v,%d", a.Hex(), acct.Balance, acct.Nonce)
	slots := make([]common.Hash, 0, len(acct.StateDiff))
	for s := range acct.StateDiff {
		slots = append(slots, s)
	}
	slices.SortFunc(slots, common.Hash.Cmp)
	for _, s := range slots {
		fmt.Fprintf(b, ",%s=%s", s.Hex(), acct.StateDiff[s].Hex())
	}
}
