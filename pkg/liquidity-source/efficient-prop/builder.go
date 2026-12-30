package efficientprop

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"math/big"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/ethereum/go-ethereum/ethclient/gethclient"
	"github.com/ethereum/go-ethereum/rpc"
	"github.com/goccy/go-json"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/club48"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/titan"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/abi"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/eth"
)

// slotSeconds is the time between two of Ethereum's blocks (its slot), s: a beacon slot's second follows the
// previous one's by that much (builderClock.beacon).
const slotSeconds = 12

// beaconGenesis is the beacon chain's genesis second: on Ethereum a /state answer's slot s names the block of second
// beaconGenesis + slotSeconds * s.
const beaconGenesis = 1_606_824_023

// stateMethod is the JSON-RPC method a /state url answers.
const stateMethod = "titan_getPammStateOverrides"

// methodVenues is the method Titan's takers docs list: it answers {venues: [...]}, each venue with its own block,
// slot and stateOverride (parseAnswers reads both shapes, whichever method asked).
const methodVenues = "titan_getPammVenues"

// methodStream is 48club's subscription on BNB Chain: the builder pushes every live quote, and serves no one-shot read.
const methodStream = "pamm_subscribe"

// streamAnswers are the frames a front's 48club streams keep as /state answers, in the url order and the newest first. A
// frame names the block its quotes are for, as an answer's blockNumber does, and the last few blocks' are kept: the
// builder is at the next block before a node shows this one.
func streamAnswers(streams []*club48.Stream) (answers []answer) {
	for rank, s := range streams {
		for _, st := range s.Frames(club48.DefaultMaxAge) {
			answers = append(answers, answer{rank: rank, frame: true, number: st.BlockNumber, accounts: st.Overrides})
		}
	}
	return answers
}

// stateMethodOf is the method a front's /state urls are asked: its config's, else the old one.
func stateMethodOf(configured string) string {
	if configured == "" {
		return stateMethod
	}
	return configured
}

// fenceNone is the fence kind NONE (scopes bits 1-2), whose word the front never carries into a later block.
const fenceNone = 2

// create3ProxyCodehash is the hash of the proxy creation code the front's CREATE3 deploys through: a builder build's
// price contract of source id is the front's CREATE3 child of id (priceContract).
var create3ProxyCodehash = common.HexToHash("0x21c35dbe1b344a2488cf3321d6ce542f8e9f305544ff09e4993a62319a497c1f")

// priceContract is the contract a builder build's front calls for source id, and that its entry names: the front's
// CREATE3 child of salt id, the proxy at CREATE2(front, id, create3ProxyCodehash), then that proxy's first CREATE.
func priceContract(front common.Address, id uint32) common.Address {
	proxy := crypto.CreateAddress2(front, common.BigToHash(new(big.Int).SetUint64(uint64(id))),
		create3ProxyCodehash[:])
	return crypto.CreateAddress(proxy, 1)
}

// answer is one url's /state answer: its place in the front's url list (rank), its target block (nil where it names
// none), its slot (0 where it names none) and the second that slot names as a beacon slot (0 where it names none or
// one past the beacon chain's reach), and each account's override. On a chain with no beacon slot (BNB Chain) the
// answer's slot is its block number, and names no second. Where two of its
// entries give an account different values, those values are left out of the override (a slot, or its balance and
// nonce) and the account is split (split): a listing whose own slots split is not read from the answer (covers), and
// any other account split anywhere is left out whole where a listing needs or carries it (whole). frame marks a stream's
// frame, which holds one block's quotes alone, so the url's other frames say nothing against it.
type answer struct {
	rank     int
	frame    bool
	number   *big.Int
	slot     uint64
	time     uint64
	accounts map[common.Address]gethclient.OverrideAccount
	split    map[common.Address]*splitValues
	// unread is each account that could not be read whole, or that an entry which could not be stands under. What is
	// written there is unknown, and may be a write the rules refuse (a desk's slot 1), so the answer covers no listing
	// that reads it; the answer's other accounts stand
	unread map[common.Address]bool
	// lost is how many entries could not be read whole
	lost int
}

// splitValues is what two entries of one answer gave an account different values of: those slots, and whether its
// balance or nonce.
type splitValues struct {
	slots   map[common.Hash]bool
	account bool
}

// whole is whether a holds account, read whole, with none of its values split and no more slots than maxAccountSlots.
func (a *answer) whole(account common.Address) bool {
	acct, held := a.accounts[account]
	return held && !a.unread[account] && a.split[account] == nil && len(acct.StateDiff) <= maxAccountSlots
}

// covers is whether a holds listing l's desk update for its target block: it writes l's stamp slot on l's account,
// with a stamp the front takes in that block, and no two of its entries gave one of l's own slots two values (nor,
// where the whole account is l's, its balance or nonce). The front takes the target block's stamp (its low 32 bits),
// and the block before's where the listing carries a word one block (carryLife, the listing's half of carries): that
// update is carried, and the caller checks the word's own carry once it reads the word in the target block.
func (a *answer) covers(l listingSlots, carryLife bool) (ok, carried bool) {
	acct, held := a.accounts[l.account]
	if a.unread[l.account] || !held || a.number == nil || !a.number.IsUint64() {
		return false, false
	}
	w, wrote := acct.StateDiff[l.stampAt]
	if !wrote {
		return false, false
	}
	// a slot of the account no answer may write (every one but a pair's quote and firm words), written or split,
	// covers none of its listings
	for slot := range acct.StateDiff {
		if l.foreign(slot) {
			return false, false
		}
	}
	if s := a.split[l.account]; s != nil {
		for slot := range s.slots {
			if l.foreign(slot) || l.owns(slot, w) {
				return false, false
			}
		}
	}
	if !l.fresh(w) {
		return false, false
	}
	// a firm quote the answer gives no firm word for takes the head's: it counts only where the head's quote word is
	// of the desk's epoch and firm too
	if _, wroteFirm := acct.StateDiff[l.firmAt]; firm(w) && !wroteFirm {
		if !l.headKnown || !firm(l.headQuote) || !l.fresh(l.headQuote) {
			return false, false
		}
	}
	stamp, target := uint64(lowStamp(w)), a.number.Uint64()&0xffffffff
	switch {
	case stamp == target:
		return true, false
	case carryLife && stamp+1 == target:
		// a word stamped with the block before the target's stands in the target block only where that block, the
		// head, landed it: the head's own quote word is the answer's
		// and where the answer writes the firm word too, that is the head's as well
		if firmW, wroteFirm := acct.StateDiff[l.firmAt]; wroteFirm && (!l.headFirmKnown || l.headFirm != firmW) {
			return false, false
		}
		if l.headKnown && l.headQuote == w {
			return true, true
		}
		return false, false
	}
	return false, false
}

// stateEntryRead is one entry of a /state answer: the name it stands under (its key in the entries' shape, its
// quoteAddress in the venues') and its stateOverride's accounts as sent, nil where that is no object.
type stateEntryRead struct {
	under    string
	accounts map[string]json.RawMessage
}

// stateAccount is an account's override as sent.
type stateAccount struct {
	StateDiff json.RawMessage `json:"stateDiff"`
	Balance   *string         `json:"balance"`
	Nonce     *string         `json:"nonce"`
}

// object decodes raw into into, a map or a struct; false where raw is not a JSON object of its kind, a null included.
func object(raw json.RawMessage, into any) bool {
	return len(raw) > 0 && raw[0] == '{' && json.Unmarshal(raw, into) == nil
}

// stateClient is one of a front's /state urls, as a log names it (its shownURL and its place in the config, which
// tells two urls of one host apart), and its client.
type stateClient struct {
	url    string
	client *rpc.Client
	// method is the JSON-RPC method asked ("": stateMethod)
	method string
}

// stateHTTP is the http client the /state urls are read with: net/http's default one, its answers bounded
// (maxStateBytes) and no redirect followed (one is a failed read), so no url sends the requests to a host the config does
// not name.
var stateHTTP = &http.Client{Transport: stateTransport{},
	CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}

type stateTransport struct{}

// RoundTrip reads the answer whole, so its bound counts whatever stands behind its JSON as well, and a host that stalls
// past the bound is not waited for.
func (stateTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	resp, err := http.DefaultTransport.RoundTrip(r)
	if err != nil {
		return nil, err
	}
	answer := resp.Body
	defer func() { _ = answer.Close() }()
	body, err := io.ReadAll(io.LimitReader(answer, maxStateBytes+1))
	if err != nil {
		return nil, err
	}
	if len(body) > maxStateBytes {
		return nil, fmt.Errorf("the answer is above %d bytes", maxStateBytes)
	}
	resp.Body = io.NopCloser(bytes.NewReader(body))
	return resp, nil
}

