package efficientprop

import (
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/valueobject"
	"github.com/holiman/uint256"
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
	// CreditMode is the listing's credit mode. A listing with one is quoted only where it has gas figures, its own
	// (Front.CreditListings) or its pool's lenders' (Front.lenderGas); Credit is then set.
	CreditMode uint8 `json:"creditMode,omitempty"`
	// Credit, on a listing with a credit mode that is quoted, is its ladders, where each steps from the pool's custody
	// to its credit route, and each class's gas. Nil on any other listing.
	Credit *Credit `json:"credit,omitempty"`
	// ValidUntil is the last unix second a fill quoted from the state may land: the end of the window its ladders were
	// sampled over, never after the last second in which a fill certainly finds the sampled word standing and its
	// maker's consent unlapsed (validUntil); zero where the listing had no ladder. On a front read through /state
	// (Builder) it is the last second a route quoted from the state may be built: its target block's time, or the next
	// block's where it carries, less the inclusion allowance, in whole seconds (lastSecond): on Ethereum that time's
	// second, on BNB Chain the last second wholly before it.
	ValidUntil uint64 `json:"validUntil,omitempty"`
	// Allowance is the time a routed fill takes to land, s (Config.InclusionAllowance): route finding quotes a fill
	// only where it lands by ValidUntil.
	Allowance uint64 `json:"allowance,omitempty"`
	// ValidUntilMs and AllowanceMs are, on a front read through /state (Builder), the end of the state's validity and
	// the inclusion allowance in milliseconds: the state is good until ValidUntilMs, its target block's time (or the
	// next block's where it carries), and route finding quotes a fill only where now plus AllowanceMs is not past it.
	// ValidUntil stays beside them in whole seconds (ValidUntilMs less AllowanceMs, lastSecond), for a reader of the
	// state that predates them; on a front read at the head both are zero.
	ValidUntilMs uint64 `json:"validUntilMs,omitempty"`
	AllowanceMs  uint64 `json:"allowanceMs,omitempty"`
	// Idle is whether the listing is not quoted for a reason no new block lifts (its desk not approved,
	// its tip cap, its class or credit mode with no gas figure, a hook of its pool's, not live): its refresh is asked
	// for less often (NextUpdateAt).
	Idle bool `json:"idle,omitempty"`
	// BaseToken1 is whether the pair's base is token 1 (the pair word's bit 8 clear), which sets each direction's gas.
	BaseToken1 bool `json:"base1,omitempty"`
	// Past is whether the listing's pair is past its pool's hook pair (doorView's base index not 0 or quote index not
	// 1), which with PoolCodeVersion and Builder picks each direction's class figure (gasOfClass).
	Past bool `json:"past,omitempty"`
	// PoolCodeVersion is the listing pool's on-chain poolCodeVersion() read at the refresh block: keys class gas
	// figures (Front.classGas). Zero (unread) or any unknown version fails closed unless explicit listing gas is set.
	PoolCodeVersion uint32 `json:"poolCodeVersion,omitempty"`
	// ChainID is the chain the pool state was read on: keys chain-specific class gas figures (gasOfClass).
	ChainID valueobject.ChainID `json:"chainId,omitempty"`
	// Builder is whether the listing's front is read through /state (Config's Front.Titan, a builder chain's): its
	// ladders hold for the answer's target block, and the next where it carries; its ValidUntil is that block's time
	// less the inclusion allowance, so its Allowance is 0 (the allowance is AllowanceMs); and its refresh is counted
	// from ReadAt (NextUpdateAt).
	Builder bool `json:"builder,omitempty"`
	// ReadAt is the wall clock's unix second the state was last read, or found standing, at. Its block's time is
	// another: on a front read through /state (Builder) a target block's, ahead of the read by up to a slot; on any
	// other the head's, behind it where the chain has made no block since or the node is behind.
	ReadAt int64 `json:"readAt,omitempty"`
	// Gas, where set, is the listing's gas with its base token in ([0]) and with its quote token in ([1]), as its
	// tracker decided it: its own (Front.ListingGas), else its class's (Front.classGas) and its pool's approved safety
	// hooks' (Front.hookGas) together. A simulator reads its class's built-in figure (gasOfClass) only where Gas is not
	// set.
	Gas *[2]int64 `json:"gas,omitempty"`
	// NoneHeld's bit i is set where the listing's pool held none of token i at the state's block (its balance read,
	// and zero): a fill with that token in writes the pool's balance of it from zero, and is charged gasFirstOfInput
	// more. Reserves does not say it: a side with no ladder zeroes its output's reserve.
	NoneHeld uint8 `json:"noneHeld,omitempty"`
	// FeeDoor, where set, is the listing's verified PropAMMFeeDoor as observed at the refresh block.
	// Empty when no fee door exists for this listing or FeeDoorFactory is unset, routing directly to the front.
	FeeDoor string `json:"feeDoor,omitempty"`
	// FeeDoorGas is the extra gas of the fee-door route over the front route (required positive when FeeDoor is set),
	// added to Gas and to any non-zero SwapInfo.GasLimit.
	FeeDoorGas int64 `json:"feeDoorGas,omitempty"`
}

// Credit is a credit-mode listing's ladders, their classes and gas. A ladder's points from From[dir] on are sizes the
// front fills through the pool's own swap (its credit route), those before it sizes it fills inside the pool's
// custody: the front's plan said so at every sample (the tip-taking quoteFrom's ROUTED tag), and no custody point
// follows a routed one. An amount strictly between the last custody point and the first routed one is not quoted. The
// ladders are kept here, not in Extra.Ladders, so a simulator that predates credit listings, which would draw a chord
// across the step and charge a custody fill's gas for a route, finds no ladder and quotes nothing.
type Credit struct {
	Ladders [2][]Point `json:"l"`
	// From is, per direction, the index of its ladder's first routed point; the ladder's length where none routes.
	From [2]int `json:"from"`
	// Gas is, per direction, a fill's gas inside the custody ([0]) and on the credit route ([1]), from the front's
	// config (CreditListing) by the direction's input, base or quote. A route figure is 0 only on a direction with no
	// routed point (a side whose route was never measured is not quoted past its custody).
	Gas [2][2]int64 `json:"gas"`
	// Limit is, per direction, the gas limit its config states for a route fill (CreditListing.RouteLimitBaseIn and
	// RouteLimitQuoteIn), 0 where it states none; nil where it states none for either.
	Limit *[2]int64 `json:"limit,omitempty"`
}

// validAt reports whether a fill quoted at unix millisecond now stands: where the state holds its end and allowance in
// milliseconds (a front read through /state), while now plus the allowance is not past the end; otherwise the
// whole-second figures apply to the second now falls in.
func (e Extra) validAt(now uint64) bool {
	if e.ValidUntilMs != 0 {
		return now+e.AllowanceMs <= e.ValidUntilMs
	}
	return now/1000+e.Allowance <= e.ValidUntil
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
