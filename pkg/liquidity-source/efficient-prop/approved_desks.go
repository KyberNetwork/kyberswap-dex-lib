package efficientprop

import (
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net/http"
	neturl "net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/KyberNetwork/logger"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/goccy/go-json"
)

const (
	// defaultDeskListMaxAge is how long a fetched desk list rules where Config.ApprovedDesksMaxAge is unset.
	defaultDeskListMaxAge = 10 * time.Minute
	// deskListEvery is how often the list is fetched at most, so how long a desk the list dropped is still quoted at
	// most; deskListTimeout bounds one fetch.
	deskListEvery   = 15 * time.Second
	deskListTimeout = 3 * time.Second
	// deskListWarnEvery is how often a failure of one kind (deskListFailure) is logged at most: a gate each kind, so a
	// failure of one kind logged never hides another's.
	deskListWarnEvery = time.Minute
	// maxDeskListBytes and maxDeskListDesks bound a list: a longer answer is refused whole.
	maxDeskListBytes = 64 << 10
	maxDeskListDesks = 1024
	// deskListAheadS is how far ahead of this reader's clock a list's updatedAt may be, seconds.
	deskListAheadS = 60
	// maxDeskListValidS is the longest a list may be valid, seconds: 30 days from its updatedAt, as the api allows.
	maxDeskListValidS = 30 * 86_400
	// maxDeskListWhole is the largest version, updatedAt and validUntil read: 2^53 - 1, the api's bound.
	maxDeskListWhole = 1<<53 - 1
	// deskListTextHead is the first line of the text the owner signs.
	deskListTextHead = "Efficient approved desks"
)

// secp256k1HalfOrder is half the curve's order: a signature whose s is above it is the high twin of another, refused.
var secp256k1HalfOrder = new(big.Int).Rsh(crypto.S256().Params().N, 1)

// deskListFailure is a kind of failed fetch or refused list. Each kind is logged once every deskListWarnEvery at most,
// on a gate of its own (failed), so a benign failure logged at each minute, a 503 say, never hides a list a stranger
// signed between them.
type deskListFailure int

const (
	// failFetch: the url is not https, the request fails, the status is not 200 or the body is not read.
	failFetch deskListFailure = iota
	// failForm: the body is over maxDeskListBytes or not the answer's JSON, another chain's, a member missing, a number
	// out of bounds, a validUntil not after updatedAt and within 30 days of it, or a row bad, out of order or too many.
	failForm
	// failSignature: the signer member is no lower-case address, the signature is malformed, high s, v not 27 or 28,
	// recovers to no address or to another than the signer member, or recovers to a signer not pinned. Its line names
	// the address recovered, where there is one.
	failSignature
	// failOrder: neither a later version stamped later than the list held nor the same list again (heldRefuses).
	failOrder
	// failAhead: stamped more than deskListAheadS ahead of this reader's clock.
	failAhead
	// failEarlyFlag: answered expired before its validUntil by this reader's clock.
	failEarlyFlag
	// failHeldExpired: the list held is at or past its validUntil, so no desk is approved.
	failHeldExpired
	deskListFailures
)

// String is the kind's name, as logged.
func (k deskListFailure) String() string {
	switch k {
	case failFetch:
		return "fetch failed"
	case failForm:
		return "form or bounds refused"
	case failSignature:
		return "signature refused"
	case failOrder:
		return "order refused"
	case failAhead:
		return "ahead of the clock"
	case failEarlyFlag:
		return "expired flag early"
	case failHeldExpired:
		return "held list expired"
	}
	return "unknown"
}

// deskListRefusal is an error of a known kind.
type deskListRefusal struct {
	kind deskListFailure
	err  error
}

func (r *deskListRefusal) Error() string { return r.err.Error() }
func (r *deskListRefusal) Unwrap() error { return r.err }

// refusedAs is err of kind.
func refusedAs(kind deskListFailure, err error) error { return &deskListRefusal{kind: kind, err: err} }

// failureOf is err's kind: failFetch where none is given.
func failureOf(err error) deskListFailure {
	if r, ok := errors.AsType[*deskListRefusal](err); ok {
		return r.kind
	}
	return failFetch
}

// deskListAnswer is the answer a desk list url gives: the owner's signed list of the desk contracts approved on a
// chain. Every member but expired is signed (deskListText). Where the api holds the list past its validUntil it
// answers it expired: desks empty and the signed rows in expiredDesks. Since expired is not signed, an answer flagged
// expired is taken only once this reader's own clock is past its validUntil too (verify).
type deskListAnswer struct {
	ChainID      uint64   `json:"chainId"`
	UpdatedAt    uint64   `json:"updatedAt"`
	Desks        []string `json:"desks"`
	Version      uint64   `json:"version"`
	ValidUntil   uint64   `json:"validUntil"`
	Expired      *bool    `json:"expired"`
	ExpiredDesks []string `json:"expiredDesks"`
	Signer       string   `json:"signer"`
	Signature    string   `json:"signature"`
}