// fetchAnswers asks each of a front's /state urls (clients, in the config's order) for its answer, as Kyber's titan
// client does: in parallel, until each has answered or failed, or until merge (titan.DefaultMergeWindow where 0) after
// the first that holds an account (an empty answer does not start the window: urls often disagree on which entries they
// carry), or the timeout. The differences from the client are the timeout's default, defaultStateTimeout (1 s) where
// the client's is titan.DefaultTimeout (10 s), as the fetch holds the front's lock, and the chain's own windows on a
// chain whose blocks are under a second apart (builderClock). It answers them in the url order, never merged. A url
// whose call fails is passed to failed, before its answer is counted; one the window or the caller cancelled
// (context.Canceled) has not failed. Each answer is read (parseAnswers) beside the wait and not after it, and until
// the wait ends, so the timeout bounds that as well. titan.FetchState is not called in its place: it merges the urls'
// answers into one override map, and a listing here is read from one answer whole (pick), with the slots an answer's
// entries disagree on marked (readAnswer). Where no url answered, err is why: a url's failure, or the wait's end.
func fetchAnswers(ctx context.Context, clients []stateClient, timeout, merge time.Duration,
	failed func(url string, err error)) (answers []answer, err error) {
	if len(clients) == 0 {
		return nil, nil
	}
	if timeout == 0 {
		timeout = defaultStateTimeout
	}
	if merge == 0 {
		merge = titan.DefaultMergeWindow
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	type got struct {
		rank    int
		answers []answer
		skipped map[string]int
		err     error
	}
	results := make(chan got, len(clients))
	for k, c := range clients {
		go func() {
			g := got{rank: k}
			var result map[string]json.RawMessage
			err := c.client.CallContext(ctx, &result, stateMethodOf(c.method))
			if err == nil && result != nil {
				g.answers, g.skipped, err = parseAnswers(ctx, k, result)
			}
			if err != nil && failed != nil && !errors.Is(err, context.Canceled) {
				failed(c.url, err)
			}
			g.err = err
			results <- g
		}()
	}
	answered := false
	var window <-chan time.Time
collect:
	for range clients {
		select {
		case g := <-results:
			if g.err != nil {
				err = fmt.Errorf("%s: %w", clients[g.rank].url, shownError(g.err))
				continue
			}
			answered = true
			if n := skippedCount(g.skipped); n > 0 && failed != nil {
				failed(clients[g.rank].url, fmt.Errorf("%d entries not read whole: %s", n, skippedText(g.skipped)))
			}
			for _, a := range g.answers {
				if window == nil && len(a.accounts) > 0 {
					window = time.After(merge)
				}
			}
			answers = append(answers, g.answers...)
		case <-window:
			break collect
		case <-ctx.Done():
			if err == nil {
				err = ctx.Err()
			}
			break collect
		}
	}
	if answered {
		err = nil
	}
	slices.SortStableFunc(answers, func(a, b answer) int { return a.rank - b.rank })
	return answers, err
}

// skippedCount is the entries skipped in all.
func skippedCount(skipped map[string]int) (n int) {
	for _, c := range skipped {
		n += c
	}
	return n
}

// skippedText is the skipped entries' reasons with their counts, in one stable line.
func skippedText(skipped map[string]int) string {
	parts := make([]string, 0, len(skipped))
	for reason, c := range skipped {
		parts = append(parts, fmt.Sprintf("%s x%d", reason, c))
	}
	slices.Sort(parts)
	return strings.Join(parts, ", ")
}

// parseAnswers is a /state result as its answers, whichever method asked. The old shape ({slot, blockNumber, one member
// an entry}) is one answer (parseAnswer). The venues shape ({venues: [{blockNumber, slot, stateOverride, ...}]}, found
// by a venues member that is a list, which no entry of the old shape is) is one answer a block and slot, each venue's
// stateOverride read under its own blockNumber and slot, so that each block's answer keeps its venues whatever the
// list's order. A venue that names no block, is no object or has no stateOverride is skipped and counted by reason: the
// first stands for no block it could be read against, the last writes nothing. An entry or a venue that cannot be read
// whole is counted as well (readAnswer), and so is a venues member that is no list. No I/O; a list of venues is read
// until ctx ends, and err is then ctx's: the worst one maxStateBytes holds takes longer than a refresh may.
func parseAnswers(ctx context.Context, rank int, result map[string]json.RawMessage) (answers []answer,
	skipped map[string]int, err error) {
	entries := func() ([]answer, map[string]int, error) {
		a := parseAnswer(rank, result)
		if a.lost == 0 {
			return []answer{a}, nil, nil
		}
		return []answer{a}, map[string]int{"entry unreadable": a.lost}, nil
	}
	raw, named := result["venues"]
	if !named {
		return entries()
	}
	if len(raw) == 0 || raw[0] != '[' {
		// a member named venues that is an old-shape entry (an object with a stateOverride) is that, not a venues list
		var entry map[string]json.RawMessage
		if json.Unmarshal(raw, &entry) == nil {
			if _, isEntry := entry["stateOverride"]; isEntry {
				return entries()
			}
		}
		return nil, map[string]int{"venues is not a list": 1}, nil
	}
	var venues []json.RawMessage
	if json.Unmarshal(raw, &venues) != nil {
		return nil, map[string]int{"venues is not a list": 1}, nil
	}
	skipped = map[string]int{}
	type group struct {
		number  *big.Int
		slot    uint64
		entries []stateEntryRead
	}
	type block struct {
		number common.Hash
		slot   uint64
	}
	var groups []*group
	byBlock := map[block]*group{}
	for _, v := range venues {
		if err := ctx.Err(); err != nil {
			return nil, nil, err
		}
		var venue map[string]json.RawMessage
		if json.Unmarshal(v, &venue) != nil {
			skipped["venue is not an object"]++
			continue
		}
		n := blockNumberOf(venue["blockNumber"])
		if n == nil {
			skipped["venue has no block number"]++
			continue
		}
		so, ok := venue["stateOverride"]
		if !ok {
			skipped["venue has no state override"]++
			continue
		}
		at := block{number: common.BigToHash(n), slot: slotOf(venue["slot"])}
		g := byBlock[at]
		if g == nil {
			g = &group{number: n, slot: at.slot}
			byBlock[at] = g
			groups = append(groups, g)
		}
		var under string
		_ = json.Unmarshal(venue["quoteAddress"], &under)
		g.entries = append(g.entries, entryRead(under, so))
	}
	slices.SortStableFunc(groups, func(a, b *group) int { return b.number.Cmp(a.number) })
	for _, g := range groups {
		if err := ctx.Err(); err != nil {
			return nil, nil, err
		}
		a := readAnswer(rank, g.number, g.slot, g.entries)
		if a.lost > 0 {
			skipped["venue state override unreadable"] += a.lost
		}
		answers = append(answers, a)
	}
	if len(skipped) == 0 {
		skipped = nil
	}
	return answers, skipped, nil
}

// slotOf is a /state answer's slot, or a venue's: 0 where it names none or one that is no number.
func slotOf(raw json.RawMessage) (slot uint64) {
	if json.Unmarshal(raw, &slot) != nil {
		return 0
	}
	return slot
}

// blockNumberOf is a /state answer's blockNumber as a number: the old method types it as a hex string ("0x19486de"),
// the venues method as a JSON number (26511070); nil where it is neither, is negative or is longer than a word.
func blockNumberOf(raw json.RawMessage) *big.Int {
	var s string
	if json.Unmarshal(raw, &s) == nil {
		digits := strings.TrimPrefix(s, "0x")
		if len(digits) > 2*common.HashLength {
			return nil
		}
		n, ok := new(big.Int).SetString(digits, 16)
		if !ok || n.Sign() < 0 {
			return nil
		}
		return n
	}
	var u uint64
	if json.Unmarshal(raw, &u) == nil {
		return new(big.Int).SetUint64(u)
	}
	return nil
}

// parseAnswer is a /state result of the entries' shape as one answer (readAnswer): its blockNumber, its slot, and an
// entry for each other member that names a stateOverride, standing under its key. A member that is not an object (the
// builder's `timestamp`, a string, an array, null) or names no stateOverride is passed over, as Kyber's titan client
// passes it; but one that is not an object under an address is that account's entry, and cannot be read.
func parseAnswer(rank int, result map[string]json.RawMessage) answer {
	var entries []stateEntryRead
	for key, raw := range result {
		if key == "slot" || key == "blockNumber" {
			continue
		}
		var member map[string]json.RawMessage
		if !object(raw, &member) {
			if _, ok := parseHexAddress(key); ok {
				entries = append(entries, stateEntryRead{under: key})
			}
			continue
		}
		if override, named := member["stateOverride"]; named {
			entries = append(entries, entryRead(key, override))
		}
	}
	var number *big.Int
	if raw, ok := result["blockNumber"]; ok {
		number = blockNumberOf(raw)
	}
	return readAnswer(rank, number, slotOf(result["slot"]), entries)
}

// entryRead is the entry standing under the name given, its stateOverride's accounts told apart.
func entryRead(under string, override json.RawMessage) stateEntryRead {
	e := stateEntryRead{under: under}
	if json.Unmarshal(override, &e.accounts) != nil {
		e.accounts = nil
	}
	return e
}

// accountRead is an account's override read whole: its slots with their values, its balance (nil where none is given)
// and its nonce.
type accountRead struct {
	slots    [][2]common.Hash
	balance  *big.Int
	nonce    uint64
	hasNonce bool
}

// readAccount is an account's override as sent, read whole; ok false where it is no object or a value of it is not what
// its field takes.
func readAccount(raw json.RawMessage) (r accountRead, ok bool) {
	var sent stateAccount
	var diff map[string]string
	if !object(raw, &sent) || (sent.StateDiff != nil && !object(sent.StateDiff, &diff)) {
		return r, false
	}
	if sent.Balance != nil {
		if r.balance, ok = parseHexBig(*sent.Balance); !ok {
			return r, false
		}
	}
	if r.hasNonce = sent.Nonce != nil; r.hasNonce {
		if r.nonce, ok = parseHexUint64(*sent.Nonce); !ok {
			return r, false
		}
	}
	for s, v := range diff {
		slot, okS := parseHexWord(s)
		value, okV := parseHexWord(v)
		if !okS || !okV {
			return r, false
		}
		r.slots = append(r.slots, [2]common.Hash{slot, value})
	}
	return r, true
}

// readAnswer is one block's answer: its block (number, nil where it names none), its slot and that slot's beacon second,
// and its entries' accounts (one with no slot skipped, as Kyber's titan client skips it), merged slot by slot. A slot two
// entries give different values is left out of its account's override, and a balance or nonce two entries give different
// values leaves both out (the head's stand); the account is marked split with them. An account that cannot be read whole
// is marked unread, and so is the account an entry stands under where the entry's stateOverride is no object or names an
// account by no address: what is lost there may be that account's. An entry under no address costs nothing.
func readAnswer(rank int, number *big.Int, slot uint64, entries []stateEntryRead) answer {
	a := answer{rank: rank, number: number, slot: slot, accounts: map[common.Address]gethclient.OverrideAccount{},
		split: map[common.Address]*splitValues{}, unread: map[common.Address]bool{}}
	if slot > 0 && slot <= (math.MaxUint64-beaconGenesis)/slotSeconds {
		a.time = beaconGenesis + slotSeconds*slot
	}
	nonceSet := map[common.Address]bool{}
	mark := func(account common.Address) *splitValues {
		s := a.split[account]
		if s == nil {
			s = &splitValues{slots: map[common.Hash]bool{}}
			a.split[account] = s
		}
		return s
	}
	for _, e := range entries {
		nameless, bad := e.accounts == nil, false
		for addr, raw := range e.accounts {
			account, ok := parseHexAddress(addr)
			if !ok {
				nameless = true
				continue
			}
			r, ok := readAccount(raw)
			if !ok {
				a.unread[account], bad = true, true
				continue
			}
			if len(r.slots) == 0 {
				continue
			}
			acct, seen := a.accounts[account]
			if !seen {
				acct = gethclient.OverrideAccount{StateDiff: make(map[common.Hash]common.Hash, len(r.slots)),
					Balance: r.balance, Nonce: r.nonce}
				nonceSet[account] = r.hasNonce
			} else if !sameBig(acct.Balance, r.balance) || acct.Nonce != r.nonce || nonceSet[account] != r.hasNonce {
				mark(account).account = true
			}
			for _, w := range r.slots {
				if old, ok := acct.StateDiff[w[0]]; ok && old != w[1] {
					mark(account).slots[w[0]] = true
				}
				acct.StateDiff[w[0]] = w[1]
			}
			a.accounts[account] = acct
		}
		if under, ok := parseHexAddress(e.under); ok && nameless {
			a.unread[under] = true
		}
		if nameless || bad {
			a.lost++
		}
	}
	for account, s := range a.split {
		acct := a.accounts[account]
		for k := range s.slots {
			delete(acct.StateDiff, k)
		}
		if s.account {
			acct.Balance, acct.Nonce = nil, 0
		}
		a.accounts[account] = acct
	}
	return a
}

// sameBig reports whether two optional big integers agree (both nil, or both non-nil and equal).
func sameBig(a, b *big.Int) bool {
	if a == nil || b == nil {
		return a == b
	}
	return a.Cmp(b) == 0
}

// hexDigits strips a required 0x/0X prefix and checks that 1..64 ASCII hex digits remain.
func hexDigits(s string) (string, bool) {
	if len(s) < 3 || s[0] != '0' || (s[1] != 'x' && s[1] != 'X') {
		return "", false
	}
	d := s[2:]
	if len(d) > 64 {
		return "", false
	}
	for i := range len(d) {
		c := d[i]
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') && (c < 'A' || c > 'F') {
			return "", false
		}
	}
	return d, true
}

