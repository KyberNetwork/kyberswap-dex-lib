package thogprop

import (
	"bytes"
	"context"
	"encoding/json"
	"math/big"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/KyberNetwork/ethrpc"
	"github.com/KyberNetwork/msgpack/v5"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/holiman/uint256"
	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/testutil"
)

func entityWithBuffer(t testing.TB, s State, bufferBps int64) entity.Pool {
	t.Helper()
	ep := entityFrom(t, s)
	var extra Extra
	require.NoError(t, json.Unmarshal([]byte(ep.Extra), &extra))
	extra.OutputBalanceBufferBps = bufferBps
	data, err := json.Marshal(&extra)
	require.NoError(t, err)
	ep.Extra = string(data)
	return ep
}

func maxAcceptedInput(t *testing.T, sim *PoolSimulator, inIdx, outIdx int, nowMs int64, lo, hi *big.Int) (*big.Int, *testutil.CalcAmountOutResult) {
	t.Helper()
	var bestIn *big.Int
	var bestRes *testutil.CalcAmountOutResult
	low, high := new(big.Int).Set(lo), new(big.Int).Set(hi)
	for low.Cmp(high) <= 0 {
		mid := new(big.Int).Add(low, high)
		mid.Rsh(mid, 1)
		res, err := sim.calcAmountOut(testutil.CalcAmountOutParams{
			TokenAmountIn: pool.TokenAmount{Token: sim.state.Tokens[inIdx].Address, Amount: mid},
			TokenOut:      sim.state.Tokens[outIdx].Address,
		}, nowMs)
		if err == nil {
			bestIn = new(big.Int).Set(mid)
			bestRes = res
			low.Add(mid, big.NewInt(1))
		} else {
			high.Sub(mid, big.NewInt(1))
		}
	}
	return bestIn, bestRes
}

func makeOutputBoundState(t testing.TB) (State, int, int) {
	t.Helper()
	s := stateFrom(t, fixture(t, "deployed-model3.json.gz").Snapshots[0])
	// Use USDC (0) -> WMON (3) with a WMON balance well below USDC's input cap
	// so the physical WMON output balance is the binding constraint.
	const inIdx, outIdx = 0, 3
	wmonBal := new(uint256.Int).Mul(uint256.NewInt(200_000), &powers[18])
	s.Balances[outIdx] = *wmonBal
	s.setAccountedUnits(outIdx, *wmonBal)
	return s, inIdx, outIdx
}

func OutputBoundEntityForTest(t testing.TB, bufferBps int64) entity.Pool {
	t.Helper()
	s, _, _ := makeOutputBoundState(t)
	return entityWithBuffer(t, s, bufferBps)
}

func TestOutputBalanceHeadroomCapsDrainAndPreservesContractParity(t *testing.T) {
	s, inIdx, outIdx := makeOutputBoundState(t)
	sim, err := NewPoolSimulator(entityFrom(t, s))
	require.NoError(t, err)
	require.Equal(t, defaultOutputBalanceBufferBps, sim.outputBalanceBufferBps)

	hi := new(big.Int).Mul(big.NewInt(50_000), big.NewInt(1e6))
	maxIn, maxRes := maxAcceptedInput(t, sim, inIdx, outIdx, sim.capturedAtMs, big.NewInt(1), hi)
	require.NotNil(t, maxIn)
	require.NotNil(t, maxRes)

	// An accepted routing quote preserves exact contract output without shaving prices.
	quoteBlock := s.BlockNumber + executionAgeLookahead
	exactAged, err := s.QuoteExactInputAt(inIdx, outIdx, *uint256.MustFromBig(maxIn), quoteBlock)
	require.NoError(t, err)
	require.Equal(t, exactAged.AmountOut.ToBig(), maxRes.TokenAmountOut.Amount)

	// Even if a fresh price push resets age to zero before settlement, the swap
	// still leaves at least defaultOutputBalanceBufferBps (2%) of WMON intact.
	postedBlock := s.small(controlBlock)
	freshQuote, err := s.QuoteExactInputAt(inIdx, outIdx, *uint256.MustFromBig(maxIn), postedBlock)
	require.NoError(t, err)
	m := arithmetic{}
	floor := m.md(s.Balances[outIdx], u(uint64(defaultOutputBalanceBufferBps)), u(uint64(bpsDenominator)), true)
	require.NoError(t, m.err)
	require.True(t, freshQuote.AmountOut.Lt(&s.Balances[outIdx]))
	remainingAtFresh := m.sub(s.Balances[outIdx], freshQuote.AmountOut)
	require.GreaterOrEqual(t, remainingAtFresh.Cmp(&floor), 0, "fresh execution breached output-balance floor")

	// A slightly larger input that drains ~99.5% of WMON still succeeds in the
	// exact contract model State.QuoteExactInputAt, but the router simulator
	// rejects it with ErrBalance so settlement cannot revert with TRANSFER_FAILED.
	overIn := new(big.Int).Mul(maxIn, big.NewInt(1015))
	overIn.Div(overIn, big.NewInt(1000))
	exactOver, err := s.QuoteExactInputAt(inIdx, outIdx, *uint256.MustFromBig(overIn), quoteBlock)
	require.NoError(t, err)
	require.True(t, exactOver.AmountOut.Lt(&s.Balances[outIdx]))

	res, err := sim.quoteAtCapture(testutil.CalcAmountOutParams{
		TokenAmountIn: pool.TokenAmount{Token: s.Tokens[inIdx].Address, Amount: overIn},
		TokenOut:      s.Tokens[outIdx].Address,
	})
	require.ErrorIs(t, err, ErrBalance)
	require.Nil(t, res)
}

