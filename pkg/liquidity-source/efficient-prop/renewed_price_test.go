package efficientprop

import (
	"context"
	"math/big"
	"testing"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
)

// renewedWord is w as its maker writes it at version and time ms.
func renewedWord(w *big.Int, version, ms uint64) common.Hash {
	w = new(big.Int).Or(w, new(big.Int).Lsh(new(big.Int).SetUint64(version), quoteVersionLo))
	return common.BigToHash(w.Or(w, new(big.Int).Lsh(new(big.Int).SetUint64(ms), quoteMakerMsLo)))
}

// A maker renews the price it keeps by a word with a later time and another version alone. At one head the state priced
// under the word before stands under it, with no call to the node, and is the one a read under the new word gives. Any
// other bit of the word, an earlier time and one past the target block are read.
func TestBuilderARenewedPriceTakesTheStateOfTheOneBefore(t *testing.T) {
	r := newHeadRig(t)
	target := slotTime(slotAfter(r.n.time)) * 1000
	price := func(k int) *big.Int { return new(big.Int).SetBit(quoteWordAt(1235, 0, false, false), 100+k, 1) }
	flipped := func(bit int) common.Hash {
		w := renewedWord(price(2), 11, target-6000).Big()
		return common.BigToHash(w.SetBit(w, bit, w.Bit(bit)^1))
	}
	for _, c := range []struct {
		name  string
		word  common.Hash
		calls int
	}{
		{"the first price of the head", renewedWord(price(1), 7, target-9000), 5},
		{"the same price, later and at the next version", renewedWord(price(1), 8, target-8000), 0},
		{"the same price, later at the same version", renewedWord(price(1), 8, target-7000), 0},
		{"another price at the same time", renewedWord(price(2), 8, target-7000), 1},
		{"that price renewed up to the target block's time", renewedWord(price(2), 9, target), 0},
		{"renewed with a time past the target block's", renewedWord(price(2), 10, target+1), 1},
		{"a higher version with an earlier time", renewedWord(price(2), 11, target-6000), 1},
		{"the same word again", renewedWord(price(2), 11, target-6000), 0},
		// the bits beside the two that a renewal changes, and those of the word's life
		{"the last bit under the version", flipped(191), 1},
		{"the bit between the two", flipped(207), 1},
		{"the first bit over the time", flipped(250), 1},
		{"another life", flipped(253), 1},
	} {
		r.st.setEntries(slotAfter(r.n.time), 1235, map[string]stateEntry{"a": {
			cellOf(7): {quoteKey(0): c.word}, create3Child(testFront, printIDs[0]): printSlots}})
		last := r.p
		assert.Equal(t, c.calls, r.refresh()["eth_call"], c.name)
		samePriced(t, r.fresh(last), r.p, c.name)
	}

	// a new head reads the price again, renewed or not
	r.newHead()
	assert.Positive(t, r.refresh()["eth_call"], "a new head")
}

// A state is kept for a renewed price only where the maker's time can't change it: both directions are quoted, no asset
// module reads the time and no fill reads the word a block later.
func TestRenewable(t *testing.T) {
	both := [2][]Point{{{}}, {{}}}
	assert.True(t, renewable(DoorView{}, both))
	assert.False(t, renewable(DoorView{}, [2][]Point{{{}}, nil}), "a direction the word before refused")
	assert.False(t, renewable(DoorView{PairWord: new(big.Int).SetBit(new(big.Int), pairAssetBit, 1)}, both), "an asset")
	carrying := DoorView{Scopes: 1<<3 | 1<<1, Word: big.NewInt(1 << 4)}
	require.True(t, carries(carrying))
	assert.False(t, renewable(carrying, both), "a word the next block reads too")
}