func parseHexAddress(s string) (common.Address, bool) {
	if len(s) != 42 {
		return common.Address{}, false
	}
	if _, ok := hexDigits(s); !ok {
		return common.Address{}, false
	}
	return common.HexToAddress(s), true
}

func parseHexWord(s string) (common.Hash, bool) {
	if _, ok := hexDigits(s); !ok {
		return common.Hash{}, false
	}
	return common.HexToHash(s), true
}

func parseHexBig(s string) (*big.Int, bool) {
	d, ok := hexDigits(s)
	if !ok {
		return nil, false
	}
	n, _ := new(big.Int).SetString(d, 16)
	return n, true
}

func parseHexUint64(s string) (uint64, bool) {
	n, ok := parseHexBig(s)
	if !ok || !n.IsUint64() {
		return 0, false
	}
	return n.Uint64(), true
}

// nextBlock is the block after the head as an answer must name it: its number and, where the chain's slots are the beacon
// chain's (beacon), its second, the head's plus one slot.
type nextBlock struct {
	number, time uint64
	beacon       bool
}

// names is whether a names block n, at its slot: a beacon slot's second is n's; on any other chain the slot, where a
// names one, is n's number.
func (a *answer) names(n nextBlock) bool {
	if a.number == nil || !a.number.IsUint64() || a.number.Uint64() != n.number {
		return false
	}
	if n.beacon {
		return a.time == n.time
	}
	return a.slot == 0 || a.slot == n.number
}

// writes is whether an entry of a writes account's storage, or cannot be read and may.
func (a *answer) writes(account common.Address) bool {
	_, held := a.accounts[account]
	return held || a.unread[account]
}

// atAnotherSlot is whether a's url also names a's block at another slot, or at none, in an entry of desk or of an account
// of need: which of the two the builder places is unknown.
func atAnotherSlot(answers []answer, a *answer, desk common.Address, need []common.Address) bool {
	return slices.ContainsFunc(answers, func(b answer) bool {
		return b.rank == a.rank && b.slot != a.slot && b.number != nil && b.number.Cmp(a.number) == 0 &&
			(b.writes(desk) || slices.ContainsFunc(need, b.writes))
	})
}

// writesPast is whether a writes desk contract desk for a block past next. The node is then behind a's url, whose block
// next is built already.
func (a *answer) writesPast(desk common.Address, next uint64) bool {
	return a.writes(desk) && a.number != nil && a.number.Cmp(new(big.Int).SetUint64(next)) > 0
}

// pick is the answer a listing is read from: of the answers for the head's next block, at its slot, that cover the
// listing's desk update (l, its slots; carryLife, whether the listing carries a word: covers), hold every account of need
// whole and name none of them for that block at another slot (atAnotherSlot), and whose url writes the listing's desk
// contract for no later block in the same reading (writesPast: no builder names two coming blocks of one desk in one),
// the one whose quote word would stand (standing), the first in the url order among equals; nil where there is none. What
// an answer writes of any other account, whatever block it names, has no part in it, nor has what another url writes.
// carried is whether the update it covers is stamped with the block before the target's. A listing's accounts are never
// taken from two answers.
func pick(answers []answer, l listingSlots, carryLife bool, next nextBlock, need ...common.Address) (a *answer,
	carried bool) {
	best := uint64(0)
	for k := range answers {
		b := &answers[k]
		if !b.names(next) || atAnotherSlot(answers, b, l.account, need) ||
			!b.frame && slices.ContainsFunc(answers, func(c answer) bool {
				return c.rank == b.rank && c.writesPast(l.account, next.number)
			}) {
			continue
		}
		ok, was := b.covers(l, carryLife)
		for _, account := range need {
			ok = ok && b.whole(account)
		}
		order := standing(b.accounts[l.account].StateDiff[l.stampAt])
		if ok && (a == nil || carried && !was || carried == was && order > best) {
			a, carried, best = b, was, order
		}
	}
	return a, carried
}

