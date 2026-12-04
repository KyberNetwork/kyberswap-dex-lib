package tracker

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/unipool/v3/internal/unipoolv3"
)

// Read reads the exact State of pair at block at: the header is
// resolved once, then every read names that block's hash with requireCanonical (EIP-1898), so the State is one
// block's storage or an error, never a mix. It checks the pins first (the address is a pair proxy of the beacon,
// the beacon serves a supported implementation with its codehash), then reads, in five dependent rounds: the
// scalars, the bitmaps' top and HOME words and the candidate ticks from the pair's logs; the other mid words, the
// map words and both balanceOf; the remaining map words; every candidate tick's version word, cell and loan
// version; the buckets and TickData at those versions. It keeps exactly the ticks whose storage is not zero, ascending.
// The candidate ticks come from the pair's logs since its creation block.
func Read(ctx context.Context, rpc RPC, cfg *Config, pair PairRef, at BlockID) (*Snapshot, Stats, error) {
	return ReadSince(ctx, rpc, cfg, pair, at, nil)
}

// ReadSince is Read resuming since, the log scan of an earlier read of the pair (its Snapshot.Scan; nil: none). The
// header of the block since ends at is read with the target's, in the same round. When the chain still holds
// since.Hash at since.Block, the logs up to it are the ones the scan read (a block's logs change only with its hash,
// and a block's hash commits to every block below it): the candidate query covers only the blocks after
// since.Block, less Config.LogOverlap blocks, and since.Ticks are kept. Otherwise (no scan, or a reorg took that
// block back) it covers the pair's whole history, as Read does. The candidates then hold Read's (more only if a node
// served the earlier scan logs of another fork); a tick enters the State by its storage, not by being a candidate,
// so the State is Read's. A target below since.Block is ErrBehindScan, before any storage read.
func ReadSince(ctx context.Context, rpc RPC, cfg *Config, pair PairRef, at BlockID, since *LogScan) (*Snapshot, Stats,
	error) {
	r := &reader{rpc: rpc, cfg: cfg, pair: pair.Address, words: map[[32]byte]uint256.Int{}}
	calls := []Call{headerCall(at)}
	if since != nil {
		calls = append(calls, headerCall(AtNumber(since.Block)))
	}
	if err := r.round(ctx, calls); err != nil {
		return nil, r.stats, err
	}
	blk, err := headerOf(calls[0], at)
	if err != nil {
		return nil, r.stats, err
	}
	from, known := pair.CreationBlock, []int32(nil)
	if since != nil {
		if blk.Number < since.Block {
			return nil, r.stats, fmt.Errorf("%w: block %d, scan up to %d", ErrBehindScan, blk.Number, since.Block)
		}
		held, err := holds(calls[1], since)
		if err != nil {
			return nil, r.stats, err
		}
		if held {
			start := since.Block + 1
			start -= min(start, cfg.LogOverlap)
			from, known = max(from, start), since.Ticks
		}
	}
	r.block = blk
	r.ref = map[string]any{"blockHash": blk.Hash.String(), "requireCanonical": true}
	snap, err := r.read(ctx, pair, from, known)
	return snap, r.stats, err
}

// holds reports whether the header call c answered (the block at since.Block on the node's chain) is since's block.
func holds(c Call, since *LogScan) (bool, error) {
	if c.Err != nil {
		return false, c.Err
	}
	if string(c.Result) == "null" {
		return false, nil
	}
	b, err := headerOf(c, AtNumber(since.Block))
	if err != nil {
		return false, err
	}
	return b.Hash == since.Hash, nil
}

type reader struct {
	rpc   RPC
	cfg   *Config
	pair  unipoolv3.Address
	block BlockRef
	ref   map[string]any
	words map[[32]byte]uint256.Int
	stats Stats
}

func (r *reader) round(ctx context.Context, calls []Call) error {
	r.stats.Calls += len(calls)
	r.stats.Rounds++
	if err := r.rpc.BatchCall(ctx, calls); err != nil {
		return err
	}
	return nil
}

type header struct {
	Number     string `json:"number"`
	Hash       string `json:"hash"`
	ParentHash string `json:"parentHash"`
	Timestamp  string `json:"timestamp"`
}

func (h header) ref() (BlockRef, error) {
	var b BlockRef
	var err error
	if b.Number, err = parseQuantity(h.Number); err != nil {
		return b, err
	}
	if b.Timestamp, err = parseQuantity(h.Timestamp); err != nil {
		return b, err
	}
	if b.Hash, err = parseHash(h.Hash); err != nil {
		return b, err
	}
	b.ParentHash, err = parseHash(h.ParentHash)
	return b, err
}