func TestOutputBalanceHeadroomAbsorbsAgeWideningOnFreshPricePush(t *testing.T) {
	s, inIdx, outIdx := makeOutputBoundState(t)
	setField(&s, controlMaxAge, u(100))
	setField(&s, controlWiden, u(50)) // 0.50 bp/block

	sim, err := NewPoolSimulator(entityWithBuffer(t, s, 200))
	require.NoError(t, err)

	// Age snapshot by 6 seconds (20 blocks -> +10 bp age widening).
	const elapsedMs = 6_000
	nowMs := sim.capturedAtMs + elapsedMs
	quoteBlock, _, err := sim.quoteContext(nowMs)
	require.NoError(t, err)
	postedBlock := s.small(controlBlock)
	require.Greater(t, quoteBlock, postedBlock+15)

	hi := new(big.Int).Mul(big.NewInt(50_000), big.NewInt(1e6))
	maxIn, _ := maxAcceptedInput(t, sim, inIdx, outIdx, nowMs, big.NewInt(1), hi)
	require.NotNil(t, maxIn)

	// Bump input slightly past maxIn so the AGED quote still leaves >= 2%
	// remaining, while the ZERO-AGE quote drops below the 2% floor.
	probeIn := new(big.Int).Mul(maxIn, big.NewInt(10004)) // +4 bp
	probeIn.Div(probeIn, big.NewInt(10000))

	agedQuote, err := s.QuoteExactInputAt(inIdx, outIdx, *uint256.MustFromBig(probeIn), quoteBlock)
	require.NoError(t, err)
	freshQuote, err := s.QuoteExactInputAt(inIdx, outIdx, *uint256.MustFromBig(probeIn), postedBlock)
	require.NoError(t, err)

	m := arithmetic{}
	floor := m.md(s.Balances[outIdx], u(200), u(uint64(bpsDenominator)), true)
	require.NoError(t, m.err)
	remAged := m.sub(s.Balances[outIdx], agedQuote.AmountOut)
	remFresh := m.sub(s.Balances[outIdx], freshQuote.AmountOut)
	require.GreaterOrEqual(t, remAged.Cmp(&floor), 0, "expected aged quote to sit above floor")
	require.Less(t, remFresh.Cmp(&floor), 0, "expected zero-age quote to breach floor")

	res, err := sim.calcAmountOut(testutil.CalcAmountOutParams{
		TokenAmountIn: pool.TokenAmount{Token: s.Tokens[inIdx].Address, Amount: probeIn},
		TokenOut:      s.Tokens[outIdx].Address,
	}, nowMs)
	require.ErrorIs(t, err, ErrBalance)
	require.Nil(t, res)
}

