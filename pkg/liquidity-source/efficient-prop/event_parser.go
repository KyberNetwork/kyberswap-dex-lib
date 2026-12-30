package efficientprop

import (
	"context"
	"errors"
	"math/big"
	"slices"
	"sync"
	"time"

	"github.com/KyberNetwork/ethrpc"
	"github.com/KyberNetwork/logger"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/ethereum/go-ethereum/core/types"
	"github.com/ethereum/go-ethereum/crypto"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool/poolfactory"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/eth"
)

// EventParser maps the logs that move a listing's price or fill to its door, the pool, so the pool is refreshed at
// once rather than at its next scheduled refresh (PoolTracker.NextUpdateAt):
//   - the front's logs naming a listing: its fills (PoolFill, through any door or entry; with it the other listings of
//     its pool that the parser has learned, as they are quoted from the same tokens and loans), its book and controls posts
//     (DepthPosted, ControlsPosted), its status, settings, key, binding and asset module (PoolStatus, SettingsSet,
//     MakerKeySet, ListingBound, SourceDarkened, LeaseSet, AssetModuleSet), and its birth and end (PoolReserved,
//     PoolRegistered, PoolRetired, ListingDelisted, ListingRelisted). The door is the factory's CREATE2 address of the
//     listing id, computed here from the configured factory and the door codehash it answers (DOOR_CODEHASH(), read
//     once).
//   - the front's logs naming a desk, its stop, revive and key changes (DeskStopped, DeskRevived, DeskKeySet): the
//     doors of every listing bound to that desk.
//   - the front's pause and unpause of every fill (AllPaused, AllUnpaused), a pair's retirement (PairRetired), a
//     pair's or the protocol's asset module (AssetModuleSet of listing 0) and a lease set for every listing (LeaseSet
//     of listing 0): every door of the front's approved desks. The parser does not learn which pair a listing trades
//     on, so a pair's event refreshes every one of them.
//   - a desk's quote contract's DeskPush (a post of the desk's words) and LaneFill: the doors of every listing whose
//     updates that contract holds, however many share it. The contract is no configured address: the parser learns
//     each listing's from the front by its front's slot rule (doorView's desk, then deskCellOf), and
//     learns again when a contract or desk it does not know logs, once a desk is approved that it did not read, or
//     after a binding to an approved desk, or a binding or a source change of a listing it learned (rebound). The logs
//     name no listing, so a log refreshes every listing of the contract.
//   - a stored price lane's Posted (a post of its prints): the doors of every listing that reads a print (PRINT or
//     SESSION, not tied) bound to a source on that lane, its primary or its backup. The parser learns each listing's
//     binding from the front's storage (record word 10 and the entries it names), and learns again after a binding, as
//     for a desk, or a source change (a SettingsSet of kind 34, which setSource logs). A post that stored nothing, or of
//     a contract no such listing reads, maps to nothing and prompts no learning.
//   - a fill's Swapped (IPropAMM's event, once per settled fill). Its emitter follows the front's build. On a storage
//     build the door called logs it: that door. On a builder build (Ethereum, BNB Chain) the filling listing's quote
//     contract logs it and no door does, naming the front's caller its sender: where the sender is a door of a listing
//     that contract holds, that door, and else (a fill through the front's own entries) every door of the contract, as
//     for LaneFill. The topic is not ours alone (any IPropAMM venue logs it), so there a Swapped of an address that is
//     no approved desk's maps to nothing and prompts no learning.
//
// The parser learns the listings the lister reads, those the slot maps of the approved desks name
// (PoolsListUpdater.deskListings), live or not, so one that is live later is mapped as it is. A desk approved after a
// learning is in none of it: its listings are mapped from the next learning on, which any log that asks what the
// parser learned prompts once the last is relearnAfter old.
//
// On a builder chain (Ethereum, BNB Chain) a desk's update lands only with the block that fills against it and comes
// in /state (Front.Titan), not by a log: no desk logs DeskPush there (the storage build's) and no stored price lane
// posts. So the parser maps neither, and reads no listing's price binding; every other log above maps as it does
// elsewhere. On BNB Chain the builder's own door (a block door, which settles bundles it places a desk's update ahead
// of) logs no Swapped either: the desk's contract logs it, as for any other caller.
//
// On the storage chains (Base, Arbitrum One, Robinhood Chain) the desk is the packed desk, which logs DeskPush only
// where its record asks (byte 13, bit 5) and logs no LaneFill: a post it does not log is seen at the listing's next
// scheduled refresh, a second after its state's block.
type EventParser struct {
	cfg          *Config
	cfgErr       error
	ethrpcClient *ethrpc.Client
	fronts       map[common.Address]Front
	// builder: the chain is a builder chain, whose desks and lanes post by no log
	builder bool
	// hashes are the code hashes the fronts and their door factories answer, read once
	hashes *codeHashes
	// desks is the lister's maker gate: anyone may open a desk, bind listings to it and have them read an approved
	// lane, so a log that moves many listings is mapped to those of approved desks alone
	desks *approvedDesks
	// ids are those desks' ids on each front, by which a learning reads their slot maps
	ids *deskIDs

	mu sync.Mutex
	// known is what the parser last learned of the fronts (learnedAt); stale after a log that may change it (rebound)
	known     learned
	learnedAt time.Time
	stale     bool
	// reboundAt is the highest block of the logs that marked it stale: a learning at an earlier block does not have them
	reboundAt uint64
	// retryAt is when the parser may learn again after a learning that failed
	retryAt time.Time
	// alone is the log, by its index in its block, that gave the doors of each of the logs alike of a block mapped one
	// at a time, maxAlone of them at most
	alone map[aloneLogs]uint
}

