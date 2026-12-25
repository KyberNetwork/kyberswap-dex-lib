package nadfun

import (
	"testing"

	"github.com/holiman/uint256"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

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

// State of token 0xd5eb900414bf4a272e86a90fed1b82f8f79c7777 on Monad. The target is a floor on the virtual token
// reserve: the chain fills virtual-target (793.1e24) and locks the curve, though the real reserve ends below target.
func TestPoolSimulator_TargetIsOnVirtualReserve(t *testing.T) {
	t.Parallel()
	vn, vt := big256.New("180000000000000000000000"), big256.New("1073000191000000000000000000")
	sim := &PoolSimulator{
		Sim:                pool.Sim{Info: pool.SimInfo{Tokens: []string{"mon", "token"}}},
		virtualNative:      vn,
		virtualToken:       vt,
		realNativeReserves: new(uint256.Int),
		realTokenReserves:  big256.New("1000000000000000000000000000"),
		targetToken:        big256.New("279900191000000000000000000"),
		k:                  new(uint256.Int).Mul(vn, vt),
		protocolFee:        uint256.NewInt(10000),
	}
	quote := func(amountOut string) (*pool.CalcAmtInResult, error) {
		return sim.CalcAmtIn(pool.CalcAmtInParams{
			TokenAmountOut: pool.TokenAmt{Token: "token", Amount: *big256.New(amountOut)}, TokenIn: "mon"})
	}

	res, err := quote("793100000000000000000000000")
	require.NoError(t, err)
	assert.True(t, res.SwapInfo.(*SwapInfo).IsLocked)

	_, err = quote("793100000000000000000000001")
	assert.ErrorIs(t, err, ErrTargetExceeded)

	// 372000 MON fills 720.7e24 on chain, past real-target
	out, err := sim.CalcAmtOut(pool.CalcAmtOutParams{
		TokenAmountIn: pool.TokenAmt{Token: "mon", Amount: *big256.New("372000000000000000000000")},
		TokenOut:      "token",
	})
	require.NoError(t, err)
	assert.Equal(t, "720734862372291529875246224", out.TokenAmountOut.Amount.Dec())
}
