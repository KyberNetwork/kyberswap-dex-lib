package solidlyv2

import (
	"math/big"

	velodromev2 "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/velodrome-v2"

	"github.com/holiman/uint256"

	poolpkg "github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/testutil"
)

// big.Int forms of the native methods for the tests written against them. The native results carry no fee, so it is
// read back from the SwapInfo.

func (p *PoolSimulator) CalcAmountOut(params poolpkg.CalcAmountOutParams) (*poolpkg.CalcAmountOutResult, error) {
	res, err := testutil.LegacySim{IPoolSim: p}.CalcAmountOut(params)
	if err == nil {
		res.Fee = &poolpkg.TokenAmount{Token: params.TokenAmountIn.Token, Amount: bigFee(res.SwapInfo)}
	}
	return res, err
}

func (p *PoolSimulator) CalcAmountIn(params poolpkg.CalcAmountInParams) (*poolpkg.CalcAmountInResult, error) {
	res, err := testutil.LegacySim{IPoolSim: p}.CalcAmountIn(params)
	if err == nil {
		res.Fee = &poolpkg.TokenAmount{Token: params.TokenAmountOut.Token, Amount: bigFee(res.SwapInfo)}
	}
	return res, err
}

func (p *PoolSimulator) UpdateBalance(params poolpkg.UpdateBalanceParams) {
	testutil.LegacySim{IPoolSim: p}.UpdateBalance(params)
}

// bigFee returns the zero value of big.Int for a zero fee, which assert.Equal tells apart from other zeros.
func bigFee(swapInfo any) *big.Int {
	if fee := feeOf(swapInfo); !fee.IsZero() {
		return fee.ToBig()
	}
	return new(big.Int)
}

func feeOf(swapInfo any) *uint256.Int {
	if info, ok := swapInfo.(velodromev2.SwapInfo); ok {
		return &info.Fee
	}
	return new(uint256.Int)
}