// learned is what the parser learned of the fronts at one block: the doors of the listings whose updates each approved
// desk's quote contract holds (accounts: by the slot rule, one or several a contract), of each approved desk's, of each
// price lane those listings read, and of every listing of each front that its approved desks' slot maps name; and each
// door's maker, its listing's desk contract, where it is bound to one.
type learned struct {
	block    uint64
	accounts map[common.Address][]string
	desks    map[deskKey][]string
	lanes    map[common.Address][]string
	all      map[common.Address][]string
	makers   map[string]common.Address
	// pools are the doors of each pool's listings, and poolOf each door's pool
	pools  map[common.Address][]string
	poolOf map[string]common.Address
	// gate are the desk contracts approved when the learning began, whose slot maps it read: a desk approved since is
	// in none of the above
	gate map[common.Address]bool
	// unread: a front, or a front's listings' binding, could not be read, so what the learning before had of it is kept,
	// or a front's desk ids are not all searched yet, and any log makes the parser learn again once the learning is
	// relearnAfter old
	unread bool
}

// keep takes what old, the learning before, had of front, which this one could not read: its doors, their makers, its
// desks, and the contracts and lanes its doors hang on. A front old does not have is left out.
func (l *learned) keep(old learned, front common.Address) {
	l.unread = true
	doors, ok := old.all[front]
	if !ok {
		return
	}
	l.all[front] = doors
	for _, door := range doors {
		if maker, ok := old.makers[door]; ok {
			l.makers[door] = maker
		}
		l.fills(old.poolOf[door], door)
	}
	for k, bound := range old.desks {
		if k.front == front {
			l.desks[k] = bound
		}
	}
	addDoors(l.accounts, old.accounts, doors)
	addDoors(l.lanes, old.lanes, doors)
}

// fills adds door to pool's.
func (l *learned) fills(pool common.Address, door string) {
	if pool != (common.Address{}) {
		l.pools[pool], l.poolOf[door] = append(l.pools[pool], door), pool
	}
}

// addDoors adds to each contract in to its doors in from, those of doors alone.
func addDoors(to, from map[common.Address][]string, doors []string) {
	of := make(map[string]bool, len(doors))
	for _, door := range doors {
		of[door] = true
	}
	for contract, held := range from {
		for _, door := range held {
			if of[door] {
				to[contract] = append(to[contract], door)
			}
		}
	}
}

