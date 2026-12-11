package hyperamm

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/KyberNetwork/ethrpc"
	gethabi "github.com/ethereum/go-ethereum/accounts/abi"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/goccy/go-json"
	"github.com/holiman/uint256"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	valantisstex "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/valantis-stex"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/big256"
)

const (
	mockAggregateABI = `[{"name":"aggregate","type":"function","stateMutability":"nonpayable",
"inputs":[{"name":"calls","type":"tuple[]","components":[{"name":"target","type":"address"},
{"name":"callData","type":"bytes"}]}],"outputs":[{"name":"blockNumber","type":"uint256"},
{"name":"returnData","type":"bytes[]"}]}]`
	mockTryBlockAndAggregateABI = `[{"name":"tryBlockAndAggregate","type":"function","stateMutability":"nonpayable",
"inputs":[{"name":"requireSuccess","type":"bool"},{"name":"calls","type":"tuple[]","components":[
{"name":"target","type":"address"},{"name":"callData","type":"bytes"}]}],
"outputs":[{"name":"blockNumber","type":"uint256"},{"name":"blockHash","type":"bytes32"},
{"name":"returnData","type":"tuple[]","components":[{"name":"success","type":"bool"},
{"name":"returnData","type":"bytes"}]}]}]`
)

var (
	mockPool  = common.HexToAddress("0x52c3b1078e5709c9e20f09962d304b33c9c1afe7")
	mockFee   = common.HexToAddress("0x8c2b31ce1f1ae032dd7a8ef883d262bba9a00eae")
	mockLens  = common.HexToAddress("0xa099e8a1b9646e4b56b09644d0672d87ba3a0b60")
	mockTok0  = common.HexToAddress("0xb88339cb7199b77e23db6e890353e22632ba630f")
	mockTok1  = common.HexToAddress("0x5555555555555555555555555555555555555555")
	mockFP    = uint256.MustFromDecimal("60000000000000000000")
	mockR0    = uint256.MustFromDecimal("1000000000000000000000") // 1000 WHYPE
	mockR1    = uint256.MustFromDecimal("50000000000000")         // 50M USDC
	mockBlock = big.NewInt(53421290)
)

// mockFeeAt is the chain's fee curve: base 6 bps plus a QUADRATIC imbalance
// component (amt²/1e4), capped at 206 (base + max imbalance penalty). Non-linear
// on purpose: interpolating across a skipped sample gives a different fee than
// the curve, so a silently dropped point is detectable.
func mockFeeAt(amt *big.Int) *big.Int {
	q := new(big.Int).Mul(amt, amt)
	q.Div(q, big.NewInt(1e4))
	if q.Cmp(big.NewInt(200)) > 0 {
		q.SetInt64(200)
	}
	return q.Add(q, big.NewInt(6))
}

// hyperammChain answers eth_call for the pool, fee module and lens through
// Multicall3. failFee makes getSwapFeeInBips revert for matching (tokenIn, amount)
// samples, as a transient HyperCore precompile failure does on chain; zeroFee
// makes matching samples return a successful 0-bps fee instead. advance runs
// between the grid-sizing multicall and the snapshot multicall (state moves a
// block); failPhase2 makes a required method revert in the snapshot multicall
// only; shortResult drops one entry from the snapshot reply (malformed node).
// eth_blockNumber always errors: the tracker must never read the head.
type hyperammChain struct {
	t           *testing.T
	failFee     func(tokenIn common.Address, amt *big.Int) bool
	zeroFee     func(tokenIn common.Address, amt *big.Int) bool
	failPhase2  func(method string) bool
	advance     func()
	fp01, fp10  *uint256.Int
	r0, r1      *uint256.Int
	tracker     *PoolTracker
	aggBlock    *big.Int // Solidity block.number inside the multicall
	shortResult bool
	mu          sync.Mutex
	phase       int      // multicall count: 1 = grid sizing, 2 = snapshot
	tags        []string // block tag of every eth_call, in order
	headReads   int
}

