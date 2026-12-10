package dexT1

import (
	"math/big"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestBuild_DetectsOldModule(t *testing.T) {
	t.Parallel()
	cs := bscChainState(t, bscPool(t, bscFixture0))
	f := NewChainStateFetch()
	f.config0, f.config1 = cs.ConfigWord0, cs.ConfigWord1
	f.timestamp = big.NewInt(cs.Timestamp)
	f.pex.SupplyToken0ExchangePrice = cs.SupplyExPrice0
	f.pex.BorrowToken0ExchangePrice = cs.BorrowExPrice0
	f.pex.SupplyToken1ExchangePrice = cs.SupplyExPrice1
	f.pex.BorrowToken1ExchangePrice = cs.BorrowExPrice1
	built, err := f.Build(new(big.Int))
	require.NoError(t, err)
	assert.True(t, built.OldModule)
}

// A failed liquidity sub-call leaves config0 = 0; Build must fail the pool closed instead of
// producing a ChainState that later divides by a zero exchange price.
func TestBuild_FailsClosedOnZeroConfig(t *testing.T) {
	t.Parallel()
	f := NewChainStateFetch()
	f.config1 = big.NewInt(1)
	f.pex.SupplyToken0ExchangePrice = big.NewInt(1)
	f.pex.BorrowToken0ExchangePrice = big.NewInt(1)
	f.pex.SupplyToken1ExchangePrice = big.NewInt(1)
	f.pex.BorrowToken1ExchangePrice = big.NewInt(1)
	f.timestamp = big.NewInt(1)
	// config0 left zero (failed read)
	_, err := f.Build(big.NewInt(3))
	require.Error(t, err, "zero config word must fail the refresh closed")
}