// headerCall is the call that reads the header of block at.
func headerCall(at BlockID) Call {
	switch {
	case at.Tag != "":
		return Call{Method: "eth_getBlockByNumber", Params: []any{at.Tag, false}}
	case at.Hash != (Hash{}):
		return Call{Method: "eth_getBlockByHash", Params: []any{at.Hash.String(), false}}
	default:
		return Call{Method: "eth_getBlockByNumber", Params: []any{hexQuantity(at.Number), false}}
	}
}

// headerOf reads the answer to headerCall(at).
func headerOf(c Call, at BlockID) (BlockRef, error) {
	if c.Err != nil {
		return BlockRef{}, c.Err
	}
	if string(c.Result) == "null" {
		return BlockRef{}, fmt.Errorf("block %+v: unknown to the node", at)
	}
	var h header
	if err := json.Unmarshal(c.Result, &h); err != nil {
		return BlockRef{}, err
	}
	b, err := h.ref()
	if err != nil {
		return b, err
	}
	if at.Tag == "" && at.Hash == (Hash{}) && b.Number != at.Number {
		return b, fmt.Errorf("block %d: header says %d", at.Number, b.Number)
	}
	return b, nil
}

// storageCalls are the calls that fetch slots (those not read yet), by the configured method.
func (r *reader) storageCalls(slots []uint256.Int) ([]Call, [][32]byte) {
	var keys [][32]byte
	seen := map[[32]byte]bool{}
	for i := range slots {
		k := slots[i].Bytes32()
		if _, ok := r.words[k]; ok || seen[k] {
			continue
		}
		seen[k] = true
		keys = append(keys, k)
	}
	if len(keys) == 0 {
		return nil, nil
	}
	pair := hexAddress(r.pair)
	if r.cfg.Method == ReadProof {
		hexKeys := make([]string, len(keys))
		for i, k := range keys {
			var s uint256.Int
			s.SetBytes32(k[:])
			hexKeys[i] = hexSlot(&s)
		}
		return []Call{{Method: "eth_getProof", Params: []any{pair, hexKeys, r.ref}}}, keys
	}
	calls := make([]Call, len(keys))
	for i, k := range keys {
		var s uint256.Int
		s.SetBytes32(k[:])
		calls[i] = Call{Method: "eth_getStorageAt", Params: []any{pair, hexSlot(&s), r.ref}}
	}
	return calls, keys
}

// keep stores the words the storage calls answered.
func (r *reader) keep(calls []Call, keys [][32]byte) error {
	if len(keys) == 0 {
		return nil
	}
	r.stats.Slots += len(keys)
	if r.cfg.Method == ReadProof {
		if calls[0].Err != nil {
			return calls[0].Err
		}
		var p struct {
			StorageProof []struct {
				Key   string `json:"key"`
				Value string `json:"value"`
			} `json:"storageProof"`
		}
		if err := json.Unmarshal(calls[0].Result, &p); err != nil {
			return err
		}
		if len(p.StorageProof) != len(keys) {
			return fmt.Errorf("eth_getProof: %d values for %d keys", len(p.StorageProof), len(keys))
		}
		for i, sp := range p.StorageProof {
			k, err := parseWord(sp.Key)
			if err != nil {
				return err
			}
			if k.Bytes32() != keys[i] {
				return fmt.Errorf("eth_getProof: key %d is %s", i, sp.Key)
			}
			v, err := parseWord(sp.Value)
			if err != nil {
				return err
			}
			r.words[keys[i]] = v
		}
		return nil
	}
	for i, c := range calls {
		if c.Err != nil {
			return c.Err
		}
		var s string
		if err := json.Unmarshal(c.Result, &s); err != nil {
			return err
		}
		v, err := parseWord(s)
		if err != nil {
			return err
		}
		r.words[keys[i]] = v
	}
	return nil
}

// fetch runs one round: the slots not read yet, plus extra calls (answered in place).
func (r *reader) fetch(ctx context.Context, slots []uint256.Int, extra []Call) error {
	calls, keys := r.storageCalls(slots)
	all := append(calls, extra...)
	if len(all) == 0 {
		return nil
	}
	if err := r.round(ctx, all); err != nil {
		return err
	}
	copy(extra, all[len(calls):])
	return r.keep(all[:len(calls)], keys)
}