func newHyperammChain(t *testing.T, failFee func(common.Address, *big.Int) bool) *hyperammChain {
	t.Helper()
	c := &hyperammChain{t: t, failFee: failFee, fp01: mockFP, fp10: mockFP,
		r0: mockR0, r1: mockR1, aggBlock: mockBlock}
	srv := httptest.NewServer(c)
	t.Cleanup(srv.Close)
	c.tracker = NewPoolTracker(
		&Config{DexId: DexType, Lens: mockLens.String()},
		ethrpc.New(srv.URL).SetMulticallContract(common.HexToAddress("0xca11bde05977b3631167028862be2a173976ca11")),
	)
	return c
}

func (c *hyperammChain) callTags() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return slices.Clone(c.tags)
}

func (c *hyperammChain) headReadCount() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.headReads
}

var _ http.Handler = (*hyperammChain)(nil)

func (c *hyperammChain) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	var req struct {
		ID     json.RawMessage   `json:"id"`
		Method string            `json:"method"`
		Params []json.RawMessage `json:"params"`
	}
	var result any
	err := json.Unmarshal(body, &req)
	switch {
	case err != nil:
	case req.Method == "eth_blockNumber":
		c.mu.Lock()
		c.headReads++
		c.mu.Unlock()
		err = errors.New("tracker must not read the head")
	case req.Method != "eth_call" || len(req.Params) < 1:
		err = errors.New("only eth_call is supported")
	default:
		var call struct {
			Input string `json:"input"`
		}
		if err = json.Unmarshal(req.Params[0], &call); err == nil {
			var tag string
			if len(req.Params) > 1 {
				_ = json.Unmarshal(req.Params[1], &tag)
			}
			c.mu.Lock()
			c.tags = append(c.tags, tag)
			c.mu.Unlock()
			result, err = c.multicall(common.FromHex(call.Input))
		}
	}
	resp := map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": result}
	if err != nil {
		resp["error"] = map[string]any{"code": -32000, "message": err.Error()}
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(resp)
}

type mockCall = struct {
	Target   common.Address `json:"target"`
	CallData []byte         `json:"callData"`
}

type mockResult = struct {
	Success    bool   `json:"success"`
	ReturnData []byte `json:"returnData"`
}

func (c *hyperammChain) multicall(data []byte) (any, error) {
	if len(data) < 4 {
		return nil, fmt.Errorf("no selector")
	}
	c.mu.Lock()
	c.phase++
	phase := c.phase
	c.mu.Unlock()
	if phase == 2 && c.advance != nil {
		c.advance()
	}
	agg, err := gethabi.JSON(strings.NewReader(mockAggregateABI))
	if err != nil {
		return nil, err
	}
	try, err := gethabi.JSON(strings.NewReader(mockTryBlockAndAggregateABI))
	if err != nil {
		return nil, err
	}
	switch {
	case bytes.Equal(data[:4], agg.Methods["aggregate"].ID):
		args, err := agg.Methods["aggregate"].Inputs.Unpack(data[4:])
		if err != nil {
			return nil, err
		}
		calls := args[0].([]mockCall)
		returnData := make([][]byte, len(calls))
		for i, call := range calls {
			if returnData[i], err = c.view(call, phase); err != nil {
				return nil, err
			}
		}
		out, err := agg.Methods["aggregate"].Outputs.Pack(c.aggBlock, returnData)
		if err != nil {
			return nil, err
		}
		return hexutil.Encode(out), nil
	case bytes.Equal(data[:4], try.Methods["tryBlockAndAggregate"].ID):
		args, err := try.Methods["tryBlockAndAggregate"].Inputs.Unpack(data[4:])
		if err != nil {
			return nil, err
		}
		calls := args[1].([]mockCall)
		results := make([]mockResult, len(calls))
		for i, call := range calls {
			out, err := c.view(call, phase)
			results[i].Success, results[i].ReturnData = err == nil, out
		}
		if c.shortResult && len(results) > 0 {
			results = results[:len(results)-1]
		}
		packed, err := try.Methods["tryBlockAndAggregate"].Outputs.Pack(c.aggBlock, [32]byte{}, results)
		if err != nil {
			return nil, err
		}
		return hexutil.Encode(packed), nil
	}
	return nil, fmt.Errorf("unknown multicall selector %x", data[:4])
}

