package refprice

import (
	"math/big"
	"testing"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/goccy/go-json"
	"github.com/holiman/uint256"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	uniswapv4 "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/uniswap/v4"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/testutil"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/valueobject"
)

var (
	testHook = common.HexToAddress("0x1111111111111111111111111111111111112888")
	base     = common.HexToAddress("0x1000000000000000000000000000000000000000")
	quoteTok = common.HexToAddress("0x2000000000000000000000000000000000000000")
)

func points(pairs ...uint64) (p []Point) {
	for i := 0; i < len(pairs); i += 2 {
		p = append(p, Point{In: uint256.NewInt(pairs[i]), Out: uint256.NewInt(pairs[i+1])})
	}
	return p
}

// testState's buy side fills 1000, 2000 and 3000, refuses 4000 and fills 5000.
func testState() *State {
	return &State{
		Base: base, Quote: quoteTok,
		BaseHeld: uint256.NewInt(10_000), QuoteHeld: uint256.NewInt(10_000),
		Buy:  Side{Points: points(1000, 2000, 2000, 3800, 3000, 5403, 4000, 0, 5000, 8000)},
		Sell: Side{Points: points(100, 40, 1000, 390)},
	}
}

func TestQuoteFromSamples(t *testing.T) {
	for _, tc := range []struct {
		name   string
		in     uint64
		out    uint64
		reason error
	}{
		{name: "sampled size", in: 2000, out: 3800},
		{name: "between samples", in: 1500, out: 2900},
		{name: "between samples, rounded down", in: 2001, out: 3801}, // 3800 + 1.603
		{name: "below the ladder, at the first sample's rate", in: 10, out: 20},
		{name: "above a refused sample", in: 4500, reason: ErrOutOfRange},
		{name: "below a refused sample", in: 3500, reason: ErrOutOfRange},
		{name: "refused sample", in: 4000, reason: ErrOutOfRange},
		{name: "sampled size above a refused sample", in: 5000, out: 8000},
		{name: "above the ladder", in: 5001, reason: ErrOutOfRange},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := testState().Buy.amountOut(uint256.NewInt(tc.in))
			if tc.reason != nil {
				assert.ErrorIs(t, err, tc.reason)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tc.out, got.Uint64())
		})
	}
}

// The inverse gives the smallest input that pays the output.
func TestAmountIn(t *testing.T) {
	side := testState().Buy
	for out := uint64(1); out <= 5403; out++ {
		in, err := side.amountIn(uint256.NewInt(out))
		require.NoError(t, err)
		paid, err := side.amountOut(in)
		require.NoError(t, err)
		require.GreaterOrEqual(t, paid.Uint64(), out)
		if in.Uint64() > 1 {
			less, err := side.amountOut(new(uint256.Int).SubUint64(in, 1))
			require.NoError(t, err)
			require.Less(t, less.Uint64(), out)
		}
	}
	_, err := side.amountIn(uint256.NewInt(5404))
	assert.ErrorIs(t, err, ErrOutOfRange, "next to a refused sample")
	in, err := side.amountIn(uint256.NewInt(8000))
	require.NoError(t, err)
	assert.Equal(t, uint64(5000), in.Uint64(), "a sample's own output, above a refused sample")
	_, err = side.amountIn(uint256.NewInt(8001))
	assert.ErrorIs(t, err, ErrOutOfRange, "above the ladder")
}

func TestOutputAboveInventory(t *testing.T) {
	h := &Hook{State: testState()}
	h.State.BaseHeld = uint256.NewInt(3799)
	for calcOut, amount := range map[bool]int64{true: 2000, false: 3800} {
		_, err := h.BeforeSwap(&uniswapv4.BeforeSwapParams{CalcOut: calcOut, AmountSpecified: big.NewInt(amount)})
		assert.ErrorIs(t, err, ErrInventory)
	}
}

// Route finding refuses old samples; the liquidity indexer (StaleCheck off) never does.
func TestStale(t *testing.T) {
	for _, tc := range []struct {
		age        int64
		staleCheck bool
		want       error
	}{{maxAgeSeconds - 5, true, nil}, {maxAgeSeconds + 5, true, ErrStale}, {maxAgeSeconds + 5, false, nil}} {
		h := &Hook{State: testState(), liveAt: time.Now().Unix() - tc.age, staleCheck: tc.staleCheck}
		_, err := h.BeforeSwap(&uniswapv4.BeforeSwapParams{CalcOut: true, AmountSpecified: big.NewInt(2000)})
		assert.ErrorIs(t, err, tc.want, "%+v", tc)
	}
}

