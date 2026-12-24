package testutil

import (
	"math/big"

	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
)

// LegacySim presents a native IPoolSim to the big.Int test helpers (TestCalcAmountOut, TestCalcAmountIn,
// TestCloneState, ...), so a port to uint256 keeps its tests and their expected values.
type LegacySim struct{ pool.IPoolSim }

var (
	_ pool.IPoolSimulator         = LegacySim{}
	_ pool.IPoolExactOutSimulator = LegacySim{}
)

func (l LegacySim) CalcAmountOut(p pool.CalcAmountOutParams) (*pool.CalcAmountOutResult, error) {
	if p.Limit != nil {
		panic("LegacySim: quote with a swap limit through CalcAmtOut")
	}
	return CalcAmountOutNative(l.IPoolSim, p.TokenAmountIn, p.TokenOut, nil)
}

func (l LegacySim) CalcAmountIn(p pool.CalcAmountInParams) (*pool.CalcAmountInResult, error) {
	if p.Limit != nil {
		panic("LegacySim: quote with a swap limit through CalcAmtIn")
	}
	return CalcAmountInNative(l.IPoolSim, p)
}

// CloneState returns nil when the simulator has none, not a wrapper of nil.
func (l LegacySim) CloneState() pool.IPoolSimulator {
	if c := l.IPoolSim.CloneState(); c != nil {
		return LegacySim{c}
	}
	return nil
}

func (l LegacySim) UpdateBalance(p pool.UpdateBalanceParams) {
	if p.SwapLimitBig != nil {
		panic("LegacySim: update with a swap limit through UpdateState")
	}
	amt := func(t pool.TokenAmount) pool.TokenAmt {
		return pool.TokenAmt{Token: t.Token, Amount: *uint256.MustFromBig(t.Amount)}
	}
	l.UpdateState(pool.UpdateStateParams{TokenAmountIn: amt(p.TokenAmountIn), TokenAmountOut: amt(p.TokenAmountOut),
		SwapInfo: p.SwapInfo})
}

func (l LegacySim) GetReserves() []*big.Int {
	reserves := l.IPoolSim.GetReserves()
	out := make([]*big.Int, len(reserves))
	for i := range reserves {
		out[i] = reserves[i].ToBig()
	}
	return out
}

func (l LegacySim) CalculateLimit() map[string]*big.Int {
	limits := l.CalcLimit()
	out := make(map[string]*big.Int, len(limits))
	for k, v := range limits {
		out[k] = v.ToBig()
	}
	return out
}