// deskKey is one front's desk.
type deskKey struct {
	front common.Address
	desk  uint32
}

var _ = poolfactory.RegisterFactoryCE(DexType, NewPoolFactory)

// relearnAfter is the least time between two learnings of the fronts prompted by a cell or desk the parser does not
// know.
const relearnAfter = 10 * time.Second

// relearnRetry is the least time between any two learnings, one that failed among them: neither a node that fails nor
// a listing bound again and again has the fronts read at each log that follows.
const relearnRetry = time.Second

// maxAlone is how many logs alike the parser remembers of those mapped one at a time, before it forgets them all: some
// blocks' worth.
const maxAlone = 4_096

// relearnTimeout is the longest a learning's node reads take together: it holds the parser's lock, at which every batch
// of logs and every log mapped alone waits.
const relearnTimeout = 5 * time.Second

var (
	topicDeskPush = cellABI.Events["DeskPush"].ID
	topicLaneFill = cellABI.Events["LaneFill"].ID
	topicSwapped  = cellABI.Events["Swapped"].ID // the door's on a storage build: one event, IPropAMM's
	topicPosted   = laneABI.Events["Posted"].ID
	topicPoolFill = frontABI.Events["PoolFill"].ID

	topicSettingsSet  = frontABI.Events["SettingsSet"].ID
	topicListingBound = frontABI.Events["ListingBound"].ID

	// listingTopic is the topic index of the listing id in each front event that names one
	listingTopic = func() map[common.Hash]int {
		m := map[common.Hash]int{}
		for _, e := range []string{"PoolFill", "PoolReserved", "PoolRegistered", "AssetModuleSet"} {
			m[frontABI.Events[e].ID] = 2
		}
		for _, e := range []string{"SettingsSet", "PoolRetired", "ListingDelisted", "ListingRelisted", "ListingBound",
			"PoolStatus", "DepthPosted", "ControlsPosted", "SourceDarkened", "LeaseSet", "MakerKeySet"} {
			m[frontABI.Events[e].ID] = 1
		}
		return m
	}()
	// deskTopics are the front events naming a desk (topic 1) that change what its listings fill
	deskTopics = map[common.Hash]bool{frontABI.Events["DeskStopped"].ID: true,
		frontABI.Events["DeskRevived"].ID: true, frontABI.Events["DeskKeySet"].ID: true}
	// frontTopics are the front events that change what every listing of the front fills, or every listing of a pair,
	// which the parser does not map to its listings: the pause and unpause of every fill, and a pair's retirement
	frontTopics = map[common.Hash]bool{frontABI.Events["AllPaused"].ID: true, frontABI.Events["AllUnpaused"].ID: true,
		frontABI.Events["PairRetired"].ID: true}
	// everyAtZero are the front events naming a listing that, with listing 0, change what every listing of the front
	// fills, or every listing of a pair: every lease cut or that cut lifted (LeaseSet), a pair's asset module bound or
	// removed for good, or the protocol's (AssetModuleSet)
	everyAtZero = map[common.Hash]bool{frontABI.Events["LeaseSet"].ID: true,
		frontABI.Events["AssetModuleSet"].ID: true}
)

func NewPoolFactory(cfg *Config, ethrpcClient *ethrpc.Client) *EventParser {
	cfgErr := cfg.validate() // first: it sets the config's defaults
	p := &EventParser{cfg: cfg, cfgErr: cfgErr, ethrpcClient: ethrpcClient, fronts: map[common.Address]Front{},
		builder: builderChains[cfg.ChainID], hashes: newCodeHashes(cfg, ethrpcClient), desks: newApprovedDesks(cfg),
		ids: newDeskIDs(), alone: map[aloneLogs]uint{}}
	if cfgErr == nil {
		for _, f := range cfg.Fronts {
			p.fronts[common.HexToAddress(f.Address)] = f
		}
	}
	return p
}

// alikeLogs is what doorsOf reads of a log to choose its doors: its contract, its event and, where the event names one,
// the listing, the desk or the fill's caller. Any other topic is the contract's own to choose.
type alikeLogs struct {
	address      common.Address
	event, named common.Hash
}

