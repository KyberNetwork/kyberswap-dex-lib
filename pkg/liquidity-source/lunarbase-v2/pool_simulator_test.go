package lunarbasev2

import (
	"math/big"
	"strings"
	"testing"

	"github.com/holiman/uint256"
	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/swaplimit"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/testutil"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/valueobject"
)

const (
	coreAddress = "0x00008a130e1a6b9195c17818cacf5d9990aa1b99"
	router      = "0x1111111111111111111111111111111111111111"
	origin      = "0x2222222222222222222222222222222222222222"
	hash        = "0x1234567890123456789012345678901234567890123456789012345678901234"
)

func fixture(t *testing.T, asset string) entity.Pool {
	t.Helper()
	for _, s := range vectors(t) {
		if s.Label != "standard" {
			continue
		}
		pair := s.RawPairs[asset]
		meta := StaticExtra{Core: coreAddress, Cash: strings.ToLower(cashToken), Base: strings.ToLower(asset), LaneID: uint256.MustFromDecimal(pair[1]).Uint64()}
		ex := Extra{Snapshot: s.Snapshots[asset], BlockHash: hash, Timestamp: s.Ctx.Timestamp, Router: router, Origin: origin, Enabled: true}
		p, err := buildEntity(DexType, meta, ex, s.Ctx.BlockNumber)
		require.NoError(t, err)
		return p
	}
	t.Fatal("missing standard fixture")
	return entity.Pool{}
}

func simulator(t *testing.T, asset string) *PoolSimulator {
	t.Helper()
	sim, err := NewPoolSimulator(pool.FactoryParams{EntityPool: fixture(t, asset), ChainID: valueobject.ChainIDBSC})
	require.NoError(t, err)
	return sim
}

func TestQuotes(t *testing.T) {
	sim := simulator(t, native)
	testutil.TestCalcAmountOut(t, sim, map[int]map[int]map[string]string{
		0: {1: {"10000000000000000": "5152715981392000000", "0": "", "100000000000000000000": ""}},
		1: {0: {"5000000000000000000": "6955164433992440"}},
	})
	testutil.TestCalcAmountIn(t, sim, 16)
	tokens := sim.GetTokens()
	meta := sim.GetMetaInfo(tokens[0], tokens[1]).(PoolMeta)
	require.Equal(t, coreAddress, meta.Core)
	require.Equal(t, strings.ToLower(native), meta.AssetIn)
	require.Empty(t, meta.ApprovalAddress)
	require.True(t, sim.SwapReceiveNativeIn(tokens[0], tokens[1], valueobject.ChainIDBSC))
	require.True(t, sim.SwapReturnNativeOut(tokens[1], tokens[0], valueobject.ChainIDBSC))
	require.Equal(t, coreAddress, sim.GetApprovalAddress(tokens[1], tokens[0]))
}

func TestSharedCash(t *testing.T) {
	a, b := simulator(t, native), simulator(t, btcb)
	limits := a.CalculateLimit()
	pool.MergeSwapLimits(limits, b)
	inv := swaplimit.NewInventory(DexType, limits)
	cloned := inv.Clone()
	first := pool.CalcAmountOutParams{TokenAmountIn: pool.TokenAmount{Token: a.Info.Tokens[0], Amount: big.NewInt(1e18)}, TokenOut: a.Info.Tokens[1], Limit: inv}
	second := pool.CalcAmountOutParams{TokenAmountIn: pool.TokenAmount{Token: b.Info.Tokens[0], Amount: big.NewInt(1e16)}, TokenOut: b.Info.Tokens[1], Limit: inv}
	_, err := b.CalcAmountOut(second)
	require.NoError(t, err)
	r, err := a.CalcAmountOut(first)
	require.NoError(t, err)
	original := a.CloneState().(*PoolSimulator)
	a.UpdateBalance(pool.UpdateBalanceParams{TokenAmountIn: first.TokenAmountIn, TokenAmountOut: *r.TokenAmountOut, SwapInfo: r.SwapInfo, SwapLimit: inv})
	require.NotEqual(t, original.Info.Reserves, a.Info.Reserves)
	_, err = b.CalcAmountOut(second)
	require.Error(t, err)
	second.Limit = cloned
	_, err = b.CalcAmountOut(second)
	require.NoError(t, err)
}

