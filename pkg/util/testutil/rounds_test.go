package testutil

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/israce"
)

func TestRounds(t *testing.T) {
	t.Parallel()
	for _, c := range []struct{ full, reduced int }{
		{0, 0}, {-3, -3}, {1, 1}, {19, 1}, {20, 1}, {21, 1}, {40, 2}, {1500, 75}, {3000, 150},
	} {
		require.Equal(t, c.full, rounds(c.full, false), "full %d off", c.full)
		require.Equal(t, c.reduced, rounds(c.full, true), "full %d reduced", c.full)
	}
	want := 3000
	if israce.Enabled || testing.Short() {
		want = 150
	}
	require.Equal(t, want, Rounds(3000))
}