// A head's first price waits for no read of every size: where that fell due since the head before, the next refresh of the
// same head asks it, whether the maker renews the price every second or writes one word a head.
func TestBuilderAsksEverySizeBehindTheFirstPriceOfAHead(t *testing.T) {
	for _, c := range []struct {
		name   string
		renews bool
		most   int64
	}{{"a word a second", true, 11}, {"a word a head", false, 12}} {
		ch := asOnEthereum(lending(oneLender, oneLoan))
		ch.listings[1].settings = shl(1|6<<18, 160)
		n := builderNode(t, ch, 1234)
		st := newStateServer(t)
		slot, cfg := slotAfter(n.time), ethConfig(st.URL)
		now, p := time.Now(), ethListed(t, n, cfg)
		tr := ethTracker(t, n, cfg, now)
		tr.now = func() time.Time { return now }
		target, wholeAt := slotTime(slot)*1000, now.Unix()
		var idle, whole, steady int
		for k := range 120 {
			if k%12 == 0 {
				n.mu.Lock()
				n.reorg++
				n.mu.Unlock()
			}
			written := k
			if !c.renews {
				written -= k % 12
			}
			word := renewedWord(deskSlot0(1235, false), uint64(written+1), target-11_000+uint64(written%12)*900)
			st.set(slot, 1235, map[common.Address]*big.Int{testCellA: word.Big()})
			now = now.Add(time.Second)
			from, trips := len(n.calls()), n.requestCounts()["eth_call"]
			var err error
			p, err = tr.GetNewPoolState(context.Background(), p, pool.GetNewPoolStateParams{})
			require.NoError(t, err)
			extra := extraOf(t, p)
			require.NotEmpty(t, extra.ladders()[0], "%s, refresh %d", c.name, k)
			if len(n.calls()) == from {
				idle++
				require.NotZero(t, k%12, "%s: a new head is read", c.name)
			}
			// each read of every size moves the ladders' tops until they stand (Extra.settled): counted from two heads on
			if steady == 0 && extra.Few {
				steady = k + 24
			}
			counted := steady != 0 && k >= steady
			if counted && k%12 == 0 {
				assert.Equal(t, 3, n.requestCounts()["eth_call"]-trips,
					"%s, refresh %d: the facts, and the head read in two parts of 48 calls at most", c.name, k)
			}
			if at := extra.FullAt; at == now.Unix() {
				if counted {
					whole++
					assert.NotZero(t, k%12, "%s, refresh %d: every size beside a head's first price", c.name, k)
					assert.LessOrEqual(t, at-wholeAt, c.most, "%s, refresh %d", c.name, k)
				}
				wholeAt = at
			}
		}
		assert.Positive(t, whole, c.name)
		assert.Greater(t, idle, 80, "%s: of 120 refreshes", c.name)
	}
}

// On BNB Chain a renewed price stands up to the target block's own millisecond, and a word a millisecond past it is read.
func TestBNBARenewedPriceStandsUpToTheTargetBlocksMillisecond(t *testing.T) {
	now, answers := time.Now(), true
	headMs := uint64(now.UnixMilli())/1000*1000 + 300
	target := headMs + 450
	n := bnbNode(t, bnbChain(), 1234, headMs, true, &answers)
	st := newStateServer(t)
	cfg := bnbConfig(st.URL)
	p, tr := ethListed(t, n, cfg), ethTracker(t, n, cfg, now)
	tr.now = func() time.Time { return now }
	for _, c := range []struct {
		name string
		at   uint64
		read bool
	}{
		{"the first price of the head", target - 400, true},
		{"renewed", target - 200, false},
		{"renewed at the target block's millisecond", target, false},
		{"a millisecond past it", target + 1, true},
	} {
		st.set(1235, 1235, map[common.Address]*big.Int{testCellA: renewedWord(deskSlot0(1235, false), 3, c.at).Big()})
		now = now.Add(stateShareWindow)
		before, last := n.requestCounts()["eth_call"], p
		var err error
		p, err = tr.GetNewPoolState(context.Background(), p, pool.GetNewPoolStateParams{})
		require.NoError(t, err)
		assert.Equal(t, c.read, n.requestCounts()["eth_call"] != before, c.name)
		fresh, err := ethTracker(t, n, cfg, now).GetNewPoolState(context.Background(), last,
			pool.GetNewPoolStateParams{})
		require.NoError(t, err)
		samePriced(t, fresh, p, c.name)
	}
}
