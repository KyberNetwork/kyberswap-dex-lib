package lunarbase

import (
	"math/big"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/testutil"
)

// CalcOut quotes natively and rebuilds the fee, which native results drop, from the post-swap reserves.
func CalcOut(sim pool.IPoolSim, p testutil.CalcAmountOutParams) (*testutil.CalcAmountOutResult, error) {
	res, err := testutil.CalcAmountOutNative(sim, p.TokenAmountIn, p.TokenOut, nil)
	if err != nil {
		return nil, err
	}
	i := sim.(*PoolSimulator).GetTokenIndex(p.TokenOut)
	next := res.SwapInfo.(SwapInfo).nextReserves[i]
	fee := new(big.Int).Sub(sim.(*PoolSimulator).reserves[i].ToBig(), next.ToBig())
	res.Fee.Amount = fee.Sub(fee, res.TokenAmountOut.Amount)
	return res, nil
}

func UpdateBal(sim pool.IPoolSim, p testutil.UpdateBalanceParams) {
	testutil.LegacySim{IPoolSim: sim}.UpdateBalance(p)
}

func ReservesBig(sim pool.IPoolSim) []*big.Int {
	return testutil.LegacySim{IPoolSim: sim}.GetReserves()
}
