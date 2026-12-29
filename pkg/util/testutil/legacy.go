package testutil

import (
	"math/big"
	"slices"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
)

type (
	CalcAmountOutParams struct {
		TokenAmountIn pool.TokenAmount
		TokenOut      string
		Limit         pool.SwapLimit
	}
	CalcAmountInParams struct {
		TokenAmountOut pool.TokenAmount
		TokenIn        string
		Limit          pool.SwapLimit
	}
	UpdateBalanceParams struct {
		TokenAmountIn  pool.TokenAmount
		TokenAmountOut pool.TokenAmount
		Fee            pool.TokenAmount
		SwapInfo       any
		SwapLimit      pool.SwapLimit
	}
	CalcAmountOutResult struct {
		TokenAmountOut         *pool.TokenAmount
		Fee                    *pool.TokenAmount
		RemainingTokenAmountIn *pool.TokenAmount
		Gas                    int64
		SwapInfo               any
	}

	CalcAmountInResult struct {
		TokenAmountIn           *pool.TokenAmount
		RemainingTokenAmountOut *pool.TokenAmount
		Fee                     *pool.TokenAmount
		Gas                     int64
		SwapInfo                any
	}
)

// LegacyPoolSim is a simulator in big.Int amounts, as the tests' expected values are. LegacySim gives it for an
// IPoolSim.
type LegacyPoolSim interface {
	CalcAmountOut(params CalcAmountOutParams) (*CalcAmountOutResult, error)
	CloneState() LegacyPoolSim
	UpdateBalance(params UpdateBalanceParams)
	CanSwapTo(address string) []string
	CanSwapFrom(address string) []string
	GetTokens() []string
	GetReserves() []*big.Int
	GetTokenIndex(address string) int
	CalculateLimit() map[string]*big.Int
}

// LegacySim presents an IPoolSim to the big.Int test helpers (TestCalcAmountOut, TestCalcAmountIn,
// TestCloneState, ...), so a port to uint256 keeps its tests and their expected values.
type LegacySim struct{ pool.IPoolSim }

var _ LegacyPoolSim = LegacySim{}

func (l LegacySim) CalcAmountOut(p CalcAmountOutParams) (*CalcAmountOutResult, error) {
	return CalcAmountOutNative(l.IPoolSim, p.TokenAmountIn, p.TokenOut, p.Limit)
}

func (l LegacySim) CalcAmountIn(p CalcAmountInParams) (*CalcAmountInResult, error) {
	return CalcAmountInNative(l.IPoolSim, p)
}

// CloneState returns nil when the simulator has none, not a wrapper of nil.
func (l LegacySim) CloneState() LegacyPoolSim {
	if c := l.IPoolSim.CloneState(); c != nil {
		return LegacySim{c}
	}
	return nil
}

func (l LegacySim) UpdateBalance(p UpdateBalanceParams) {
	l.UpdateState(pool.UpdateStateParams{TokenAmountIn: toAmt(p.TokenAmountIn), TokenAmountOut: toAmt(p.TokenAmountOut),
		SwapInfo: p.SwapInfo, SwapLimit: p.SwapLimit})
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

// LegacyPool is the base of an old big.Int model kept to compare a simulator with.
type LegacyPool struct {
	Info LegacyPoolInfo
}

type LegacyPoolInfo struct {
	Address     string
	Exchange    string
	Type        string
	Tokens      []string
	Reserves    []*big.Int
	SwapFee     *big.Int
	BlockNumber uint64
}

func (i *LegacyPoolInfo) GetTokenIndex(address string) int { return slices.Index(i.Tokens, address) }

func (p *LegacyPool) GetTokenIndex(address string) int    { return p.Info.GetTokenIndex(address) }
func (p *LegacyPool) GetTokens() []string                 { return p.Info.Tokens }
func (p *LegacyPool) GetReserves() []*big.Int             { return p.Info.Reserves }
func (p *LegacyPool) CalculateLimit() map[string]*big.Int { return nil }
func (p *LegacyPool) CanSwapFrom(address string) []string { return p.CanSwapTo(address) }

func (p *LegacyPool) CanSwapTo(address string) []string {
	if p.GetTokenIndex(address) < 0 {
		return nil
	}
	return slices.DeleteFunc(slices.Clone(p.Info.Tokens), func(t string) bool { return t == address })
}

func (r *CalcAmountOutResult) IsValid() bool {
	return r.TokenAmountOut != nil && r.TokenAmountOut.Amount != nil && r.TokenAmountOut.Amount.Sign() > 0 &&
		(r.RemainingTokenAmountIn == nil || r.RemainingTokenAmountIn.Amount.Sign() >= 0)
}