// headRead is a listing's head read: its doorView, its pool's balances of both tokens, the front's clock, each side's
// top (the door's quoteFillable of the most the front takes), the words its level ends are read from (rungs), and
// what the pool answers of its version, its compliance hook and its lenders, result saying which of them answered, the
// block they were read at and the multicall that read them (nil where the node's answer did not name it). On a front
// read through /state, carried is whether the listing's update in the answer is stamped with the block before the
// target's, which a fill reads in the target block alone (readBuilderHead).
type headRead struct {
	view      doorViewOut
	balances  [2]*big.Int
	clock     frontClock
	tops      [2]fillableOut
	rungs     rungRead
	result    []bool
	block     *big.Int
	multicall *common.Address
	carried   bool
	// poolViews are what the listing's pool answered of its version and its hooks (Front.poolRefuses),
	// lenderViews of its lenders (routable), and stepCapViews of swapSteps(tokenIn, tokenOut, 0) for each direction,
	// each nil where it reverted
	poolViews    [3][]byte
	lenderViews  [][]byte
	stepCapViews [2][]byte
	// bounds is where the first of two lender steps ends in each direction (stepBounds)
	bounds [2]*big.Int
	// ce is the listing's cache entry at the head the refresh read (nil: none), key the bytes of its override, and held
	// what was priced under both before: the refresh then reads nothing more
	ce   *headEntry
	key  string
	held *pricedOut
	// sourceIds is the listing's source ids word (record word 10) as the facts batch read it at block, nil where it
	// was not read: sourcesApproved takes it in place of a read of its own
	sourceIds *big.Int
	// targetMs is the time of the answer's target block, ms, where the read is ahead (0: none): its beacon slot's
	// second on Ethereum, the head's milliseconds plus one block on a chain with no beacon slot
	targetMs uint64
	// msOK: on a chain with BEP-706's millisecond precompile (builderClock.msPrecompile), 0x70 answered consistently at
	// the head and in the target block's override (either empty pre-BEP-706 or the exact targetMs placed via prevRandao)
	msOK bool
	// deskLive is whether the listing's desk is live at the head (listingSlots.live)
	deskLive bool
	// headSec is the head's second as the facts read it (0: not read), and entries the entries of the listing's
	// source ids read with them (builderFacts.entries)
	headSec uint64
	entries map[uint32]*big.Int
	// prefetch is the door's answers the head read asked ahead (nil: none asked)
	prefetch *prefetch
}

// prefetch is the door's answers a refresh's head read asked ahead under its override, at the sizes the listing's
// last quoted refresh named for this one (nextAsk): in the head read (own), the target block's time and number (block)
// and the door's quote at each size, then where plan its plan at each (asked); beside it, in the same batch, the same
// at each sample the listing's window may take (at, each one's answers in samples, nil where the node refused it).
// The calls are the pinned read's and the window's own, in the same block on the same override, so their answers are
// those reads': probe and sampleWindow take them where every size they ask was asked, and read as they would where
// one was not.
type prefetch struct {
	sizes [2][]*big.Int
	plan  bool
	steps bool
	block [][]byte
	asked [][]byte
	at    []override
	// reads are the samples as asked, samples their answers
	reads   []*multiRead
	samples [][][]byte
}

// near is the sizes pf asked where each of points, those the refresh draws, is within 1/2048 of one asked and each asked
// of one drawn, else points: a move of the price moves the sizes at the levels' ends and at a side's own by as much, and
// a side is asked 1/1024 under its end (underDepth). The two may differ in number: where the depth goes up, the last
// ladder's top is drawn beside the new one.
func (pf *prefetch) near(points [2][]*big.Int) [2][]*big.Int {
	if pf == nil {
		return points
	}
	for dir := range points {
		if !eachNear(points[dir], pf.sizes[dir]) || !eachNear(pf.sizes[dir], points[dir]) {
			return points
		}
	}
	return pf.sizes
}

// eachNear is whether each of sizes is within 1/2048 of one of of's (ascending).
func eachNear(sizes, of []*big.Int) bool {
	return !slices.ContainsFunc(sizes, func(a *big.Int) bool {
		i, _ := slices.BinarySearchFunc(of, a, (*big.Int).Cmp)
		return !slices.ContainsFunc(of[max(i-1, 0):min(i+1, len(of))], func(b *big.Int) bool {
			d := new(big.Int).Sub(a, b)
			return d.Lsh(d.Abs(d), 11).Cmp(b) <= 0
		})
	})
}

func prefetchPasses(plan, steps bool) int {
	passes := 1
	if plan {
		passes++
	}
	if steps {
		passes++
	}
	return passes
}

// answers are pf's answers of the pinned read's door calls at points: each size's quote, then where plan each size's
// plan, then where steps each size's swapSteps. ok is false where pf asked not every size or missed a wanted pass.
func (pf *prefetch) answers(points [2][]*big.Int, plan, steps bool) ([][]byte, bool) {
	if pf == nil || plan && !pf.plan || steps && !pf.steps {
		return nil, false
	}
	return pickRets(pf.asked, pf.sizes, points, prefetchPasses(pf.plan, pf.steps), prefetchPasses(plan, steps))
}

// sample is pf's answers of window sample o at sized, as sampleWindow asks them: its block reads (blockCalls), then
// each size's quote, then where plan each size's plan, then where steps each size's swapSteps. ok is false where pf
// did not ask o, the node refused it, or a size or pass was not asked.
func (pf *prefetch) sample(multicall common.Address, o override, sized [2][]*big.Int, plan, steps bool) ([][]byte, bool) {
	if pf == nil || plan && !pf.plan || steps && !pf.steps {
		return nil, false
	}
	k := slices.Index(pf.at, o)
	if k < 0 || pf.samples[k] == nil {
		return nil, false
	}
	head, rets := len(blockCalls(multicall, o)), pf.samples[k]
	picked, ok := pickRets(rets[head:], pf.sizes, sized, prefetchPasses(pf.plan, pf.steps), prefetchPasses(plan, steps))
	if !ok {
		return nil, false
	}
	return append(slices.Clone(rets[:head]), picked...), true
}

// pickRets is, of rets, the answers of per-size calls at sizes (each direction's ascending and distinct: hasPasses
// sequential passes over all sizes of both directions), those at points for the first wantPasses passes. ok is false
// where a size of points is not among sizes or wantPasses > hasPasses.
func pickRets(rets [][]byte, sizes, points [2][]*big.Int, hasPasses, wantPasses int) ([][]byte, bool) {
	n := len(sizes[0]) + len(sizes[1])
	if len(rets) != hasPasses*n || wantPasses > hasPasses {
		return nil, false
	}
	out := make([][]byte, 0, wantPasses*(len(points[0])+len(points[1])))
	for pass := range wantPasses {
		off := pass * n
		for dir := range 2 {
			for _, size := range points[dir] {
				i, found := slices.BinarySearchFunc(sizes[dir], size, (*big.Int).Cmp)
				if !found {
					return nil, false
				}
				out = append(out, rets[off+i])
			}
			off += len(sizes[dir])
		}
	}
	return out, true
}

// askedWindow are the samples a window of the listing may take at o (builderWindow), read before the word under o is:
// its view v is the last quoted refresh's, its word taken to carry wherever its carry life is set, so a carried word's
// next block is asked whether or not the word under o carries.
func askedWindow(v DoorView, o override, clk builderClock, allowanceMs, targetMs uint64, carried bool) []override {
	if carryLife(v.Scopes) {
		w := new(big.Int)
		if v.Word != nil {
			w.Set(v.Word)
		}
		v.Word = w.SetBit(w, 4, 1)
	}
	w := builderWindow(v, pinned{number: o.number}, o, clk, allowanceMs, targetMs, carried)
	var at []override
	for _, os := range w.at {
		for _, o := range os {
			if !slices.Contains(at, o) {
				at = append(at, o)
			}
		}
	}
	return at
}

// headReads is how many calls a head read makes (headCalls) before those of stepAsks, lendersAt the place of the first of
// them that asks the pool its lenders (count, then each of the first maxLenders), and stepCapsAt the two
// swapSteps(tokenIn, tokenOut, 0) capability probes.
const (
	lendersAt  = 10
	stepCapsAt = lendersAt + 1 + maxLenders
	headReads  = stepCapsAt + 2
)

