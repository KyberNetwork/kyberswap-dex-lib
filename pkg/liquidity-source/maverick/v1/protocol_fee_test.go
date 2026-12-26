package maverickv1

import (
	"math/big"
	"strings"
	"testing"

	"github.com/goccy/go-json"
	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/big256"
)

// TestProtocolFeeLeavesTenPowAlone: a quote on a pool with a protocol fee must not write to big256.TenPow(15),
// which every package shares; it once did, so each such quote changed the next ones and every other user of 1e15.
func TestProtocolFeeLeavesTenPowAlone(t *testing.T) {
	ep := rawPool
	var extra map[string]any
	dec := json.NewDecoder(strings.NewReader(ep.Extra))
	dec.UseNumber()
	require.NoError(t, dec.Decode(&extra))
	extra["protocFeeRatio"] = json.Number("200000000000000000")
	b, err := json.Marshal(extra)
	require.NoError(t, err)
	ep.Extra = string(b)
	p, err := NewPoolSimulator(ep)
	require.NoError(t, err)
	param := pool.CalcAmountOutParams{TokenAmountIn: pool.TokenAmount{Token: p.Info.Tokens[0],
		Amount: big.NewInt(100100100100100100)}, TokenOut: p.Info.Tokens[1]}
	first, err := p.CalcAmountOut(param)
	require.NoError(t, err)
	second, err := p.CalcAmountOut(param)
	require.NoError(t, err)
	require.Equal(t, first.TokenAmountOut.Amount.String(), second.TokenAmountOut.Amount.String())
	require.Equal(t, "1000000000000000", big256.TenPow(15).Dec())
}
