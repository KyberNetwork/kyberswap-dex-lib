package dexT1

import (
	"encoding/json"
	"math/big"
	"testing"

	"github.com/holiman/uint256"
	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/big256"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/bignumber"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/testutil"
)

func bp(s string) *big.Int {
	b, ok := new(big.Int).SetString(s, 10)
	if !ok {
		panic("bad decimal " + s)
	}
	return b
}

// big.Int forms of production constants, for the reference math in tests.
var (
	bI1e27      = bignumber.TenPowInt(27)
	spyTimes1e4 = big.NewInt(365 * 86400 * 1e4)
)

func toU256(b *big.Int) uint256.Int {
	return *uint256.MustFromBig(b)
}

func up(s string) *uint256.Int {
	v := toU256(bp(s))
	return &v
}

const dec1e27 = "1000000000000000000000000000"

// _priceDiffCheck bounds a swap against the STORED older/last oracle price, not the
// pre-swap pool price. priceDiff = 1e18 - old*1e18/new (floor); revert when |priceDiff| > 5e16.
// A fall of f gives ratio = 1e18/(1-f); a rise of r gives ratio = 1e18/(1+r).
func TestOracle_FallAndRiseBoundary(t *testing.T) {
	t.Parallel()
	old := up(dec1e27)
	mul := func(num, den string) uint256.Int {
		var r uint256.Int
		big256.MulDivDown(&r, old, up(num), up(den))
		return r
	}
	// 4.7% fall: ratio = 1000/953*1e18 = 1.049318e18 -> diff 4.93e16 < 5e16 -> accept
	n47 := mul("953", "1000")
	require.NoError(t, oraclePriceCheck(old, &n47))
	// 4.8% fall: ratio = 1000/952*1e18 = 1.050420e18 -> diff 5.04e16 > 5e16 -> reject (51040)
	n48 := mul("952", "1000")
	require.ErrorIs(t, oraclePriceCheck(old, &n48), ErrOracleUpdateHugeSwapDiff)
	// 5.2% rise: ratio = 1000/1052*1e18 = 0.950570e18 -> diff 4.94e16 -> accept
	r52 := mul("1052", "1000")
	require.NoError(t, oraclePriceCheck(old, &r52))
	// 5.3% rise: ratio = 1000/1053*1e18 = 0.949668e18 -> diff 5.03e16 -> reject
	r53 := mul("1053", "1000")
	require.ErrorIs(t, oraclePriceCheck(old, &r53), ErrOracleUpdateHugeSwapDiff)
}

// Oracle evolution of the first swap on a same-block snapshot takes the new-block branch
// (older <- last, center/time advance); only the NEXT swap of the route is same-block.
func TestOracle_EvolveFirstSwapNewBlockThenSameBlock(t *testing.T) {
	t.Parallel()
	cs := &ChainState{
		Timestamp: 1000, OracleLastSwapTime: 1000,
		OracleOlderPrice:  up(dec1e27),
		OracleLastPrice:   up("960000000000000000000000000"),
		OracleCenterPrice: up("1250000000000000000000000000"),
	}
	newP := up("1015000000000000000000000000")
	center := up("1251000000000000000000000000")
	evolveOracleU(cs, newP, center)
	cn, cc := compressDecodeU(newP), compressDecodeU(center)
	require.Equal(t, up("960000000000000000000000000"), cs.OracleOlderPrice)
	require.Equal(t, &cn, cs.OracleLastPrice)
	require.Equal(t, &cc, cs.OracleCenterPrice)
	require.Equal(t, int64(1000), cs.OracleLastSwapTime)

	older, ctr := cs.OracleOlderPrice, cs.OracleCenterPrice
	p2 := up("1020000000000000000000000000")
	evolveOracleU(cs, p2, up("1252000000000000000000000000"))
	c2 := compressDecodeU(p2)
	require.Equal(t, older, cs.OracleOlderPrice)
	require.Equal(t, ctr, cs.OracleCenterPrice)
	require.Equal(t, &c2, cs.OracleLastPrice)
}

// Full-simulator integration: a snapshot whose last swap shares its block still quotes the first
// swap against lastPrice (accepts here; the same-block olderPrice gate would revert 51040). After
// UpdateBalance the next swap of the route IS same-block and gates against olderPrice.
func TestOracle_SameBlockSnapshotFirstSwapIntegration(t *testing.T) {
	t.Parallel()
	var ep entity.Pool
	require.NoError(t, json.Unmarshal([]byte(chainFixturePool), &ep))
	sim, err := NewPoolSimulator(ep)
	require.NoError(t, err)
	cs := sim.ChainState
	cs.OracleLastSwapTime = cs.Timestamp
	cs.OracleOlderPrice = up("1000000000000000000000000000000") // 1e30: same-block gate would revert
	cs.OracleLastPrice = sim.CenterPrice.Clone()
	cs.OracleCenterPrice = sim.CenterPrice.Clone()
	one := big.NewInt(1e18)
	param := testutil.CalcAmountOutParams{
		TokenAmountIn: pool.TokenAmount{Token: sim.Info.Tokens[1], Amount: one}, TokenOut: sim.Info.Tokens[0]}
	res, err := testutil.LegacySim{IPoolSim: sim}.CalcAmountOut(param)
	require.NoError(t, err, "first swap runs in a later block: gated against lastPrice ~ center")
	testutil.LegacySim{IPoolSim: sim}.UpdateBalance(testutil.UpdateBalanceParams{
		TokenAmountIn: param.TokenAmountIn, TokenAmountOut: *res.TokenAmountOut, SwapInfo: res.SwapInfo})

	sim.ChainState.OracleOlderPrice = up("1000000000000000000000000000000")
	_, err = testutil.LegacySim{IPoolSim: sim}.CalcAmountOut(param)
	require.ErrorIs(t, err, ErrOracleUpdateHugeSwapDiff, "second swap of the route is same-block: olderPrice gate")
}