func (p *EventParser) alike(log types.Log) alikeLogs {
	if len(log.Topics) == 0 {
		return alikeLogs{address: log.Address}
	}
	a, k := alikeLogs{address: log.Address, event: log.Topics[0]}, 0
	if _, front := p.fronts[log.Address]; front {
		k = listingTopic[a.event]
	}
	if deskTopics[a.event] || p.builder && a.event == topicSwapped {
		k = 1
	}
	if k > 0 && k < len(log.Topics) {
		a.named = log.Topics[k]
	}
	return a
}

// aloneLogs is the logs alike of one block, as the chain holds it or as it took it back.
type aloneLogs struct {
	alikeLogs
	block   common.Hash
	removed bool
}

// Decode maps each log to the doors whose state it moves. What the parser learned is marked stale for the whole batch
// before any of its logs is mapped: the batch learns the fronts once, however many of its logs rebind. A log that
// rebinds a listing names it, so a door that leaves a desk or a lane in this batch is mapped by that log. A lane, or a
// desk's maker, may log as often as it likes, and logs alike (alikeLogs) move the same doors: a batch maps the last of
// them the chain still holds and none before it, so a refresh it asks for has to reach that log's block.
func (p *EventParser) Decode(ctx context.Context, logs []types.Log) (map[string][]types.Log, error) {
	if p.cfgErr != nil {
		return nil, p.cfgErr
	}
	p.mu.Lock()
	for _, log := range logs {
		p.mark(ctx, log)
	}
	p.mu.Unlock()
	addressLogs := make(map[string][]types.Log)
	mapped := map[alikeLogs]bool{} // whether the chain still holds the one mapped
	for _, log := range slices.Backward(logs) {
		alike := p.alike(log)
		if held, ok := mapped[alike]; held || ok && log.Removed {
			continue
		}
		doors, err := p.doorsOf(ctx, log)
		if err != nil {
			return nil, err
		}
		if len(doors) > 0 {
			mapped[alike] = !log.Removed
		}
		for _, door := range doors {
			addressLogs[door] = append(addressLogs[door], log)
		}
	}
	for _, moved := range addressLogs {
		slices.Reverse(moved)
	}
	return addressLogs, nil
}

// DecodePoolAddressesFromFactoryLog is the doors whose state log moves, for a service that maps its logs one at a time:
// those Decode gives log alone. Where logs carry their block's hash and their index in it, the first of a block's logs
// alike that maps to a door gives its doors, as often as it is asked, and the others none until the parser forgets them
// (maxAlone): a refresh at that block or a later one reads what all of them moved. A log that names no block is always
// mapped.
func (p *EventParser) DecodePoolAddressesFromFactoryLog(ctx context.Context, log types.Log) ([]string, error) {
	if p.cfgErr != nil {
		return nil, p.cfgErr
	}
	alike := aloneLogs{alikeLogs: p.alike(log), block: log.BlockHash, removed: log.Removed}
	p.mu.Lock()
	p.mark(ctx, log)
	first, mapped := p.alone[alike]
	p.mu.Unlock()
	if mapped && first != log.Index {
		return nil, nil
	}
	doors, err := p.doorsOf(ctx, log)
	if err == nil && len(doors) > 0 && log.BlockHash != (common.Hash{}) {
		p.mu.Lock()
		if len(p.alone) >= maxAlone {
			clear(p.alone)
		}
		p.alone[alike] = log.Index
		p.mu.Unlock()
	}
	return doors, err
}

// mark marks what the parser learned stale where log rebinds, under the lock its caller holds.
func (p *EventParser) mark(ctx context.Context, log types.Log) {
	if p.rebound(ctx, log) {
		p.stale, p.reboundAt = true, max(p.reboundAt, log.BlockNumber)
	}
}