// headCalls are a listing's head reads, in headRead's order: its pool's hooks, lenders, and swapSteps
// capability headers are asked with everything else the refresh reads of the listing, in the same block.
func headCalls(front, door common.Address, listing uint32, tokens [2]common.Address, custody common.Address,
	maxIn *big.Int, at [2]*big.Int) []call {
	calls := []call{{abi: &frontABI, target: front, method: "doorView", params: []any{big.NewInt(int64(listing))}}}
	for _, token := range tokens {
		calls = append(calls, call{abi: &abi.Erc20ABI, target: token, method: "balanceOf", params: []any{custody}})
	}
	calls = append(calls, call{abi: &frontABI, target: front, method: "clock"})
	for dir := range 2 {
		calls = append(calls, call{abi: &doorABI, target: door, method: "quoteFillable",
			params: []any{tokens[dir], tokens[1-dir], maxIn}})
	}
	calls = append(calls, rungCall(front, listing))
	for _, view := range []string{"poolCodeVersion", "complianceConfig", "safetyHooks", "venueCount"} {
		calls = append(calls, call{abi: &poolABI, target: custody, method: view})
	}
	for id := range uint8(maxLenders) {
		calls = append(calls, call{abi: &poolABI, target: custody, method: "venueInfo", params: []any{id}})
	}
	for dir := range 2 {
		calls = append(calls, call{abi: &poolABI, target: custody, method: "swapSteps",
			params: []any{tokens[dir], tokens[1-dir], new(big.Int)}})
	}
	return append(calls, stepAsks(custody, tokens, at)...)
}

// readBuilderHead is the head read of a listing of a front read through /state (f, a builder chain's), in three steps:
//
//   - the /state answers, fetched while the head's block and the multicall are read (by a doorView at the head, which
//     names the listing's desk);
//   - at the head's block, its second, the listing's slots (its front's slot rule: the desk's quote contract, the
//     listing's own slots in it and its stamp's slot), the listing's bound source ids and the source it reads now
//     (record words 10 and 2), each bound id's price contract its front's CREATE3 child;
//   - the listing's head read pinned to the head's block, run in the answer's target block, at its second and on its
//     overrides (o), beside the slot rule's read again.
//
// The answer is the one pick takes: of those for the head's next block, at its slot, that cover the listing's update (it
// writes the listing's stamp slot with the target block's stamp, or the block before's where the listing carries, and
// none of the listing's own slots split in it) and, on a listing that reads a print (PRINT or SESSION), hold the price
// contract it reads now, the one whose word would stand on chain. A quote contract's other slots in the answer do not
// make it cover the listing: another listing's update on the same contract is not this one's. Of that answer o carries
// only the listing's own words of the quote contract and the bound price contracts, each where nothing of it split: no
// other slot or account rides on the listing's calls. mapped is whether the
// listing is quoted on that state: the answer's block is the head's next, on Ethereum its slot is the head's slot plus
// one (its second the head's plus slotSeconds), on a chain with no beacon slot its slot, where it names one, is that
// block's number (the block's time is then the head's milliseconds plus one block), the node ran the read in that
// block, the desk and its slots are the ones the head named, and a carried update's word carries (carries). An answer
// for a later slot is not read: the one for the head's next slot is still to come, or that slot was missed. After a
// missed slot nothing new is read until the block the answer names: a late block of the slot missed, which neither the
// node nor the /state url has seen, would make a fill sent on that answer revert. Where no answer is such, h is the
// head's facts and o is zero: GetNewPoolState keeps the state it finds, or empties it where the facts stop the listing.
// A node that refuses a read fails the refresh, and so does a fetch no /state url answers.
func (t *PoolTracker) readBuilderHead(ctx context.Context, f *Front, p entity.Pool, se StaticExtra,
	tokens [2]common.Address, maxIn *big.Int, due uint64, skipHeld bool) (h headRead, o override, mapped bool,
	err error) {
	fetched := sync.OnceValues(func() ([]answer, error) { return t.stateAnswers(ctx, f, due) })
	go func() { _, _ = fetched() }()
	// where no url answered the last fetch, the node is asked for nothing before one answers this
	if t.shared[f.Address].failed.Load() {
		if _, err := fetched(); err != nil {
			return h, o, false, err
		}
	}
	front, door := common.HexToAddress(se.Front), common.HexToAddress(p.Address)
	clk := t.cfg.clock()
	rule, err := t.slotRule(ctx, f)
	if err != nil {
		return h, o, false, err
	}
	// the chain's head, by hash, and what is held of this listing at it
	hd, probed := t.headProbe(ctx, f, due)
	var ce *headEntry
	if probed {
		ce = t.cache.at(door, hd)
	}
	// a head read asked with the facts, on the plan the facts of the head before drew (guess)
	var ask *headAsk
	var guess headPlan
	bf := ce.getFacts()
	if bf == nil {
		hint := ce.getHint()
		type factsRead struct {
			bf        *builderFacts
			cacheable bool
			err       error
		}
		read := make(chan factsRead, 1)
		go func() {
			bf, cacheable, err := t.readBuilderFacts(ctx, f, se, front, hd, probed, hint)
			read <- factsRead{bf, cacheable, err}
		}()
		// a new head: where an answer covers the listing on the facts the head before named, the head read under it
		// is asked while the facts are read, and stands where they name the same plan (headPlan.same)
		if prev := ce.getPrev(); prev != nil && hint != nil && probed && hd.time != 0 {
			if mc, known := t.multicallOf(); known && mc == prev.multicall {
				answers, _ := fetched()
				guess = planHead(front, se, prev.guessAt(hd), answers, rule, clk)
				if guess.ahead {
					var askErr error
					ask, askErr = t.askHead(front, door, se, tokens, maxIn, stepsAt(sizingPool(p, ce.getGuide())), mc, hd.number,
						guess, ce.getNext(), rule, clk)
					if askErr == nil {
						askErr = t.send(ctx, ask.batch)
					}
					// a guess the node did not answer is asked again on the facts' plan
					if askErr != nil {
						ask = nil
					}
				}
			}
		}
		r := <-read
		if r.err != nil {
			return h, o, false, r.err
		}
		bf = r.bf
		if r.cacheable {
			ce.setFacts(bf)
		} else {
			ce = nil
		}
	}
	answers, err := fetched()
	if err != nil {
		return h, o, false, err
	}
	h.block = bf.block
	multicall := bf.multicall
	h.multicall = &multicall
	h.ce = ce
	h.entries = bf.entries
	h.deskLive = bf.slots.live()
	if bf.headTime != nil && bf.headTime.IsUint64() {
		h.headSec = bf.headTime.Uint64()
	}
	if bf.ids != nil {
		h.sourceIds = bf.ids
	}
	hp := planHead(front, se, bf, answers, rule, clk)
	o = hp.o
	if hp.ahead {
		h.targetMs = hp.targetMs
	}
	if hp.later != nil {
		t.stateLater(namedURL(f, hp.later.rank), hp.slots.account, hp.later.number, bf.block.Uint64()+1)
	}

	// the same head under the same override: what the refresh priced then stands
	h.key = overrideKey(o)
	if held := ce.getPriced(h.key); held != nil && !skipHeld {
		h.held = held
		return h, o, false, nil
	}
	// no answer covers the listing's update for the head's next block: nothing of it is sampled this refresh, and h is
	// what the head's facts say (its doorView and the front's clock at the head), with no read of its own
	if !hp.ahead && h.headSec != 0 && bf.clockOK {
		h.view, h.clock, h.msOK = bf.at, bf.clock, bf.msOK
		h.result = make([]bool, headReads)
		h.result[0], h.result[3] = bf.atOK, true
		return h, o, false, nil
	}
	// the head read asked with the facts stands where the facts read name its plan, at the block it was pinned to;
	// else it is asked now
	if ask != nil && (!hp.same(guess) || bf.block == nil || bf.block.Cmp(hd.number) != 0 || multicall != ask.multicall) {
		ask = nil
	}
	if ask != nil {
		hp.o, o = guess.o, guess.o
	} else {
		if ask, err = t.askHead(front, door, se, tokens, maxIn, stepsAt(sizingPool(p, ce.getGuide())), multicall, h.block, hp,
			ce.getNext(), rule, clk); err != nil {
			return h, o, false, err
		}
		if err := t.send(ctx, ask.batch); err != nil {
			return h, o, false, err
		}
	}
	mapped, err = ask.read(&h, hp, rule, front)
	return h, o, mapped, err
}

// headPlan is what a listing's head read under a /state answer is drawn from, as planHead draws it from the head's
// facts: the override (o), whether the read is ahead (the answer covers the listing for the head's next block) and its
// target block's time (targetMs), whether the update carried, the listing's binding and the slots the head named.
type headPlan struct {
	o        override
	ahead    bool
	targetMs uint64
	carried  bool
	msOK     bool
	b        binding
	slots    listingSlots
	// later is, where no answer covers the listing, the first that writes its desk contract for a block past the head's
	// next (writesPast); nil where none does
	later *answer
}

// same is whether p and q are one plan: the same binding, slots, carry and target, and overrides of the same bytes.
func (p headPlan) same(q headPlan) bool {
	return p.ahead == q.ahead && p.targetMs == q.targetMs && p.carried == q.carried && p.b == q.b &&
		p.slots.same(q.slots) && p.o.time == q.o.time && p.o.number == q.o.number && overrideKey(p.o) == overrideKey(q.o)
}