func (r *reader) word(s *uint256.Int) *uint256.Int {
	v, ok := r.words[s.Bytes32()]
	if !ok {
		panic(fmt.Sprintf("tracker: slot %s used before it was read", hexSlot(s)))
	}
	return &v
}

func resultString(c Call) (string, error) {
	if c.Err != nil {
		return "", c.Err
	}
	var s string
	err := json.Unmarshal(c.Result, &s)
	return s, err
}

var (
	selImplementation = "0x5c60da1b" // implementation()
	selBalanceOf      = "0x70a08231" // balanceOf(address)
)

func (r *reader) read(ctx context.Context, pair PairRef, from uint64, known []int32) (*Snapshot, error) {
	st := unipoolv3.State{ReadAt: unipoolv3.Block{Number: r.block.Number, Timestamp: r.block.Timestamp}}
	var bases [2][2]uint256.Int // per side: the exec bitmap's base, then the loan bitmap's
	for side := 0; side < 2; side++ {
		bases[side][0] = bitmapBase(side, true)
		bases[side][1] = bitmapBase(side, false)
	}

	// round 1: pins, scalars, bitmap tops and HOME mids, candidate ticks
	var slots []uint256.Int
	slots = append(slots, *beaconSlot)
	for _, k := range pairSlots {
		slots = append(slots, add(storageMain, k))
	}
	for side := 0; side < 2; side++ {
		tb := tokenBase(side)
		for _, k := range tokenSlots {
			slots = append(slots, add(&tb, k))
		}
		for kind := 0; kind < 2; kind++ {
			slots = append(slots, bitmapTopSlot(&bases[side][kind]), bitmapMidSlot(&bases[side][kind], homeRegion))
		}
	}
	extra := []Call{
		{Method: "eth_call", Params: []any{map[string]string{"to": hexAddress(r.cfg.Beacon), "data": selImplementation}, r.ref}},
		{Method: "eth_getProof", Params: []any{hexAddress(r.pair), []string{}, r.ref}},
	}
	if err := r.fetch(ctx, slots, extra); err != nil {
		return nil, err
	}
	impl, err := r.checkPins(ctx, extra)
	if err != nil {
		return nil, err
	}
	cands, err := r.candidates(ctx, from, known)
	if err != nil {
		return nil, err
	}

	decodePair(func(k uint64) *uint256.Int { s := add(storageMain, k); return r.word(&s) }, &st.Pair)
	for side := 0; side < 2; side++ {
		tb := tokenBase(side)
		decodeToken(func(k uint64) *uint256.Int { s := add(&tb, k); return r.word(&s) }, &st.Token[side])
	}

	// rounds 2-3: the bitmaps from `top`; both balances
	extra = []Call{
		{Method: "eth_call", Params: []any{map[string]string{"to": hexAddress(st.Token[0].TokenAddress), "data": selBalanceOf + strings.Repeat("0", 24) + hexAddress(r.pair)[2:]}, r.ref}},
		{Method: "eth_call", Params: []any{map[string]string{"to": hexAddress(st.Token[1].TokenAddress), "data": selBalanceOf + strings.Repeat("0", 24) + hexAddress(r.pair)[2:]}, r.ref}},
	}
	var bits [2][2][]int32
	if err := r.bitmaps(ctx, &bases, &bits, extra); err != nil {
		return nil, err
	}
	for side := 0; side < 2; side++ {
		s, err := resultString(extra[side])
		if err != nil {
			return nil, fmt.Errorf("balanceOf: %w", err)
		}
		if st.Token[side].BalanceOf, err = parseWord(s); err != nil {
			return nil, err
		}
	}

	// round 4: version words of every exec candidate (and its versions-word neighbour), cells, loan versions
	named := map[int32]bool{}
	for _, t := range cands {
		named[t] = true
	}
	for side := 0; side < 2; side++ {
		for _, t := range append(slices.Clone(bits[side][0]), bits[side][1]...) {
			named[t] = true
		}
	}
	cellCands := union(cands, bits[0][0], bits[1][0])
	var execTicks [2][]int32
	for side := 0; side < 2; side++ {
		var ts []int32
		for _, t := range cellCands {
			ts = append(ts, t, t^1)
		}
		execTicks[side] = union(ts)
	}
	loanTicks := [2][]int32{union(bits[0][1], cands), union(bits[1][1], cands)}
	slots = slots[:0]
	for side := 0; side < 2; side++ {
		for _, t := range execTicks[side] {
			slots = append(slots, execVersionsSlot(side, t))
		}
		for _, t := range loanTicks[side] {
			slots = append(slots, tickVersionSlot(side, t))
		}
	}
	for _, t := range cellCands {
		c := flipCellSlot(t)
		for k := uint64(0); k < cellWords; k++ {
			slots = append(slots, add(&c, k))
		}
	}
	if err := r.fetch(ctx, slots, nil); err != nil {
		return nil, err
	}
	isCell := map[int32]bool{}
	for _, t := range cellCands {
		c := flipCellSlot(t)
		var cell unipoolv3.FlipCell
		zero := true
		decodeCell(func(k uint64) *uint256.Int {
			s := add(&c, k)
			w := r.word(&s)
			if !w.IsZero() {
				zero = false
			}
			return w
		}, &cell)
		if zero {
			continue
		}
		isCell[t] = true
		st.Cells = append(st.Cells, unipoolv3.CellAt{Tick: t, Cell: cell})
	}

	// round 5: buckets at the current versions, TickData at the loan versions
	type legs struct {
		lv, dv uint64
		lt, dt uint8
	}
	var execLegs [2][]legs
	var loanVersion [2][]uint64
	slots = slots[:0]
	for side := 0; side < 2; side++ {
		for _, t := range execTicks[side] {
			vs := execVersionsSlot(side, t)
			w := r.word(&vs)
			var l legs
			l.lv, l.lt = leg(w, t, true)
			l.dv, l.dt = leg(w, t, false)
			execLegs[side] = append(execLegs[side], l)
			for _, lent := range []bool{true, false} {
				v := l.dv
				if lent {
					v = l.lv
				}
				b := execBucketSlot(side, lent, t, v)
				for k := uint64(0); k < bucketWords; k++ {
					slots = append(slots, add(&b, k))
				}
			}
		}
		for _, t := range loanTicks[side] {
			vs := tickVersionSlot(side, t)
			w := r.word(&vs)
			if w.BitLen() > 64 {
				return nil, fmt.Errorf("%w: tickVersion of tick %d on side %d is %s", ErrRange, t, side, w.Dec())
			}
			loanVersion[side] = append(loanVersion[side], w.Uint64())
			d := tickDataSlot(side, t, w.Uint64())
			for k := uint64(0); k < tickDataWords; k++ {
				slots = append(slots, add(&d, k))
			}
		}
	}
	if err := r.fetch(ctx, slots, nil); err != nil {
		return nil, err
	}
	for side := 0; side < 2; side++ {
		populated := set(bits[side][0])
		for i, t := range execTicks[side] {
			l := execLegs[side][i]
			et := unipoolv3.ExecTick{Tick: t, Populated: populated[t]}
			et.Lent = unipoolv3.SubBucket{Version: l.lv, Tag: l.lt}
			et.Dead = unipoolv3.SubBucket{Version: l.dv, Tag: l.dt}
			zero := l.lv == 0 && l.lt == 0 && l.dv == 0 && l.dt == 0
			for _, sb := range []*unipoolv3.SubBucket{&et.Lent, &et.Dead} {
				b := execBucketSlot(side, sb == &et.Lent, t, sb.Version)
				decodeBucket(func(k uint64) *uint256.Int {
					s := add(&b, k)
					w := r.word(&s)
					if !w.IsZero() {
						zero = false
					}
					return w
				}, &sb.Bucket)
			}
			if !et.Populated && !isCell[t] && zero {
				continue
			}
			if !named[t] && !isCell[t] {
				return nil, fmt.Errorf("%w: token%d tick %d holds exec storage but no bitmap, cell or log names it", ErrIncomplete, side, t)
			}
			st.Exec[side].Ticks = append(st.Exec[side].Ticks, et)
		}
		lpop := set(bits[side][1])
		for i, t := range loanTicks[side] {
			lt := unipoolv3.LoanTick{Tick: t, Populated: lpop[t], Version: loanVersion[side][i]}
			d := tickDataSlot(side, t, lt.Version)
			zero := lt.Version == 0
			decodeTickData(func(k uint64) *uint256.Int {
				s := add(&d, k)
				w := r.word(&s)
				if !w.IsZero() {
					zero = false
				}
				return w
			}, &lt.Data)
			if !lt.Populated && zero {
				continue
			}
			st.Loans[side].Ticks = append(st.Loans[side].Ticks, lt)
		}
	}
	return &Snapshot{ChainID: r.cfg.ChainID, Pair: pair, Block: r.block, Implementation: impl, State: st,
		Scan: LogScan{Block: r.block.Number, Hash: r.block.Hash, Ticks: cands}}, nil
}