// rebound is whether log is a front's log after which what the parser learned may be others: a listing (topic 1) bound to
// an approved desk (topic 2), or one it learned bound elsewhere or reading another source. Anyone may open a desk,
// reserve a listing, bind it and change its source: a stranger's logs change nothing a learning reads.
func (p *EventParser) rebound(ctx context.Context, log types.Log) bool {
	f, front := p.fronts[log.Address]
	if !front || len(log.Topics) < 2 {
		return false
	}
	bound := log.Topics[0] == topicListingBound && len(log.Topics) > 2
	if !bound && !sourceChange(log) {
		return false
	}
	hash, err := p.hashes.door(ctx, f)
	if err != nil {
		return true // which listing it is cannot be told
	}
	if _, learned := p.known.makers[doorOf(f, hash, uint32(log.Topics[1].Big().Uint64()))]; learned || !bound {
		return learned
	}
	cell, err := p.hashes.cell(ctx, f)
	return err != nil || slices.Contains(p.desks.list(),
		deskContractOf(log.Address, cell, uint32(log.Topics[2].Big().Uint64())))
}

func (p *EventParser) doorsOf(ctx context.Context, log types.Log) ([]string, error) {
	if len(log.Topics) == 0 {
		return nil, nil
	}
	topic := log.Topics[0]
	if f, ok := p.fronts[log.Address]; ok {
		every := func() []string {
			return p.learnedDoors(ctx, func(l learned) ([]string, bool) {
				doors, ok := l.all[log.Address]
				return p.approvedDoors(ctx, l, doors), ok
			})
		}
		if frontTopics[topic] {
			return every(), nil
		}
		if deskTopics[topic] {
			if len(log.Topics) < 2 || log.Topics[1].Big().BitLen() > 32 {
				return nil, nil
			}
			k := deskKey{front: log.Address, desk: uint32(log.Topics[1].Big().Uint64())}
			cell, err := p.hashes.cell(ctx, f)
			if err != nil {
				p.skipFront(f, err)
				return nil, nil
			}
			if !p.desks.approved(ctx, deskContractOf(log.Address, cell, k.desk)) {
				return nil, nil
			}
			return p.learnedDoors(ctx, func(l learned) ([]string, bool) {
				doors, ok := l.desks[k]
				return doors, ok
			}), nil
		}
		k, ok := listingTopic[topic]
		if !ok || len(log.Topics) <= k {
			return nil, nil
		}
		id := log.Topics[k].Big()
		if id.Sign() == 0 && everyAtZero[topic] {
			return every(), nil
		}
		if id.Sign() == 0 || id.BitLen() > 24 {
			return nil, nil // no listing
		}
		hash, err := p.hashes.door(ctx, f)
		if err != nil {
			// no door can be named for this log; the other logs of the batch are mapped as usual
			p.skipFront(f, err)
			return nil, nil
		}
		door := doorOf(f, hash, uint32(id.Uint64()))
		if topic != topicPoolFill {
			return []string{door}, nil
		}
		return append([]string{door}, p.siblings(ctx, door)...), nil
	}
	switch topic {
	case topicSwapped:
		if !p.builder {
			// a storage build: the door called logs its own fill
			return []string{hexutil.Encode(log.Address[:])}, nil
		}
		// a builder build: the filling listing's quote contract logs the fill, and names the front's caller its
		// sender (topic 1), behind a door that door
		if !p.desks.approved(ctx, log.Address) {
			return nil, nil
		}
		doors := p.learnedDoors(ctx, func(l learned) ([]string, bool) {
			doors, ok := l.accounts[log.Address]
			return doors, ok
		})
		if len(log.Topics) > 1 {
			if sender := hexutil.Encode(log.Topics[1][common.HashLength-common.AddressLength:]); slices.Contains(doors,
				sender) {
				return []string{sender}, nil
			}
		}
		return doors, nil
	case topicDeskPush, topicLaneFill:
		// anyone's contract may log what a desk's does
		if p.builder && topic == topicDeskPush || !p.desks.approved(ctx, log.Address) {
			return nil, nil
		}
		return p.learnedDoors(ctx, func(l learned) ([]string, bool) {
			doors, ok := l.accounts[log.Address]
			return doors, ok
		}), nil
	case topicPosted:
		// a post that stored no feed moved no print; anyone's contract may log it, so a lane not learned is not asked
		// for
		if p.builder || new(big.Int).SetBytes(log.Data).Sign() == 0 {
			return nil, nil
		}
		return p.learnedDoors(ctx, func(l learned) ([]string, bool) {
			return p.approvedDoors(ctx, l, l.lanes[log.Address]), true
		}), nil
	}
	return nil, nil
}