// planHead is the head read's plan on the head's facts bf and the /state answers: of the answers, the one pick takes,
// and the override that carries of it the listing's quote contract and its price contracts (readBuilderHead).
func planHead(front common.Address, se StaticExtra, bf *builderFacts, answers []answer, rule deskRule,
	clk builderClock) (hp headPlan) {
	at := bf.at
	desk := uint32(0)
	if bf.atOK {
		desk = at.View.Desk
	}
	hp.b = binding{listing: se.Listing, desk: desk, wordIndex: at.View.WordIndex}
	headTime, slots, slotted := bf.headTime, bf.slots, bf.slotted
	hp.slots, hp.msOK = slots, bf.msOK
	keep := []common.Address{slots.account}
	if bf.ids != nil {
		for _, id := range []uint64{bits(bf.ids, 0, 32), bits(bf.ids, 32, 32)} {
			if id != 0 {
				keep = append(keep, priceContract(front, uint32(id)))
			}
		}
	}
	var need []common.Address
	if printed(at.View.Scopes) {
		// a builder build's live source word names the id it reads at bits 0-31 (0: none, a dark listing)
		reads := common.Address{}
		if bf.live != nil {
			if id := bits(bf.live, 0, 32); id != 0 {
				reads = priceContract(front, uint32(id))
			}
		}
		need = append(need, reads)
		if !slices.Contains(keep, reads) {
			keep = append(keep, reads)
		}
	}
	if !slotted || desk == 0 || slices.Contains(need, common.Address{}) || bf.block == nil || !bf.block.IsUint64() ||
		headTime == nil || !headTime.IsUint64() {
		return hp
	}
	next := nextBlock{number: bf.block.Uint64() + 1, time: headTime.Uint64() + slotSeconds, beacon: clk.beacon}
	a, carried := pick(answers, slots, carryLife(at.View.Scopes), next, need...)
	if a == nil {
		if k := slices.IndexFunc(answers, func(b answer) bool {
			return b.writesPast(slots.account, next.number)
		}); k >= 0 {
			hp.later = &answers[k]
		}
		return hp
	}
	hp.carried = carried
	targetMs := a.time * 1000
	if !clk.beacon {
		// the head's milliseconds where the probe read them at this head, else the start of its second (earlier, so
		// the state ends sooner, and the late sample covers the second after)
		headMs := headTime.Uint64() * 1000
		if bf.headMs/1000 == headTime.Uint64() {
			headMs = bf.headMs
		}
		targetMs = headMs + clk.blockMs
	}
	hp.ahead, hp.targetMs = true, targetMs
	accounts := make(map[common.Address]gethclient.OverrideAccount, len(keep))
	for _, account := range keep {
		// of the desk contract the listing's own words alone, the only ones of the answer's a fill of it reads (covers
		// checked them): another listing's new word is then no new override. Every other account whole, and only where
		// nothing of it split
		if account == slots.account {
			own := make(map[common.Hash]common.Hash, 2)
			for _, slot := range []common.Hash{slots.stampAt, slots.firmAt} {
				if w, ok := a.accounts[account].StateDiff[slot]; ok {
					own[slot] = w
				}
			}
			accounts[account] = gethclient.OverrideAccount{StateDiff: own}
		} else if a.whole(account) {
			accounts[account] = a.accounts[account]
		}
	}
	hp.o = override{time: targetMs / 1000, number: a.number.Uint64(),
		state: &titan.State{Overrides: accounts, BlockNumber: a.number, BlockTimestamp: targetMs / 1000}}
	if clk.msPrecompile && (!bf.clockOK || bf.clock.ClockMode.Uint64() == clockPrecompile) {
		hp.o.precompile, hp.o.precompileMs, hp.o.msAnswered = true, targetMs, bf.msAnswered
	}
	return hp
}

// headAsk is a head read asked of the node: its multicall's calls, where its parts sit in them, the slot rule's read
// again, the door's calls asked ahead (pf), and the batch that asks it all (own, then each window sample asked ahead).
type headAsk struct {
	multicall            common.Address
	head, slotsAt, asked int
	again                call
	againHolder          any
	stepsAt              [2]*big.Int // the sizes stepAsks asked
	own                  *multiRead
	pf                   *prefetch
	batch                []rpc.BatchElem
}

// askHead is the head read of plan hp pinned to block: the listing's head calls, the block's time, number and (on a
// mode-3 chain) millisecond precompile (blockCalls), and the slot rule's read again, all run in the plan's override;
// and where the plan is ahead and the listing's last quoted refresh named its next sizes (next), the door's quotes
// (and plans) at them in the same read and each window sample at them beside it, in parts of maxCalls calls (askAll).
func (t *PoolTracker) askHead(front, door common.Address, se StaticExtra, tokens [2]common.Address, maxIn *big.Int,
	stepsAt [2]*big.Int, multicall common.Address, block *big.Int, hp headPlan, next *nextAsk, rule deskRule,
	clk builderClock) (*headAsk, error) {
	o := hp.o
	ha := &headAsk{multicall: multicall, stepsAt: stepsAt}
	calls := headCalls(front, door, se.Listing, tokens, common.HexToAddress(se.Custody), maxIn, ha.stepsAt)
	ha.head = len(calls)
	calls = append(calls, blockCalls(multicall, o)...)
	ha.slotsAt = len(calls)
	ha.again, ha.againHolder = rule.read(front, hp.b)
	calls = append(calls, ha.again)
	// the door's calls the pinned read and the window will make, asked ahead at the sizes the listing's last quoted
	// refresh named for this one: in the head read, and each window sample beside it in the same batch
	var asks []call
	if hp.ahead && next != nil {
		pf := &prefetch{sizes: next.sizes, plan: next.plan, steps: next.steps}
		var plan *planRead
		if pf.plan {
			plan = &planRead{front: front, listing: se.Listing}
		}
		var sr *stepRead
		if pf.steps {
			sr = &stepRead{pool: common.HexToAddress(se.Custody)}
		}
		asks = append(quoteCalls(door, tokens, pf.sizes), plan.calls(door, tokens, pf.sizes)...)
		asks = append(asks, sr.calls(tokens, pf.sizes)...)
		pf.at = askedWindow(next.view, o, clk, t.cfg.builderAllowanceMs(), hp.targetMs, hp.carried)
		pf.reads, pf.samples = make([]*multiRead, len(pf.at)), make([][][]byte, len(pf.at))
		ha.pf = pf
	}
	ha.asked = len(calls)
	var err error
	if ha.own, ha.batch, err = t.askAll(nil, multicall, calls, ha.head, ha.slotsAt-ha.head, asks, block, o); err != nil {
		return nil, err
	}
	if ha.pf != nil {
		for k, at := range ha.pf.at {
			own := blockCalls(multicall, at)
			if ha.pf.reads[k], ha.batch, err = t.askAll(ha.batch, multicall, own, 0, len(own), asks, block, at); err != nil {
				return nil, err
			}
		}
	}
	return ha, nil
}

// read takes the head read's answers into h, the batch asked: mapped is whether the listing is quoted on the plan's
// state (readBuilderHead). A node that ran it outside the plan's block fails it (ErrMisplaced), as one that refuses it
// does.
func (ha *headAsk) read(h *headRead, hp headPlan, rule deskRule, front common.Address) (mapped bool, err error) {
	rets, err := ha.own.answers(ha.batch)
	if err != nil {
		return false, err
	}
	head, o := ha.head, hp.o
	h.result = make([]bool, head)
	for k, ret := range rets[:head] {
		h.result[k] = ret != nil
	}
	// the view of another layout refuses the front (ErrGeneration)
	if h.result[0] {
		if err := unpackView(rets[0], &h.view); err != nil {
			return false, err
		}
	}
	for i := range h.balances {
		h.balances[i] = unpackUint(&abi.Erc20ABI, "balanceOf", rets[1+i])
	}
	if h.result[3] {
		_ = frontABI.UnpackIntoInterface(&h.clock, "clock", rets[3])
	}
	for dir := range h.tops {
		if h.result[4+dir] {
			_ = doorABI.UnpackIntoInterface(&h.tops[dir], "quoteFillable", rets[4+dir])
		}
	}
	h.rungs = unpackRungRead(rets[6])
	h.poolViews, h.lenderViews = [3][]byte(rets[7:lendersAt]), rets[lendersAt:stepCapsAt]
	h.stepCapViews = [2][]byte(rets[stepCapsAt:headReads])
	h.bounds = stepBounds(rets[headReads:head], ha.stepsAt)
	blockRets := rets[head:ha.slotsAt]
	h.msOK = hp.msOK && o.precompile && len(blockRets) > 2 &&
		readsPrecompile(blockRets[2], o.msAnswered, o.precompileMs)
	if pf := ha.pf; pf != nil {
		pf.block, pf.asked = blockRets, rets[ha.asked:]
		for k, r := range pf.reads {
			pf.samples[k], _ = r.answers(ha.batch)
		}
		h.prefetch = pf
	}
	if !hp.ahead {
		return false, nil
	}
	if !readsBlockPlacement(blockRets, o, o.number) {
		return false, ErrMisplaced
	}
	pinned, ok := slotsOf(rule, front, hp.b, ha.again, ha.againHolder, rets[ha.slotsAt])
	// an update stamped with the block before the target's stands there only where its word carries
	mapped = h.view.View.Desk == hp.b.desk && ok && pinned.same(hp.slots) && (!hp.carried || carries(h.view.View))
	h.carried = mapped && hp.carried
	return mapped, nil
}