// deskList is an answer verified: its signed members, and the desks it approves, none where it was answered expired.
type deskList struct {
	version, updatedAt, validUntil uint64
	expired                        bool
	rows                           []string
	listed                         map[common.Address]struct{}
}

// approvedDesks is the maker gate: the desk contracts whose listings are listed and quoted. A listing's maker is its
// desk, and anyone may open a desk and a listing on the front, so no listing is quoted for being there: only where
// its desk's contract is approved.
//
// The static set is Config.ApprovedDesks. Where Config.ApprovedDesksURL is set, its list is fetched in the background
// (never on the caller's path, which goes on with what is held) every deskListEvery at most, the first fetch started
// when the gate is made (newApprovedDesks). With a url, no desk is approved before a list is taken: not the static set
// either, so a url that is blocked or failing from the start approves nobody. A list is taken only where one of
// Config.ApprovedDesksSigners signed it (verify), and only where it is a later version stamped later than the list
// held, or the same list again (heldRefuses). The list held rules while its fetch is at most maxAge old; once it is
// older (the url failing, or answering a list that is refused) the static set rules, less every desk that list left
// out. Once this reader's clock is at or past the held list's validUntil, no desk is approved at all, whatever the
// fetches since. So a failing url never brings a desk in, a list held never outlives its expiry, and only this
// reader's clock against the signed validUntil ends a list: never the unsigned expired flag.
type approvedDesks struct {
	static  map[common.Address]struct{}
	url     string
	chainID uint64
	signers map[common.Address]struct{}
	maxAge  time.Duration
	client  *http.Client
	now     func() time.Time
	// warn logs a failure of kind, once every deskListWarnEvery at most for each kind (failed).
	warn func(kind deskListFailure, err error)
	// spawn runs a fetch; go where nil. A test sets it to run the fetch in line.
	spawn func(func())

	mu        sync.Mutex
	fetching  bool
	warnedAt  [deskListFailures]time.Time // when each kind was last logged
	warned    [deskListFailures]bool      // whether each kind was logged
	held      *deskList                   // the last list taken; nil where none was
	fetchedAt time.Time
	nextAt    time.Time
}

// newApprovedDesks is the maker gate of cfg, its first fetch of the list started at once where cfg names a url, so the
// first pass after a start sees nobody for that one fetch alone.
func newApprovedDesks(cfg *Config) *approvedDesks {
	d := approvedDesksOf(cfg)
	d.refresh()
	return d
}

// approvedDesksOf is the maker gate of cfg, no fetch started.
func approvedDesksOf(cfg *Config) *approvedDesks {
	d := &approvedDesks{static: make(map[common.Address]struct{}, len(cfg.ApprovedDesks)), url: cfg.ApprovedDesksURL,
		chainID: uint64(cfg.ChainID), signers: make(map[common.Address]struct{}, len(cfg.ApprovedDesksSigners)),
		maxAge: defaultDeskListMaxAge, now: time.Now,
		client: &http.Client{Timeout: deskListTimeout, CheckRedirect: func(req *http.Request, _ []*http.Request) error {
			if req.URL.Scheme != "https" {
				return errors.New("redirected off https")
			}
			return nil
		}}}
	for _, a := range cfg.ApprovedDesks {
		d.static[common.HexToAddress(a)] = struct{}{}
	}
	for _, a := range cfg.ApprovedDesksSigners {
		d.signers[common.HexToAddress(a)] = struct{}{}
	}
	if cfg.ApprovedDesksMaxAge != 0 {
		d.maxAge = time.Duration(cfg.ApprovedDesksMaxAge) * time.Second
	}
	d.warn = func(kind deskListFailure, err error) {
		logger.WithFields(logger.Fields{"dexId": cfg.dexID(), "url": shownURL(d.url), "kind": kind.String(),
			"error": err.Error()}).Warn("efficient-prop: the approved desks list was not taken")
	}
	if len(d.static) == 0 && d.url == "" {
		logger.WithFields(logger.Fields{"dexId": cfg.dexID()}).
			Warn("efficient-prop: no approved desks are configured: no listing is listed or quoted")
	}
	return d
}

