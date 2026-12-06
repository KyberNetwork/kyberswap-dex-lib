package unipoolv3

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"testing"

	"github.com/holiman/uint256"
	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/unipool/v3/internal/unipoolv3/revert"
)

// recordedSwap is one swap of the source package's recorded transactions, on the state the earlier swaps of its
// transaction left.
type recordedSwap struct {
	at        string
	st        *State
	token0Out bool
	amountIn  uint256.Int
	now       uint64
}

// recordedSwaps are the swaps of the source package's swaps.jsonl and gas.jsonl, each transaction's swaps on the state
// its earlier ones left (SwapExactIn's), the swaps the pair refuses included.
func recordedSwaps(t *testing.T) (swaps []recordedSwap) {
	for _, file := range []string{"../../testdata/swaps.jsonl", "../../testdata/gas.jsonl"} {
		swaps = append(swaps, recordedSwapsIn(t, file)...)
	}
	return swaps
}

func recordedSwapsIn(t *testing.T, file string) (swaps []recordedSwap) {
	f, err := os.Open(file)
	require.NoError(t, err)
	defer f.Close()
	sc := bufio.NewScanner(f)
	sc.Buffer(nil, 1<<24)
	for sc.Scan() {
		var c struct {
			Name string
			Pool struct{ Extra string }
			Txs  []struct {
				Time  uint64
				Swaps []struct {
					Token0Out bool
					AmountIn  string
				}
			}
		}
		require.NoError(t, json.Unmarshal(sc.Bytes(), &c))
		var extra struct{ State *State }
		require.NoError(t, json.Unmarshal([]byte(c.Pool.Extra), &extra))
		for i, tx := range c.Txs {
			st := extra.State
			for j, s := range tx.Swaps {
				in := uint256.MustFromDecimal(s.AmountIn)
				now := max(tx.Time, st.ReadAt.Timestamp)
				swaps = append(swaps, recordedSwap{fmt.Sprintf("%s, transaction %d swap %d", c.Name, i, j), st, s.Token0Out,
					*in, now})
				if res, err := SwapExactIn(st, s.Token0Out, in, now); err == nil {
					st = &res.Post
				}
			}
		}
	}
	require.NoError(t, sc.Err())
	return swaps
}

// A swap counting its hinted path returns what the plain swap returns, whatever that count meets: the same output, fee,
// hint, work and state after, or the same refusal. When the count reverts or panics, the swap gives no hinted work, so
// no hint is sent and the gas is the unhinted path's; when the hinted plan finds another split, the hinted work is that
// of the swap run with the hint.
func TestSwapExactInCounted_HintedPathFaults(t *testing.T) {
	swaps := recordedSwaps(t)
	defer func() { hintFault = nil }()
	for _, fault := range []struct {
		name string
		do   func() hintStatus
	}{
		{"revert", func() hintStatus { revert.Throw(revert.Panic(revert.PanicOverflow)); return 0 }},
		{"panic", func() hintStatus { panic("a defect on the hinted path") }},
		{"other split", func() hintStatus { return hintSplitDiffers }},
	} {
		hintFault = fault.do
		hinted := 0
		for _, s := range swaps {
			at := fault.name + ": " + s.at
			plain, perr := SwapExactIn(s.st, s.token0Out, &s.amountIn, s.now)
			counted, cerr := SwapExactInCounted(s.st, s.token0Out, &s.amountIn, s.now, 2)
			require.Equal(t, perr, cerr, at)
			if perr != nil {
				continue
			}
			require.Equal(t, plain.AmountOut, counted.AmountOut, at)
			require.Equal(t, plain.Fee, counted.Fee, at)
			require.Equal(t, plain.KStar, counted.KStar, at)
			require.Equal(t, plain.Work, counted.Work, at)
			a, err := json.Marshal(&plain.Post)
			require.NoError(t, err, at)
			b, err := json.Marshal(&counted.Post)
			require.NoError(t, err, at)
			require.JSONEq(t, string(a), string(b), at)
			if plain.KStar < 2 {
				require.False(t, counted.HintCounted, at)
				continue
			}
			hinted++
			if fault.name != "other split" {
				require.False(t, counted.HintCounted, at)
				continue
			}
			whole, err := SwapExactInHint(s.st, s.token0Out, &s.amountIn, s.now, plain.KStar)
			require.NoError(t, err, at)
			require.True(t, counted.HintCounted, at)
			require.Equal(t, whole.Work, counted.HintWork, at)
		}
		require.Positive(t, hinted, "%s: no recorded swap reaches the hinted count", fault.name)
		t.Logf("%s: %d swaps, %d reach the hinted count", fault.name, len(swaps), hinted)
	}
}

// Counted in the swap itself, the hinted path's work is that of the swap run with the hint, on every recorded swap.
func TestSwapExactInCounted_HintWork(t *testing.T) {
	hinted, swaps := 0, recordedSwaps(t)
	defer func() { t.Logf("%d swaps, %d reach the hinted count", len(swaps), hinted) }()
	for _, s := range swaps {
		counted, err := SwapExactInCounted(s.st, s.token0Out, &s.amountIn, s.now, 2)
		if err != nil || counted.KStar < 2 {
			continue
		}
		hinted++
		whole, err := SwapExactInHint(s.st, s.token0Out, &s.amountIn, s.now, counted.KStar)
		require.NoError(t, err, s.at)
		require.True(t, counted.HintCounted, s.at)
		require.Equal(t, whole.Work, counted.HintWork, s.at)
		require.Equal(t, whole.AmountOut, counted.AmountOut, s.at)
	}
	require.Positive(t, hinted)
}