// readBuilderFacts reads a listing's head-fixed facts: its doorView at the head (a multicall that names the head's
// block), then, pinned to that block, the head's second, the front's clock, the listing's slots and its price
// contracts. Where the probe named the head (hd) and an earlier head named the listing's binding (hint), all of it is
// asked in one batch pinned to the probed head, the hinted desk's words and the hinted source ids' entries with it
// (readFactsAhead), and only what moved is read again. cacheable is whether the head the doorView named is the one
// probed and the node answered every word: its facts are then the cache's at hd's hash.
func (t *PoolTracker) readBuilderFacts(ctx context.Context, f *Front, se StaticExtra, front common.Address, hd headID,
	probed bool, hint *factsHint) (bf *builderFacts, cacheable bool, err error) {
	bf = &builderFacts{}
	var hdMs uint64
	if multicall, known := t.multicallOf(); known && probed && hd.number != nil && hint != nil {
		bf.headMs, hdMs = hd.ms, hd.ms
		done, err := t.readFactsAhead(ctx, f, se, front, hd.number, multicall, hint, bf)
		if err != nil {
			return nil, false, err
		}
		if done {
			return bf, true, nil
		}
		cacheable = true
	} else {
		resp, err := t.ethrpcClient.NewRequest().SetContext(ctx).AddCall(viewCall(se.Front, se.Listing, &bf.at)).
			TryBlockAndAggregate()
		if err != nil {
			return nil, false, err
		}
		if resp.BlockNumber == nil {
			return nil, false, ErrNoBlockNumber
		}
		if resp.Request == nil || resp.Request.RawCallMsg.To == nil || len(resp.Result) != 1 {
			return nil, false, ErrInvalidState
		}
		bf.block = resp.BlockNumber
		bf.multicall = *resp.Request.RawCallMsg.To
		t.setMulticall(bf.multicall)
		bf.atOK = resp.Result[0]
		if bf.atOK {
			if err := viewOf(bf.at.View); err != nil {
				return nil, false, err
			}
		}
		cacheable = probed && hd.number != nil && hd.number.Cmp(bf.block) == 0
		if cacheable {
			bf.headMs, hdMs = hd.ms, hd.ms
		}
	}
	desk := uint32(0)
	if bf.atOK {
		desk = bf.at.View.Desk
	}
	multicall := bf.multicall
	rule, err := t.slotRule(ctx, f)
	if err != nil {
		return nil, false, err
	}
	b := binding{listing: se.Listing, desk: desk, wordIndex: bf.at.View.WordIndex}
	named, holder := rule.read(front, b)
	block := bf.block

	// the head's second, the front's clock, the listing's slots, its price contracts and (on BNB Chain) 0x70, at the head
	var factsRaw, ids, live, deskWord, headQuote, headFirm hexutil.Bytes
	factCalls := []call{
		{abi: &abi.Multicall3ABI, target: multicall, method: "getCurrentBlockTimestamp"}, named,
		{abi: &frontABI, target: front, method: "clock"}}
	if t.cfg.clock().msPrecompile {
		factCalls = append(factCalls, call{abi: &baseTimeABI, target: msPrecompile, method: "timestampMs"})
	}
	factsElem, err := multicallElem(multicall, factCalls, block, override{}, &factsRaw)
	if err != nil {
		return nil, false, err
	}
	facts := []rpc.BatchElem{factsElem,
		{Method: "eth_getStorageAt", Args: []any{front, sourceIdsSlot(se.Listing), hexutil.EncodeBig(block)},
			Result: &ids},
		{Method: "eth_getStorageAt", Args: []any{front, liveSourceSlot(se.Listing), hexutil.EncodeBig(block)},
			Result: &live}}
	// the desk word, from the chain's head and no answer
	deskAccount, deskSlot, guarded := rule.deskWord(front, desk)
	if guarded {
		facts = append(facts, rpc.BatchElem{Method: "eth_getStorageAt",
			Args: []any{deskAccount, deskSlot, hexutil.EncodeBig(block)}, Result: &deskWord},
			// and the listing's own quote word, which an update stamped with the head's block must equal
			rpc.BatchElem{Method: "eth_getStorageAt",
				Args:   []any{deskAccount, pairSlot(quoteWordBase, b.wordIndex), hexutil.EncodeBig(block)},
				Result: &headQuote},
			// and its firm word, which a carried update's own must equal: nothing lands the pair in the target block
			rpc.BatchElem{Method: "eth_getStorageAt",
				Args:   []any{deskAccount, pairSlot(firmWordBase, b.wordIndex), hexutil.EncodeBig(block)},
				Result: &headFirm})
	}
	if err := eth.BatchCallWithRetry(ctx, t.ethrpcClient.GetETHClient().Client(), facts,
		eth.DefaultBatchRetry); err != nil {
		return nil, false, err
	}
	// a read the node refused is no fact of the head: the refresh fails, and the next one asks again
	if k := slices.IndexFunc(facts, refusedRead); k >= 0 {
		return nil, false, facts[k].Error
	}
	if r, err := unpackTry(factsRaw, len(factCalls)); err == nil {
		bf.headTime = unpackUint(&abi.Multicall3ABI, "getCurrentBlockTimestamp", r[0])
		bf.slots, bf.slotted = slotsOf(rule, front, b, named, holder, r[1])
		bf.clock, bf.clockOK = clockOf(r[2])
		if len(r) > 3 {
			bf.setPrecompile(r[3], hdMs)
		}
	}
	if bf.slotted && guarded {
		bf.slots.setDeskWords(deskWord, headQuote, headFirm)
	}
	if len(ids) == common.HashLength {
		bf.ids = new(big.Int).SetBytes(ids)
	}
	if len(live) == common.HashLength {
		bf.live = new(big.Int).SetBytes(live)
	}
	return bf, cacheable, nil
}

// refusedRead is whether the node answered a batch's element with an error.
func refusedRead(e rpc.BatchElem) bool { return e.Error != nil }