// Two fills of a route stay within the largest sampled fill's output, not only its input.
func TestRouteOutputCap(t *testing.T) {
	h := &Hook{State: testState()}
	h.State.Sell.Points = points(500, 500, 1000, 990)
	params := &uniswapv4.BeforeSwapParams{CalcOut: true, ZeroForOne: true, AmountSpecified: big.NewInt(500)}
	first, err := h.BeforeSwap(params)
	require.NoError(t, err)
	h.UpdateBalance(first.SwapInfo)
	_, err = h.BeforeSwap(params)
	assert.ErrorIs(t, err, ErrInventory)
}

func simulator(t *testing.T, s *State, trackedAt int64) *uniswapv4.PoolSimulator {
	t.Helper()
	uniswapv4.RegisterHooksFactory(newHook, testHook)
	hx, err := json.Marshal(&Hook{State: s})
	require.NoError(t, err)
	staticExtra, err := json.Marshal(uniswapv4.StaticExtra{TickSpacing: 60, HooksAddress: testHook})
	require.NoError(t, err)
	extra, err := json.Marshal(map[string]any{"liquidity": 0, "sqrtPriceX96": new(big.Int).Lsh(big.NewInt(1), 96),
		"tickSpacing": 60, "tick": 0, "ticks": []any{}, "hX": json.RawMessage(hx),
		"lv": trackedAt})
	require.NoError(t, err)
	sim, err := uniswapv4.NewPoolSimulator(entity.Pool{
		Address: "0x01", Exchange: string(valueobject.ExchangeUniswapV4RefPrice), Type: uniswapv4.DexType,
		Tokens: []*entity.PoolToken{{Address: hexLower(base), Decimals: 18, Swappable: true},
			{Address: hexLower(quoteTok), Decimals: 18, Swappable: true}},
		Reserves: entity.PoolReserves{"10000", "10000"}, StaticExtra: string(staticExtra), Extra: string(extra),
		Timestamp: trackedAt,
	}, valueobject.ChainIDAvalancheCChain)
	require.NoError(t, err)
	return sim
}

func hexLower(a common.Address) string { return hexutil.Encode(a[:]) }

func buyParams(amount int64) pool.CalcAmountOutParams {
	return pool.CalcAmountOutParams{
		TokenAmountIn: pool.TokenAmount{Token: hexLower(quoteTok), Amount: big.NewInt(amount)}, TokenOut: hexLower(base)}
}

// Through the v4 pool simulator: token order, deltas, the empty tick range, the inverse quote and the
// route's running total.
func TestPoolSimulator(t *testing.T) {
	sim := simulator(t, testState(), time.Now().Unix())

	first, err := sim.CalcAmountOut(buyParams(3000))
	require.NoError(t, err)
	assert.Equal(t, "5403", first.TokenAmountOut.Amount.String())
	assert.Zero(t, first.RemainingTokenAmountIn.Amount.Sign())

	sell, err := sim.CalcAmountOut(pool.CalcAmountOutParams{
		TokenAmountIn: pool.TokenAmount{Token: hexLower(base), Amount: big.NewInt(1000)}, TokenOut: hexLower(quoteTok)})
	require.NoError(t, err)
	assert.Equal(t, "390", sell.TokenAmountOut.Amount.String())

	inverse, err := sim.CalcAmountIn(pool.CalcAmountInParams{TokenIn: hexLower(quoteTok),
		TokenAmountOut: pool.TokenAmount{Token: hexLower(base), Amount: big.NewInt(5403)}})
	require.NoError(t, err)
	assert.Equal(t, "3000", inverse.TokenAmountIn.Amount.String())

	// Both quotes move the same state: 3000 in and 5403 out are routed, of at most 5000 and 8000.
	for _, swapInfo := range []any{first.SwapInfo, inverse.SwapInfo} {
		clone := sim.CloneState()
		clone.UpdateBalance(pool.UpdateBalanceParams{TokenAmountIn: buyParams(3000).TokenAmountIn,
			TokenAmountOut: *first.TokenAmountOut, SwapInfo: swapInfo})
		_, err = clone.CalcAmountOut(buyParams(1200))
		assert.NoError(t, err)
		_, err = clone.CalcAmountOut(buyParams(1500))
		assert.ErrorIs(t, err, ErrInventory)
		_, err = sim.CalcAmountOut(buyParams(3000))
		assert.NoError(t, err, "the original is untouched")
	}
}

func TestCalcAmountIn(t *testing.T) {
	s := testState()
	s.BaseHeld, s.QuoteHeld = uint256.NewInt(1e13), uint256.NewInt(1e13)
	s.Buy.Points = points(1e11, 2e11, 1e12, 19e11)
	s.Sell.Points = points(1e11, 4e10, 1e12, 39e10)
	testutil.TestCalcAmountIn(t, simulator(t, s, time.Now().Unix()))
}
