package arenabc

import (
	"math/big"
	"testing"

	"github.com/goccy/go-json"
	"github.com/holiman/uint256"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// During a rolling deploy the previous release builds routes quoted by this one, and it reads tI into a *big.Int.
func TestSwapInfoReadableByPreviousRelease(t *testing.T) {
	t.Parallel()
	info := &SwapInfo{TokenManager: "0x1", IsBuy: true, TokenId: uint256.NewInt(12), SwapAmount: uint256.NewInt(34),
		MinScaledTokenAmountOut: 5, MaxScaledTokenAmountOut: 6}
	// as the route holds it: behind an interface
	b, err := json.Marshal(map[string]any{"extra": info})
	require.NoError(t, err)
	assert.JSONEq(t, `{"extra":{"tM":"0x1","iB":true,"tI":12,"sA":"34","miSA":5,"maSA":6}}`, string(b))

	var previous struct {
		Extra struct {
			TokenId    *big.Int     `json:"tI"`
			SwapAmount *uint256.Int `json:"sA"`
		}
	}
	require.NoError(t, json.Unmarshal(b, &previous))
	assert.Equal(t, "12", previous.Extra.TokenId.String())

	var back struct{ Extra SwapInfo }
	require.NoError(t, json.Unmarshal(b, &back))
	assert.Equal(t, *info, back.Extra)
}