func TestOutputBalanceHeadroomPersistsAcrossMultiLegUpdateBalance(t *testing.T) {
	s, inIdx, outIdx := makeOutputBoundState(t)
	sim, err := NewPoolSimulator(entityWithBuffer(t, s, 200))
	require.NoError(t, err)

	hi := new(big.Int).Mul(big.NewInt(50_000), big.NewInt(1e6))
	maxSingleIn, _ := maxAcceptedInput(t, sim, inIdx, outIdx, sim.capturedAtMs, big.NewInt(1), hi)
	require.NotNil(t, maxSingleIn)

	// Leg 1 consumes ~80% of the single-leg budget.
	leg1In := new(big.Int).Mul(maxSingleIn, big.NewInt(80))
	leg1In.Div(leg1In, big.NewInt(100))
	leg1Res, err := sim.quoteAtCapture(testutil.CalcAmountOutParams{
		TokenAmountIn: pool.TokenAmount{Token: s.Tokens[inIdx].Address, Amount: leg1In},
		TokenOut:      s.Tokens[outIdx].Address,
	})
	require.NoError(t, err)

	clone := sim.CloneState().(*PoolSimulator)
	clone.UpdateState(pool.UpdateStateParams{SwapInfo: leg1Res.SwapInfo})

	// Msgpack round-trip preserves initialBalances and outputBalanceBufferBps
	// even after UpdateBalance shrinks live Balances[outIdx].
	var buf bytes.Buffer
	enc := msgpack.NewEncoder(&buf)
	enc.IncludeUnexported(true)
	enc.SetForceAsArray(true)
	require.NoError(t, enc.Encode(clone))
	var decoded PoolSimulator
	dec := msgpack.NewDecoder(&buf)
	dec.IncludeUnexported(true)
	dec.SetForceAsArray(true)
	require.NoError(t, dec.Decode(&decoded))
	require.Equal(t, sim.initialBalances[outIdx], decoded.initialBalances[outIdx])
	require.Equal(t, sim.outputBalanceBufferBps, decoded.outputBalanceBufferBps)

	// Leg 2 on the post-leg-1 simulator must still respect 2% of the INITIAL
	// snapshot balance, not 2% of the remaining 20%.
	maxLeg2In, maxLeg2Res := maxAcceptedInput(t, &decoded, inIdx, outIdx, decoded.capturedAtMs, big.NewInt(1), maxSingleIn)
	require.NotNil(t, maxLeg2In)
	require.NotNil(t, maxLeg2Res)

	m := arithmetic{}
	floor := m.md(s.Balances[outIdx], u(200), u(uint64(bpsDenominator)), true)
	require.NoError(t, m.err)
	swap2 := maxLeg2Res.SwapInfo.(SwapInfo)
	require.GreaterOrEqual(t, swap2.OutputBalance.Cmp(&floor), 0, "multi-leg route eroded initial output-balance floor")
}

func TestOutputBalanceBufferConfigValidationAndOverride(t *testing.T) {
	_, err := NewPoolTracker(&Config{OutputBalanceBufferBps: -1}, nil)
	require.Error(t, err)
	_, err = NewPoolTracker(&Config{OutputBalanceBufferBps: bpsDenominator}, nil)
	require.Error(t, err)
	_, err = NewPoolTracker(&Config{OutputBalanceBufferBps: 500}, nil)
	require.NoError(t, err)

	s, inIdx, outIdx := makeOutputBoundState(t)
	_, err = NewPoolSimulator(entityWithBuffer(t, s, -1))
	require.ErrorIs(t, err, ErrInvalidState)
	_, err = NewPoolSimulator(entityWithBuffer(t, s, bpsDenominator))
	require.ErrorIs(t, err, ErrInvalidState)

	simTight, err := NewPoolSimulator(entityWithBuffer(t, s, 100)) // 1%
	require.NoError(t, err)
	simWide, err := NewPoolSimulator(entityWithBuffer(t, s, 500)) // 5%
	require.NoError(t, err)

	hi := new(big.Int).Mul(big.NewInt(50_000), big.NewInt(1e6))
	maxTightIn, _ := maxAcceptedInput(t, simTight, inIdx, outIdx, simTight.capturedAtMs, big.NewInt(1), hi)
	maxWideIn, _ := maxAcceptedInput(t, simWide, inIdx, outIdx, simWide.capturedAtMs, big.NewInt(1), hi)
	require.Positive(t, maxTightIn.Cmp(maxWideIn))

	// Tighter buffer's max input must be rejected by the wider 5% buffer.
	res, err := simWide.quoteAtCapture(testutil.CalcAmountOutParams{
		TokenAmountIn: pool.TokenAmount{Token: s.Tokens[inIdx].Address, Amount: maxTightIn},
		TokenOut:      s.Tokens[outIdx].Address,
	})
	require.ErrorIs(t, err, ErrBalance)
	require.Nil(t, res)
}