// checkPins requires a pair proxy of the configured beacon, serving a supported implementation with its codehash.
func (r *reader) checkPins(ctx context.Context, extra []Call) (Implementation, error) {
	bw := r.word(beaconSlot)
	if wordAddress(bw, 0) != r.cfg.Beacon {
		return Implementation{}, fmt.Errorf("%w: ERC-1967 beacon slot holds %s", ErrProxy, hexAddress(wordAddress(bw, 0)))
	}
	if extra[1].Err != nil {
		return Implementation{}, extra[1].Err
	}
	var acc struct {
		CodeHash string `json:"codeHash"`
	}
	if err := json.Unmarshal(extra[1].Result, &acc); err != nil {
		return Implementation{}, err
	}
	ch, err := parseHash(strings.ToLower(acc.CodeHash))
	if err != nil {
		return Implementation{}, err
	}
	if ch != r.cfg.ProxyCodehash {
		return Implementation{}, fmt.Errorf("%w: runtime codehash %s", ErrProxy, ch)
	}
	s, err := resultString(extra[0])
	if err != nil {
		return Implementation{}, fmt.Errorf("beacon implementation(): %w", err)
	}
	iw, err := parseWord(s)
	if err != nil {
		return Implementation{}, err
	}
	addr := wordAddress(&iw, 0)
	impl, ok := r.cfg.supported(addr)
	if !ok {
		return Implementation{}, fmt.Errorf("%w: beacon serves %s", ErrImplementation, hexAddress(addr))
	}
	calls := []Call{{Method: "eth_getProof", Params: []any{hexAddress(addr), []string{}, r.ref}}}
	if err := r.round(ctx, calls); err != nil {
		return Implementation{}, err
	}
	if calls[0].Err != nil {
		return Implementation{}, calls[0].Err
	}
	if err := json.Unmarshal(calls[0].Result, &acc); err != nil {
		return Implementation{}, err
	}
	if ch, err = parseHash(strings.ToLower(acc.CodeHash)); err != nil {
		return Implementation{}, err
	}
	if ch != impl.Codehash {
		return Implementation{}, fmt.Errorf("%w: %s has codehash %s", ErrImplementation, hexAddress(addr), ch)
	}
	return impl, nil
}

