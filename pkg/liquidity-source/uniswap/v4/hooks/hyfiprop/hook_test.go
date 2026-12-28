package hyfiprop

import (
	"os"
	"testing"
	"time"

	"github.com/goccy/go-json"
	"github.com/holiman/uint256"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	uniswapv4 "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/uniswap/v4"
)

// testdata/sequences.json: an anvil fork of Base against the HyFi contract 0x3faB..., with injected
// multi-tick books on USDC/cbBTC and ETH/USDC. Each step is a real swapExactInDirect (equal to
// quoteExactInDirect with ignoreStalenessFee); an empty out means it reverted. progress is
// expectedProgress() after the last step.
type sequence struct {
	Name     string          `json:"name"`
	Hx       json.RawMessage `json:"hx"`
	Progress uint256.Int     `json:"progress"`
	Steps    []struct {
		ZeroForOne bool   `json:"zeroForOne"`
		In         string `json:"in"`
		Out        string `json:"out"`
	} `json:"steps"`
}

func loadSequences(t testing.TB) []sequence {
	t.Helper()
	raw, err := os.ReadFile("testdata/sequences.json")
	require.NoError(t, err)
	var seqs []sequence
	require.NoError(t, json.Unmarshal(raw, &seqs))
	return seqs
}

func newHook(t testing.TB, hx []byte, staleCheck bool) *Hook {
	t.Helper()
	h, ok := uniswapv4.GetHook(HookAddresses[1], &uniswapv4.HookParam{HookExtra: hx, StaleCheck: staleCheck})
	require.True(t, ok)
	return h.(*Hook)
}

func exactIn(h *Hook, zeroForOne bool, amount string) (*uniswapv4.BeforeSwapResult, error) {
	return h.BeforeSwap(&uniswapv4.BeforeSwapParams{CalcOut: true, ZeroForOne: zeroForOne,
		AmountSpecified: uint256.MustFromDecimal(amount)})
}

func TestBeforeSwap_MatchesChainSwaps(t *testing.T) {
	t.Parallel()
	for _, seq := range loadSequences(t) {
		h := newHook(t, seq.Hx, false)
		for i, step := range seq.Steps {
			res, err := exactIn(h, step.ZeroForOne, step.In)
			if step.Out == "" {
				require.Error(t, err, "%s step %d", seq.Name, i)
				continue
			}
			require.NoError(t, err, "%s step %d", seq.Name, i)
			var out uint256.Int
			assert.Equal(t, step.Out, out.Neg(res.DeltaUnspecified).Dec(), "%s step %d", seq.Name, i)
			h.UpdateBalance(res.SwapInfo)
		}
		assert.Equal(t, seq.Progress.Dec(), h.Progress.Dec(), seq.Name)
	}
}

func TestBeforeSwap_CalcIn(t *testing.T) {
	t.Parallel()
	seq := loadSequences(t)[0]
	h := newHook(t, seq.Hx, false)
	res, err := exactIn(h, true, "250000000")
	require.NoError(t, err)
	var out uint256.Int
	out.Neg(res.DeltaUnspecified)
	back, err := h.BeforeSwap(&uniswapv4.BeforeSwapParams{ZeroForOne: true, AmountSpecified: &out})
	require.NoError(t, err)
	got, err := exactIn(h, true, back.DeltaUnspecified.Dec())
	require.NoError(t, err)
	assert.False(t, got.DeltaUnspecified.Neg(got.DeltaUnspecified).Lt(&out))
	assert.True(t, back.DeltaUnspecified.Cmp(uint256.NewInt(250000000)) <= 0)
}

// The contract reverts an expired book, and the staleness fee is never charged in the quote: an old
// but live book quotes the same as a fresh one. Indexing (StaleCheck=false) ignores age.
func TestBeforeSwap_StaleCheck(t *testing.T) {
	t.Parallel()
	seq := loadSequences(t)[0]
	const amount = "1000000"
	quote := func(age int64, expireAfter, feePerSecond uint64, staleCheck bool) (string, error) {
		h := newHook(t, seq.Hx, staleCheck)
		h.Cfg.ExpireAfter, h.Cfg.FeePerSecond = expireAfter, feePerSecond
		var mask, ts uint256.Int
		mask.Lsh(uint256.NewInt(0xFFFFFFFF), tsShift)
		h.Tip.And(&h.Tip, mask.Not(&mask))
		h.Tip.Or(&h.Tip, ts.Lsh(ts.SetUint64(uint64(time.Now().Unix()-age)), tsShift))
		res, err := exactIn(h, true, amount)
		if err != nil {
			return "", err
		}
		return res.DeltaUnspecified.Neg(res.DeltaUnspecified).Dec(), nil
	}
	fresh, err := quote(0, 250, 100, true)
	require.NoError(t, err)
	old, err := quote(200, 250, 100, true)
	require.NoError(t, err)
	assert.Equal(t, fresh, old)
	_, err = quote(300, 250, 0, true)
	assert.ErrorIs(t, err, ErrBookExpired)
	_, err = quote(20000, 0, 100, true) // fee at 100%: BookTooStale
	assert.ErrorIs(t, err, ErrBookExpired)
	_, err = quote(20000, 0, 0, true)
	assert.NoError(t, err)
	_, err = quote(300, 250, 0, false)
	assert.NoError(t, err)
}
