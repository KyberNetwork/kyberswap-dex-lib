package efficientprop

import (
	"slices"

	"github.com/holiman/uint256"

	big256 "github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/big256"

	"github.com/ethereum/go-ethereum/common"
)

// The words the tracker reads from the front's storage beside doorView, in the head read's multicall: each side's
// board (record word 8 for the bid, the base in; 9 for the ask, the quote in), whose running paid amount (bits 52-91)
// places the side on its quote (quote_high.go), the listing's settings, and the front proxy's implementation. They are
// sizes and gates, never prices.
const (
	// settingsWord is the record word of the listing's settings (P1): its minimum fill in bits 160-183
	settingsWord = 1
	boardBidWord = 8
	boardAskWord = 9

	// maxBoardExp is the most the front writes as a pair's board exponent
	maxBoardExp = 16
)

// slotsABI is the front's raw storage read, extSloads: the words at the slots asked, in order.
var slotsABI = mustABI([]byte(`[{"type":"function","name":"extSloads","stateMutability":"view",` +
	`"inputs":[{"name":"slots","type":"bytes32[]"}],"outputs":[{"name":"","type":"bytes32[]"}]}]`))

// rungRead is what the level ends, each side's "left" and the minimum fill need beside doorView, read from the front's
// storage in the head read: the two sides' board words (0: the bid, the base in; 1: the ask, the quote in), the front
// proxy's implementation and the listing's settings word, all at the head read's block. ok is whether the front
// answered all four.
type rungRead struct {
	board          [2]*uint256.Int
	implementation common.Address
	settings       *uint256.Int
	ok             bool
}

// rungSlots are the slots of a listing's rungRead, in its order.
func rungSlots(listing uint32) [][32]byte {
	return [][32]byte{listingSlot(listing, boardBidWord), listingSlot(listing, boardAskWord), implementationSlot,
		listingSlot(listing, settingsWord)}
}

// rungCall is the head read's call for a listing's rungRead: one more call of the head multicall, no request of its
// own.
func rungCall(front common.Address, listing uint32) call {
	return call{abi: &slotsABI, target: front, method: "extSloads", params: []any{rungSlots(listing)}}
}

// rungReadOf is a rungRead from extSloads' answer for rungSlots; not ok for any other answer.
func rungReadOf(words [][32]byte) (r rungRead) {
	if len(words) != 4 {
		return r
	}
	for i := range r.board {
		r.board[i] = new(uint256.Int).SetBytes32(words[i][:])
	}
	r.implementation = common.BytesToAddress(words[2][:])
	r.settings = new(uint256.Int).SetBytes32(words[3][:])
	r.ok = true
	return r
}

// unpackRungRead is rungCall's return data as a rungRead; not ok where the call reverted or answered something else.
func unpackRungRead(ret []byte) rungRead {
	if ret == nil {
		return rungRead{}
	}
	vals, err := slotsABI.Methods["extSloads"].Outputs.Unpack(ret)
	if err != nil || len(vals) != 1 {
		return rungRead{}
	}
	words, _ := vals[0].([][32]byte)
	return rungReadOf(words)
}

// sideIsBid is whether direction dir (0: token0 in) sells the pair's base, the side the front calls the bid: the pair
// word's bit 8 says the base is token 0.
func sideIsBid(pairWord *uint256.Int, dir int) bool {
	return (dir == 0) == (pairWord != nil && bits(pairWord, 8, 1) == 1)
}

// boardExp is the board exponent of the token a side takes in (the base on the bid, the quote on the ask), from the
// pair word; not ok above the most the front writes. The side's board counts the other side's (what it pays).
func boardExp(pairWord *uint256.Int, bid bool) (uint8, bool) {
	lo := uint(120)
	if bid {
		lo = 112
	}
	e := bits(pairWord, lo, 8)
	return uint8(e), pairWord != nil && e <= maxBoardExp
}

// withEdges is sizes (ascending, distinct) with each level's end (ladderEdges) in its place, and the middle of each
// level: between two neighbouring sizes the walk is then on one level, at one price. The last level's end is left out:
// a fill of the whole side is past the depth's margin (underDepth), whose size is on that level.
func withEdges(sizes, edges []*uint256.Int) []*uint256.Int {
	prev := new(uint256.Int)
	for i, e := range edges {
		if e.IsZero() || !e.Lt(maxPointInput) {
			continue
		}
		if i < len(edges)-1 {
			sizes = withSize(sizes, e)
		}
		if mid := new(uint256.Int).Add(prev, e); mid.Rsh(mid, 1).Gt(prev) {
			sizes = withSize(sizes, mid)
		}
		prev = e
	}
	return sizes
}

// underDepth ends sizes 1/1024 (0.1%) under depth, the door's remaining depth (nil: not known). A fill is all or
// nothing, so one near the depth reverts once a price moves for the taker before it lands.
func underDepth(sizes []*uint256.Int, depth *uint256.Int) []*uint256.Int {
	if depth == nil {
		return sizes
	}
	top := new(uint256.Int).Rsh(depth, 10)
	top.Sub(depth, top) // top is depth/1024, at most depth
	sizes = slices.DeleteFunc(sizes, func(s *uint256.Int) bool { return s.Gt(top) && !s.Gt(depth) })
	return withSize(sizes, top)
}

// minFill is the listing's minimum fill, from its settings word: a 24-bit amount at bits 160-183, an 18-bit mantissa
// times ten to a 6-bit exponent (PropAMMLaneLib.amount24), in base units of the pair's quote token. The front counts
// it on a fill's quote leg: the output of a fill with the base in, the input of one with the quote in.
func minFill(settings *uint256.Int) *uint256.Int {
	m := uint256.NewInt(bits(settings, 160, 18))
	return m.Mul(m, tenTo(bits(settings, 178, 6))) // under 2^18 x 10^63 < 2^228
}

// overMinimum starts sizes at least (minSize; nil: not known), as underDepth ends them under the depth.
func overMinimum(sizes []*uint256.Int, least *uint256.Int) []*uint256.Int {
	if least == nil || !least.Lt(maxPointInput) {
		return sizes
	}
	return withSize(slices.DeleteFunc(sizes, func(s *uint256.Int) bool { return s.Lt(least) }), least)
}

// minSize is the size direction dir's ladder starts at, a little over the listing's minimum fill: a route planned at
// the first point then still fills where a little less arrives. With the quote in, the minimum is an input, and the
// size is 1/1024 over it. With the base in it is an output, and the least input that pays it is not read from any
// word: the size is 1/256 over the one that pays it on the line from nothing to the last ladder's first point (first),
// which a concave output is never under, so it pays the minimum until the price falls by that much, and each refresh
// moves the first point down to it. None (nil) on a first refresh of the base in, nor where the listing has no minimum.
func minSize(v DoorView, dir int, r rungRead, first Point) *uint256.Int {
	if !r.ok || v.PairWord == nil {
		return nil
	}
	least, room := minFill(r.settings), uint(10)
	if least.IsZero() {
		return nil
	}
	if sideIsBid(v.PairWord, dir) {
		if first[0] == nil || first[1] == nil || first[0].IsZero() || first[1].IsZero() {
			return nil
		}
		// a minimum past 256 bits is past maxPointInput, which overMinimum takes as none
		if _, overflow := least.MulDivOverflow(least, first[0], first[1]); overflow {
			return nil
		}
		room = 8
	}
	var spare uint256.Int
	if _, overflow := least.AddOverflow(least, spare.Rsh(least, room)); overflow {
		return nil
	}
	if _, overflow := least.AddOverflow(least, big256.U1); overflow {
		return nil
	}
	return least
}
