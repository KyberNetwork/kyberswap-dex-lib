package unipoolv3

import (
	"slices"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/unipool/v3/internal/unipoolv3/revert"
)

// The tick grids. The pair finds its ticks in a bitmap and keeps a version of each limit-order tick, bumped when a fill
// consumes it; the state holds every tick in order, at its current version.

// maxVersion is UniPoolPairExecVersions.MAX_VERSION, (1 << 60) − 1.
const maxVersion = 1<<60 - 1

// bump moves the sub-bucket to version + 1, untagged, whose slot is zero; it reverts SafeCastLib.Overflow() at
// MAX_VERSION.
//
// port of UniPoolPairExecVersions._bump.
func (sb *SubBucket) bump() {
	if sb.Version >= maxVersion {
		revert.Throw(revert.ErrSafeCastOverflow)
	}
	*sb = SubBucket{Version: sb.Version + 1}
}

func (g *ExecGrid) find(tick int32) (int, bool) {
	return slices.BinarySearchFunc(g.Ticks, tick, func(t ExecTick, tick int32) int { return int(t.Tick - tick) })
}

// at is the tick to read, all zero when the grid holds none.
func (g *ExecGrid) at(tick int32) *ExecTick {
	if i, ok := g.find(tick); ok {
		return &g.Ticks[i]
	}
	return &noTick
}

// noTick is read only.
var noTick ExecTick

// edit is the tick to write, in the swap's own copy of the grid. The pointer holds until another tick is inserted.
func (g *ExecGrid) edit(tick int32) *ExecTick {
	if !g.owned {
		g.Ticks, g.owned = append(make([]ExecTick, 0, len(g.Ticks)+4), g.Ticks...), true
	}
	i, ok := g.find(tick)
	if !ok {
		g.Ticks = slices.Insert(g.Ticks, i, ExecTick{Tick: tick})
	}
	return &g.Ticks[i]
}

// due are the ticks up to currentTick, past the last one walked when one was (int24.max: none): the pair's walk searches
// its bitmap from lastTick + 1, which never wraps (a stored tick is below maxTick, within TICK_CAP < int24.max).
func (g LoanGrid) due(last, currentTick int32) LoanGrid {
	for len(g) > 0 && last != maxInt24 && g[0].Tick <= last {
		g = g[1:]
	}
	n := 0
	for n < len(g) && g[n].Tick <= currentTick {
		n++
	}
	return g[:n]
}
