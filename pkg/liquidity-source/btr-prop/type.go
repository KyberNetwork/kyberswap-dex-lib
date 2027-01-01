package btrprop

import (
	"errors"
	"math"
	"math/big"
	"time"

	"github.com/holiman/uint256"
)

var (
	// ErrBTRGated is returned when a leg is halted or swapped off.
	ErrBTRGated = errors.New("btr: leg gated or halted")
	// ErrBTRGatedCaller is returned when the pool's swap gate is closed and the executor is not
	// a swap-gate member: every swap reverts NotAuthorized.
	ErrBTRGatedCaller = errors.New("btr: pool swap gate closed; executor not a member")
	// ErrBTRNoRoute is returned when no sampled ladder exists for the pair.
	ErrBTRNoRoute = errors.New("btr: no sampled ladder for pair")
	// ErrBTRNoFill is returned when a sampled quote yields zero.
	ErrBTRNoFill = errors.New("btr: no fill at this size")
	// ErrBTRAmountTooLarge is returned above the largest sampled amount. The
	// ladder is never extrapolated: past the pool's liquidity cap swap_qe takes
	// the full input but pays only the capped output.
	ErrBTRAmountTooLarge = errors.New("btr: amount above sampled range")
	// ErrBTRInvalidAmount is returned for a nil/non-positive amount in.
	ErrBTRInvalidAmount = errors.New("btr: invalid amount in")
	// ErrBTRBadState is returned when the pool state cannot be trusted.
	ErrBTRBadState = errors.New("btr: invalid pool state")
	// ErrBTRStale is returned when the sampled ladders are older than MaxAge at quote time.
	ErrBTRStale = errors.New("btr: sampled state older than MaxAge")
)

// DexType is the dex-lib pool type for BTR's AIMM book.
const DexType = "btr-prop"

// Point is one on-chain-probed sample of the curve: quoting In returns Out.
type Point struct {
	In  uint256.Int
	Out uint256.Int
}

// Ladder is the sampled curve for one ordered pair, as [in, out] pairs ascending
// and strictly increasing in both. It marshals to bare arrays, as there are
// hundreds of samples per pool and keys would dominate the Extra size.
type Ladder [][2]uint256.Int

// newLadder packs pts into a non-nil Ladder, so a pair without samples marshals to [].
func newLadder(pts []Point) Ladder {
	l := make(Ladder, len(pts))
	for k := range pts {
		l[k] = [2]uint256.Int{pts[k].In, pts[k].Out}
	}
	return l
}

// points unpacks the samples into Points.
func (l Ladder) points() []Point {
	pts := make([]Point, len(l))
	for k := range l {
		pts[k].In, pts[k].Out = l[k][0], l[k][1]
	}
	return pts
}

// Extra is the mutable per-block state. BTR prices from keeper-pushed marks in
// a separate store, so a reserve-only model is wrong: the tracker probes the
// on-chain `getSwapQuote` view over a grid per ordered pair and stores the
// resulting ladder. The view omits BTR's execution guards, so the risk flags
// are cached too and every leg is gated before a ladder is used.
// FloorLeg is a leg's storageVersion 15 impact floor inputs for the worst-case quote haircut.
// A zero A is an unarmed leg.
type FloorLeg struct {
	// A, Lam, Cap and Dz are the impact floor params (ImpactFloorLib): A u13 (x10 pbps),
	// Lam u7 (0.1/s), Cap u4 (s), Dz u17 (dead zone, ppm of max(R, L)).
	A   uint16 `json:"a,omitempty"`
	Lam uint8  `json:"l,omitempty"`
	Cap uint8  `json:"c,omitempty"`
	Dz  uint32 `json:"z,omitempty"`
	// Kb and Ud size the follow-on toll an armed leg charges: Kb/20 of the spread, growing with
	// the carried |D| in depth units of Ud*1000 ppm.
	Kb uint8 `json:"k,omitempty"`
	Ud uint8 `json:"d,omitempty"`
	// M0 is |D| decayed to the sample block time (ppm).
	M0 uint32 `json:"m,omitempty"`
	// Book is max(R, L) in the leg's token units; nil reads as an unknown (full-book) size.
	Book *uint256.Int `json:"b,omitempty"`
	// FloorAt is the unix second the floor's age term starts counting (obs + stale free window).
	FloorAt uint64 `json:"f,omitempty"`
	// MidSell is the token's sell-leg curve mid (upward leg quote MidPrice, WAD base per token);
	// the base is 1e18. MidBuy is the lower bound on the token's buy-leg internal mid
	// (WAD^2 / (quote MidPrice + 1)). They size a buy leg's contract volume from the pair input.
	MidSell *uint256.Int `json:"s,omitempty"`
	MidBuy  *uint256.Int `json:"u,omitempty"`
}