// bitmaps walks the four bitmaps from `top` (UniPoolBitmap: top bit r ⟺ mid[r] ≠ 0 outside HOME; mid bit w ⟺
// map word ≠ 0; HOME never in top) and returns each one's set ticks, ascending; extra calls ride the first round.
func (r *reader) bitmaps(ctx context.Context, bases *[2][2]uint256.Int, bits *[2][2][]int32, extra []Call) error {
	type bm struct {
		side, kind int
		regions    []uint64
	}
	var all []bm
	var slots []uint256.Int
	for side := 0; side < 2; side++ {
		for kind := 0; kind < 2; kind++ {
			base := &bases[side][kind]
			ts := bitmapTopSlot(base)
			top := r.word(&ts)
			if bitAt(top, homeRegion) {
				return fmt.Errorf("%w: token%d bitmap %d records HOME in top", ErrBitmap, side, kind)
			}
			b := bm{side: side, kind: kind, regions: []uint64{homeRegion}}
			for reg := uint64(0); reg < 256; reg++ {
				if bitAt(top, int(reg)) {
					b.regions = append(b.regions, reg)
					slots = append(slots, bitmapMidSlot(base, reg))
				}
			}
			all = append(all, b)
		}
	}
	// mids of the recorded regions, and the map words of HOME's set mid bits, in one round
	mapWords := func(b bm, reg uint64) ([]uint256.Int, []uint64) {
		base := &bases[b.side][b.kind]
		ms := bitmapMidSlot(base, reg)
		mid := r.word(&ms)
		var out []uint256.Int
		var ws []uint64
		for bit := uint64(0); bit < 256; bit++ {
			if bitAt(mid, int(bit)) {
				ws = append(ws, reg<<8|bit)
				out = append(out, bitmapMapSlot(base, reg<<8|bit))
			}
		}
		return out, ws
	}
	for _, b := range all {
		s, _ := mapWords(b, homeRegion)
		slots = append(slots, s...)
	}
	if err := r.fetch(ctx, slots, extra); err != nil {
		return err
	}
	slots = slots[:0]
	for _, b := range all {
		base := &bases[b.side][b.kind]
		for _, reg := range b.regions[1:] {
			ms := bitmapMidSlot(base, reg)
			if r.word(&ms).IsZero() {
				return fmt.Errorf("%w: token%d bitmap %d top bit %d set, mid word zero", ErrBitmap, b.side, b.kind, reg)
			}
			s, _ := mapWords(b, reg)
			slots = append(slots, s...)
		}
	}
	if len(slots) > 0 {
		if err := r.fetch(ctx, slots, nil); err != nil {
			return err
		}
	}
	for _, b := range all {
		var ticks []int32
		for _, reg := range b.regions {
			ms, ws := mapWords(b, reg)
			for i := range ms {
				w := r.word(&ms[i])
				if w.IsZero() {
					return fmt.Errorf("%w: token%d bitmap %d mid bit for word %d set, word zero", ErrBitmap, b.side, b.kind, ws[i])
				}
				for bit := 0; bit < 256; bit++ {
					if bitAt(w, bit) {
						ticks = append(ticks, tickOfIndex(ws[i]<<8|uint64(bit)))
					}
				}
			}
		}
		slices.Sort(ticks)
		bits[b.side][b.kind] = ticks
	}
	return nil
}

