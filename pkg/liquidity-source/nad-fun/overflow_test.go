package nadfun

import (
	"testing"

	"github.com/holiman/uint256"
	"github.com/stretchr/testify/assert"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/big256"
)

// A buy past the real reserve used to wrap the remaining reserve and pass the target check.
func TestPoolSimulator_HugeAmountErrors(t *testing.T) {
	t.Parallel()
	vn, vt := big256.New("90000000000000000000000"), big256.New("1073000000000000000000000000")
	sim := &PoolSimulator{
		Sim:                pool.Sim{Info: pool.SimInfo{Tokens: []string{"mon", "token"}}},
		virtualNative:      vn,
		virtualToken:       vt,
		realNativeReserves: new(uint256.Int),
		realTokenReserves:  big256.New("793100000000000000000000000"),
		targetToken:        big256.New("279900000000000000000000000"),
		k:                  new(uint256.Int).Mul(vn, vt),
		protocolFee:        uint256.NewInt(10000),
	}

	_, err := sim.CalcAmtOut(pool.CalcAmtOutParams{
		TokenAmountIn: pool.TokenAmt{Token: "mon", Amount: *big256.New("1000000000000000000000000000")},
		TokenOut:      "token",
	})
	assert.ErrorIs(t, err, ErrTargetExceeded)

	_, err = sim.CalcAmtIn(pool.CalcAmtInParams{
		TokenAmountOut: pool.TokenAmt{Token: "token", Amount: *big256.New("900000000000000000000000000")},
		TokenIn:        "mon",
	})
	assert.ErrorIs(t, err, ErrTargetExceeded)
}