// readFactsAhead is readBuilderFacts in one batch pinned to block, the head the probe named: one multicall of the
// listing's doorView, the head's second, the front's clock, the slot rule's read of the hinted desk and the front's
// words of the listing's source ids, its live source and each hinted id's entry (extSloads), beside the desk word and
// the listing's quote and firm words of the hinted desk and pair slot. done is whether the doorView names the hinted
// desk and pair slot and the front and the node answered every word: else the caller reads the slots, the desk's
// words and the front's words again, with bf's doorView, block and multicall set.
func (t *PoolTracker) readFactsAhead(ctx context.Context, f *Front, se StaticExtra, front common.Address,
	block *big.Int, multicall common.Address, hint *factsHint, bf *builderFacts) (done bool, err error) {
	rule, err := t.slotRule(ctx, f)
	if err != nil {
		return false, err
	}
	b := binding{listing: se.Listing, desk: hint.desk, wordIndex: hint.wordIndex}
	named, holder := rule.read(front, b)
	words := [][32]byte{sourceIdsSlot(se.Listing), liveSourceSlot(se.Listing)}
	hinted := sourceIDs(hint.ids)
	for _, id := range hinted {
		words = append(words, sourceSlot(id))
	}
	calls := []call{
		{abi: &frontABI, target: front, method: "doorView", params: []any{big.NewInt(int64(se.Listing))}},
		{abi: &abi.Multicall3ABI, target: multicall, method: "getCurrentBlockTimestamp"},
		{abi: &frontABI, target: front, method: "clock"},
		{abi: &slotsABI, target: front, method: "extSloads", params: []any{words}},
	}
	namedAt := -1
	if hint.desk != 0 {
		namedAt = len(calls)
		calls = append(calls, named)
	}
	msAt := -1
	if t.cfg.clock().msPrecompile {
		msAt = len(calls)
		calls = append(calls, call{abi: &baseTimeABI, target: msPrecompile, method: "timestampMs"})
	}
	var raw, deskWord, headQuote, headFirm hexutil.Bytes
	elem, err := multicallElem(multicall, calls, block, override{}, &raw)
	if err != nil {
		return false, err
	}
	batch := []rpc.BatchElem{elem}
	deskAccount, deskSlot, guarded := rule.deskWord(front, hint.desk)
	if guarded {
		at := hexutil.EncodeBig(block)
		batch = append(batch,
			rpc.BatchElem{Method: "eth_getStorageAt", Args: []any{deskAccount, deskSlot, at}, Result: &deskWord},
			rpc.BatchElem{Method: "eth_getStorageAt", Args: []any{deskAccount, pairSlot(quoteWordBase, b.wordIndex), at},
				Result: &headQuote},
			rpc.BatchElem{Method: "eth_getStorageAt", Args: []any{deskAccount, pairSlot(firmWordBase, b.wordIndex), at},
				Result: &headFirm})
	}
	if err := eth.BatchCallWithRetry(ctx, t.ethrpcClient.GetETHClient().Client(), batch,
		eth.DefaultBatchRetry); err != nil {
		return false, err
	}
	if batch[0].Error != nil {
		return false, batch[0].Error
	}
	rets, err := unpackTry(raw, len(calls))
	if err != nil {
		return false, err
	}
	bf.block, bf.multicall = block, multicall
	if rets[0] != nil {
		if err := unpackView(rets[0], &bf.at); err != nil {
			return false, err
		}
		bf.atOK = true
	}
	got, _ := unpackWords(rets[3])
	if !bf.atOK || bf.at.View.Desk != hint.desk || bf.at.View.WordIndex != hint.wordIndex || len(got) != len(words) ||
		slices.ContainsFunc(batch, refusedRead) {
		return false, nil
	}
	bf.headTime = unpackUint(&abi.Multicall3ABI, "getCurrentBlockTimestamp", rets[1])
	bf.clock, bf.clockOK = clockOf(rets[2])
	if namedAt >= 0 {
		bf.slots, bf.slotted = slotsOf(rule, front, b, named, holder, rets[namedAt])
	}
	if msAt >= 0 {
		bf.setPrecompile(rets[msAt], bf.headMs)
	}
	if bf.slotted && guarded {
		bf.slots.setDeskWords(deskWord, headQuote, headFirm)
	}
	bf.ids, bf.live = new(big.Int).SetBytes(got[0][:]), new(big.Int).SetBytes(got[1][:])
	bf.entries = map[uint32]*big.Int{}
	for k, id := range hinted {
		bf.entries[id] = new(big.Int).SetBytes(got[2+k][:])
	}
	return true, nil
}

// setDeskWords sets the slots' desk word, the head's quote word and its firm word, each where its read answered a word.
func (l *listingSlots) setDeskWords(deskWord, headQuote, headFirm hexutil.Bytes) {
	if len(deskWord) == common.HashLength {
		l.deskWord, l.deskKnown = common.BytesToHash(deskWord), true
	}
	if len(headQuote) == common.HashLength {
		l.headQuote, l.headKnown = common.BytesToHash(headQuote), true
	}
	if len(headFirm) == common.HashLength {
		l.headFirm, l.headFirmKnown = common.BytesToHash(headFirm), true
	}
}

// sourceIDs are the source ids a listing's source ids word names: the primary (bits 0-31) and the backup (32-63),
// each where not 0.
func sourceIDs(ids *big.Int) []uint32 {
	var out []uint32
	if ids == nil {
		return nil
	}
	for _, id := range []uint64{bits(ids, 0, 32), bits(ids, 32, 32)} {
		if id != 0 {
			out = append(out, uint32(id))
		}
	}
	return out
}

// unpackWords is extSloads' answer: the words asked, in order; false where the call reverted or answered otherwise.
func unpackWords(ret []byte) ([][32]byte, bool) {
	if ret == nil {
		return nil, false
	}
	vals, err := slotsABI.Methods["extSloads"].Outputs.Unpack(ret)
	if err != nil || len(vals) != 1 {
		return nil, false
	}
	words, ok := vals[0].([][32]byte)
	return words, ok
}

// clockOf is the front's clock() answer; false where it reverted or answered otherwise.
func clockOf(ret []byte) (c frontClock, ok bool) {
	if ret == nil || frontABI.UnpackIntoInterface(&c, "clock", ret) != nil {
		return frontClock{}, false
	}
	return c, true
}

// multicallOf is the multicall contract the tracker's node requests name, once one has named it.
func (t *PoolTracker) multicallOf() (common.Address, bool) {
	t.mcMu.Lock()
	defer t.mcMu.Unlock()
	return t.mc, t.mcKnown
}

func (t *PoolTracker) setMulticall(a common.Address) {
	t.mcMu.Lock()
	t.mc, t.mcKnown = a, true
	t.mcMu.Unlock()
}

// slotRule is front f's slot rule: the per-desk rule under the front's CELL_CODEHASH, read from the front once.
func (t *PoolTracker) slotRule(ctx context.Context, f *Front) (deskRule, error) {
	return slotRuleOf(ctx, t.hashes, f)
}

// carries is whether a fill in the block after a word's landing still reads it, as the builder build's front judges
// a desk's word fresh: the listing's carry life (carryLife) and the word's own carry (bits 4-7) both set.
func carries(v DoorView) bool {
	return carryLife(v.Scopes) && bits(v.Word, 4, 4) != 0
}

// carryLife is the listing's half of carries: its carry life (scopes bit 3) set, on a fence kind that is not NONE.
// The front's carry life is two bits (scopes bits 3-4), of which a life of one block sets bit 3 alone, and bit 4 is a
// tied listing's mark; reading bit 3 alone treats any longer life as none, which shortens the quote's validity and
// never lengthens it.
func carryLife(scopes uint8) bool {
	return (scopes>>3)&1 == 1 && (scopes>>1)&3 != fenceNone
}

// lastSecond is the whole second a state good to unix millisecond ms is good to (Extra.ValidUntil), as a reader of
// the state that predates ValidUntilMs takes it: valid while the second it reads the time in is at most it. On
// Ethereum ms falls on a whole second (a block's beacon second less a whole-second allowance), and it is that second,
// as before ValidUntilMs. On a chain whose blocks fall within seconds (BNB Chain) it is the last second wholly at or
// before ms, so no moment of it is past ms: a state valid to the middle of a second is valid in whole seconds to the
// second before.
func (clk builderClock) lastSecond(ms uint64) uint64 {
	if clk.beacon {
		return ms / 1000
	}
	if ms < 999 {
		return 0
	}
	return (ms+1)/1000 - 1
}

// builderWindow is the window of a listing read through /state, whose word fills in the answer's target block alone
// (the pinned sample s, which ran there, at targetMs). Route finding quotes the state for maxAge past that block's time
// (Extra.validAt): a fill in a later block reads the word the maker wrote for that one. On a chain with no beacon slot
// (BNB Chain) the target block's time is the head's plus one block, and a block may come late: the same block is
// sampled a second later too (o's second plus one), each size keeping its lower output, so a word whose life ends
// there is not quoted. Where the listing and the word both carry (carries), a fill may still read the word in the next
// block under the same slots: that block is sampled too, one block later (clk.blockMs), each size keeping its lower
// output. Where that sample is not read, or refuses every size of a direction (a word whose life ends before that
// block), the direction keeps the target block's outputs (keep). Each direction's end, in whole seconds (lastSecond),
// is the time of the last block it was sampled in, less the inclusion allowance (allowanceMs): only a reader that
// predates ValidUntilMs stops there. An update already carried into the target block (carried: stamped with the block
// before it) is read in no later block, so its window is the target block alone. No other moment needs a sample: the
// word fills only in those blocks, and the front's clock (the block's second, SEAL, or BNB Chain's BEP-706 millisecond
// precompile placed via prevRandao, at targetMs, at (o.time+1)*1000+999 covering the whole late second, and at nextMs)
// reads that sample's moment.
func builderWindow(v DoorView, s pinned, o override, clk builderClock, allowanceMs, targetMs uint64,
	carried bool) (w window) {
	end := uint64(0)
	if targetMs > allowanceMs {
		end = clk.lastSecond(targetMs - allowanceMs)
	}
	var at, keep []override
	if end != 0 && !clk.beacon {
		late := o
		late.time = o.time + 1
		if late.precompile {
			late.precompileMs = (o.time+1)*1000 + 999
		}
		at = append(at, late)
	}
	carry := carries(v) && !carried && end != 0
	nextMs := targetMs + clk.blockMs
	if carry {
		next := o
		next.time, next.number = nextMs/1000, s.number+1
		if next.precompile {
			next.precompileMs = nextMs
		}
		at, keep = append(at, next), append(keep, next)
	}
	w.targetMs = targetMs
	for dir := range 2 {
		w.end[dir] = end
		if len(at) > 0 {
			w.at[dir], w.keep[dir] = slices.Clone(at), slices.Clone(keep)
			w.cap[dir] = end
		}
		if carry {
			w.end[dir] = clk.lastSecond(nextMs - allowanceMs)
		}
	}
	w.guarded = s.guarded
	return w
}
