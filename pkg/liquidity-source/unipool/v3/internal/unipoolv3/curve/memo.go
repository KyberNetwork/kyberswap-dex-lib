package curve

import "github.com/holiman/uint256"

// Memo replays a solve already run with the same arguments on one curve: its values and the steps it counted. Not a
// port: the pair solves each time. A swap that counts the work of its split plan with the hint beside the unhinted one
// runs most of the same solves twice, and each memoized solver below reads nothing but its arguments, so a replay
// returns what a run returns and counts the steps a run counts. A solve that reverts is not remembered.
//
// A Memo is used by one swap at a time, attached to the Steps its solves count into (UseMemo).
type Memo struct {
	ann, gamma, d uint256.Int // the curve its solves are of; others run unmemoized
	gen           uint32      // the slots of another generation are empty
	slots         [memoSlots]memoEntry
}

// memoSlots is a power of two, above the distinct solves of a swap's plans: when the slots are full, a solve runs.
const memoSlots = 128

// memoOp is the memoized solver.
type memoOp uint8

const (
	memoGetY memoOp = iota + 1
	memoGetYSeeded
	memoGetYAnalytic
	memoBracketLo
	memoBracketHi
	memoFastCanonical
	memoFastReconstruct
	memoCanonicalPoint
)

// memoEntry is one remembered solve: its arguments past the curve (key, flag), its values (out, ok) and the steps it
// counted.
type memoEntry struct {
	gen          uint32
	op           memoOp
	flag, ok     bool
	newton, fast uint32
	key, out     [3]uint256.Int
}

// Reset empties m for the solves of the curve (ann, gamma, d).
func (m *Memo) Reset(ann, gamma, d *uint256.Int) {
	m.ann, m.gamma, m.d = *ann, *gamma, *d
	if m.gen++; m.gen == 0 { // wrapped: an entry of the old generation 0 would read as current
		clear(m.slots[:])
		m.gen = 1
	}
}

// UseMemo has the solves counted into s replayed from m (nil: none).
func (s *Steps) UseMemo(m *Memo) { s.memo = m }

// memoCall is one solve looked up in a memo, and the steps counted before it ran.
type memoCall struct {
	m            *Memo
	op           memoOp
	flag         bool
	key          [3]uint256.Int
	newton, fast uint32
}

// lookup finds the solve op(key, flag) of the curve (ann, gamma, d) in s's memo: the entry it replays, whose steps it
// adds to s, or nil and the call to record once it ran (whose memo is nil when the memo holds another curve).
func (s *Steps) lookup(op memoOp, ann, gamma, d *uint256.Int, flag bool, key *[3]uint256.Int) (*memoEntry, memoCall) {
	m := s.memo
	if m == nil || !ann.Eq(&m.ann) || !gamma.Eq(&m.gamma) || !d.Eq(&m.d) {
		return nil, memoCall{}
	}
	for i, h := 0, memoHash(op, flag, key); i < memoSlots; i++ {
		e := &m.slots[(h+i)&(memoSlots-1)]
		if e.gen != m.gen {
			break
		}
		if e.op == op && e.flag == flag && e.key == *key {
			s.Newton += e.newton
			s.Fast += e.fast
			return e, memoCall{}
		}
	}
	return nil, memoCall{m: m, op: op, flag: flag, key: *key, newton: s.Newton, fast: s.Fast}
}

// record remembers the call's values and the steps s counted since it was looked up, in the first empty slot of its
// probe: the solves it ran itself took theirs meanwhile.
func (s *Steps) record(c *memoCall, ok bool, out0, out1, out2 *uint256.Int) {
	m := c.m
	if m == nil {
		return
	}
	for i, h := 0, memoHash(c.op, c.flag, &c.key); i < memoSlots; i++ {
		e := &m.slots[(h+i)&(memoSlots-1)]
		if e.gen == m.gen {
			continue
		}
		*e = memoEntry{gen: m.gen, op: c.op, flag: c.flag, ok: ok, newton: s.Newton - c.newton, fast: s.Fast - c.fast,
			key: c.key}
		for j, v := range [3]*uint256.Int{out0, out1, out2} {
			if v != nil {
				e.out[j] = *v
			}
		}
		return
	}
}

// memoHash spreads a solve's arguments over the slots.
func memoHash(op memoOp, flag bool, key *[3]uint256.Int) int {
	h := uint64(op)*0x9e3779b97f4a7c15 ^ key[0][0] ^ key[1][0]*0xbf58476d1ce4e5b9 ^ key[2][0]*0x94d049bb133111eb
	if flag {
		h = ^h
	}
	h ^= h >> 31
	h *= 0xd6e8feb86659fd93
	return int(h >> 32)
}
