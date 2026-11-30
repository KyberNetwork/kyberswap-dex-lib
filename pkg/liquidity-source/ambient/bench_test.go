package ambient

import (
	"testing"

	"github.com/goccy/go-json"
	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	bignum "github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/bignumber"
)

func BenchmarkCalcAmountOut(b *testing.B) {
	var ep entity.Pool
	require.NoError(b, json.Unmarshal([]byte(pepePepePoolJSON), &ep))
	sim, err := NewPoolSimulator(ep)
	require.NoError(b, err)
	tokens := sim.GetTokens()
	p := calcParams(tokens[0], tokens[1], bignum.NewBig10("1000000000000000000")) // crosses ticks

	for b.Loop() {
		if _, err := sim.CalcAmountOut(p); err != nil {
			b.Fatal(err)
		}
	}
}