// Extra is the mutable per-block state. BTR prices from keeper-pushed marks in
// a separate store, so a reserve-only model is wrong: the tracker probes the
// on-chain `getSwapQuote` view over a grid per ordered pair and stores the
// resulting ladder. The view omits BTR's execution guards, so the risk flags
// are cached too and every leg is gated before a ladder is used.
type Extra struct {
	// Version is Pool.storageVersion(); 15 arms the impact floor haircut and the v15 stale term.
	Version uint64 `json:"v,omitempty"`
	// Base is the pool's base token address (lowercase). The impact floor applies only to
	// non-base edge legs.
	Base string `json:"b,omitempty"`
	// Floors[i] are token i's impact floor inputs; armed legs only.
	Floors []FloorLeg `json:"i,omitempty"`
	// Flags[i] is the raw 16-bit word from Pool.getRiskFlags(Tokens[i]); 0 when
	// the read failed or the pool's storageVersion is below MinStorageVersion (treated as
	// swap disabled).
	Flags []uint16 `json:"f"`
	// GateOK is true when the executor is a swap-gate member: Pool.inSwapGate(executor) or one
	// of the Pool.hotGate() slots. It lets the executor swap while the pool's swap gate is
	// closed. False when unreadable.
	GateOK bool `json:"k,omitempty"`
	// SwapsOpen is true when Pool.swapGated() read false: the pool's swap gate is open and any
	// caller may swap. False when unreadable, so a closed or unknown gate needs GateOK.
	SwapsOpen bool `json:"o,omitempty"`
	// Ladders[from][to] is the curve for Tokens[from] -> Tokens[to]; the diagonal
	// and pairs without a sample are empty.
	Ladders [][]Ladder `json:"l"`
	// Hops[from][to] is the number of nodes on the pool's route for the pair (2 = a direct edge
	// through the hub, more = a spoke-to-spoke route through the anchor tree); zero when unknown.
	Hops [][]uint8 `json:"h,omitempty"`
	// Time is the block timestamp the ladders were sampled at. Zero for a state written before
	// the haircut moved to quote time: its ladders already carry the fixed-window haircut.
	Time uint64 `json:"t,omitempty"`
	// Stale[i] replays token i's staleness premium (zero when its word was unreadable).
	Stale []StaleLeg `json:"s,omitempty"`
	// Cuts[from][to] sizes the pair's haircut at quote time; empty without a ladder.
	Cuts [][]PairCut `json:"c,omitempty"`
	// Cash[i] is the most of token i the pool pays from liquid cash alone (liquidRoom); an output
	// past it makes the pool recall from the leg's hook inside the swap, which costs RecallGas[i]
	// more. Both are empty when no leg has a usable recall.
	Cash      []uint256.Int `json:"q,omitempty"`
	RecallGas []int64       `json:"r,omitempty"`
}