func (c *hyperammChain) view(call mockCall, phase int) ([]byte, error) {
	if len(call.CallData) < 4 {
		return nil, fmt.Errorf("no selector")
	}
	var m gethabi.Method
	for _, abi := range []gethabi.ABI{hyperAMMABI, hyperAMMSwapFeeModuleABI, hyperAMMLensABI} {
		for _, candidate := range abi.Methods {
			if bytes.Equal(candidate.ID, call.CallData[:4]) {
				m = candidate
				break
			}
		}
	}
	if m.ID == nil {
		return nil, fmt.Errorf("unknown selector %x", call.CallData[:4])
	}
	if phase == 2 && c.failPhase2 != nil && c.failPhase2(m.Name) {
		return nil, fmt.Errorf("required read %s failed", m.Name)
	}
	args, err := m.Inputs.Unpack(call.CallData[4:])
	if err != nil {
		return nil, err
	}
	switch m.Name {
	case "paused":
		return m.Outputs.Pack(false)
	case "fairPriceInScale18":
		if args[0].(bool) {
			return m.Outputs.Pack(c.fp01.ToBig())
		}
		return m.Outputs.Pack(c.fp10.ToBig())
	case "getAvailableLiquidity":
		return m.Outputs.Pack(c.r0.ToBig(), c.r1.ToBig())
	case "getSwapFeeInBips":
		tokenIn, amt := args[0].(common.Address), args[2].(*big.Int)
		if c.failFee != nil && c.failFee(tokenIn, amt) {
			return nil, fmt.Errorf("HyperCore read failed")
		}
		fee := mockFeeAt(amt)
		if c.zeroFee != nil && c.zeroFee(tokenIn, amt) {
			fee = new(big.Int)
		}
		return m.Outputs.Pack(valantisstex.SwapFeeModuleData{FeeInBips: fee})
	}
	return nil, fmt.Errorf("no answer for %s", m.Name)
}

func (c *hyperammChain) track(t *testing.T) (entity.Pool, error) {
	t.Helper()
	return c.trackDecimals(t, 6, 18)
}

func (c *hyperammChain) trackDecimals(t *testing.T, dec0, dec1 uint8) (entity.Pool, error) {
	t.Helper()
	staticExtraB, err := json.Marshal(StaticExtra{SwapFeeModule: mockFee.String()})
	require.NoError(t, err)
	return c.tracker.GetNewPoolState(context.Background(), entity.Pool{
		Address:  mockPool.String(),
		Exchange: DexType,
		Type:     DexType,
		Reserves: entity.PoolReserves{"0", "0"},
		Tokens: []*entity.PoolToken{
			{Address: mockTok0.String(), Decimals: dec0},
			{Address: mockTok1.String(), Decimals: dec1},
		},
		StaticExtra: string(staticExtraB),
	}, pool.GetNewPoolStateParams{})
}

func mockGrid(t *testing.T) [2][]*uint256.Int {
	t.Helper()
	precision := big256.TenPow(30)
	return [2][]*uint256.Int{
		feeGridAmounts(big256.MulDivDown(new(uint256.Int), mockR1, mockFP, precision)),
		feeGridAmounts(big256.MulDivDown(new(uint256.Int), mockR0, precision, mockFP)),
	}
}

func simFromTracked(t *testing.T, p entity.Pool) *PoolSimulator {
	t.Helper()
	sim, err := NewPoolSimulator(pool.FactoryParams{EntityPool: p})
	require.NoError(t, err)
	return sim
}

func quoteErr(t *testing.T, ps *PoolSimulator, dir int, amt *uint256.Int) error {
	t.Helper()
	_, err := ps.CalcAmountOut(pool.CalcAmountOutParams{
		TokenAmountIn: pool.TokenAmount{Token: ps.GetTokens()[dir], Amount: amt.ToBig()},
		TokenOut:      ps.GetTokens()[1-dir],
	})
	return err
}

