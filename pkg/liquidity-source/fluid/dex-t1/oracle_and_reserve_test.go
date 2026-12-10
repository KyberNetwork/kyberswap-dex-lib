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
)

func bp(s string) *big.Int {
	b, ok := new(big.Int).SetString(s, 10)
	if !ok {
		panic("bad decimal " + s)
	}
	return b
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

// Two same-direction 3% falls in ONE block. The first swap applied to a snapshot runs in a later
// block (older <- last); the second shares that block, so _updateOracle checks it against the
// STORED olderPrice and only advances lastPrice: 0.97*0.97 = 0.9409 -> 6.28% cumulative fall > 5%
// -> second swap reverts (51040).
func TestOracle_TwoSameBlockThreePercentFalls(t *testing.T) {
	t.Parallel()
	p0 := up(dec1e27)
	cs := &ChainState{
		Timestamp: 1000, OracleLastSwapTime: 1000,
		OracleOlderPrice: bp(dec1e27), OracleLastPrice: bp(dec1e27), OracleCenterPrice: bp(dec1e27),
	}
	drop := func(p *uint256.Int) uint256.Int {
		var r uint256.Int
		big256.MulDivDown(&r, p, up("97"), up("100"))
		return r
	}
	p1 := drop(p0) // 3% fall: ratio 100/97*1e18 = 1.030928e18 -> diff 3.09e16 < 5e16
	var older uint256.Int
	require.False(t, uSet(&older, cs.OracleOlderPrice))
	require.NoError(t, oraclePriceCheck(&older, &p1))
	evolveOracleU(cs, &p1, p0) // first swap: older <- last (both p0), last <- compress(p1)
	require.Equal(t, bp(dec1e27), cs.OracleOlderPrice)

	p2 := drop(&p1) // cumulative 0.9409: ratio 1e18/0.9409 = 1.062812e18 -> diff 6.28e16 > 5e16
	require.False(t, uSet(&older, cs.OracleOlderPrice))
	require.ErrorIs(t, oraclePriceCheck(&older, &p2), ErrOracleUpdateHugeSwapDiff)
}

// The first swap applied to a snapshot executes in a LATER block than the snapshot, even when the
// pool's last on-chain swap shares the snapshot block (Timestamp == OracleLastSwapTime). It must be
// gated against lastPrice (new-block branch), not olderPrice. Reviewer's example: older 1.00,
// last 0.96, new 1.015 -> same-block diff 1.48% (would accept), new-block diff 5.42% (revert 51040).
func TestOracle_FirstSwapAfterSnapshotUsesNewBlockGate(t *testing.T) {
	t.Parallel()
	cs := &ChainState{
		Timestamp: 1000, OracleLastSwapTime: 1000,
		OracleOlderPrice:  bp(dec1e27),
		OracleLastPrice:   bp("960000000000000000000000000"),
		OracleCenterPrice: bp("1250000000000000000000000000"),
	}
	// swap1To0 debt leg: newPrice = (debtIIn+payback)*1e27/(debtIOut-outDebt)
	// = 2.03e27*1e27/2e27 = 1.015e27 exactly.
	colI := up(dec1e27)
	_, err := checkSwapPriceU(false, colI, colI,
		up("2000000000000000000000000000"), up("2100000000000000000000000000"),
		new(uint256.Int), up("30000000000000000000000000"),
		new(uint256.Int), up("100000000000000000000000000"),
		cs, up("1250000000000000000000000000"))
	require.ErrorIs(t, err, ErrOracleUpdateHugeSwapDiff)
}

// Oracle evolution of the first swap on a same-block snapshot takes the new-block branch
// (older <- last, center/time advance); only the NEXT swap of the route is same-block.
func TestOracle_EvolveFirstSwapNewBlockThenSameBlock(t *testing.T) {
	t.Parallel()
	cs := &ChainState{
		Timestamp: 1000, OracleLastSwapTime: 1000,
		OracleOlderPrice:  bp(dec1e27),
		OracleLastPrice:   bp("960000000000000000000000000"),
		OracleCenterPrice: bp("1250000000000000000000000000"),
	}
	newP := up("1015000000000000000000000000")
	center := up("1251000000000000000000000000")
	evolveOracleU(cs, newP, center)
	cn, cc := compressDecodeU(newP), compressDecodeU(center)
	require.Equal(t, bp("960000000000000000000000000"), cs.OracleOlderPrice)
	require.Equal(t, cn.ToBig(), cs.OracleLastPrice)
	require.Equal(t, cc.ToBig(), cs.OracleCenterPrice)
	require.Equal(t, int64(1000), cs.OracleLastSwapTime)

	older, ctr := cs.OracleOlderPrice, cs.OracleCenterPrice
	p2 := up("1020000000000000000000000000")
	evolveOracleU(cs, p2, up("1252000000000000000000000000"))
	c2 := compressDecodeU(p2)
	require.Equal(t, older, cs.OracleOlderPrice)
	require.Equal(t, ctr, cs.OracleCenterPrice)
	require.Equal(t, c2.ToBig(), cs.OracleLastPrice)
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
	cs.OracleOlderPrice = bp("1000000000000000000000000000000") // 1e30: same-block gate would revert
	cs.OracleLastPrice = new(big.Int).Set(sim.CenterPrice)
	cs.OracleCenterPrice = new(big.Int).Set(sim.CenterPrice)
	one := big.NewInt(1e18)
	param := pool.CalcAmountOutParams{
		TokenAmountIn: pool.TokenAmount{Token: sim.Info.Tokens[1], Amount: one}, TokenOut: sim.Info.Tokens[0]}
	res, err := sim.CalcAmountOut(param)
	require.NoError(t, err, "first swap runs in a later block: gated against lastPrice ~ center")
	sim.UpdateBalance(pool.UpdateBalanceParams{
		TokenAmountIn: param.TokenAmountIn, TokenAmountOut: *res.TokenAmountOut, SwapInfo: res.SwapInfo})

	sim.ChainState.OracleOlderPrice = bp("1000000000000000000000000000000")
	_, err = sim.CalcAmountOut(param)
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

// Integration: swapInChain wires the exact stored-price gate. With a stored oracle price
// far above the pool price every swap reverts (51040); with the snapshot absent the conservative
// pool-price bound still accepts a small swap. Production and the frozen big.Int oracle agree.
func TestOracle_Integration_StoredPriceGate(t *testing.T) {
	t.Parallel()
	var ep entity.Pool
	require.NoError(t, json.Unmarshal([]byte(chainFixturePool), &ep))
	one := big.NewInt(1e18)
	farPrice := bp("1000000000000000000000000000000") // 1e30

	setOracle := func(s *PoolSimulator, last *big.Int) {
		s.ChainState.OracleLastPrice = last
		s.ChainState.OracleOlderPrice = last
		s.ChainState.OracleCenterPrice = new(big.Int).Set(s.CenterPrice)
		s.ChainState.OracleLastSwapTime = s.ChainState.Timestamp - 100 // new block -> lastPrice gate
	}

	far, err := NewPoolSimulator(ep)
	require.NoError(t, err)
	setOracle(far, new(big.Int).Set(farPrice))
	farRef, err := NewPoolSimulator(ep)
	require.NoError(t, err)
	setOracle(farRef, new(big.Int).Set(farPrice))
	diffQuote(t, far, farRef, far.Info.Tokens[1], one, false)
	_, err = far.CalcAmountOut(pool.CalcAmountOutParams{
		TokenAmountIn: pool.TokenAmount{Token: far.Info.Tokens[1], Amount: one}, TokenOut: far.Info.Tokens[0]})
	require.ErrorIs(t, err, ErrOracleUpdateHugeSwapDiff)

	near, err := NewPoolSimulator(ep)
	require.NoError(t, err)
	setOracle(near, new(big.Int).Set(near.CenterPrice)) // newPrice ~ center -> diff ~ 0
	nearRef, err := NewPoolSimulator(ep)
	require.NoError(t, err)
	setOracle(nearRef, new(big.Int).Set(nearRef.CenterPrice))
	diffQuote(t, near, nearRef, near.Info.Tokens[1], one, true)

	// absent snapshot -> conservative fallback accepts the same small swap
	plain, err := NewPoolSimulator(ep)
	require.NoError(t, err)
	require.Nil(t, plain.ChainState.OracleLastPrice)
	_, err = plain.CalcAmountOut(pool.CalcAmountOutParams{
		TokenAmountIn: pool.TokenAmount{Token: plain.Info.Tokens[1], Amount: one}, TokenOut: plain.Info.Tokens[0]})
	require.NoError(t, err)
}

// The pool-view borrow exchange price floors (liquidityCalcs.sol) while the Liquidity
// operate value ceils (liq_impl/.../liquidityCalcs.sol). After time passes the two differ by dust;
// reserve derivation must use the floored view value, and only the borrow side rounds up.
func TestBorrowPrice_FloorForViewCeilForOperate(t *testing.T) {
	t.Parallel()
	var ep entity.Pool
	require.NoError(t, json.Unmarshal([]byte(chainFixturePool), &ep))
	sim, err := NewPoolSimulator(ep)
	require.NoError(t, err)
	tok, ok := decodeFastToken(sim.ChainState, 0)
	require.True(t, ok)
	later := sim.ChainState.Timestamp + 100000 // time passed -> non-zero interest remainder
	sFloor, bFloor, okF := fExchangePrices(&tok, later, false)
	sCeil, bCeil, okC := fExchangePrices(&tok, later, true)
	require.True(t, okF && okC)
	require.Equal(t, sFloor, sCeil, "supply exchange price never rounds up")
	require.True(t, bCeil.Cmp(&bFloor) > 0, "ceil borrow price exceeds floored view price by dust")
	require.Equal(t, uint64(1), bCeil.Sub(&bCeil, &bFloor).Uint64(), "dust is exactly one wei-unit")
}

// Once UpdateBalance cannot derive reserves from the evolved ChainState the simulator
// fails closed — every later CalcAmountOut AND CalcAmountIn errors instead of quoting stale reserves.
func TestDeriveReserves_FailClosed(t *testing.T) {
	t.Parallel()
	var ep entity.Pool
	require.NoError(t, json.Unmarshal([]byte(chainFixturePool), &ep))
	sim, err := NewPoolSimulator(ep)
	require.NoError(t, err)
	tIn, tOut := sim.Info.Tokens[1], sim.Info.Tokens[0]
	one := big.NewInt(1e18)

	res, err := sim.CalcAmountOut(pool.CalcAmountOutParams{
		TokenAmountIn: pool.TokenAmount{Token: tIn, Amount: one}, TokenOut: tOut})
	require.NoError(t, err)

	// Craft a degenerate evolved state: enabled debt with all debt paid back -> resolver view divides
	// by zero. deriveReservesSafe returns an error; UpdateBalance must latch it.
	bad := res.SwapInfo.(SwapInfo)
	bad.NewChainState = sim.ChainState.clone()
	bad.NewChainState.DebtEnabled = true
	bad.NewChainState.RawBorrow0 = new(big.Int)
	bad.NewChainState.RawBorrow1 = new(big.Int)
	res.SwapInfo = bad
	sim.UpdateBalance(pool.UpdateBalanceParams{
		TokenAmountIn:  pool.TokenAmount{Token: tIn, Amount: one},
		TokenAmountOut: *res.TokenAmountOut,
		SwapInfo:       res.SwapInfo,
	})
	require.Error(t, sim.deriveErr)

	_, err = sim.CalcAmountOut(pool.CalcAmountOutParams{
		TokenAmountIn: pool.TokenAmount{Token: tIn, Amount: one}, TokenOut: tOut})
	require.ErrorIs(t, err, sim.deriveErr, "later exact-in quotes must fail closed")
	_, err = sim.CalcAmountIn(pool.CalcAmountInParams{
		TokenAmountOut: pool.TokenAmount{Token: tOut, Amount: one}, TokenIn: tIn})
	require.ErrorIs(t, err, sim.deriveErr, "later exact-out quotes must fail closed")
}