// approved is whether desk, a desk contract, is approved now.
func (d *approvedDesks) approved(_ context.Context, desk common.Address) bool {
	if desk == (common.Address{}) {
		return false
	}
	d.refresh()
	d.mu.Lock()
	defer d.mu.Unlock()
	_, static := d.static[desk]
	if d.held == nil {
		// with a url, nobody until a list is taken: a url that fails or is blocked never stands in for one
		return d.url == "" && static
	}
	now := d.now()
	if d.held.expiredAt(now) {
		return false
	}
	_, listed := d.held.listed[desk]
	if now.Sub(d.fetchedAt) <= d.maxAge {
		return listed
	}
	return static && listed
}

// refresh starts a fetch of the list where one is due and none is running, and returns at once: the fetch runs on its
// own goroutine under its own timeout, never on the caller's context or time.
func (d *approvedDesks) refresh() {
	if d.url == "" {
		return
	}
	d.mu.Lock()
	now := d.now()
	if d.fetching || now.Before(d.nextAt) {
		d.mu.Unlock()
		return
	}
	d.nextAt = now.Add(deskListEvery)
	d.fetching = true
	d.mu.Unlock()
	run := func() {
		defer func() {
			d.mu.Lock()
			d.fetching = false
			d.mu.Unlock()
		}()
		d.fetchAndHold()
	}
	if d.spawn != nil {
		d.spawn(run)
		return
	}
	go run()
}

// fetchAndHold fetches the list and holds it where it is taken; a refused or failed one is logged, by its kind, and
// leaves the held list as it was. A held list past its validUntil is logged too, as a kind of its own: it approves no
// desk.
func (d *approvedDesks) fetchAndHold() {
	a, err := d.fetch(context.Background())
	now := d.now()
	var l *deskList
	if err == nil {
		l, err = d.verify(a, now)
	}
	d.mu.Lock()
	if err == nil {
		if refused := heldRefuses(d.held, l); refused != nil {
			err = refusedAs(failOrder, refused)
		} else {
			d.held, d.fetchedAt = l, now
		}
	}
	held := d.held
	d.mu.Unlock()
	if err != nil {
		d.failed(failureOf(err), err)
	}
	if held != nil && held.expiredAt(now) {
		d.failed(failHeldExpired, fmt.Errorf("the list held, version %d, expired at %d: no desk is approved",
			held.version, held.validUntil))
	}
}

// failed logs a failure of kind, once every deskListWarnEvery at most for each kind: one kind logged never holds back
// another's line. The kind is taken before shownError, which keeps the text alone.
func (d *approvedDesks) failed(kind deskListFailure, err error) {
	d.mu.Lock()
	now := d.now()
	due := !d.warned[kind] || now.Sub(d.warnedAt[kind]) >= deskListWarnEvery
	if due {
		d.warned[kind], d.warnedAt[kind] = true, now
	}
	d.mu.Unlock()
	if due && d.warn != nil {
		d.warn(kind, shownError(err))
	}
}

// fetch is the url's answer, read: status 200, at most maxDeskListBytes, the answer's shape.
func (d *approvedDesks) fetch(ctx context.Context) (a deskListAnswer, err error) {
	u, err := neturl.Parse(d.url)
	if err != nil || u.Scheme != "https" {
		return a, errors.New("the url is not https")
	}
	ctx, cancel := context.WithTimeout(ctx, deskListTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, d.url, nil)
	if err != nil {
		return a, err
	}
	req.Header.Set("Accept", "application/json")
	resp, err := d.client.Do(req)
	if err != nil {
		return a, err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return a, fmt.Errorf("status %d", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxDeskListBytes+1))
	if err != nil {
		return a, err
	}
	if len(body) > maxDeskListBytes {
		return a, refusedAs(failForm, fmt.Errorf("the list is above %d bytes", maxDeskListBytes))
	}
	if err = json.Unmarshal(body, &a); err != nil {
		return a, refusedAs(failForm, notTheAnswer(err))
	}
	return a, nil
}

// notTheAnswer is why a body is not the answer's JSON, from err, json.Unmarshal's: its kind and place, and the member
// it names, never the text it quotes from the body (a number's digits, say), which is never logged.
func notTheAnswer(err error) error {
	if e, ok := errors.AsType[*json.UnmarshalTypeError](err); ok {
		return fmt.Errorf("the list's %s is not a %s (at byte %d)", e.Field, e.Type, e.Offset)
	}
	if e, ok := errors.AsType[*json.SyntaxError](err); ok {
		return fmt.Errorf("the list is not JSON (at byte %d)", e.Offset)
	}
	return errors.New("the list is not the answer's JSON")
}