// setRecall records, per leg with usable recall, its liquid-only room and recall gas.
func (e *Extra) setRecall(n int, recalls []recall, liquids []*big.Int, assets []*rpcAssetResult) {
	for i, r := range recalls {
		if r.Gas == 0 || r.Room.IsZero() || assets[i] == nil {
			continue
		}
		cash := liquidRoom(liquids[i], &assets[i].Asset)
		if cash == nil {
			continue
		}
		if e.Cash == nil {
			e.Cash, e.RecallGas = make([]uint256.Int, n), make([]int64, n)
		}
		e.Cash[i], e.RecallGas[i] = *cash, r.Gas
	}
}

// swapGas is gas plus the recall gas of the output leg when taken (earlier swaps of the route's
// quotes) plus out reaches past its liquid cash.
func (e *Extra) swapGas(from, to int, taken, out *uint256.Int) int64 {
	g := e.gas(from, to)
	if to < 0 || to >= len(e.RecallGas) || e.RecallGas[to] == 0 {
		return g
	}
	var need uint256.Int
	if _, over := need.AddOverflow(taken, out); over || need.Gt(&e.Cash[to]) {
		g += e.RecallGas[to]
	}
	return g
}

// setCut records the haircut inputs of from -> to in an n x n matrix.
func (e *Extra) setCut(n, from, to int, c PairCut) {
	if e.Cuts == nil {
		e.Cuts = make([][]PairCut, n)
		for i := range e.Cuts {
			e.Cuts[i] = make([]PairCut, n)
		}
	}
	e.Cuts[from][to] = c
}

// factor returns num/den, the share of the sampled ladder of from -> to that a swap quoted age
// seconds after the sample may promise: the path's premium growth over age + InclusionAllowance.
// An Extra without a sample time quotes its ladders as stored. ok is false without haircut data.
func (e *Extra) factor(from, to int, age uint64) (num, den uint64, ok bool) {
	if e.Time == 0 {
		return 1, 1, true
	}
	if from < 0 || from >= len(e.Cuts) || to < 0 || to >= len(e.Cuts[from]) {
		return 0, 0, false
	}
	c := e.Cuts[from][to]
	if e.Version >= 15 {
		return c.factorV15(e.Stale, e.Time, age+uint64(InclusionAllowance/time.Second))
	}
	return c.factor(e.Stale, e.Time, age+uint64(InclusionAllowance/time.Second))
}

// setHops records the route length of from -> to in an n x n matrix.
func (e *Extra) setHops(n, from, to, hops int) {
	if e.Hops == nil {
		e.Hops = make([][]uint8, n)
		for i := range e.Hops {
			e.Hops[i] = make([]uint8, n)
		}
	}
	e.Hops[from][to] = uint8(min(hops, math.MaxUint8))
}

// gas is the swap_qe gas estimate for from -> to: DefaultGas for a direct edge, more for every
// extra node the route crosses.
func (e *Extra) gas(from, to int) int64 {
	if from < 0 || from >= len(e.Hops) || to < 0 || to >= len(e.Hops[from]) {
		return DefaultGas
	}
	return DefaultGas + int64(max(int(e.Hops[from][to])-2, 0))*GasPerExtraHop
}

// ladder returns the points for Tokens[from] -> Tokens[to], or nil.
func (e *Extra) ladder(from, to int) []Point {
	if from < 0 || from >= len(e.Ladders) || to < 0 || to >= len(e.Ladders[from]) {
		return nil
	}
	return e.Ladders[from][to].points()
}

// callerOK reports whether the executor passes the pool-wide swap gate.
func (e *Extra) callerOK() bool { return e.SwapsOpen || e.GateOK }

// PoolMeta is the GetMetaInfo payload. ApprovalAddress is the core pool: the
// executor approves the pool and swap_qe pulls amountIn via transferFrom.
type PoolMeta struct {
	ApprovalAddress string `json:"approvalAddress"`
	BlockNumber     uint64 `json:"blockNumber"`
	// Gated reports whether any cached leg is closed to the executor (halted or swap
	// disabled), or the pool's swap gate is closed with the executor outside it.
	Gated bool `json:"gated"`
}