// siblings are the other doors of door's pool as the parser last learned them: a fill moves the tokens and the loans that
// each of them is quoted from. It never waits for a learning, nor asks for one: the filled listing's door goes first.
func (p *EventParser) siblings(ctx context.Context, door string) []string {
	if !p.mu.TryLock() {
		return nil
	}
	defer p.mu.Unlock()
	return slices.DeleteFunc(p.approvedDoors(ctx, p.known, p.known.pools[p.known.poolOf[door]]),
		func(d string) bool { return d == door })
}

// sourceChange is whether a front's log is a listing's source change: setSource logs SettingsSet(listing, kind,
// value) with kind 34 (its first data word), and no ListingBound.
func sourceChange(log types.Log) bool {
	return log.Topics[0] == topicSettingsSet && len(log.Data) >= common.HashLength &&
		new(big.Int).SetBytes(log.Data[:common.HashLength]).Cmp(big.NewInt(kindSource)) == 0
}

// approvedDoors is those of doors whose maker is approved now.
func (p *EventParser) approvedDoors(ctx context.Context, l learned, doors []string) []string {
	var out []string
	for _, door := range doors {
		if p.desks.approved(ctx, l.makers[door]) {
			out = append(out, door)
		}
	}
	return out
}

// learnedDoors is the doors find picks from what the parser learned of the fronts, learning again first where that is
// stale, never learned, or where the last learning is relearnAfter old and find knows nothing, the learning left a
// front unread or a desk was approved since. A failed learning is logged and the doors last learned are kept.
func (p *EventParser) learnedDoors(ctx context.Context, find func(learned) ([]string, bool)) []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	doors, known := find(p.known)
	if p.stale || p.known.all == nil ||
		time.Since(p.learnedAt) >= relearnAfter && (!known || p.known.unread || p.approvedSince()) {
		p.relearn(ctx)
		doors, _ = find(p.known)
	}
	return doors
}

// approvedSince is whether a desk is approved now that was not when the parser last learned, under the lock its
// caller holds: its slot map was not read, so its listings are in nothing the parser learned.
func (p *EventParser) approvedSince() bool {
	return slices.ContainsFunc(p.desks.list(), func(a common.Address) bool { return !p.known.gate[a] })
}

// relearn learns the fronts again, under the lock its caller holds, unless the last learning is less than relearnRetry
// old: until then a log that needs a binding made since is mapped by the listings last learned. One that fails is
// logged, and what the parser last learned is kept. One of a block before the logs that asked for it, from a node that
// is behind, is taken and leaves them owed: the next learning is asked for them again.
func (p *EventParser) relearn(ctx context.Context) {
	if now := time.Now(); now.Before(p.retryAt) || now.Sub(p.learnedAt) < relearnRetry {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, relearnTimeout)
	defer cancel()
	l, err := p.learn(ctx)
	if err != nil {
		p.retryAt = time.Now().Add(relearnRetry)
		logger.WithFields(logger.Fields{"dexId": p.cfg.dexID()}).
			Warnf("efficient-prop: learning the fronts' listings failed: %v", err)
		return
	}
	p.known, p.learnedAt, p.stale = l, time.Now(), l.block < p.reboundAt
}

