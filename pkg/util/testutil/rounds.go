package testutil

import (
	"testing"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/israce"
)

// reducedDiv is how much Rounds cuts a randomized test's round count under the race detector or -short.
const reducedDiv = 20

// Rounds returns full, the round count of a randomized test, or full/20 (at least 1) when the race detector
// is on or -short is set: the race detector slows such tests by 10x or more, and the CI runs every package
// with it at once. Every round still checks all it checks in a full run; only the number of random cases
// falls.
func Rounds(full int) int {
	return rounds(full, israce.Enabled || testing.Short())
}

func rounds(full int, reduced bool) int {
	if !reduced || full <= 0 {
		return full
	}
	return max(1, full/reducedDiv)
}