// candidates are the known ticks and the ticks the pair's tick-naming logs name from block from to the read block. The span is split in halves when the node refuses it as too wide or too large.
func (r *reader) candidates(ctx context.Context, from uint64, known []int32) ([]int32, error) {
	r.stats.LogsFrom = from
	if from > r.block.Number {
		return union(known), nil
	}
	topics := make([]string, len(tickSources))
	for i, s := range tickSources {
		topics[i] = s.topic0.String()
	}
	topics = slices.Compact(topics)
	logs, err := r.logs(ctx, from, r.block.Number, topics)
	if err != nil {
		return nil, err
	}
	for _, l := range logs {
		if l.Address != r.pair || len(l.Topics) == 0 || !isTickTopic(l.Topics[0]) {
			return nil, fmt.Errorf("the candidate query returned a log naming no tick (block %d, log %d)", l.BlockNumber, l.LogIndex)
		}
	}
	named, err := TicksOfLogs(r.pair, logs)
	if err != nil {
		return nil, err
	}
	return union(known, named), nil
}

func isTickTopic(t Hash) bool {
	for _, s := range tickSources {
		if s.topic0 == t {
			return true
		}
	}
	return false
}

func (r *reader) logs(ctx context.Context, from, to uint64, topics []string) ([]Log, error) {
	if r.cfg.MaxLogRange > 0 && to-from+1 > r.cfg.MaxLogRange {
		mid := from + r.cfg.MaxLogRange - 1
		a, err := r.logs(ctx, from, mid, topics)
		if err != nil {
			return nil, err
		}
		b, err := r.logs(ctx, mid+1, to, topics)
		return append(a, b...), err
	}
	filter := map[string]any{"address": hexAddress(r.pair), "fromBlock": hexQuantity(from), "toBlock": hexQuantity(to),
		"topics": []any{topics}}
	calls := []Call{{Method: "eth_getLogs", Params: []any{filter}}}
	if err := r.round(ctx, calls); err != nil {
		return nil, err
	}
	if calls[0].Err != nil {
		var re *RPCError
		if errors.As(calls[0].Err, &re) && from < to {
			mid := from + (to-from)/2
			a, err := r.logs(ctx, from, mid, topics)
			if err != nil {
				return nil, err
			}
			b, err := r.logs(ctx, mid+1, to, topics)
			return append(a, b...), err
		}
		return nil, calls[0].Err
	}
	out, err := ParseLogs(calls[0].Result)
	if err != nil {
		return nil, err
	}
	r.stats.Logs += len(out)
	// a log of the read block itself must come from the block read
	for _, l := range out {
		if l.BlockNumber == r.block.Number && l.BlockHash != r.block.Hash {
			return nil, fmt.Errorf("%w: a log of block %d comes from block %s", ErrReorg, l.BlockNumber, l.BlockHash)
		}
	}
	return out, nil
}

func union(lists ...[]int32) []int32 {
	var out []int32
	for _, l := range lists {
		out = append(out, l...)
	}
	slices.Sort(out)
	return slices.Compact(out)
}

func set(ts []int32) map[int32]bool {
	m := make(map[int32]bool, len(ts))
	for _, t := range ts {
		m[t] = true
	}
	return m
}
