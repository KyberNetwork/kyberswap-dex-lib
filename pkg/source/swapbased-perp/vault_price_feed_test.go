package swapbasedperp

import (
	"testing"

	"github.com/KyberNetwork/int256"
	"github.com/holiman/uint256"
	"github.com/stretchr/testify/assert"
)

// VaultPriceFeed.getPrimaryPrice takes the min or max of rounds N, N-1, ..., and reverts on a missing one.
func TestGetPrimaryPrice_SampleRounds(t *testing.T) {
	t.Parallel()
	feed := &PriceFeed{RoundID: uint256.NewInt(10), Answer: int256.NewInt(200), Answers: map[string]*int256.Int{
		"9": int256.NewInt(300), "8": int256.NewInt(100),
	}}
	pf := &VaultPriceFeed{
		PriceFeeds:       map[string]*PriceFeed{"t": feed},
		PriceDecimals:    map[string]*uint256.Int{"t": uint256.NewInt(30)},
		PriceSampleSpace: uint256.NewInt(3),
	}
	for maximise, want := range map[bool]uint64{true: 300, false: 100} {
		price, err := pf.getPrimaryPrice("t", maximise)
		assert.NoError(t, err)
		assert.Equal(t, uint256.NewInt(want), price)
	}

	delete(feed.Answers, "8")
	_, err := pf.getPrimaryPrice("t", true)
	assert.ErrorIs(t, err, ErrVaultPriceFeedInvalidPrice)
}
