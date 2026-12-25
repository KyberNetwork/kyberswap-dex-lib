package skypsm

import (
	"testing"

	"github.com/KyberNetwork/blockchain-toolkit/number"
	"github.com/holiman/uint256"
	"github.com/stretchr/testify/assert"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/big256"
)

// An amount that overflows the conversion must error, not dereference the nil quote.
func TestPoolSimulator_getSwapQuote_Overflow(t *testing.T) {
	t.Parallel()
	p := &PoolSimulator{
		usdcPrecision: big256.TenPow(6),
		usdsPrecision: big256.TenPow(18),
		balances:      []*uint256.Int{uint256.NewInt(1), uint256.NewInt(1), uint256.NewInt(1)},
	}
	_, err := p.getSwapQuote(0, 1, new(uint256.Int).SetAllOne(), false)
	assert.ErrorIs(t, err, number.ErrOverflow)
}
