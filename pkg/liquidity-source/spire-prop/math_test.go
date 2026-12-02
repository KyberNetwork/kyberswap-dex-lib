package spireprop

import (
	"testing"

	"github.com/KyberNetwork/int256"
	"github.com/holiman/uint256"
	"github.com/stretchr/testify/require"
)

// LastLe/FirstGe invert Price on a segment: the walk that sizes a partial fill
// depends on the boundary being exact, since being one atom off changes the output.
func TestLastLeFirstGeAreExactInverses(t *testing.T) {
	t.Parallel()
	sim := simOf(t, loadFixture(t)[0].Pool, nil)
	c := sim.curve
	require.NotNil(t, c)
	checked := 0
	for side := -1; side <= 1; side++ {
		a := c.anchors[side+1]
		for _, off := range []int64{-5_000_000, -17, 0, 3, 123_456_789} {
			var pos, one int256.Int
			pos.SetInt64(off)
			pos.Add(&pos, &a.position)
			p, err := c.Price(&pos)
			if err != nil || !inSegment(c, side, &pos) {
				continue
			}
			last, err := c.LastLe(side, &p)
			require.NoError(t, err)
			one.SetInt64(1)
			next := *new(int256.Int).Add(&last, &one)
			if !inSegment(c, side, &next) || !inSegment(c, side, &last) {
				continue // the inverse only holds inside one segment
			}
			pl, err := c.Price(&last)
			require.NoError(t, err)
			pn, err := c.Price(&next)
			require.NoError(t, err)
			require.False(t, pl.Gt(&p), "side %d off %d: price(last) must be <= limit", side, off)
			require.True(t, pn.Gt(&p), "side %d off %d: price(last+1) must exceed limit", side, off)
			checked++

			first, err := c.FirstGe(side, &p)
			require.NoError(t, err)
			if prev := *new(int256.Int).Sub(&first, &one); !inSegment(c, side, &first) || !inSegment(c, side, &prev) {
				continue
			}
			pf, err := c.Price(&first)
			require.NoError(t, err)
			prev := *new(int256.Int).Sub(&first, &one)
			pp, err := c.Price(&prev)
			require.NoError(t, err)
			require.False(t, pf.Lt(&p), "side %d off %d: price(first) must be >= limit", side, off)
			require.True(t, pp.Lt(&p), "side %d off %d: price(first-1) must be below limit", side, off)
			checked++
		}
	}
	require.GreaterOrEqual(t, checked, 4)
}

// The chain reverts when `limit + 1` wraps; the port must not clamp to a position.
func TestLastLeRejectsWhatTheChainReverts(t *testing.T) {
	t.Parallel()
	c := simOf(t, loadFixture(t)[0].Pool, nil).curve
	_, err := c.LastLe(0, uMaxUint256)
	require.ErrorIs(t, err, ErrOverflow)
	_, err = c.FirstGe(0, new(uint256.Int))
	require.ErrorIs(t, err, ErrOverflow)
}

func inSegment(c *CurveV2, side int, pos *int256.Int) bool {
	lo, hi := &c.anchors[0].position, &c.anchors[2].position
	switch side {
	case -1:
		return pos.Lt(lo)
	case 1:
		return pos.Gt(hi)
	}
	return !pos.Lt(lo) && !pos.Gt(hi)
}
