package thogprop

import (
	"bytes"
	"maps"
	"math/big"
	"sort"
	"testing"

	"github.com/KyberNetwork/msgpack/v5"
	"github.com/KyberNetwork/msgpack/v5/msgpcode"
	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/testutil"
)

func TestSimulatorMsgpackPreservesSharesAndUpdatedInventory(t *testing.T) {
	s := stateFrom(t, fixture(t, "execution-model3.json.gz").Snapshots[1])
	sim, err := NewPoolSimulator(entityFrom(t, s))
	require.NoError(t, err)
	// Exercise non-unit shares, including after UpdateBalance. Some directions
	// legitimately exceed the read-only capacity after the multiplier changes.
	checked := 0
	for _, c := range fixture(t, "execution-model3.json.gz").Snapshots[1].Cases {
		if !c.Success || c.Method != "execution" || (c.InputIndex < 8 && c.OutputIndex < 8) {
			continue
		}
		amount := number(t, c.Amount)
		params := testutil.CalcAmountOutParams{TokenAmountIn: pool.TokenAmount{Token: s.Tokens[c.InputIndex].Address, Amount: amount.ToBig()}, TokenOut: s.Tokens[c.OutputIndex].Address}
		expected, err := sim.quoteAtCapture(params)
		if err != nil {
			continue
		}
		var buffer bytes.Buffer
		encoder := msgpack.NewEncoder(&buffer)
		encoder.IncludeUnexported(true)
		encoder.SetForceAsArray(true)
		require.NoError(t, encoder.Encode(sim))
		var decoded PoolSimulator
		decoder := msgpack.NewDecoder(&buffer)
		decoder.IncludeUnexported(true)
		decoder.SetForceAsArray(true)
		require.NoError(t, decoder.Decode(&decoded))
		require.Equal(t, sim.state, decoded.state)
		actual, err := decoded.quoteAtCapture(params)
		require.NoError(t, err)
		require.Equal(t, expected, actual)
		decoded.UpdateState(pool.UpdateStateParams{SwapInfo: actual.SwapInfo})
		sim.UpdateState(pool.UpdateStateParams{SwapInfo: expected.SwapInfo})
		require.Equal(t, sim.state, decoded.state)
		checked++
		if checked == 3 {
			break
		}
	}
	require.Equal(t, 3, checked)
}

// legacyPoolSimulator matches the pre-headroom 7-field PoolSimulator struct
// layout verbatim, with no custom msgpack methods (so msgpack encodes it as a
// positional 7-element array under SetForceAsArray(true) + IncludeUnexported(true)).
type legacyPoolSimulator struct {
	pool.Sim
	staticExtra      StaticExtra
	state            State
	capturedAtMs     int64
	blockTimeMs      int64
	maxSnapshotAgeMs int64
	noStaleCheck     bool
}

func encodeForcedArray(t *testing.T, v any) []byte {
	t.Helper()
	var buf bytes.Buffer
	enc := msgpack.NewEncoder(&buf)
	enc.IncludeUnexported(true)
	enc.SetForceAsArray(true)
	require.NoError(t, enc.Encode(v))
	return buf.Bytes()
}

func decodeForcedArray(data []byte, dst any) error {
	dec := msgpack.NewDecoder(bytes.NewReader(data))
	dec.IncludeUnexported(true)
	dec.SetForceAsArray(true)
	return dec.Decode(dst)
}

