package unieth

import (
	"testing"

	"github.com/holiman/uint256"
	"github.com/stretchr/testify/assert"

	poolpkg "github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
)

// Only WETH -> uniETH mints; a pair with one right token must not be quoted.
func TestPoolSimulator_CalcAmtOut_WrongPair(t *testing.T) {
	t.Parallel()
	s := &PoolSimulator{
		Sim:            poolpkg.Sim{Info: poolpkg.SimInfo{Tokens: []string{WETH, UNIETH}}},
		totalSupply:    uint256.NewInt(1),
		currentReserve: uint256.NewInt(1),
	}
	for _, pair := range [][2]string{{WETH, WETH}, {UNIETH, UNIETH}, {UNIETH, WETH}} {
		_, err := s.CalcAmtOut(poolpkg.CalcAmtOutParams{
			TokenAmountIn: poolpkg.TokenAmt{Token: pair[0], Amount: *uint256.NewInt(1)},
			TokenOut:      pair[1],
		})
		assert.ErrorIs(t, err, ErrUnsupportedSwap, pair)
	}
}
