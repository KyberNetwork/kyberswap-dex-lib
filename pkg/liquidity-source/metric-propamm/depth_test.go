package metricpropamm

import (
	"math/big"
	"math/rand"
	"testing"
	"time"

	"github.com/holiman/uint256"
	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/bignumber"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/testutil"
)

func depthSim(diff int, bids, asks []PairBin) *PoolSimulator {
	huge := uint256.MustFromDecimal("1" + "000000000000000000000000000000000000000")
	return &PoolSimulator{
		Sim: pool.Sim{Info: pool.SimInfo{Tokens: []string{"a", "b"}, Reserves: []uint256.Int{*huge, *huge}}},
		extra: Extra{QuoteAvailable: true, InitBid: uint256.NewInt(1), InitAsk: uint256.NewInt(1), MaxAge: 1 << 40,
			Bids: ConvertBins(bids), Asks: ConvertBins(asks)},
		poolTimestamp: time.Now().Unix(),
		decimalsDiff:  diff,
	}
}

func quote(t *testing.T, s *PoolSimulator, in, out, amt string) string {
	t.Helper()
	r, err := testutil.LegacySim{IPoolSim: s}.CalcAmountOut(testutil.CalcAmountOutParams{
		TokenAmountIn: pool.TokenAmount{Token: in, Amount: bignumber.NewBig(amt)}, TokenOut: out})
	require.NoError(t, err)
	return r.TokenAmountOut.Amount.String()
}

// Metric docs example (WETH/USDC bids, sell 5 WETH): the proportional share gives 13535579525,
// the exact in-bin fill 13535754492. Legacy price averaging cannot produce the latter.
func TestDepthDocExampleBids(t *testing.T) {
	bids := []PairBin{
		{BinIdx: -1, Price: "49937913286041055521250", CummlativeVolume: "7430706558", CumulativeInput: "2744786401520641763"},
		{BinIdx: -2, Price: "49932918995283375647711", CummlativeVolume: "21731301391", CumulativeInput: "8027598362225637937"},
	}
	s := depthSim(12, bids, nil)
	require.Equal(t, "13535754492", quote(t, s, "a", "b", "5000000000000000000"))
	// an order ending exactly on a bin edge takes the whole bin
	require.Equal(t, "7430706558", quote(t, s, "a", "b", "2744786401520641763"))
}

// Live Ethereum TEST/WETH asks (6.25% bins), snapshot-matched with MetricOmmSwapQuoter.quoteLiveExactInSingle.
// The estimate must stay at or just under the on-chain amount; legacy averaging overshot it by ~4e-4.
func TestDepthAsksVsOnChain(t *testing.T) {
	asks := []PairBin{
		{BinIdx: 0, Price: "39591324469", CummlativeVolume: "25491833097124322491019563", CumulativeInput: "53352173083312259"},
		{BinIdx: 1, Price: "41920225908", CummlativeVolume: "53224589131911939843496922", CumulativeInput: "114624230948645291"},
		{BinIdx: 2, Price: "44249127347", CummlativeVolume: "78742612724814343675399011", CumulativeInput: "174224764803291247"},
	}
	s := depthSim(0, nil, asks)
	for _, c := range []struct{ in, sim, chain string }{
		{"17784057694437419", "8642861302178277680024930", "8642861302565720663737683"},
		{"83988202015978775", "39556261818046938629457961", "39556261818628092766197632"},
		{"134491075566860609", "61885226129908243235374919", "61885226130283288765005063"},
	} {
		got := quote(t, s, "b", "a", c.in)
		require.Equal(t, c.sim, got)
		g, ch := bignumber.NewBig(got), bignumber.NewBig(c.chain)
		require.True(t, g.Cmp(ch) <= 0, "never above the pool")
		require.True(t, new(big.Int).Mul(new(big.Int).Sub(ch, g), big.NewInt(1e9)).Cmp(ch) < 0, "within 1e-9 of the pool")
	}
}

// A flat bin (E=0) falls back to the proportional share.
func TestDepthFlatBinProportional(t *testing.T) {
	// asks, no decimals gap: closeIn = O*p/2^64 = 2e6 = binIn
	asks := []PairBin{{BinIdx: 0, Price: "36893488147419103232", CummlativeVolume: "1000000", CumulativeInput: "2000000"}}
	require.Equal(t, "250000", quote(t, depthSim(0, nil, asks), "b", "a", "500000"))
}

func TestDepthInsufficientAndUpdateBalance(t *testing.T) {
	bids := []PairBin{
		{BinIdx: 0, Price: "36893488147419103232", CummlativeVolume: "1000", CumulativeInput: "500"},
		{BinIdx: 1, Price: "36893488147419103232", CummlativeVolume: "3000", CumulativeInput: "1500"},
	}
	s := depthSim(0, bids, nil)
	_, err := testutil.LegacySim{IPoolSim: s}.CalcAmountOut(testutil.CalcAmountOutParams{
		TokenAmountIn: pool.TokenAmount{Token: "a", Amount: big.NewInt(1501)}, TokenOut: "b"})
	require.ErrorIs(t, err, ErrInsufficientLiquidity)

	// swap 500 in / 1000 out consumes bin 0; bin 1 restarts from zero
	testutil.LegacySim{IPoolSim: s}.UpdateBalance(testutil.UpdateBalanceParams{
		TokenAmountIn:  pool.TokenAmount{Token: "a", Amount: big.NewInt(500)},
		TokenAmountOut: pool.TokenAmount{Token: "b", Amount: big.NewInt(1000)},
	})
	require.Len(t, s.extra.Bids, 1)
	require.Equal(t, "2000", s.extra.Bids[0].CumulativeVolume.String())
	require.Equal(t, "1000", s.extra.Bids[0].CumulativeInput.String())
}

