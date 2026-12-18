package everlongflamm

import (
	"os"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
)

// TestReleaseCheckGasTablesComplete enforces that no hook family remains pending measurement (gasNotMeasured / <= 0)
// before opening a release PR.
//
// Run during release verification with:
//
//	RELEASE_CHECK=1 GOFLAGS=-mod=mod GOPROXY=off go test -v -run TestReleaseCheck ./pkg/liquidity-source/everlong/...
func TestReleaseCheckGasTablesComplete(t *testing.T) {
	if os.Getenv("RELEASE_CHECK") != "1" {
		t.Skip("set RELEASE_CHECK=1 to enforce measured gas tables before release")
	}

	for _, f := range pendingFamilies {
		assert.Failf(t, "pending hook family",
			"release blocker: hook family %s (%s) is still in pendingFamilies", f.Name, f.CodeHash)
	}
	assert.Empty(t, pendingCells, "release blocker: pendingCells still contains %d unmeasured cells", len(pendingCells))
	assert.Empty(t, pendingSecondFills,
		"release blocker: pendingSecondFills still contains %d unmeasured second-fill charges", len(pendingSecondFills))

	for _, c := range pendingCells {
		assert.Positive(t, c.gas, "release blocker: pending cell unmeasured: %+v", c)
	}
	for _, s := range pendingSecondFills {
		assert.Positive(t, s.gas, "release blocker: pending second-fill unmeasured: %+v", s)
	}

	assert.NotEmpty(t, gasCells, "release blocker: gasCells must not be empty")
	assert.NotEmpty(t, gasSecondFills, "release blocker: gasSecondFills must not be empty")
	for _, c := range gasCells {
		assert.Positive(t, c.gas, "release blocker: gasCells entry has non-positive gas: %+v", c)
	}
	for _, s := range gasSecondFills {
		assert.Positive(t, s.gas, "release blocker: gasSecondFills entry has non-positive gas: %+v", s)
	}
	for _, f := range gasFamilies {
		hasCell, hasSecond := false, false
		for _, c := range gasCells {
			if c.gas > 0 && strings.EqualFold(c.family, f.CodeHash) {
				hasCell = true
				break
			}
		}
		for _, s := range gasSecondFills {
			if s.gas > 0 && strings.EqualFold(s.family, f.CodeHash) {
				hasSecond = true
				break
			}
		}
		assert.True(t, hasCell, "release blocker: gasFamilies entry %s (%s) has no measured gasCells", f.Name, f.CodeHash)
		assert.True(t, hasSecond, "release blocker: gasFamilies entry %s (%s) has no measured gasSecondFills", f.Name, f.CodeHash)
	}
}