func TestOutputBalanceHeadroomHandlesShareBasedOutputDust(t *testing.T) {
	s := stateFrom(t, fixture(t, "deployed-stored-multipliers.json.gz").Snapshots[0])
	// Find a share-based token with nonzero balance and make USDC -> shareToken output-bound.
	inIdx, outIdx := 0, -1
	for i := 1; i < len(s.Tokens); i++ {
		if s.shareBased(i) && !s.Balances[i].IsZero() && s.small(controlBuySide(i)) != 0 {
			outIdx = i
			break
		}
	}
	require.NotEqual(t, -1, outIdx)

	sim, err := NewPoolSimulator(entityWithBuffer(t, s, 200))
	require.NoError(t, err)
	hi := new(big.Int).Mul(big.NewInt(1_000_000), big.NewInt(1e6))
	maxIn, maxRes := maxAcceptedInput(t, sim, inIdx, outIdx, sim.capturedAtMs, big.NewInt(1), hi)
	require.NotNil(t, maxIn)
	require.NotNil(t, maxRes)

	m := arithmetic{}
	floor := m.md(s.Balances[outIdx], u(200), u(uint64(bpsDenominator)), true)
	dust := s.transferDust(outIdx)
	require.False(t, dust.IsZero())
	outWithDust := m.add(*uint256.MustFromBig(maxRes.TokenAmountOut.Amount), dust)
	require.NoError(t, m.err)
	require.True(t, outWithDust.Cmp(&s.Balances[outIdx]) <= 0)
	rem := m.sub(s.Balances[outIdx], outWithDust)
	require.GreaterOrEqual(t, rem.Cmp(&floor), 0)
}

func TestTrackerWritesOutputBalanceBufferBpsToExtra(t *testing.T) {
	f, _, payload := lensPayload(t)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var request rpcRequest
		require.NoError(t, json.NewDecoder(r.Body).Decode(&request))
		w.Header().Set("Content-Type", "application/json")
		require.NoError(t, json.NewEncoder(w).Encode(map[string]any{
			"jsonrpc": "2.0",
			"id":      request.ID,
			"error":   map[string]any{"code": 3, "message": "execution reverted", "data": hexutil.Encode(payload)},
		}))
	}))
	defer server.Close()

	for _, tc := range []struct {
		cfgBps  int64
		wantBps int64
	}{
		{0, defaultOutputBalanceBufferBps},
		{350, 350},
	} {
		tracker, err := NewPoolTracker(&Config{OutputBalanceBufferBps: tc.cfgBps}, ethrpc.New(server.URL))
		require.NoError(t, err)
		ep, err := tracker.GetNewPoolState(context.Background(), entity.Pool{
			Address:     f.Proxy,
			Type:        DexType,
			StaticExtra: `{"poolId":"0xce389e78282dedac7b18ba7f775b7602d2ab3ab171bbd6711eb0239be6ef4dcc"}`,
		}, pool.GetNewPoolStateParams{})
		require.NoError(t, err)
		var extra Extra
		require.NoError(t, json.Unmarshal([]byte(ep.Extra), &extra))
		require.Equal(t, tc.wantBps, extra.OutputBalanceBufferBps)
		sim, err := NewPoolSimulator(ep)
		require.NoError(t, err)
		require.Equal(t, tc.wantBps, sim.outputBalanceBufferBps)
	}
}

