package efficientprop

import (
	"context"
	"encoding/binary"
	"fmt"
	"math/big"
	"slices"
	"sync"

	"github.com/KyberNetwork/ethrpc"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"
)

// Anyone may reserve a listing id on a front, and no id is ever freed, so the ids are no list a reader can walk: a
// stranger's reservations would stand before an approved desk's listing without end. The listings are found from the
// desks instead. A front keeps, for each desk and each of its 256 pair slots, the listing last bound there (its slot
// map), which every binding writes and only the desk's own cold key can; a binding is refused while another live
// listing holds the slot. So a live listing bound to a desk is the one its slot names, and an approved desk's listings
// are 256 words of the front's storage away, whatever strangers reserve. The slot map only says where to look:
// doorView stays the proof of what a listing is.
const (
	// frontIdsIndex is the front's Layout slot of its ids word, and frontSlotMapIndex that of its slot map
	// (mapping(uint256 => uint256), keyed (desk << 8) | pair slot)
	frontIdsIndex     = 11
	frontSlotMapIndex = 19
	// deskSlots is a desk's pair slots, the word indices 0 to 255
	deskSlots = 256
	// slotMapDesks is how many desks' slot maps one multicall reads: 2,048 words of the front's storage, about 4.4M
	// gas where every word is read cold (2,100 a word, counted, not measured)
	slotMapDesks = 8
	// deskSearchIds is how many further desk ids one read of a front searches for the approved desks' contracts
	deskSearchIds = 16_384
)

var (
	// idsSlot is the front's storage slot of its ids word: the next pair id at bits 0-31, the next listing id at 32-55,
	// the last desk id given at 56-87, the last source id given at 88-119, and bit 255 once the front is initialized
	idsSlot = common.BigToHash(new(big.Int).Add(frontStore.Big(), big.NewInt(frontIdsIndex)))
	// slotMapBase is the slot map's own slot, which its words' slots are hashed with
	slotMapBase = common.BigToHash(new(big.Int).Add(frontStore.Big(), big.NewInt(frontSlotMapIndex)))
)

// slotMapSlots are the front's storage slots of desk's slot map, its 256 words in order of pair slot: the word of pair
// slot i is at keccak256(abi.encode((desk << 8) | i, namespace + 19)), and holds the listing last bound there, 0 for
// none.
func slotMapSlots(desk uint32) [][32]byte {
	var buf [2 * common.HashLength]byte
	copy(buf[common.HashLength:], slotMapBase[:])
	slots := make([][32]byte, deskSlots)
	for i := range slots {
		binary.BigEndian.PutUint64(buf[common.HashLength-8:common.HashLength], uint64(desk)<<8|uint64(i))
		slots[i] = crypto.Keccak256Hash(buf[:])
	}
	return slots
}

// idsCall is the ethrpc call of front's ids word and its output.
func idsCall(front string, out *[][32]byte) (*ethrpc.Call, []any) {
	return &ethrpc.Call{ABI: slotsABI, Target: front, Method: "extSloads", Params: []any{[][32]byte{idsSlot}}},
		[]any{out}
}

// lastDesk is the last desk id a front has given, from idsCall's answer (ok: the call answered). An answer that is not
// one word, or a word that is not an initialized front's, is an error: a front whose ids are not read is not read.
func lastDesk(ok bool, words [][32]byte) (uint32, error) {
	if !ok || len(words) != 1 {
		return 0, fmt.Errorf("%w: the ids word is not answered", ErrSlotMap)
	}
	w := new(big.Int).SetBytes(words[0][:])
	if w.Bit(255) == 0 {
		return 0, fmt.Errorf("%w: the ids word %#x is not an initialized front's", ErrSlotMap, words[0])
	}
	return uint32(bits(w, 56, 32)), nil
}

// deskIDs finds the ids of approved desks. The approved list names desk contracts, and a front's slot map is keyed by
// desk id. A desk's contract is the CREATE2 child of its front at a salt of its id (deskContractOf), so its id is found
// by trying the ids the front has given, from 1 to the last (its ids word). Every contract tried is kept by its id, for
// good: it is a function of the front, its desk code hash and the id alone, which no block changes. So the search
// never starts again: each read goes on from where the last stopped, deskSearchIds ids at most, and a desk approved
// later whose id was searched is found with no search. A front on which desks were opened by the million costs a read
// that many ids and no more, and the desks found so far are read meanwhile.
type deskIDs struct {
	mu     sync.Mutex
	fronts map[common.Address]*deskSearch
	// unfound are the approved contracts last reported as no desk of any front (unfoundOf), so each is reported once
	unfound map[common.Address]bool
}

// deskSearch is what the search has of one front: the contract of every desk id from 1 to searched, and the last desk
// id the front had given when it was last read.
type deskSearch struct {
	ids      map[common.Address]uint32
	searched uint32
	last     uint32
}

func newDeskIDs() *deskIDs {
	return &deskIDs{fronts: map[common.Address]*deskSearch{}, unfound: map[common.Address]bool{}}
}