// learn reads every listing the slot maps of each front's approved desks name, live or not (the lister's read, at one
// block), the quote contract of each listing bound to an approved desk (its front's slot rule, each distinct call
// once) and, on a chain whose lanes post by a log, each print-reading listing's binding. Of a front it cannot read, its
// ids word or a desk's slot map among the rest, it keeps what the parser last learned (keep).
func (p *EventParser) learn(ctx context.Context) (learned, error) {
	u := &PoolsListUpdater{cfg: p.cfg, ethrpcClient: p.ethrpcClient, desks: p.desks, ids: p.ids}
	approved := p.desks.list()
	l := learned{accounts: map[common.Address][]string{}, desks: map[deskKey][]string{},
		lanes: map[common.Address][]string{}, all: map[common.Address][]string{}, makers: map[string]common.Address{},
		pools: map[common.Address][]string{}, poolOf: map[string]common.Address{},
		gate: make(map[common.Address]bool, len(approved))}
	for _, a := range approved {
		l.gate[a] = true
	}
	head, err := p.ethrpcClient.GetBlockNumber(ctx)
	if err != nil {
		return l, err
	}
	l.block = head
	block := new(big.Int).SetUint64(head)
	for _, f := range p.cfg.Fronts {
		front := common.HexToAddress(f.Address)
		// a front whose door or desk hash cannot be read, or whose lane is of another kind, is not read by this
		// learning; the others carry on
		doorHash, err := p.hashes.door(ctx, f)
		if err != nil {
			p.skipFront(f, err)
			l.keep(p.known, front)
			continue
		}
		cellHash, err := p.hashes.cell(ctx, f)
		if err != nil {
			p.skipFront(f, err)
			l.keep(p.known, front)
			continue
		}
		listings, behind, err := u.everyListing(ctx, f, doorHash, cellHash, approved, block)
		if err != nil {
			p.skipFront(f, err)
			l.keep(p.known, front)
			continue
		}
		// desk ids are left to search for the approved contracts: a later learning goes on with them
		l.unread = l.unread || behind
		rule := deskRule{cellHash: cellHash}
		// the slot rule's calls, each sent once (several listings, as a desk's under one quote contract per desk,
		// may share one), and each bound listing's door and call
		type bound struct {
			b    binding
			door string
			read int
		}
		var reads []call
		var holders []any
		var bounds []bound
		sent := map[string]int{}
		all := []string{}
		for _, li := range listings {
			door := doorOf(f, doorHash, li.id)
			all = append(all, door)
			l.fills(li.view.Pool, door)
			if li.view.Desk == 0 {
				continue
			}
			maker := deskContractOf(front, cellHash, li.view.Desk)
			l.makers[door] = maker
			if !p.desks.approved(ctx, maker) {
				continue
			}
			k := deskKey{front: front, desk: li.view.Desk}
			l.desks[k] = append(l.desks[k], door)
			b := binding{listing: li.id, desk: li.view.Desk, wordIndex: li.view.WordIndex}
			c, holder := rule.read(front, b)
			data, err := c.abi.Pack(c.method, c.params...)
			if err != nil {
				return l, err
			}
			key := string(c.target[:]) + string(data)
			r, ok := sent[key]
			if !ok {
				r = len(reads)
				sent[key] = r
				reads, holders = append(reads, c), append(holders, holder)
			}
			bounds = append(bounds, bound{b: b, door: door, read: r})
		}
		l.all[front] = all
		lanes, err := p.learnLanes(ctx, f, doorHash, block, listings)
		if err != nil {
			// the front's lanes stay as last learned until a later learning, which any log asks for once this one is
			// relearnAfter old; the desks and cells this learning reads are kept
			logger.WithFields(logger.Fields{"dexId": p.cfg.dexID(), "front": f.Address}).
				Warnf("efficient-prop: reading the listings' price sources failed: %v", err)
			l.unread = true
			addDoors(l.lanes, p.known.lanes, all)
		}
		for lane, doors := range lanes {
			l.lanes[lane] = append(l.lanes[lane], doors...)
		}
		if len(reads) == 0 {
			continue
		}
		req := p.ethrpcClient.NewRequest().SetContext(ctx).SetBlockNumber(block)
		for k, c := range reads {
			req.AddCall(&ethrpc.Call{ABI: *c.abi, Target: hexutil.Encode(c.target[:]), Method: c.method,
				Params: c.params}, []any{holders[k]})
		}
		resp, err := tryAll(req)
		if err != nil {
			return l, err
		}
		for _, b := range bounds {
			if !resp.Result[b.read] {
				continue
			}
			// only the desk's CREATE2 child under the front's validated CELL_CODEHASH
			s, ok := rule.slots(front, b.b, holders[b.read])
			if !ok {
				continue
			}
			l.accounts[s.account] = append(l.accounts[s.account], b.door)
		}
	}
	return l, nil
}