func TestSimulatorMsgpackBidirectionalCrossVersionCompatibility(t *testing.T) {
	s, inIdx, outIdx := makeOutputBoundState(t)
	setField(&s, controlMaxAge, u(100))
	setField(&s, controlWiden, u(50))

	sim, err := NewPoolSimulator(entityWithBuffer(t, s, 350))
	require.NoError(t, err)
	sim.noStaleCheck = true

	// 1. Legacy 7-field positional array -> new PoolSimulator.
	legacy := legacyPoolSimulator{
		Sim:              sim.Sim,
		staticExtra:      sim.staticExtra,
		state:            sim.state,
		capturedAtMs:     sim.capturedAtMs,
		blockTimeMs:      sim.blockTimeMs,
		maxSnapshotAgeMs: sim.maxSnapshotAgeMs,
		noStaleCheck:     sim.noStaleCheck,
	}
	legacyBytes := encodeForcedArray(t, &legacy)
	decPeek := msgpack.NewDecoder(bytes.NewReader(legacyBytes))
	code, err := decPeek.PeekCode()
	require.NoError(t, err)
	require.True(t, msgpcode.IsFixedArray(code), "legacy encoder should emit a 7-element positional array")

	var fromLegacy PoolSimulator
	require.NoError(t, decodeForcedArray(legacyBytes, &fromLegacy))
	require.Equal(t, legacy.Sim, fromLegacy.Sim)
	require.Equal(t, legacy.staticExtra, fromLegacy.staticExtra)
	require.Equal(t, legacy.state, fromLegacy.state)
	require.Equal(t, legacy.capturedAtMs, fromLegacy.capturedAtMs)
	require.Equal(t, legacy.blockTimeMs, fromLegacy.blockTimeMs)
	require.Equal(t, legacy.maxSnapshotAgeMs, fromLegacy.maxSnapshotAgeMs)
	require.Equal(t, legacy.noStaleCheck, fromLegacy.noStaleCheck)
	require.Equal(t, defaultOutputBalanceBufferBps, fromLegacy.outputBalanceBufferBps)
	require.Equal(t, legacy.state.Balances, fromLegacy.initialBalances)

	params := testutil.CalcAmountOutParams{
		TokenAmountIn: pool.TokenAmount{Token: s.Tokens[inIdx].Address, Amount: big.NewInt(1_000_000)},
		TokenOut:      s.Tokens[outIdx].Address,
	}
	wantQ, err := sim.quoteAtCapture(params)
	require.NoError(t, err)
	gotQ, err := fromLegacy.quoteAtCapture(params)
	require.NoError(t, err)
	require.Equal(t, wantQ.TokenAmountOut, gotQ.TokenAmountOut)

	// 2. New PoolSimulator (fresh AND post-UpdateBalance with extraFreshOutflow)
	//    -> unmodified legacyPoolSimulator decoder.
	agedRes, err := sim.calcAmountOut(params, sim.capturedAtMs+6_000)
	require.NoError(t, err)
	postSwap := sim.CloneState().(*PoolSimulator)
	postSwap.UpdateState(pool.UpdateStateParams{SwapInfo: agedRes.SwapInfo})
	require.False(t, postSwap.extraFreshOutflow[outIdx].IsZero())

	for _, tc := range []struct {
		name string
		src  *PoolSimulator
	}{
		{"fresh", sim},
		{"post-update-balance", postSwap},
	} {
		t.Run("new_to_legacy/"+tc.name, func(t *testing.T) {
			raw := encodeForcedArray(t, tc.src)
			var dst legacyPoolSimulator
			require.NoError(t, decodeForcedArray(raw, &dst))
			require.Equal(t, tc.src.Sim, dst.Sim)
			require.Equal(t, tc.src.staticExtra, dst.staticExtra)
			require.Equal(t, tc.src.state, dst.state)
			require.Equal(t, tc.src.capturedAtMs, dst.capturedAtMs)
			require.Equal(t, tc.src.blockTimeMs, dst.blockTimeMs)
			require.Equal(t, tc.src.maxSnapshotAgeMs, dst.maxSnapshotAgeMs)
			require.Equal(t, tc.src.noStaleCheck, dst.noStaleCheck)
		})
	}

	// 3. New -> New preserves custom buffer, initialBalances, and extraFreshOutflow.
	var roundTripped PoolSimulator
	require.NoError(t, decodeForcedArray(encodeForcedArray(t, postSwap), &roundTripped))
	require.Equal(t, postSwap.outputBalanceBufferBps, roundTripped.outputBalanceBufferBps)
	require.Equal(t, postSwap.initialBalances, roundTripped.initialBalances)
	require.Equal(t, postSwap.extraFreshOutflow, roundTripped.extraFreshOutflow)
	require.Equal(t, postSwap.state, roundTripped.state)
}

func TestSimulatorMsgpackRejectsMalformedAndSkipsUnknownFields(t *testing.T) {
	s, _, _ := makeOutputBoundState(t)
	sim, err := NewPoolSimulator(entityFrom(t, s))
	require.NoError(t, err)

	var fields map[string]msgpack.RawMessage
	require.NoError(t, decodeForcedArray(encodeForcedArray(t, sim), &fields))
	cloneFields := func() map[string]msgpack.RawMessage {
		out := make(map[string]msgpack.RawMessage, len(fields))
		maps.Copy(out, fields)
		return out
	}
	mutate := func(key string, val any) []byte {
		next := cloneFields()
		next[key] = encodeForcedArray(t, val)
		return encodeForcedArray(t, next)
	}
	missing := func(key string) []byte {
		next := cloneFields()
		delete(next, key)
		return encodeForcedArray(t, next)
	}

	// Build a frame with a duplicate key.
	var dupBuf bytes.Buffer
	dupEnc := msgpack.NewEncoder(&dupBuf)
	dupEnc.IncludeUnexported(true)
	dupEnc.SetForceAsArray(true)
	require.NoError(t, dupEnc.EncodeMapLen(len(fields)+1))
	keys := make([]string, 0, len(fields))
	for k := range fields {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		require.NoError(t, dupEnc.EncodeString(k))
		require.NoError(t, dupEnc.Encode(fields[k]))
	}
	require.NoError(t, dupEnc.EncodeString("capturedAtMs"))
	require.NoError(t, dupEnc.EncodeInt64(sim.capturedAtMs))

	for _, tc := range []struct {
		name string
		data []byte
	}{
		{"legacy array wrong len 6", encodeForcedArray(t, make([]any, 6))},
		{"legacy array wrong len 8", encodeForcedArray(t, make([]any, 8))},
		{"missing Info", missing("Info")},
		{"missing state", missing("state")},
		{"duplicate key", dupBuf.Bytes()},
		{"negative buffer", mutate("outputBalanceBufferBps", int64(-1))},
		{"buffer >= 10000", mutate("outputBalanceBufferBps", int64(bpsDenominator))},
		{"negative capturedAtMs", mutate("capturedAtMs", int64(-1))},
		{"unexpected scalar code", encodeForcedArray(t, "not-a-struct")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			target := sim.CloneState().(*PoolSimulator)
			before := encodeForcedArray(t, target)
			require.Error(t, decodeForcedArray(tc.data, target))
			require.Equal(t, before, encodeForcedArray(t, target), "failed decode must not mutate target")
		})
	}

	t.Run("direct nil rejected without mutating target", func(t *testing.T) {
		target := sim.CloneState().(*PoolSimulator)
		before := encodeForcedArray(t, target)
		dec := msgpack.NewDecoder(bytes.NewReader(encodeForcedArray(t, nil)))
		require.Error(t, target.DecodeMsgpack(dec))
		require.Equal(t, before, encodeForcedArray(t, target))
	})

	t.Run("unknown future map key is skipped", func(t *testing.T) {
		var dst PoolSimulator
		require.NoError(t, decodeForcedArray(mutate("futureField", []string{"v1", "v2"}), &dst))
		require.Equal(t, sim.state, dst.state)
		require.Equal(t, sim.outputBalanceBufferBps, dst.outputBalanceBufferBps)
	})
}
