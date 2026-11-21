package testutil

import (
	"errors"
	"math/big"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/swaplimit"
)

// cpPool is a constant-product pool whose UpdateBalance stores new reserve values into Info.Reserves and marks the
// input token as traded (the same value on every swap); mode picks a right or wrong CloneState.
type cpPool struct {
	pool.Pool
	mode   string
	traded []bool
}

func newCPPool(mode string) *cpPool {
	return &cpPool{Pool: pool.Pool{Info: pool.PoolInfo{Address: "cp", Tokens: []string{"a", "b"},
		Reserves: []*big.Int{big.NewInt(1_000_000), big.NewInt(2_000_000)}}}, mode: mode, traded: make([]bool, 2)}
}

func (p *cpPool) CalcAmountOut(params pool.CalcAmountOutParams) (*pool.CalcAmountOutResult, error) {
	in, out := p.GetTokenIndex(params.TokenAmountIn.Token), p.GetTokenIndex(params.TokenOut)
	if in < 0 || out < 0 {
		return nil, errors.New("bad token")
	}
	a := params.TokenAmountIn.Amount
	num := new(big.Int).Mul(a, p.Info.Reserves[out])
	amt := num.Quo(num, new(big.Int).Add(p.Info.Reserves[in], a))
	if amt.Sign() <= 0 {
		return nil, errors.New("zero out")
	}
	return &pool.CalcAmountOutResult{TokenAmountOut: &pool.TokenAmount{Token: params.TokenOut, Amount: amt},
		Fee: &pool.TokenAmount{Token: params.TokenAmountIn.Token, Amount: big.NewInt(0)}, Gas: 1}, nil
}

func (p *cpPool) UpdateBalance(params pool.UpdateBalanceParams) {
	in, out := p.GetTokenIndex(params.TokenAmountIn.Token), p.GetTokenIndex(params.TokenAmountOut.Token)
	p.Info.Reserves[in] = new(big.Int).Add(p.Info.Reserves[in], params.TokenAmountIn.Amount)
	p.Info.Reserves[out] = new(big.Int).Sub(p.Info.Reserves[out], params.TokenAmountOut.Amount)
	p.traded[in] = true
}

func (p *cpPool) GetMetaInfo(string, string) any { return nil }

type otherPool struct{ *cpPool }

func (p *cpPool) CloneState() pool.IPoolSimulator {
	c := *p
	switch p.mode {
	case "nil":
		return nil
	case "self":
		return p
	case "other":
		return otherPool{&c}
	case "shared": // the reserve and traded slices shared with the original
	case "stale": // own reserves, but not the current ones
		c.Info.Reserves = []*big.Int{big.NewInt(1_000_000), big.NewInt(2_000_000)}
		c.traded = slices.Clone(p.traded)
	case "sharedmark": // own reserves, the traded marks shared (an idempotent shared write)
		c.Info.Reserves = slices.Clone(p.Info.Reserves)
	default:
		c.Info.Reserves = slices.Clone(p.Info.Reserves)
		c.traded = slices.Clone(p.traded)
	}
	return &c
}

func cpSwaps() []CloneSwap {
	return []CloneSwap{{TokenIn: "a", TokenOut: "b", AmountIn: big.NewInt(1_000)},
		{TokenIn: "b", TokenOut: "a", AmountIn: big.NewInt(5_000)}, {TokenIn: "a", TokenOut: "b", AmountIn: big.NewInt(20_000)}}
}

func TestCheckCloneIsolation(t *testing.T) {
	for _, tc := range []struct{ mode, want string }{
		{"own", ""},
		{"nil", "returned nil"},
		{"self", "the pool itself"},
		{"other", "returned a testutil.otherPool"},
		{"shared", "changed the original"},
		{"stale", "quote differently"},
		{"sharedmark", "the equivalence sweep changed the original"},
	} {
		t.Run(tc.mode, func(t *testing.T) {
			sim := newCPPool(tc.mode)
			if tc.mode == "stale" { // the clone's fresh reserves differ only once the pool has moved
				require.NoError(t, applySwaps(sim, cpSwaps()[:1], nil))
			}
			err := CheckCloneIsolation(sim, cpSwaps())
			if tc.want == "" {
				require.NoError(t, err)
				return
			}
			require.Error(t, err)
			require.True(t, strings.Contains(err.Error(), tc.want), err.Error())
		})
	}
}

func TestCheckCloneIsolationEdges(t *testing.T) {
	require.ErrorContains(t, CheckCloneIsolation(newCPPool("own"), nil), "no swaps")
	bad := []CloneSwap{{TokenIn: "a", TokenOut: "x", AmountIn: big.NewInt(1)}}
	require.ErrorContains(t, CheckCloneIsolation(newCPPool("own"), bad), "does not quote")
	require.Equal(t, 0, len(sweepAmounts(big.NewInt(0))))
	require.Equal(t, []*big.Int{big.NewInt(1), big.NewInt(5), big.NewInt(10), big.NewInt(20), big.NewInt(50)},
		sweepAmounts(big.NewInt(10)))
}

func TestCloneIsolationPasses(t *testing.T) {
	TestCloneIsolation(t, newCPPool("own"), cpSwaps())
}

// limPool quotes only against a swap limit and moves it on UpdateBalance.
type limPool struct{ *cpPool }

func (p limPool) CalcAmountOut(params pool.CalcAmountOutParams) (*pool.CalcAmountOutResult, error) {
	if params.Limit == nil {
		return nil, errors.New("no limit")
	}
	return p.cpPool.CalcAmountOut(params)
}

func (p limPool) UpdateBalance(params pool.UpdateBalanceParams) {
	p.cpPool.UpdateBalance(params)
	_, _, _ = params.SwapLimit.UpdateLimit(params.TokenAmountOut.Token, params.TokenAmountIn.Token,
		params.TokenAmountOut.Amount, params.TokenAmountIn.Amount)
}

func (p limPool) CloneState() pool.IPoolSimulator { return limPool{p.cpPool.CloneState().(*cpPool)} }

func TestCheckCloneIsolationLimit(t *testing.T) {
	newLimit := func() pool.SwapLimit {
		return swaplimit.NewInventory("cp", map[string]*big.Int{"a": big.NewInt(1e9), "b": big.NewInt(1e9)})
	}
	require.ErrorContains(t, CheckCloneIsolation(limPool{newCPPool("own")}, cpSwaps()), "no limit")
	require.NoError(t, CheckCloneIsolationLimit(limPool{newCPPool("own")}, cpSwaps(), newLimit))
	require.ErrorContains(t, CheckCloneIsolationLimit(limPool{newCPPool("shared")}, cpSwaps(), newLimit),
		"changed the original")
	TestCloneIsolationLimit(t, limPool{newCPPool("own")}, cpSwaps(), newLimit)
}