// verify is a, checked with this reader's clock reading now, or why it is refused whole: a member missing; another
// chain's; a version, updatedAt or validUntil not a whole number from 1 to 2^53 - 1; a validUntil not after updatedAt
// or more than 30 days after it; an updatedAt more than deskListAheadS ahead of now; an answer flagged expired while
// now is before its validUntil, since the flag is not signed; rows in both desks and expiredDesks; more than
// maxDeskListDesks rows, or one that is not a lower-case non-zero address, out of order or named again; a signer
// member that is not a lower-case address; or a signature that is not one of the pinned signers' over the text the
// owner signed (deskListText), the signer member naming the address it recovers to. The rows are desks, or
// expiredDesks where the list was answered expired, at or past its validUntil, which then approves no desk.
func (d *approvedDesks) verify(a deskListAnswer, now time.Time) (*deskList, error) {
	if a.ChainID != d.chainID {
		return nil, refusedAs(failForm, fmt.Errorf("the list is chain %d's, not chain %d's", a.ChainID, d.chainID))
	}
	if a.Expired == nil || a.Desks == nil || a.ExpiredDesks == nil {
		return nil, refusedAs(failForm, errors.New("the list names no expired, desks or expiredDesks"))
	}
	for _, n := range []struct {
		name  string
		value uint64
	}{{"version", a.Version}, {"updatedAt", a.UpdatedAt}, {"validUntil", a.ValidUntil}} {
		if n.value == 0 || n.value > maxDeskListWhole {
			return nil, refusedAs(failForm, fmt.Errorf("the list's %s is not a whole number from 1 to 2^53 - 1", n.name))
		}
	}
	if a.ValidUntil <= a.UpdatedAt || a.ValidUntil > a.UpdatedAt+maxDeskListValidS {
		return nil, refusedAs(failForm, fmt.Errorf("the list's validUntil %d is not after its updatedAt %d and "+
			"within 30 days of it", a.ValidUntil, a.UpdatedAt))
	}
	if clock := unixOf(now); a.UpdatedAt > clock+deskListAheadS {
		return nil, refusedAs(failAhead, fmt.Errorf("the list is stamped %d, over %d s ahead of the clock's %d",
			a.UpdatedAt, deskListAheadS, clock))
	}
	if clock := unixOf(now); *a.Expired && clock < a.ValidUntil {
		return nil, refusedAs(failEarlyFlag, fmt.Errorf("the list is answered expired before its validUntil %d by "+
			"the clock's %d: the flag is not signed, so only the clock ends a list", a.ValidUntil, clock))
	}
	rows, other := a.Desks, a.ExpiredDesks
	if *a.Expired {
		rows, other = other, rows
	}
	if len(other) > 0 {
		return nil, refusedAs(failForm, errors.New("the list serves rows in both desks and expiredDesks"))
	}
	if len(rows) > maxDeskListDesks {
		return nil, refusedAs(failForm, fmt.Errorf("the list names %d desks, above %d", len(rows), maxDeskListDesks))
	}
	l := &deskList{version: a.Version, updatedAt: a.UpdatedAt, validUntil: a.ValidUntil, expired: *a.Expired,
		rows: rows, listed: make(map[common.Address]struct{}, len(rows))}
	for i, row := range rows {
		if !isLowerHex(row, 2*common.AddressLength) || common.HexToAddress(row) == (common.Address{}) {
			// its place, not the row: the row is the body's text, never logged
			return nil, refusedAs(failForm, fmt.Errorf("the list's row %d is no lower-case non-zero address", i))
		}
		if i > 0 && row <= rows[i-1] {
			return nil, refusedAs(failForm, fmt.Errorf("the list names %s after %s: the desks are in order, each once",
				row, rows[i-1]))
		}
		if !l.expired {
			l.listed[common.HexToAddress(row)] = struct{}{}
		}
	}
	if !isLowerHex(a.Signer, 2*common.AddressLength) {
		return nil, refusedAs(failSignature, errors.New("the list's signer is no lower-case address"))
	}
	signer, err := deskListSigner(deskListText(a.ChainID, a.Version, a.UpdatedAt, a.ValidUntil, rows), a.Signature)
	if err != nil {
		return nil, refusedAs(failSignature, err)
	}
	// the address recovered is named, and the signer member checked to be one; the signature and body never are
	if signer != common.HexToAddress(a.Signer) {
		return nil, refusedAs(failSignature, fmt.Errorf("the list's signature recovers to %s, not its signer %s: the "+
			"text signed is not this list's", hexutil.Encode(signer[:]), a.Signer))
	}
	if _, ok := d.signers[signer]; !ok {
		return nil, refusedAs(failSignature, fmt.Errorf("the list is signed by %s, which is not one of "+
			"approvedDesksSigners", hexutil.Encode(signer[:])))
	}
	return l, nil
}