func applyExecutionSwap(t *testing.T, s *State, inIdx, outIdx int, amountIn uint256.Int, block uint64) Quote {
	t.Helper()
	q, err := s.QuoteExecution(inIdx, outIdx, amountIn, ExecutionContext{BlockNumber: block})
	require.NoError(t, err)
	c, err := s.prepare(inIdx, outIdx, block)
	require.NoError(t, err)
	swap, err := s.settlement(&c, q.AmountIn, q.AmountOut)
	require.NoError(t, err)
	s.Balances[inIdx] = swap.InputBalance
	s.Balances[outIdx] = swap.OutputBalance
	s.setAccountedUnits(inIdx, swap.InputUnits)
	s.setAccountedUnits(outIdx, swap.OutputUnits)
	if s.shareBased(inIdx) {
		s.Shares[inIdx].Shares = swap.InputUnits
	}
	if s.shareBased(outIdx) {
		s.Shares[outIdx].Shares = swap.OutputUnits
	}
	return q
}

func TestOutputBalanceHeadroomCarriesFreshOutflowAcrossTwoInputRoute(t *testing.T) {
	s, in1Idx, outIdx := makeOutputBoundState(t)
	setField(&s, controlMaxAge, u(100))
	setField(&s, controlWiden, u(50)) // 0.50 bp/block

	// Pick a second distinct input token (AUSD, same stablecoin category as USDC)
	// so two legs can route into the same WMON output in one transaction.
	in2Idx := -1
	for i := range s.Tokens {
		if i != in1Idx && i != outIdx && s.Tokens[i].Category == s.Tokens[in1Idx].Category && s.small(controlSellSide(i)) != 0 {
			in2Idx = i
			break
		}
	}
	require.NotEqual(t, -1, in2Idx)

	const elapsedMs = 6_000 // +10 bp age widening across 20 blocks
	postedBlock := s.small(controlBlock)

	for _, bufferBps := range []int64{defaultOutputBalanceBufferBps, 1} {
		t.Run("buffer_"+big.NewInt(bufferBps).String()+"bp", func(t *testing.T) {
			sim, err := NewPoolSimulator(entityWithBuffer(t, s, bufferBps))
			require.NoError(t, err)
			nowMs := sim.capturedAtMs + elapsedMs

			hi := new(big.Int).Mul(big.NewInt(50_000), big.NewInt(1e6))
			maxLeg1In, _ := maxAcceptedInput(t, sim, in1Idx, outIdx, nowMs, big.NewInt(1), hi)
			require.NotNil(t, maxLeg1In)

			// Leg 1 consumes ~65% of the single-leg budget via USDC -> WMON.
			leg1In := new(big.Int).Mul(maxLeg1In, big.NewInt(65))
			leg1In.Div(leg1In, big.NewInt(100))
			leg1Res, err := sim.calcAmountOut(testutil.CalcAmountOutParams{
				TokenAmountIn: pool.TokenAmount{Token: s.Tokens[in1Idx].Address, Amount: leg1In},
				TokenOut:      s.Tokens[outIdx].Address,
			}, nowMs)
			require.NoError(t, err)
			leg1Swap := leg1Res.SwapInfo.(SwapInfo)
			require.False(t, leg1Swap.freshOutflowDelta.IsZero(), "aged leg 1 should carry positive zero-age delta")

			afterLeg1 := sim.CloneState().(*PoolSimulator)
			afterLeg1.UpdateState(pool.UpdateStateParams{SwapInfo: leg1Res.SwapInfo})
			require.Equal(t, leg1Swap.freshOutflowDelta, afterLeg1.extraFreshOutflow[outIdx])

			// Round-trip the post-leg-1 simulator through msgpack to verify
			// extraFreshOutflow survives router serialization.
			var buf bytes.Buffer
			enc := msgpack.NewEncoder(&buf)
			enc.IncludeUnexported(true)
			enc.SetForceAsArray(true)
			require.NoError(t, enc.Encode(afterLeg1))
			var decoded PoolSimulator
			dec := msgpack.NewDecoder(&buf)
			dec.IncludeUnexported(true)
			dec.SetForceAsArray(true)
			require.NoError(t, dec.Decode(&decoded))
			require.Equal(t, afterLeg1.extraFreshOutflow[outIdx], decoded.extraFreshOutflow[outIdx])

			// Leg 2 routes the second input token (AUSD -> WMON) up to the simulator's
			// maximum accepted size.
			leg2In, leg2Res := maxAcceptedInput(t, &decoded, in2Idx, outIdx, nowMs, big.NewInt(1), hi)
			require.NotNil(t, leg2In)
			require.NotNil(t, leg2Res)

			// Probing past leg2In must be rejected by the carried fresh-outflow check.
			overLeg2 := new(big.Int).Add(leg2In, big.NewInt(1_000_000))
			overRes, err := decoded.calcAmountOut(testutil.CalcAmountOutParams{
				TokenAmountIn: pool.TokenAmount{Token: s.Tokens[in2Idx].Address, Amount: overLeg2},
				TokenOut:      s.Tokens[outIdx].Address,
			}, nowMs)
			require.ErrorIs(t, err, ErrBalance)
			require.Nil(t, overRes)

			// Replay both legs sequentially against the execution model after a fresh
			// price push resets quote age to postedBlock (prices unchanged).
			execState := s
			execState.BlockNumber = postedBlock
			applyExecutionSwap(t, &execState, in1Idx, outIdx, *uint256.MustFromBig(leg1In), postedBlock)
			applyExecutionSwap(t, &execState, in2Idx, outIdx, *uint256.MustFromBig(leg2In), postedBlock)

			m := arithmetic{}
			floor := m.md(s.Balances[outIdx], u(uint64(bufferBps)), u(uint64(bpsDenominator)), true)
			require.NoError(t, m.err)
			require.GreaterOrEqual(t, execState.Balances[outIdx].Cmp(&floor), 0,
				"two-input route breached output-balance floor after fresh price push")
		})
	}
}

