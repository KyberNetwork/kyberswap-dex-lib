package efficientprop

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestReleaseCheckGasClassesMeasured enforces that all eight class gas figures have been measured on the deployed
// front builds and that no pre-measurement placeholder markers remain before opening a release PR.
//
// Run during release verification with:
//
//	RELEASE_CHECK=1 GOFLAGS=-mod=mod GOPROXY=off go test -v -run TestReleaseCheck ./pkg/liquidity-source/efficient-prop/...
func TestReleaseCheckGasClassesMeasured(t *testing.T) {
	if os.Getenv("RELEASE_CHECK") != "1" {
		t.Skip("set RELEASE_CHECK=1 to enforce measured gas classes before release")
	}

	classes := []struct {
		name string
		gas  int64
	}{
		{"gasStorageHookBaseIn", gasStorageHookBaseIn},
		{"gasStorageHookQuoteIn", gasStorageHookQuoteIn},
		{"gasStoragePastBaseIn", gasStoragePastBaseIn},
		{"gasStoragePastQuoteIn", gasStoragePastQuoteIn},
		{"gasBuilderHookBaseIn", gasBuilderHookBaseIn},
		{"gasBuilderHookQuoteIn", gasBuilderHookQuoteIn},
		{"gasBuilderPastBaseIn", gasBuilderPastBaseIn},
		{"gasBuilderPastQuoteIn", gasBuilderPastQuoteIn},
		{"gasFeeDoor", gasFeeDoor},
	}
	for _, c := range classes {
		assert.Positive(t, c.gas, "release blocker: %s is unmeasured (%d)", c.name, c.gas)
	}

	for _, builder := range []bool{false, true} {
		for _, past := range []bool{false, true} {
			baseIn, quoteIn, ok := gasOfClass(builder, past)
			assert.True(t, ok, "release blocker: gasOfClass(builder=%v, past=%v) is unmeasured", builder, past)
			assert.Positive(t, baseIn, "release blocker: gasOfClass(builder=%v, past=%v) baseIn <= 0", builder, past)
			assert.Positive(t, quoteIn, "release blocker: gasOfClass(builder=%v, past=%v) quoteIn <= 0", builder, past)
		}
	}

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