// One reverting fee sample (transient HyperCore precompile failure) must not sink
// the refresh, but it must not be skipped silently either: the curve is cut at the
// first failed sample and the simulator refuses every quote at or above the cut.
// The mock curve is non-linear, so interpolating across the dropped point would
// give a wrong fee at the failed amount.
func TestPoolTracker_FeeSamplePartialFailure(t *testing.T) {
	t.Parallel()
	grid := mockGrid(t)
	failed := grid[0][3]
	c := newHyperammChain(t, func(tokenIn common.Address, amt *big.Int) bool {
		return tokenIn == mockTok0 && amt.Cmp(failed.ToBig()) == 0
	})
	got, err := c.track(t)
	require.NoError(t, err)

	assert.Equal(t, mockBlock.Uint64(), got.BlockNumber)
	assert.Equal(t, entity.PoolReserves{mockR0.Dec(), mockR1.Dec()}, got.Reserves)

	var extra Extra
	require.NoError(t, json.Unmarshal([]byte(got.Extra), &extra))
	require.Len(t, extra.FeeSamples[0], 4) // amount-0 ref + grid points below the cut
	for i, s := range extra.FeeSamples[0] {
		assert.True(t, s.Amount.Lt(failed), "sample at/above the cut must be dropped")
		if i > 0 {
			assert.True(t, s.Amount.Eq(grid[0][i-1]))
		}
		assert.Equal(t, mockFeeAt(s.Amount.ToBig()).Uint64(), s.FeeBps)
	}
	require.NotNil(t, extra.FeeCutFrom[0])
	assert.True(t, extra.FeeCutFrom[0].Eq(failed))
	assert.Nil(t, extra.FeeCutFrom[1])
	require.Len(t, extra.FeeSamples[1], len(grid[1])+1)

	// The mock really is non-linear at the failed point: the chord across it
	// differs from the true fee, so skipping the point would change quotes.
	a, b := extra.FeeSamples[0][3], FeeSample{Amount: grid[0][4], FeeBps: mockFeeAt(grid[0][4].ToBig()).Uint64()}
	var dx, da, chord uint256.Int
	dx.Sub(failed, a.Amount)
	da.Sub(b.Amount, a.Amount)
	big256.MulDivUp(&chord, uint256.NewInt(b.FeeBps-a.FeeBps), &dx, &da)
	assert.NotEqual(t, mockFeeAt(failed.ToBig()).Uint64(), a.FeeBps+chord.Uint64())

	ps := simFromTracked(t, got)
	assert.ErrorIs(t, quoteErr(t, ps, 0, failed), ErrFeeCurveIncomplete)
	assert.ErrorIs(t, quoteErr(t, ps, 0, grid[0][len(grid[0])-1]), ErrFeeCurveIncomplete)
	// Between the last surviving sample and the cut the fee is unknown and the
	// curve rises: clamping to the last fee would under-fee (over-quote).
	between := new(uint256.Int).Add(grid[0][2], failed)
	between.Rsh(between, 1)
	require.True(t, between.Gt(grid[0][2]) && between.Lt(failed))
	assert.ErrorIs(t, quoteErr(t, ps, 0, between), ErrFeeCurveIncomplete)
	require.NoError(t, quoteErr(t, ps, 0, grid[0][2]))                    // below the cut still quotes
	require.NoError(t, quoteErr(t, ps, 1, uint256.NewInt(1000000000000))) // other direction unaffected
}

// A direction whose whole fee grid reverts must error the refresh, not store a
// pool that refuses every non-zero quote in that direction: a transient
// HyperCore failure would otherwise brick a healthy pool until the next refresh.
func TestPoolTracker_FeeSampleDirectionFailure(t *testing.T) {
	t.Parallel()
	c := newHyperammChain(t, func(tokenIn common.Address, amt *big.Int) bool {
		return tokenIn == mockTok1 && amt.Sign() > 0
	})
	got, err := c.track(t)
	require.Error(t, err)
	assert.Empty(t, got.Extra, "no partial state when a whole direction failed")
	assert.Zero(t, got.BlockNumber)
}

// The fee grid of each direction is gated on ITS OWN fair price only: a zero
// fp01 must not suppress the direction-1 grid (and vice versa).
func TestPoolTracker_FeeGridPerDirectionGate(t *testing.T) {
	t.Parallel()
	grid := mockGrid(t)
	for name, tc := range map[string]struct {
		zeroDir int
	}{
		"fp01 zero": {zeroDir: 0},
		"fp10 zero": {zeroDir: 1},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			c := newHyperammChain(t, nil)
			if tc.zeroDir == 0 {
				c.fp01 = uint256.NewInt(0)
			} else {
				c.fp10 = uint256.NewInt(0)
			}
			got, err := c.track(t)
			require.NoError(t, err)

			var extra Extra
			require.NoError(t, json.Unmarshal([]byte(got.Extra), &extra))
			live := 1 - tc.zeroDir
			require.Len(t, extra.FeeSamples[tc.zeroDir], 1) // amount-0 seed only
			assert.Nil(t, extra.FeeCutFrom[tc.zeroDir])
			require.Len(t, extra.FeeSamples[live], len(grid[live])+1)
			for i, amt := range grid[live] {
				s := extra.FeeSamples[live][i+1]
				assert.True(t, s.Amount.Eq(amt))
				assert.Equal(t, mockFeeAt(amt.ToBig()).Uint64(), s.FeeBps)
			}
		})
	}
}