// heldRefuses is why a reader holding held refuses next, both verified, or nil where it takes it. It takes any list
// where it holds none, a later version stamped later, or the same list again: the same version and stamp, and then
// the same validUntil and rows, only whether it is answered expired differing. It refuses every other, an older list
// answered again included. A list taken again live never approves past its validUntil (approved).
//
// Two edges are bounded, not closed. Two lists of one version, stamped apart, split readers: one holding either
// refuses the other until a later version joins them or the version's validUntil ends both (the api's tool seals one
// list a version, so only a hand-copied file makes a twin). A list stamped up to deskListAheadS ahead of this reader's
// clock holds off the owner's next list until that list is stamped later than it: deskListAheadS + 1 s at most.
func heldRefuses(held, next *deskList) error {
	switch {
	case held == nil, next.version > held.version && next.updatedAt > held.updatedAt:
		return nil
	case next.version == held.version && next.updatedAt == held.updatedAt:
		if next.validUntil != held.validUntil || !slices.Equal(next.rows, held.rows) {
			return fmt.Errorf("the list is version %d stamped %d, as the list held is, but not the same list",
				next.version, next.updatedAt)
		}
		return nil
	}
	return fmt.Errorf("the list is version %d stamped %d: not a later version stamped later than the held list's "+
		"version %d stamped %d", next.version, next.updatedAt, held.version, held.updatedAt)
}

// expiredAt is whether the clock, reading now, is at or past the list's validUntil.
func (l *deskList) expiredAt(now time.Time) bool {
	return !now.Before(time.Unix(int64(l.validUntil), 0))
}

// deskListText is the text the owner signs for a list, one line each and no line ending after the last, its rows
// each on a line of its own, as the api writes it:
//
//	Efficient approved desks
//	chain 1
//	version 3
//	updated_at 1796400000
//	valid_until 1797609600
//	desks 2
//	desk 0x…
//	desk 0x…
func deskListText(chainID, version, updatedAt, validUntil uint64, rows []string) string {
	var b strings.Builder
	_, _ = fmt.Fprintf(&b, "%s\nchain %d\nversion %d\nupdated_at %d\nvalid_until %d\ndesks %d", deskListTextHead,
		chainID, version, updatedAt, validUntil, len(rows))
	for _, row := range rows {
		b.WriteString("\ndesk ")
		b.WriteString(row)
	}
	return b.String()
}

// deskListSigner is the address whose EIP-191 personal signature over text signature is, or why there is none:
// signature is 0x and 130 lower-case hex digits (r, s and v), its s at most half the curve's order and its v 27 or
// 28, each checked before recovery, as the api checks a signed list.
func deskListSigner(text, signature string) (common.Address, error) {
	if !isLowerHex(signature, 2*crypto.SignatureLength) {
		return common.Address{}, errors.New("the list's signature is not 65 bytes, 0x and 130 lower-case hex digits")
	}
	sig, _ := hex.DecodeString(signature[2:])
	r, s, v := new(big.Int).SetBytes(sig[:32]), new(big.Int).SetBytes(sig[32:64]), sig[64]
	if s.Cmp(secp256k1HalfOrder) > 0 {
		return common.Address{}, errors.New("the list's signature has a high s: the low form is the one taken")
	}
	if v != 27 && v != 28 {
		return common.Address{}, fmt.Errorf("the list's signature's v is %d, not 27 or 28", v)
	}
	if !crypto.ValidateSignatureValues(v-27, r, s, true) {
		return common.Address{}, errors.New("the list's signature is no secp256k1 signature")
	}
	hash := crypto.Keccak256([]byte("\x19Ethereum Signed Message:\n" + strconv.Itoa(len(text)) + text))
	pub, err := crypto.SigToPub(hash, append(sig[:64:64], v-27))
	if err != nil {
		return common.Address{}, fmt.Errorf("the list's signature recovers to no address: %w", err)
	}
	return crypto.PubkeyToAddress(*pub), nil
}

// isLowerHex is whether s is 0x and digits lower-case hex digits.
func isLowerHex(s string, digits int) bool {
	if len(s) != 2+digits || s[:2] != "0x" {
		return false
	}
	for _, c := range s[2:] {
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}

// unixOf is now in whole Unix seconds, zero before 1970.
func unixOf(now time.Time) uint64 {
	return uint64(max(now.Unix(), 0))
}
