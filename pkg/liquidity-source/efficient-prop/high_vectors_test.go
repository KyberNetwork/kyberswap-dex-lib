package efficientprop

import (
	"math/big"
	"os"
	"testing"

	"github.com/goccy/go-json"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The quote's high half and the controls word against the contracts' own reference vectors
// (testdata/high_vectors.json: the rows of test/propamm/deskcode/vectors-high-controls.json that read a quote or a
// controls word, 344 of its 388; its signer's roundings, encoder refusals and signed posts are the kit's): each side's
// total at every mantissa edge and exponent, each exponent's smallest and largest total and the code under its floor,
// each first tier at 1 and 16 rungs, each step code on each step base, the reference across a unit boundary and the
// 40-bit wrap, a side's place and what it has left on a board, the pair word's board unit, and the controls word's
// version, nonce and key epoch.
// The offers rows a cut to a smaller exponent holds (hCut) leave that side at zero in the chain's doorView while it
// still has its place's left: highCut reproduces every row's held verdict so ladderLefts matches the chain on that
// side and keeps the opposite side quoting.
func TestHighHalfMatchesTheContractsVectors(t *testing.T) {
	raw, err := os.ReadFile("testdata/high_vectors.json")
	require.NoError(t, err)
	var v struct {
		Totals []struct {
			M, X  uint64
			Total string
			High  string
		}
		Ranges []struct {
			X                                 uint64
			Smallest, Largest, High, OffBelow string
		}
		Ladders []struct {
			TierCode, Num, Rungs uint64
			High                 string
		}
		Steps []struct {
			BasePpm, StepPpm uint64
			High             string
		}
		Refs []struct {
			Name                                        string
			FilledField, Ref, Total, Paid, Lifted, Left uint64
			High                                        string
		}
		Offers []struct {
			Name                             string
			Bid, Held                        bool
			Filled, Tag, PayerExp, MakerTs   uint64
			LeadMs, AgeSlackMs               uint64
			Total, Paid, Lifted, Left, Offer uint64
			High                             string
		}
		Units []struct {
			Name, PairWord string
			Bid            bool
			Exp            uint8
		}
		Controls []struct {
			Name                     string
			Version, Nonce, KeyEpoch uint64
			Word                     string
		}
	}
	require.NoError(t, json.Unmarshal(raw, &v))
	require.Len(t, v.Totals, 112)
	require.Len(t, v.Ranges, 16)
	require.Len(t, v.Ladders, 16)
	require.Len(t, v.Steps, 128)
	require.Len(t, v.Refs, 24)
	require.Len(t, v.Offers, 27)
	require.Len(t, v.Units, 6)
	require.Len(t, v.Controls, 15)
	word := func(s string) *big.Int {
		w, ok := new(big.Int).SetString(s, 0)
		require.True(t, ok, s)
		return w
	}
	high := func(s string) uint64 {
		w := word(s)
		require.LessOrEqual(t, w.BitLen(), 64, s)
		return w.Uint64()
	}
	sides := []bool{true, false}

	for _, r := range v.Totals {
		for _, bid := range sides {
			got, _ := highTotal(high(r.High), bid)
			assert.Equal(t, word(r.Total).Uint64(), got, "total m %d x %d, bid %v", r.M, r.X, bid)
		}
	}
	for _, r := range v.Ranges {
		lo, _ := highTotal(high(r.High), true)
		hi, _ := highTotal(high(r.High), false)
		off, _ := highTotal(high(r.OffBelow), true)
		assert.Equal(t, word(r.Smallest).Uint64(), lo, "x %d, the smallest", r.X)
		assert.Equal(t, word(r.Largest).Uint64(), hi, "x %d, the largest", r.X)
		assert.Zero(t, off, "x %d, the mantissa under its floor", r.X)
	}
	for _, r := range v.Ladders {
		for _, bid := range sides {
			num, rungs, _ := highLadder(high(r.High), bid, 10)
			assert.Equal(t, [2]uint64{r.Num, r.Rungs}, [2]uint64{num, rungs}, "tier code %d, %d rungs", r.TierCode,
				r.Rungs)
		}
	}
	for _, r := range v.Steps {
		for _, bid := range sides {
			_, _, step := highLadder(high(r.High), bid, r.BasePpm)
			assert.Equal(t, r.StepPpm, step, "step base %d", r.BasePpm)
		}
	}
	for _, r := range v.Refs {
		h := high(r.High)
		total, paid, lifted := highPlace(h, true, r.FilledField)
		assert.Equal(t, r.Ref, highRef(h, true), r.Name)
		assert.Equal(t, [3]uint64{r.Total, r.Paid, r.Lifted}, [3]uint64{total, paid, lifted}, r.Name)
		assert.Equal(t, r.Left, highLeft(h, true, r.FilledField), r.Name)
	}
	held := 0
	for _, r := range v.Offers {
		h := high(r.High)
		total, paid, lifted := highPlace(h, r.Bid, r.Filled)
		assert.Equal(t, [3]uint64{r.Total, r.Paid, r.Lifted}, [3]uint64{total, paid, lifted}, r.Name)
		left := highLeft(h, r.Bid, r.Filled)
		assert.Equal(t, r.Left, left, r.Name)
		board := qhBoardWord(r.Tag, r.Filled, r.PayerExp)
		gotHeld := highCut(h, r.Bid, u256(board), r.MakerTs, r.LeadMs+r.AgeSlackMs+sightSlackMs)
		assert.Equal(t, r.Held, gotHeld, r.Name)
		gotOffer := left
		if gotHeld {
			gotOffer = 0
			held++
		}
		assert.Equal(t, r.Offer, gotOffer, r.Name)
	}
	assert.Equal(t, 8, held, "the rows the cut holds")
	for _, r := range v.Units {
		exp, ok := boardExp(u256(word(r.PairWord)), !r.Bid)
		require.True(t, ok, r.Name)
		assert.Equal(t, r.Exp, exp, r.Name)
	}
	for _, r := range v.Controls {
		w := word(r.Word)
		assert.Equal(t, [3]uint64{r.Version, r.Nonce, r.KeyEpoch}, [3]uint64{bits(u256(w), 0, 8), bits(u256(w), 16, 48),
			bits(u256(w), 136, 32)}, r.Name)
	}
}
