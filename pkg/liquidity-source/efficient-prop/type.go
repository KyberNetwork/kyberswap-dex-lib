package efficientprop

import (
	"math"
	"time"

	"github.com/goccy/go-json"
	"github.com/holiman/uint256"
	"github.com/samber/lo"
)

// StaticExtra is a listing door's immutable routing data. The pool's address is the door itself.
type StaticExtra struct {
	Front   string `json:"front"`
	Listing uint32 `json:"listing"`
	// Custody is the listing's pool: it holds the tokens a fill pays out, shared by every listing of that pool.
	Custody string `json:"custody"`
	// Door is the listing's door, the pool's address.
	Door string `json:"door"`
}

// Point is one sampled quote: door.quote(tokenIn, tokenOut, Point[0]) answered Point[1] at the refresh block.
type Point [2]*uint256.Int

// Extra is a listing's state at the refresh block: one ladder a direction (0: token0 in, 1: token1 in), strictly
// ascending in input with the output never falling, and the listing's settings a fill reads. A listing with a credit
// mode keeps its ladders in Credit and none here (ladders).
type Extra struct {
	Ladders [2][]Point `json:"l"`
	// TipCapWei is the listing's taker tip cap, wei per gas above the base fee: a fill sent at a higher tip
	// reverts. Zero on a storage build: the listing fills nothing; on any other: no cap.
	TipCapWei uint64 `json:"tipCapWei,omitempty"`
	// CreditMode is the listing's credit mode.
	CreditMode uint8 `json:"creditMode,omitempty"`
	// Credit, on a listing with a credit mode that is quoted, is its ladders, where each steps from the pool's custody
	// to its credit route, and each class's gas. Nil on any other listing.
	Credit *Credit `json:"credit,omitempty"`
	// ValidUntil is the last unix second a fill quoted from the state may land: the end of the window its ladders were
	// sampled over, never after the last second in which a fill certainly finds the sampled word standing (validUntil);
	// zero where the listing had no ladder. On a front read through /state (Builder) it is its target block's time, or
	// the next block's where it carries, less the inclusion allowance, in whole seconds (lastSecond): on Ethereum that
	// time's second, on BNB Chain the last second wholly before it. Only a reader that predates ValidUntilMs stops
	// there.
	ValidUntil uint64 `json:"validUntil,omitempty"`
	// Allowance is the time a routed fill takes to land, s (Config.InclusionAllowance): route finding quotes a fill
	// only where it lands by ValidUntil.
	Allowance uint64 `json:"allowance,omitempty"`
	// ValidUntilMs and AllowanceMs are, on a front read through /state (Builder), the time of the state's target block
	// and the inclusion allowance, in milliseconds: route finding quotes the state for maxAge past that time, less the
	// allowance (validAt). On a front read at the head both are zero.
	ValidUntilMs uint64 `json:"validUntilMs,omitempty"`
	AllowanceMs  uint64 `json:"allowanceMs,omitempty"`
	// StaleMostMs, beside ValidUntilMs, is the most of the state's age past staleLeniency that cuts its quotes, ms: how
	// long the cut takes to reach what the listing's price moves (staleMost). Nil bounds nothing.
	StaleMostMs *uint64 `json:"staleMostMs,omitempty"`
	// Idle is whether the listing is not quoted for a reason no new block lifts (its desk not approved, its tip cap,
	// its pool or its pair's kind, not live).
	Idle bool `json:"idle,omitempty"`
	// ReadAt is the unix second of the last refresh, one that found the state standing included: the next is taken to
	// be as far off as this one was from the last, so its head read asks the sizes that will be due then.
	ReadAt int64 `json:"readAt,omitempty"`
	// Builder is whether the listing's front is read through /state (Config's Front.Titan, a builder chain's): its
	// ladders are sampled in the answer's target block, and the next where it carries, its Allowance is 0 (the
	// allowance is AllowanceMs).
	Builder bool `json:"builder,omitempty"`
	// Gas is each direction's gas, as its tracker decided it; on a listing with a credit mode Credit's stands in its
	// place. A state with a ladder and no Gas is refused.
	Gas *[2]int64 `json:"gas,omitempty"`
	// LimitOver is what every fill may need over its lenders' gas limit, 0 on most pools: its safety hooks and a tokenized
	// stock's checks (limitOver).
	LimitOver int64 `json:"limitOver,omitempty"`
	// FeeDoor, where set, is the listing's verified PropAMMFeeDoor as observed at the refresh block.
	// Empty when no fee door exists for this listing or FeeDoorFactory is unset, routing directly to the front.
	FeeDoor string `json:"feeDoor,omitempty"`
	// FullAt is the unix second every size was last asked for its quote, 0 where another read of all would still find
	// sizes this one didn't (Extra.settled). For fullEvery from then on a few answer for the others where Few is set
	// (pinned.stands). Head names what the head answered of the listing at the last read, and Payers how the ends of the
	// ladders' runs were paid: while the head answers the same, a refresh reads those ends alone (Extra.agrees). Empty on a
	// front read through /state. All are empty where a few sizes never answer for the others (askRule).
	FullAt int64  `json:"fullAt,omitempty"`
	Few    bool   `json:"few,omitempty"`
	Head   string `json:"head,omitempty"`
	Payers string `json:"payers,omitempty"`
}

