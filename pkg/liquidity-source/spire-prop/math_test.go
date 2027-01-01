package spireprop

import (
	"testing"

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
			var pos, one uint256.Int
			pos = signedInt(off)
			pos.Add(&pos, &a.position)
			p, err := c.Price(&pos)
			if err != nil || !inSegment(c, side, &pos) {
				continue
			}
			last, err := c.LastLe(side, &p)
			require.NoError(t, err)
			one.SetUint64(1)
			next := *new(uint256.Int).Add(&last, &one)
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
			if prev := *new(uint256.Int).Sub(&first, &one); !inSegment(c, side, &first) || !inSegment(c, side, &prev) {
				continue
			}
			pf, err := c.Price(&first)
			require.NoError(t, err)
			prev := *new(uint256.Int).Sub(&first, &one)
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

func inSegment(c *CurveV2, side int, pos *uint256.Int) bool {
	lo, hi := &c.anchors[0].position, &c.anchors[2].position
	switch side {
	case -1:
		return pos.Slt(lo)
	case 1:
		return pos.Sgt(hi)
	}
	return !pos.Slt(lo) && !pos.Sgt(hi)
}

func signedInt(v int64) uint256.Int {
	var x uint256.Int
	x.SetUint64(uint64(v))
	return *x.ExtendSign(&x, u7)
}

// The chain computes `amount * (1e6 - fee) / 1e6` and `gross * proto / 1e6` with checked 256-bit
// multiplies, so a product past 2^256 reverts. A 512-bit mulDiv would accept it and quote a swap
// the vault rejects.
func TestFeeMathRejectsWhatTheChainReverts(t *testing.T) {
	t.Parallel()
	const fee = 1000 // keep factor 999_000
	var limit, over uint256.Int
	limit.Div(uMaxUint256, uint256.NewInt(feeDenominator-fee)) // largest amount whose product fits
	over.AddUint64(&limit, 1)

	got, err := keep(&limit, fee)
	require.NoError(t, err)
	var want uint256.Int
	want.Mul(&limit, uint256.NewInt(feeDenominator-fee)).Div(&want, uFeeScale)
	require.Equal(t, want, got, "the largest fitting amount quotes exactly like the chain")
	_, err = keep(&over, fee)
	require.ErrorIs(t, err, ErrOverflow)

	var protoOver uint256.Int
	protoOver.Div(uMaxUint256, uint256.NewInt(maxProtocolFeePips)).AddUint64(&protoOver, 1)
	_, err = protocolFee(&protoOver, maxProtocolFeePips)
	require.ErrorIs(t, err, ErrOverflow)
}
