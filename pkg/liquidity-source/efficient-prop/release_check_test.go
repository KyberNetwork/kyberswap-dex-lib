package efficientprop

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/valueobject"
)

// TestReleaseCheckGasClassesMeasured enforces that all production chains' class gas figures have been measured on the
// deployed front builds and that no pre-measurement placeholder markers remain before opening a release PR.
//
// Run during release verification with:
//
//	RELEASE_CHECK=1 GOFLAGS=-mod=mod GOPROXY=off go test -v -run TestReleaseCheck ./pkg/liquidity-source/efficient-prop/...
func TestReleaseCheckGasClassesMeasured(t *testing.T) {
	if os.Getenv("RELEASE_CHECK") != "1" {
		t.Skip("set RELEASE_CHECK=1 to enforce measured gas classes before release")
	}

	chains := []struct {
		name    string
		chainID valueobject.ChainID
		builder bool
	}{
		{"Ethereum", valueobject.ChainIDEthereum, true},
		{"Base", valueobject.ChainIDBase, false},
		{"BNB Chain", valueobject.ChainIDBSC, true},
		{"Arbitrum One", valueobject.ChainIDArbitrumOne, false},
		{"Robinhood Chain", valueobject.ChainIDRobinhood, false},
	}

	for _, ch := range chains {
		cur, hasCur := classGasByChainVersion[classGasKey{chainID: ch.chainID, poolCodeVersion: poolCodeVersionCurrent}]
		require.True(t, hasCur, "release blocker: classGasByChainVersion missing %s (chain %d, poolCodeVersion %d)",
			ch.name, ch.chainID, poolCodeVersionCurrent)

		for _, c := range []struct {
			name string
			gas  int64
		}{
			{"hookBaseIn", cur.hookBaseIn},
			{"hookQuoteIn", cur.hookQuoteIn},
			{"pastBaseIn", cur.pastBaseIn},
			{"pastQuoteIn", cur.pastQuoteIn},
		} {
			assert.Positive(t, c.gas, "release blocker: %s %s is unmeasured (%d)", ch.name, c.name, c.gas)
		}

		for _, past := range []bool{false, true} {
			baseIn, quoteIn, ok := gasOfClass(ch.chainID, poolCodeVersionCurrent, ch.builder, past)
			assert.True(t, ok, "release blocker: gasOfClass(chain=%s, ver=%d, builder=%v, past=%v) is unmeasured",
				ch.name, poolCodeVersionCurrent, ch.builder, past)
			assert.Positive(t, baseIn, "release blocker: gasOfClass(chain=%s, ver=%d, builder=%v, past=%v) baseIn <= 0",
				ch.name, poolCodeVersionCurrent, ch.builder, past)
			assert.Positive(t, quoteIn, "release blocker: gasOfClass(chain=%s, ver=%d, builder=%v, past=%v) quoteIn <= 0",
				ch.name, poolCodeVersionCurrent, ch.builder, past)

			_, _, mismatchOK := gasOfClass(ch.chainID, poolCodeVersionCurrent, !ch.builder, past)
			assert.False(t, mismatchOK, "build-kind mismatch on %s must fail closed", ch.name)

			for _, unknown := range []uint32{0, poolCodeVersionCurrent + 1, 999} {
				_, _, uok := gasOfClass(ch.chainID, unknown, ch.builder, past)
				assert.False(t, uok, "unknown poolCodeVersion=%d on %s must fail closed", unknown, ch.name)
			}
		}
	}
	assert.Positive(t, gasFeeDoor, "release blocker: gasFeeDoor is unmeasured (%d)", gasFeeDoor)

	entries, err := os.ReadDir(".")
	require.NoError(t, err)
	for _, e := range entries {
		name := e.Name()
		if e.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		raw, err := os.ReadFile(filepath.Join(".", name))
		require.NoError(t, err)
		text := string(raw)
		assert.NotContains(t, text, "MEASURE:", "release blocker: %s still contains a MEASURE: placeholder marker", name)
		assert.NotContains(t, text, "NOT YET MEASURED", "release blocker: %s still contains a NOT YET MEASURED marker", name)
	}
}