func TestFastOutputSlopeBoundNeverUnderestimatesFreshOutput(t *testing.T) {
	testedFastBound := 0
	for _, name := range []string{"execution-model3.json.gz", "deployed-model3.json.gz"} {
		f := fixture(t, name)
		for _, snap := range f.Snapshots {
			s := stateFrom(t, snap)
			if s.small(controlWiden) == 0 {
				setField(&s, controlWiden, u(50))
			}
			setField(&s, controlMaxAge, u(1000))
			sim, err := NewPoolSimulator(entityWithBuffer(t, s, defaultOutputBalanceBufferBps))
			require.NoError(t, err)

			posted := s.small(controlBlock)
			freshState := s
			freshState.BlockNumber = posted
			quoteBlock := s.BlockNumber + 20
			for o := range s.Tokens {
				if s.small(controlBuySide(o)) == 0 {
					continue
				}
				for i := range s.Tokens {
					if i == o || s.small(controlSellSide(i)) == 0 {
						continue
					}
					c, err := s.prepareWithAgeCheck(i, o, quoteBlock, false)
					if err != nil || c.exitSlope.IsZero() {
						continue
					}
					// Probe small, medium, and large inputs on every exitSlope > 0 pair.
					for _, usd := range []uint64{10, 1_000, 25_000, 100_000} {
						m := arithmetic{}
						amt := m.md(m.mul(u(usd), powers[18]), c.inputScale, c.priceIn, true)
						if m.err != nil || amt.IsZero() {
							continue
						}
						q, afterSpread, available, err := s.quoteReadOnlyWithAvailable(&c, amt)
						if err != nil {
							continue
						}
						freshDelta, err := sim.checkOutputBalanceHeadroom(&c, q, afterSpread, available, quoteBlock)
						if err != nil {
							continue
						}
						exactFresh, err := freshState.QuoteExactInputAt(i, o, amt, posted)
						require.NoError(t, err)
						var boundedFresh uint256.Int
						boundedFresh.Add(&q.AmountOut, &freshDelta)
						require.GreaterOrEqual(t, boundedFresh.Cmp(&exactFresh.AmountOut), 0,
							"fast slope bound underestimated exact zero-age output for %s (%d->%d, $%d)", name, i, o, usd)
						testedFastBound++
					}
				}
			}
		}
	}
	require.Positive(t, testedFastBound, "expected at least one exitSlope > 0 pair in fixtures")
}