// of is the ids of front's desks among approved, in order, after searching on towards last, the last desk id the front
// has given; behind is whether ids are left to search, which a later read goes on with.
func (d *deskIDs) of(front common.Address, cellHash common.Hash, last uint32,
	approved []common.Address) (ids []uint32, behind bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	s := d.fronts[front]
	if s == nil {
		s = &deskSearch{ids: map[common.Address]uint32{}}
		d.fronts[front] = s
	}
	s.last = last
	for n := 0; n < deskSearchIds && s.searched < last; n++ {
		s.searched++
		s.ids[deskContractOf(front, cellHash, s.searched)] = s.searched
	}
	for _, a := range approved {
		if id, ok := s.ids[a]; ok {
			ids = append(ids, id)
		}
	}
	slices.Sort(ids)
	return ids, s.searched < last
}

// unfoundOf are those of approved that are no desk of any of fronts, each given once for as long as it stays approved:
// a contract none of their desk ids gives, a desk not opened yet or the desk of a front the config does not name. None
// is given while a front was never read or its search is behind, as its later ids may give them.
func (d *deskIDs) unfoundOf(approved, fronts []common.Address) []common.Address {
	d.mu.Lock()
	defer d.mu.Unlock()
	for _, f := range fronts {
		if s := d.fronts[f]; s == nil || s.searched < s.last {
			return nil
		}
	}
	var out []common.Address
	now := make(map[common.Address]bool)
	for _, a := range approved {
		if slices.ContainsFunc(fronts, func(f common.Address) bool { _, ok := d.fronts[f].ids[a]; return ok }) {
			continue
		}
		now[a] = true
		if !d.unfound[a] {
			out = append(out, a)
		}
	}
	d.unfound = now
	return out
}

// deskListings is the listings the slot maps of f's desks among approved name at block, in order of id: the candidate
// ids, which doorView then proves or drops (scan). last is the last desk id the front has given (lastDesk); behind is
// whether desk ids are left to search for the approved contracts. Each desk's 256 words are one call, slotMapDesks
// desks a multicall, so no request grows with the desks approved. A slot map the front does not answer whole is a
// failed read of the front, never a desk with no listing: nothing is taken from the maps that were read.
func (u *PoolsListUpdater) deskListings(ctx context.Context, f Front, cellHash common.Hash, approved []common.Address,
	last uint32, block *big.Int) ([]uint32, bool, error) {
	if len(approved) == 0 {
		return nil, false, nil
	}
	desks, behind := u.ids.of(common.HexToAddress(f.Address), cellHash, last, approved)
	var ids []uint32
	for lo := 0; lo < len(desks); lo += slotMapDesks {
		batch := desks[lo:min(lo+slotMapDesks, len(desks))]
		words := make([][][32]byte, len(batch))
		req := u.ethrpcClient.NewRequest().SetContext(ctx).SetBlockNumber(block)
		for k, desk := range batch {
			req.AddCall(&ethrpc.Call{ABI: slotsABI, Target: f.Address, Method: "extSloads",
				Params: []any{slotMapSlots(desk)}}, []any{&words[k]})
		}
		resp, err := tryAll(req)
		if err != nil {
			return nil, false, err
		}
		for k, desk := range batch {
			if !resp.Result[k] || len(words[k]) != deskSlots {
				return nil, false, fmt.Errorf("%w: the slot map of desk %d is not answered", ErrSlotMap, desk)
			}
			for i, w := range words[k] {
				id := new(big.Int).SetBytes(w[:])
				// a listing id is 24 bits: a longer word is another layout's
				if id.BitLen() > 24 {
					return nil, false, fmt.Errorf("%w: pair slot %d of desk %d holds %#x, no listing id", ErrSlotMap, i,
						desk, w)
				}
				if id.Sign() != 0 {
					ids = append(ids, uint32(id.Uint64()))
				}
			}
		}
	}
	// a listing rebound leaves its id in the slot it left, so two desks may name one listing
	slices.Sort(ids)
	return slices.Compact(ids), behind, nil
}

// everyListing is every listing the slot maps of f's desks among approved name at block, live or not, and whether desk
// ids are left to search: the parser's read. The front's ids word is a request of its own here, where the lister reads
// it with the front's head.
func (u *PoolsListUpdater) everyListing(ctx context.Context, f Front, doorHash, cellHash common.Hash,
	approved []common.Address, block *big.Int) ([]listing, bool, error) {
	var words [][32]byte
	resp, err := tryAll(u.ethrpcClient.NewRequest().SetContext(ctx).SetBlockNumber(block).
		AddCall(idsCall(f.Address, &words)))
	if err != nil {
		return nil, false, err
	}
	last, err := lastDesk(resp.Result[0], words)
	if err != nil {
		return nil, false, err
	}
	ids, behind, err := u.deskListings(ctx, f, cellHash, approved, last, block)
	if err != nil {
		return nil, false, err
	}
	listings, err := u.scan(ctx, f, doorHash, block, ids, func(uint32, DoorView) bool { return true })
	return listings, behind, err
}
