package maverickv1

import (
	"math/big"
	"strings"
	"testing"

	"github.com/goccy/go-json"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/big256"
)

// A quote on a pool with a protocol fee must not write to big256.TenPow(15), which every package shares: that
// changes the reserves the next swaps leave in the bins and every other use of 10^15.
func TestProtocolFeeLeavesTenPowAlone(t *testing.T) {
	t.Cleanup(func() { big256.TenPow(15).SetUint64(1e15) }) // a failure must not reach the other tests
	ep := rawPool
	var extra map[string]any
	dec := json.NewDecoder(strings.NewReader(ep.Extra))
	dec.UseNumber()
	require.NoError(t, dec.Decode(&extra))
	extra["protocFeeRatio"] = json.Number("100") // 10% of the fee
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
	assert.Equal(t, first.TokenAmountOut.Amount.String(), second.TokenAmountOut.Amount.String())
	assert.Equal(t, first.SwapInfo, second.SwapInfo)
	assert.Equal(t, "1000000000000000", big256.TenPow(15).Dec())
}