// pool-service fills token decimals AFTER the tracker returns, so a tracker
// error on zero decimals would block the pool forever: the refresh must succeed
// and the simulator must refuse to quote until decimals are set.
func TestPoolTracker_ZeroDecimals(t *testing.T) {
	t.Parallel()
	for name, dec := range map[string][2]uint8{
		"token0": {0, 18},
		"token1": {6, 0},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			c := newHyperammChain(t, nil)
			got, err := c.trackDecimals(t, dec[0], dec[1])
			require.NoError(t, err)
			assert.Len(t, c.callTags(), 1, "grid-sizing call must be skipped when decimals are unset")
			_, err = NewPoolSimulator(pool.FactoryParams{EntityPool: got})
			assert.ErrorIs(t, err, ErrZeroDecimals)

			// pool-service then fills the decimals and stores this Extra: no curve was
			// sampled at the wrong scale, so the simulator refuses until the next refresh.
			got.Tokens[0].Decimals, got.Tokens[1].Decimals = 6, 18
			ps, err := NewPoolSimulator(pool.FactoryParams{EntityPool: got})
			require.NoError(t, err)
			for dir := 0; dir < 2; dir++ {
				_, err = ps.feeFor(dir, uint256.NewInt(1))
				assert.ErrorIs(t, err, ErrFeeCurveIncomplete)
			}
		})
	}
}

// With no failures both curves are tracked in full, seeded with the amount-0
// reference fee, and the pool quotes from them.
func TestPoolTracker_FeeSampleAllSucceed(t *testing.T) {
	t.Parallel()
	grid := mockGrid(t)
	c := newHyperammChain(t, nil)
	got, err := c.track(t)
	require.NoError(t, err)

	var extra Extra
	require.NoError(t, json.Unmarshal([]byte(got.Extra), &extra))
	assert.Equal(t, [2]uint64{6, 6}, extra.RefFeeFrom)
	for dir := 0; dir < 2; dir++ {
		require.Len(t, extra.FeeSamples[dir], len(grid[dir])+1)
		assert.True(t, extra.FeeSamples[dir][0].Amount.IsZero())
		assert.Equal(t, uint64(6), extra.FeeSamples[dir][0].FeeBps)
		for i, amt := range grid[dir] {
			s := extra.FeeSamples[dir][i+1]
			assert.True(t, s.Amount.Eq(amt))
			assert.Equal(t, mockFeeAt(amt.ToBig()).Uint64(), s.FeeBps)
		}
	}
}

// The whole stored snapshot (prices, reserves, paused, amount-0 fees, curve)
// must come from the ONE snapshot multicall, and the stored BlockNumber must be
// that call's Solidity block.number. Here the chain advances a block between the
// grid-sizing call and the snapshot call: storing any grid-sizing value, or a
// separately-read head, would mix two blocks. No eth_blockNumber may be read and
// no eth_call may be pinned (HyperCore precompiles revert on historical blocks).
func TestPoolTracker_SnapshotFromOneCall(t *testing.T) {
	t.Parallel()
	c := newHyperammChain(t, nil)
	nextFP := uint256.MustFromDecimal("70000000000000000000")
	nextR0 := uint256.MustFromDecimal("2000000000000000000000")
	nextR1 := uint256.MustFromDecimal("60000000000000")
	nextBlock := new(big.Int).Add(mockBlock, big.NewInt(1))
	c.advance = func() {
		c.fp01, c.fp10 = nextFP, nextFP
		c.r0, c.r1 = nextR0, nextR1
		c.aggBlock = nextBlock
	}
	got, err := c.track(t)
	require.NoError(t, err)

	assert.Equal(t, nextBlock.Uint64(), got.BlockNumber, "stored block must be the snapshot multicall's block")
	assert.Equal(t, entity.PoolReserves{nextR0.Dec(), nextR1.Dec()}, got.Reserves, "reserves must come from the snapshot call")
	var extra Extra
	require.NoError(t, json.Unmarshal([]byte(got.Extra), &extra))
	assert.True(t, extra.FairPriceFrom[0].Eq(nextFP), "fair prices must come from the snapshot call")
	assert.True(t, extra.FairPriceFrom[1].Eq(nextFP))

	// The grid is still sized from the earlier call's maxIn (its only role).
	grid := mockGrid(t)
	for dir := 0; dir < 2; dir++ {
		require.Len(t, extra.FeeSamples[dir], len(grid[dir])+1)
		for i, amt := range grid[dir] {
			assert.True(t, extra.FeeSamples[dir][i+1].Amount.Eq(amt))
		}
	}

	assert.Zero(t, c.headReadCount(), "tracker must not read eth_blockNumber")
	tags := c.callTags()
	require.Len(t, tags, 2, "one multicall per phase")
	for _, tag := range tags {
		assert.Equal(t, "latest", tag, "no block pinning: precompiles revert on historical blocks")
	}
}