func TestCloneStateKeepsCumulativeInput(t *testing.T) {
	bids := []PairBin{
		{BinIdx: -1, Price: "49937913286041055521250", CummlativeVolume: "7430706558", CumulativeInput: "2744786401520641763"},
		{BinIdx: -2, Price: "49932918995283375647711", CummlativeVolume: "21731301391", CumulativeInput: "8027598362225637937"},
	}
	asks := []PairBin{
		{BinIdx: 1, Price: "50000000000000000000000", CummlativeVolume: "5000000000000000000", CumulativeInput: "10000000000"},
	}
	s := depthSim(12, bids, asks)
	origBidQuote := quote(t, s, "a", "b", "1000000000000000000")
	origAskQuote := quote(t, s, "b", "a", "5000000000")

	c := s.CloneState().(*PoolSimulator)
	require.Equal(t, "2744786401520641763", c.extra.Bids[0].CumulativeInput.String())
	require.Equal(t, "10000000000", c.extra.Asks[0].CumulativeInput.String())

	// Mutating the clone via UpdateBalance on both sides must not alter the original's depth or quotes.
	testutil.LegacySim{IPoolSim: c}.UpdateBalance(testutil.UpdateBalanceParams{
		TokenAmountIn:  pool.TokenAmount{Token: "a", Amount: bignumber.NewBig("1000000000000000000")},
		TokenAmountOut: pool.TokenAmount{Token: "b", Amount: bignumber.NewBig(origBidQuote)},
	})
	testutil.LegacySim{IPoolSim: c}.UpdateBalance(testutil.UpdateBalanceParams{
		TokenAmountIn:  pool.TokenAmount{Token: "b", Amount: bignumber.NewBig("5000000000")},
		TokenAmountOut: pool.TokenAmount{Token: "a", Amount: bignumber.NewBig(origAskQuote)},
	})

	require.Equal(t, "2744786401520641763", s.extra.Bids[0].CumulativeInput.String())
	require.Equal(t, "7430706558", s.extra.Bids[0].CumulativeVolume.String())
	require.Equal(t, "10000000000", s.extra.Asks[0].CumulativeInput.String())
	require.Equal(t, "5000000000000000000", s.extra.Asks[0].CumulativeVolume.String())
	require.Equal(t, origBidQuote, quote(t, s, "a", "b", "1000000000000000000"))
	require.Equal(t, origAskQuote, quote(t, s, "b", "a", "5000000000"))

	require.Equal(t, "1744786401520641763", c.extra.Bids[0].CumulativeInput.String())
	require.Equal(t, "5000000000", c.extra.Asks[0].CumulativeInput.String())
	require.NotSame(t, s.extra.Bids[0].CumulativeInput, c.extra.Bids[0].CumulativeInput)
	require.NotSame(t, s.extra.Asks[0].CumulativeInput, c.extra.Asks[0].CumulativeInput)
}

// A swap that ends inside a bin keeps that bin's cumulative input, lowered by the swap's input, so the
// next quote still walks the depth instead of falling back to the legacy estimate.
func TestUpdateBalanceInsideABinKeepsCumulativeInput(t *testing.T) {
	bids := []PairBin{
		{BinIdx: -1, Price: "49937913286041055521250", CummlativeVolume: "7430706558", CumulativeInput: "2744786401520641763"},
		{BinIdx: -2, Price: "49932918995283375647711", CummlativeVolume: "21731301391", CumulativeInput: "8027598362225637937"},
	}
	s := depthSim(12, bids, nil)
	out := quote(t, s, "a", "b", "1000000000000000000")
	testutil.LegacySim{IPoolSim: s}.UpdateBalance(testutil.UpdateBalanceParams{
		TokenAmountIn:  pool.TokenAmount{Token: "a", Amount: bignumber.NewBig("1000000000000000000")},
		TokenAmountOut: pool.TokenAmount{Token: "b", Amount: bignumber.NewBig(out)},
	})
	require.Len(t, s.extra.Bids, 2)
	require.Equal(t, "1744786401520641763", s.extra.Bids[0].CumulativeInput.String())
	require.Equal(t, "7027598362225637937", s.extra.Bids[1].CumulativeInput.String())
	// the rest of the first bin, taken whole, pays out what the first bin had left
	left := new(big.Int).Sub(bignumber.NewBig("7430706558"), bignumber.NewBig(out))
	require.Equal(t, left.String(), quote(t, s, "a", "b", "1744786401520641763"))
}

// The asks root must round up exactly: one low and the estimate pays above the pool.
func TestCeilSqrtSum(t *testing.T) {
	rnd := rand.New(rand.NewSource(1))
	random := func() *uint256.Int {
		x := &uint256.Int{rnd.Uint64(), rnd.Uint64(), rnd.Uint64(), rnd.Uint64()}
		return x.Rsh(x, uint(64+rnd.Intn(192)))
	}
	check := func(a, b, c *uint256.Int) {
		sum := new(big.Int).Mul(a.ToBig(), a.ToBig())
		sum.Add(sum, new(big.Int).Mul(b.ToBig(), c.ToBig()))
		want := new(big.Int).Sqrt(sum)
		if new(big.Int).Mul(want, want).Cmp(sum) < 0 {
			want.Add(want, big.NewInt(1))
		}
		require.Equal(t, want.String(), ceilSqrtSum(a, b, c).Dec(), "%s %s %s", a, b, c)
	}
	zero, one := new(uint256.Int), uint256.NewInt(1)
	check(zero, zero, zero)
	for range 20000 {
		a := random()
		check(a, random(), random())
		check(a, zero, zero) // a perfect square
		check(a, one, one)   // just above one
	}
}