func TestDisabledOrStale(t *testing.T) {
	p := fixture(t, native)
	p.BlockNumber += 100
	params := pool.FactoryParams{EntityPool: p, ChainID: valueobject.ChainIDBSC}
	sim, err := NewPoolSimulator(params)
	require.NoError(t, err)
	params.Opts.StaleCheck = true
	_, err = NewPoolSimulator(params)
	require.Error(t, err)
	q := pool.CalcAmountOutParams{TokenAmountIn: pool.TokenAmount{Token: sim.Info.Tokens[0], Amount: big.NewInt(1e15)}, TokenOut: sim.Info.Tokens[1]}
	_, err = sim.CalcAmountOut(q)
	require.Error(t, err)
	sim.Info.BlockNumber -= 100
	for _, flag := range []*bool{&sim.Extra.Enabled, &sim.Extra.Snapshot.CorePaused, &sim.Extra.Snapshot.LanePaused, &sim.Extra.Unsupported} {
		*flag = !*flag
		_, err = sim.CalcAmountOut(q)
		require.Error(t, err)
		*flag = !*flag
	}
	q.TokenOut = q.TokenAmountIn.Token
	_, err = sim.CalcAmountOut(q)
	require.Error(t, err)
}

func TestMixedInventoryRejected(t *testing.T) {
	for _, change := range []func(*PoolSimulator){
		func(s *PoolSimulator) { s.Extra.BlockHash = "0x" + strings.Repeat("a", 64) },
		func(s *PoolSimulator) { s.Extra.Router = origin },
		func(s *PoolSimulator) { s.Extra.Origin = router },
	} {
		a, b := simulator(t, native), simulator(t, btcb)
		change(b)
		limits := a.CalculateLimit()
		pool.MergeSwapLimits(limits, b)
		inv := swaplimit.NewInventory(DexType, limits)
		for _, s := range []*PoolSimulator{a, b} {
			_, ok := s.withInventory(inv)
			require.False(t, ok)
		}
	}
}

type failingInventory struct {
	pool.SwapLimit
	calls int
}

func (l *failingInventory) UpdateLimit(_, _ string, _, _ *big.Int) (*big.Int, *big.Int, error) {
	l.calls++
	return nil, nil, pool.ErrNotEnoughInventory
}

func TestPartnerInventory(t *testing.T) {
	a, b := simulator(t, native), simulator(t, btcb)
	for _, sim := range []*PoolSimulator{a, b} {
		sim.Extra.Snapshot.CashPartner = Partner{Active: true, SharePpm: 333333, MarkupPpm: 1000, Remainder: 100}
	}
	limits := a.CalculateLimit()
	pool.MergeSwapLimits(limits, b)
	inv := swaplimit.NewInventory(DexType, limits)
	q := pool.CalcAmountOutParams{TokenAmountIn: pool.TokenAmount{Token: a.Info.Tokens[0], Amount: big.NewInt(1e16)}, TokenOut: a.Info.Tokens[1], Limit: inv}
	r, err := a.CalcAmountOut(q)
	require.NoError(t, err)
	old := a.Extra.Snapshot
	broken := &failingInventory{SwapLimit: inv}
	u := pool.UpdateBalanceParams{TokenAmountIn: q.TokenAmountIn, TokenAmountOut: *r.TokenAmountOut, SwapInfo: r.SwapInfo, SwapLimit: broken}
	a.UpdateBalance(u)
	require.Equal(t, 1, broken.calls)
	require.Equal(t, old, a.Extra.Snapshot)
	u.SwapLimit = inv
	a.UpdateBalance(u)
	state, ok := b.withInventory(inv)
	require.True(t, ok)
	require.Equal(t, a.Extra.Snapshot.Cash, state.Cash)
	require.Equal(t, a.Extra.Snapshot.CashPartner, state.CashPartner)
	require.NotEqual(t, old.CashPartner, state.CashPartner)
	// A fill cannot be replayed against already updated inventory.
	a.UpdateBalance(u)
	again, ok := b.withInventory(inv)
	require.True(t, ok)
	require.Equal(t, state, again)
}