// skipFront logs a front the parser leaves out of a learning.
func (p *EventParser) skipFront(f Front, err error) {
	logger.WithFields(logger.Fields{"dexId": p.cfg.dexID(), "front": f.Address}).
		Warnf("efficient-prop: the front's listings are not learned: %v", err)
}

// laneReads is how many storage reads learnLanes sends in one JSON-RPC batch: the lister's batch, under what a
// provider that caps a batch at 100 requests takes.
const laneReads = scanBatch

// learnLanes is, for each price source, the doors of front f's listings that read a print (PRINT or SESSION, not tied)
// bound to it, as their primary or their backup (record word 10, each id's entry naming the source's contract, read
// from the front's storage at block, in batches of laneReads), where the front may read it (Front.approves). A word or a
// batch the node or its provider refuses fails the read. On a builder chain, where no lane posts by a log, nothing.
func (p *EventParser) learnLanes(ctx context.Context, f Front, doorHash common.Hash, block *big.Int,
	listings []listing) (map[common.Address][]string, error) {
	if p.builder {
		return nil, nil
	}
	lanes := map[common.Address][]string{}
	front := common.HexToAddress(f.Address)
	read := func(reads []eth.StorageRead) error {
		for chunk := range slices.Chunk(reads, laneReads) {
			if err := eth.BatchGetStorageAtAtBlock(ctx, p.ethrpcClient.GetETHClient().Client(), front, chunk, block,
				eth.DefaultBatchRetry); err != nil {
				return err
			}
		}
		return nil
	}
	var reading []listing
	var ids, entries []eth.StorageRead
	for _, li := range listings {
		if printed(li.view.Scopes) && (li.view.Scopes>>1)&15 != tiedScopes {
			reading = append(reading, li)
			ids = append(ids, eth.StorageRead{Slot: sourceIdsSlot(li.id)})
		}
	}
	if err := read(ids); err != nil {
		return nil, err
	}
	sourcesOf := func(ids eth.StorageRead) []uint32 {
		w := ids.Result.Big()
		return []uint32{uint32(bits(w, 0, 32)), uint32(bits(w, 32, 32))}
	}
	var sources []uint32
	for _, w := range ids {
		for _, id := range sourcesOf(w) {
			if id != 0 && !slices.Contains(sources, id) {
				sources = append(sources, id)
				entries = append(entries, eth.StorageRead{Slot: sourceSlot(id)})
			}
		}
	}
	if err := read(entries); err != nil {
		return nil, err
	}
	for k, li := range reading {
		door := doorOf(f, doorHash, li.id)
		for _, id := range sourcesOf(ids[k]) {
			if id == 0 {
				continue
			}
			lane := common.BytesToAddress(entries[slices.Index(sources, id)].Result[:])
			if f.approves(lane) && !slices.Contains(lanes[lane], door) {
				lanes[lane] = append(lanes[lane], door)
			}
		}
	}
	return lanes, nil
}

// doorOf is a listing's door: the CREATE2 address of the listing id under the front's door factory and hash, the
// doors' creation code hash the factory answers (DOOR_CODEHASH()), as the factory's own doorOf computes it.
func doorOf(f Front, hash common.Hash, listing uint32) string {
	a := crypto.CreateAddress2(common.HexToAddress(f.DoorFactory), common.BigToHash(big.NewInt(int64(listing))),
		hash.Bytes())
	return hexutil.Encode(a[:])
}

// DecodePoolCreated is not used: the lister finds doors by the front's state (PoolsListUpdater.GetNewPools).
func (p *EventParser) DecodePoolCreated(types.Log) (*entity.Pool, error) {
	return nil, errors.New("efficient-prop: doors are listed by the front's state, not by a creation log")
}

func (p *EventParser) IsEventSupported(common.Hash) bool { return false }