// The grid is sized from the Phase 1 call, but the STORED state comes from Phase 2.
// When liquidity or the fair price grows between the calls, the stored maxIn can
// outgrow the grid: quotes above the last sample must fail closed
// (ErrFeeCurveIncomplete), never clamp to the last sampled fee (over-quote).
// Quotes inside the sampled range must still work.
func TestPoolTracker_FeeGridCoversStoredState(t *testing.T) {
	t.Parallel()
	grid := mockGrid(t)

	t.Run("state outgrows grid", func(t *testing.T) {
		t.Parallel()
		c := newHyperammChain(t, nil)
		c.advance = func() {
			c.fp01, c.fp10 = uint256.MustFromDecimal("70000000000000000000"), uint256.MustFromDecimal("70000000000000000000")
			c.r0, c.r1 = uint256.MustFromDecimal("2000000000000000000000"), uint256.MustFromDecimal("60000000000000")
		}
		got, err := c.track(t)
		require.NoError(t, err)

		var extra Extra
		require.NoError(t, json.Unmarshal([]byte(got.Extra), &extra))
		ps := simFromTracked(t, got)
		for dir := 0; dir < 2; dir++ {
			last := grid[dir][len(grid[dir])-1]
			require.NotNil(t, extra.FeeCutFrom[dir], "dir %d: stored maxIn outgrew the grid", dir)
			assert.True(t, extra.FeeCutFrom[dir].Eq(new(uint256.Int).AddUint64(last, 1)))
			above := new(uint256.Int).AddUint64(last, 1)
			assert.ErrorIs(t, quoteErr(t, ps, dir, above), ErrFeeCurveIncomplete, "dir %d", dir)
			require.NoError(t, quoteErr(t, ps, dir, last), "dir %d: last sample still quotes", dir)
			require.NoError(t, quoteErr(t, ps, dir, grid[dir][10]), "dir %d: inside the range still quotes", dir)
		}
	})

	t.Run("empty grid refilled", func(t *testing.T) {
		t.Parallel()
		c := newHyperammChain(t, nil)
		c.r1 = uint256.NewInt(0) // direction 0 drained at grid-sizing time
		c.advance = func() { c.r1 = mockR1 }
		got, err := c.track(t)
		require.NoError(t, err)

		var extra Extra
		require.NoError(t, json.Unmarshal([]byte(got.Extra), &extra))
		require.Len(t, extra.FeeSamples[0], 1) // amount-0 seed only
		require.NotNil(t, extra.FeeCutFrom[0])
		assert.True(t, extra.FeeCutFrom[0].IsZero(), "no grid samples: cut at amount 0")
		assert.Nil(t, extra.FeeCutFrom[1])

		ps := simFromTracked(t, got)
		assert.ErrorIs(t, quoteErr(t, ps, 0, uint256.NewInt(1000)), ErrFeeCurveIncomplete)
		require.NoError(t, quoteErr(t, ps, 1, grid[1][10]))
	})
}