// Same-block CenterPriceOutOfRange guard (51052): center must stay within
// [old*(1e8-1)/1e8, old*(1e8+1)/1e8].
func TestOracle_CenterPriceOutOfRange(t *testing.T) {
	t.Parallel()
	old := up(dec1e27)
	var hi, lo uint256.Int
	big256.MulDivDown(&hi, old, up("100000001"), up("100000000"))
	big256.MulDivDown(&lo, old, up("99999999"), up("100000000"))
	require.NoError(t, centerPriceCheck(&hi, old))
	require.NoError(t, centerPriceCheck(&lo, old))
	var above, below uint256.Int
	above.Add(&hi, fuOne)
	below.Sub(&lo, fuOne)
	require.ErrorIs(t, centerPriceCheck(&above, old), ErrCenterPriceOutOfRange)
	require.ErrorIs(t, centerPriceCheck(&below, old), ErrCenterPriceOutOfRange)
}

// Integration: swapInChain wires the exact stored-price gate. With a stored oracle price far above
// the pool price every swap reverts (51040); a stored price at the center accepts; with the oracle
// snapshot absent the conservative pool-price bound still accepts a small swap.
func TestOracle_Integration_StoredPriceGate(t *testing.T) {
	t.Parallel()
	var ep entity.Pool
	require.NoError(t, json.Unmarshal([]byte(chainFixturePool), &ep))
	one := big.NewInt(1e18)

	setOracle := func(s *PoolSimulator, last *uint256.Int) {
		s.ChainState.OracleLastPrice = last
		s.ChainState.OracleOlderPrice = last
		s.ChainState.OracleCenterPrice = s.CenterPrice.Clone()
		s.ChainState.OracleLastSwapTime = s.ChainState.Timestamp - 100 // new block -> lastPrice gate
	}
	quote := func(s *PoolSimulator) error {
		_, err := testutil.LegacySim{IPoolSim: s}.CalcAmountOut(testutil.CalcAmountOutParams{
			TokenAmountIn: pool.TokenAmount{Token: s.Info.Tokens[1], Amount: one}, TokenOut: s.Info.Tokens[0]})
		return err
	}

	far, err := NewPoolSimulator(ep)
	require.NoError(t, err)
	setOracle(far, up("1000000000000000000000000000000")) // 1e30
	require.ErrorIs(t, quote(far), ErrOracleUpdateHugeSwapDiff)

	near, err := NewPoolSimulator(ep)
	require.NoError(t, err)
	setOracle(near, near.CenterPrice.Clone()) // newPrice ~ center -> diff ~ 0
	require.NoError(t, quote(near))

	// absent snapshot -> conservative fallback accepts the same small swap
	plain, err := NewPoolSimulator(ep)
	require.NoError(t, err)
	require.Nil(t, plain.ChainState.OracleLastPrice)
	require.NoError(t, quote(plain))
}

// Pinned swapRoutingInU outputs (chain formula: a = (y2*sqrt(x*y*1e18) + t*sqrt(x*y*1e18) -
// y*sqrt(x2*y2*1e18)) / (sqrt(x*y*1e18)+sqrt(x2*y2*1e18)), negative branch rounds UP).
// Cases: mid-split, both all-to-one branches, exact vs remainder ceil division, 256-bit overflow
// panics and the zero-denominator guard.
func TestSwapRoutingInU_Pinned(t *testing.T) {
	t.Parallel()
	cases := []struct {
		t, x, y, x2, y2 string
		want            string
		neg, ok         bool
	}{
		{"1000000000000000000", "2000000000000000000", "3000000000000000000", "1000000000000000000", "4000000000000000000",
			"1404082057734575214", false, true},
		{"1000000000000000", "1000000000000000000", "100000000000000000000", "100000000000000000000", "1000000000000000000",
			"49499500000000000000", true, true},
		{"1000000000000000", "100000000000000000000", "1000000000000000000", "1000000000000000000", "100000000000000000000",
			"49500500000000000000", false, true},
		{"1", "1", "1000000", "1000000", "1", "499999", true, true},
		{"1", "1", "3000000", "1000000", "1", "1098075", true, true},
		{"123456789", "98765432109876543210", "12345678901234567890", "55555555555555555555", "77777777777777777777",
			"18920209577269822405", false, true},
		{"1", "340282366920938463463374607431768211456", "340282366920938463463374607431768211456", "1", "1", "", false, false},
		{"1", "1267650600228229401496703205376", "1267650600228229401496703205376", "1", "1", "", false, false},
		{"1", "0", "0", "0", "0", "", false, false},
	}
	for _, tc := range cases {
		a, neg, ok := swapRoutingInU(up(tc.t), up(tc.x), up(tc.y), up(tc.x2), up(tc.y2))
		require.Equal(t, tc.ok, ok, "t=%s", tc.t)
		require.Equal(t, tc.neg, neg, "t=%s", tc.t)
		if tc.ok {
			require.Equal(t, tc.want, a.ToBig().String(), "t=%s x=%s y=%s", tc.t, tc.x, tc.y)
		}
	}
}
