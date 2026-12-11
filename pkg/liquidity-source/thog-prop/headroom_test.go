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

func maxAcceptedInput(t *testing.T, sim *PoolSimulator, inIdx, outIdx int, nowMs int64, lo, hi *big.Int) (*big.Int, *pool.CalcAmountOutResult) {
	t.Helper()
	var bestIn *big.Int
	var bestRes *pool.CalcAmountOutResult
	low, high := new(big.Int).Set(lo), new(big.Int).Set(hi)
	for low.Cmp(high) <= 0 {
		mid := new(big.Int).Add(low, high)
		mid.Rsh(mid, 1)
		res, err := sim.calcAmountOut(pool.CalcAmountOutParams{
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

func makeOutputBoundState(t *testing.T) (State, int, int) {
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

	res, err := sim.quoteAtCapture(pool.CalcAmountOutParams{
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

	res, err := sim.calcAmountOut(pool.CalcAmountOutParams{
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
	leg1Res, err := sim.quoteAtCapture(pool.CalcAmountOutParams{
		TokenAmountIn: pool.TokenAmount{Token: s.Tokens[inIdx].Address, Amount: leg1In},
		TokenOut:      s.Tokens[outIdx].Address,
	})
	require.NoError(t, err)

	clone := sim.CloneState().(*PoolSimulator)
	clone.UpdateBalance(pool.UpdateBalanceParams{SwapInfo: leg1Res.SwapInfo})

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
	res, err := simWide.quoteAtCapture(pool.CalcAmountOutParams{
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