// Credit is a credit-mode listing's ladders, their classes and gas. A ladder's points from From[dir] on are sizes the
// front fills through the pool's own swap (its credit route), those before it sizes it fills inside the pool's
// custody: the front's plan said so at every sample (the tip-taking quoteFrom's ROUTED tag), and no custody point
// follows a routed one. Where the front routes the whole side, as where the pool's cheap fill is off, those before it
// are the sizes the pool's balance covers, which that swap pays from it. An amount strictly between the point before
// From and the one at it is not quoted. The ladders are kept here, not in Extra.Ladders, so a simulator that predates
// credit listings, which would draw a chord across the step and charge a custody fill's gas for a route, finds no
// ladder and quotes nothing.
type Credit struct {
	Ladders [2][]Point `json:"l"`
	// From is, per direction, the index of its ladder's first point charged a lender's figure: the first the front routes
	// or, on a side it routes whole, the first the pool's balance does not cover; the ladder's length where none is.
	From [2]int `json:"from"`
	// Gas is, per direction, the dearest figure of a fill from the pool's own tokens ([0]) and of one on the credit route
	// through a lender ([1]). That may be 0 only on a direction with no point from From on.
	Gas [2][2]int64 `json:"gas"`
	// Limit is, per direction, a gas limit that every fill fits (gasLimitOf), 0 or nil where none is stated.
	Limit *[2]int64 `json:"limit,omitempty"`
	// StepGas is, per direction, each ladder point's execution gas from the pool's step inspector (swapSteps).
	// Nil on pools without swapSteps. These retain the two-class Gas layout.
	StepGas *[2][]int64 `json:"stepGas,omitempty"`
	// StepGaps, when set, lists interior ladder indices k (0 < k < len(Ladders[dir])) whose span (k-1, k) must not be
	// interpolated: a size between was left out or its output fell, or the lenders' steps change (collectStepRun).
	StepGaps *[2][]int `json:"stepGaps,omitempty"`
	// TwoSteps is whether a swap of the pool can take two lender steps: the next refresh then asks where the first ends.
	TwoSteps bool `json:"twoSteps,omitempty"`
}

// validAt reports whether route finding quotes the state at unix millisecond now. On a front read through /state
// (ValidUntilMs) it does for maxAge past the state's block, less the allowance: the maker writes a new word for each
// block, a route is found on a state some seconds old and lands blocks later, and its fill reads the word of the block
// it lands in. On any other front the word sampled is the one a fill reads, and the fill must land before it ends.
func (e Extra) validAt(now uint64) bool {
	if e.ValidUntilMs != 0 {
		return now+e.AllowanceMs <= e.ValidUntilMs+uint64(maxAge/time.Millisecond)
	}
	return now/1000+e.Allowance <= e.ValidUntil
}

// staleMost is the StaleMostMs of e, read behind the state held (JSON): the age whose cut is as much as either
// direction's price at its least size moved since, but not under held's own, which fades with the time between the two
// target blocks (staleMostFade). So the cut stays whole on a pair that moves fast and goes on one whose price stands. It
// is maxAge, which cuts as no bound does, where held has none or no price to compare.
func (e Extra) staleMost(held string) *uint64 {
	const most = uint64(maxAge / time.Millisecond)
	var last Extra
	if held != "" {
		_ = json.Unmarshal([]byte(held), &last)
	}
	bound := most
	if last.StaleMostMs != nil {
		passed := max(e.ValidUntilMs, last.ValidUntilMs) - last.ValidUntilMs
		bound = *last.StaleMostMs * staleMostFade / (staleMostFade + passed)
	}
	price := func(p Point) float64 { return p[1].Float64() / p[0].Float64() }
	was := last.ladders()
	for dir, l := range e.ladders() {
		if len(l) == 0 {
			continue
		}
		if len(was[dir]) == 0 {
			return lo.ToPtr(most)
		}
		moved := math.Abs(price(l[0])/price(was[dir][0]) - 1)
		if moved *= staleCutDiv / staleCutNum; !(moved < float64(most)) {
			return lo.ToPtr(most)
		}
		bound = max(bound, uint64(moved))
	}
	bound = max(bound, staleMostLeast)
	return &bound
}

// standsAt is whether the state holds a ladder route finding quotes at unix millisecond now.
func (e Extra) standsAt(now uint64) bool {
	l := e.ladders()
	return (len(l[0]) > 0 || len(l[1]) > 0) && e.validAt(now)
}

// ladders is the listing's ladders: Credit's on a listing with a credit mode, else Ladders.
func (e *Extra) ladders() [2][]Point {
	if e.Credit != nil {
		return e.Credit.Ladders
	}
	return e.Ladders
}

// PoolMeta is what the encoder needs: the executor data is two words abi.encode(front, listing) on a front route, or
// four words abi.encode(front, listing, feeDoor, extraFeePpm) when FeeDoor is named. Word 3 (0-indexed; 4th word, bytes 96..127: extraFeePpm) is written
// by the router's encoder with its own per-swap alpha fee and is never carried in PoolMeta; this source quotes gross.
// ApprovalAddress is the one contract the adapter may approve: the fee door when FeeDoor is named, else the front.
type PoolMeta struct {
	BlockNumber     uint64 `json:"blockNumber"`
	Front           string `json:"front"`
	Listing         uint32 `json:"listing"`
	ApprovalAddress string `json:"approvalAddress"`
	TipCapWei       uint64 `json:"tipCapWei,omitempty"`
	FeeDoor         string `json:"feeDoor,omitempty"`
}