// A failed re-read of any required mutable value in the snapshot multicall must
// error the refresh with no partial state (TryBlockAndAggregate reports it only
// in the per-call success flag, not as an RPC error).
func TestPoolTracker_RequiredReadFailure(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		failPhase2 func(method string) bool
		failFee    func(common.Address, *big.Int) bool
	}{
		"paused":       {failPhase2: func(m string) bool { return m == "paused" }},
		"fair price":   {failPhase2: func(m string) bool { return m == "fairPriceInScale18" }},
		"liquidity":    {failPhase2: func(m string) bool { return m == "getAvailableLiquidity" }},
		"amount-0 fee": {failFee: func(_ common.Address, amt *big.Int) bool { return amt.Sign() == 0 }},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			c := newHyperammChain(t, tc.failFee)
			c.failPhase2 = tc.failPhase2
			got, err := c.track(t)
			require.Error(t, err)
			assert.Empty(t, got.Extra, "no partial state on a failed required re-read")
			assert.Zero(t, got.BlockNumber)
		})
	}
}

// A node reply with fewer results than calls makes ethrpc return no error and an
// empty Result; the tracker must error cleanly, not panic indexing it.
func TestPoolTracker_ResultLengthMismatch(t *testing.T) {
	t.Parallel()
	c := newHyperammChain(t, nil)
	c.shortResult = true
	got, err := c.track(t)
	require.Error(t, err)
	assert.ErrorContains(t, err, "wrong number of results")
	assert.Empty(t, got.Extra)
	assert.Zero(t, got.BlockNumber)
}

// A successful 0-bps fee sample is valid, not a reverted call: the curve must
// stay complete and quote (a 0-bps direction quotes fee-free), never cut and
// refuse every quote.
func TestPoolTracker_ZeroFeeSample(t *testing.T) {
	t.Parallel()
	grid := mockGrid(t)
	precision := big256.TenPow(30)

	t.Run("whole direction zero", func(t *testing.T) {
		t.Parallel()
		c := newHyperammChain(t, nil)
		c.zeroFee = func(tokenIn common.Address, _ *big.Int) bool { return tokenIn == mockTok1 }
		got, err := c.track(t)
		require.NoError(t, err)

		var extra Extra
		require.NoError(t, json.Unmarshal([]byte(got.Extra), &extra))
		assert.Equal(t, uint64(0), extra.RefFeeFrom[1], "a successful fee(0)=0 is the reference fee, not the base-fee fallback")
		assert.Nil(t, extra.FeeCutFrom[1])
		require.Len(t, extra.FeeSamples[1], len(grid[1])+1)
		for _, s := range extra.FeeSamples[1] {
			assert.Equal(t, uint64(0), s.FeeBps)
		}
		require.Len(t, extra.FeeSamples[0], len(grid[0])+1)

		ps := simFromTracked(t, got)
		amt := grid[1][10]
		res, err := ps.CalcAmountOut(pool.CalcAmountOutParams{
			TokenAmountIn: pool.TokenAmount{Token: ps.GetTokens()[1], Amount: amt.ToBig()},
			TokenOut:      ps.GetTokens()[0],
		})
		require.NoError(t, err)
		want := big256.MulDivDown(new(uint256.Int), amt, mockFP, precision)
		assert.Equal(t, want.Dec(), res.TokenAmountOut.Amount.String(), "0-bps fee quotes the full input")
	})

	t.Run("zero tail", func(t *testing.T) {
		t.Parallel()
		c := newHyperammChain(t, nil)
		c.zeroFee = func(tokenIn common.Address, amt *big.Int) bool {
			return tokenIn == mockTok1 && amt.Cmp(grid[1][5].ToBig()) >= 0
		}
		got, err := c.track(t)
		require.NoError(t, err)

		var extra Extra
		require.NoError(t, json.Unmarshal([]byte(got.Extra), &extra))
		assert.Equal(t, uint64(6), extra.RefFeeFrom[1])
		assert.Nil(t, extra.FeeCutFrom[1])
		require.Len(t, extra.FeeSamples[1], len(grid[1])+1)
		for i, s := range extra.FeeSamples[1] {
			if i <= 5 {
				assert.Equal(t, mockFeeAt(s.Amount.ToBig()).Uint64(), s.FeeBps)
			} else {
				assert.Equal(t, uint64(0), s.FeeBps, "sample %d", i)
			}
		}

		ps := simFromTracked(t, got)
		require.NoError(t, quoteErr(t, ps, 1, grid[1][10]))
		require.NoError(t, quoteErr(t, ps, 1, grid[1][len(grid[1])-2]))
	})
}
