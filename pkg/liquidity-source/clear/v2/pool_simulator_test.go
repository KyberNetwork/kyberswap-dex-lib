package clearv2

import (
	"math/big"
	"os"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/ethereum/go-ethereum/core/types"
	"github.com/goccy/go-json"
	"github.com/holiman/uint256"
	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/bignumber"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/testutil"
)

// testdata/pools.json: block 26633781 of Ethereum. Base reserve USDC/USDT is as on mainnet (USDC to
// USDT open, max 108007881729). Meta USDG (0xd09f31..) has its native accountedBalance forced to
// 5503488652 on a fork, so bLP is over-weight and USDG to bLP is open (max 1494016504). Meta PYUSD
// is as on mainnet, in balance. Expected values are previewRebalance / maxRebalanceAmountIn at that
// block (see TestLiveParity).
const (
	baseAddr = "0xd1b4d7f6f651c13b687a22fc97b718aad3a0e41d"
	usdc     = "0xa0b86991c6218b36c1d19d4a2e9eb0ce3606eb48"
	usdt     = "0xdac17f958d2ee523a2206206994597c13d831ec7"
	usdg     = "0xe343167631d89b6ffc58b88d6b7fb0228795491d"
	pyusd    = "0x6c3ea9036406852006290770bedfcaba0e23a0e8"
)

func loadPools(t *testing.T, mutate func(*entity.Pool), staleCheck bool) map[string]*PoolSimulator {
	raw, err := os.ReadFile("testdata/pools.json")
	require.NoError(t, err)
	var eps []entity.Pool
	require.NoError(t, json.Unmarshal(raw, &eps))
	baseMap, sims := map[string]pool.IPoolSim{}, map[string]*PoolSimulator{}
	for _, ep := range eps {
		if mutate != nil {
			mutate(&ep)
		}
		sim, err := NewPoolSimulator(pool.FactoryParams{EntityPool: ep, BasePoolMap: baseMap,
			Opts: pool.FactoryOpts{StaleCheck: staleCheck}})
		require.NoError(t, err)
		if sim.b != nil {
			baseMap[ep.Address] = sim
		}
		sims[ep.Address[:8]] = sim
	}
	return sims
}

const (
	metaUSDG  = "0xd09f31"
	metaPYUSD = "0x4ff500"
	baseKey   = "0xd1b4d7"
)

func TestCalcAmountOut(t *testing.T) {
	t.Parallel()
	sims := loadPools(t, nil, false)
	// "" expects an error: past maxRebalanceAmountIn, or the direction is closed.
	testutil.TestCalcAmtOutIPoolSim(t, sims[baseKey], map[int]map[int]map[string]string{
		0: {1: {"1": "1", "1000000": "1000600", "1000000000": "1000600360",
			"108007881729": "108072725364", "108007881730": "", "1000000000000": ""}},
		1: {0: {"1000000": ""}},
	})
	testutil.TestCalcAmtOutIPoolSim(t, sims[metaUSDG], map[int]map[int]map[string]string{
		1: {0: {"1": "981168617421", "1000000": "981168617421709702", "1494016504": "1465882107634896224773",
			"1494016505": "", "1000000000000": ""}},
		0: {1: {"1000000000000000000": ""}},
	})
	// PYUSD is in balance: neither direction is open.
	testutil.TestCalcAmtOutIPoolSim(t, sims[metaPYUSD], map[int]map[int]map[string]string{
		0: {1: {"1000000000000000000": ""}}, 1: {0: {"1000000": ""}},
	})
}

func TestCalcAmountIn(t *testing.T) {
	t.Parallel()
	sims := loadPools(t, nil, false)
	for _, k := range []string{baseKey, metaUSDG} {
		requireExactOutRoundTrip(t, sims[k])
	}
}

func TestCanSwap(t *testing.T) {
	t.Parallel()
	sims := loadPools(t, nil, false)
	require.Equal(t, []string{usdt}, sims[baseKey].CanSwapFrom(usdc))
	require.Empty(t, sims[baseKey].CanSwapFrom(usdt))
	require.Equal(t, []string{baseAddr}, sims[metaUSDG].CanSwapFrom(usdg))
	require.Empty(t, sims[metaUSDG].CanSwapFrom(baseAddr))
	require.Empty(t, sims[metaPYUSD].CanSwapFrom(pyusd))
}

// A base-reserve swap moves its NAV per share, so the meta quote must follow it.
func TestMetaFollowsBase(t *testing.T) {
	t.Parallel()
	sims := loadPools(t, nil, false)
	meta, base := sims[metaUSDG], sims[baseKey]
	quote := func() uint256.Int {
		res, err := meta.CalcAmtOut(pool.CalcAmtOutParams{
			TokenAmountIn: pool.TokenAmt{Token: usdg, Amount: *uint256.NewInt(1e6)}, TokenOut: baseAddr})
		require.NoError(t, err)
		return res.TokenAmountOut.Amount
	}
	before := quote()
	in := pool.TokenAmt{Token: usdc, Amount: *uint256.NewInt(1e9)}
	res, err := base.CalcAmtOut(pool.CalcAmtOutParams{TokenAmountIn: in, TokenOut: usdt})
	require.NoError(t, err)
	base.UpdateState(pool.UpdateStateParams{TokenAmountIn: in, TokenAmountOut: *res.TokenAmountOut})
	// the swap moves base NAV and the net-weighted average redemption price, both inputs of the bLP value
	require.NotEqual(t, before, quote())
}

// The router asks every pool for its base pools and reads each one's address, a base reserve's too: it has none.
func TestGetBasePools(t *testing.T) {
	for addr, sim := range loadPools(t, nil, false) {
		bases := sim.GetBasePools()
		if sim.m == nil {
			require.Empty(t, bases, addr)
			continue
		}
		require.Len(t, bases, 1, addr)
		require.Equal(t, sim.basePoolID, bases[0].GetAddress())
	}
}

func TestCloneStateIsolation(t *testing.T) {
	t.Parallel()
	sims := loadPools(t, nil, false)
	orig := sims[metaUSDG]
	want, err := orig.CalcAmtOut(pool.CalcAmtOutParams{
		TokenAmountIn: pool.TokenAmt{Token: usdg, Amount: *uint256.NewInt(1e9)}, TokenOut: baseAddr})
	require.NoError(t, err)

	cl := orig.CloneState().(*PoolSimulator)
	in := pool.TokenAmt{Token: usdg, Amount: *uint256.NewInt(1e9)}
	cl.UpdateState(pool.UpdateStateParams{TokenAmountIn: in, TokenAmountOut: *want.TokenAmountOut})
	// the clone's state moved; the original must not
	again, err := orig.CalcAmtOut(pool.CalcAmtOutParams{TokenAmountIn: in, TokenOut: baseAddr})
	require.NoError(t, err)
	require.Equal(t, want.TokenAmountOut.Amount, again.TokenAmountOut.Amount)
	require.NotEqual(t, orig.Info.Reserves[1].String(), cl.Info.Reserves[1].String())
	// a clone also owns its base reserve
	require.NotSame(t, orig.basePool.b, cl.basePool.b)
}

func TestGates(t *testing.T) {
	t.Parallel()
	in := pool.CalcAmtOutParams{TokenAmountIn: pool.TokenAmt{Token: usdc, Amount: *uint256.NewInt(1e9)}, TokenOut: usdt}

	expired := loadPools(t, func(ep *entity.Pool) {
		var e Extra
		require.NoError(t, json.Unmarshal([]byte(ep.Extra), &e))
		e.Expiry = 1
		b, _ := json.Marshal(e)
		ep.Extra = string(b)
	}, true)
	_, err := expired[baseKey].CalcAmtOut(in)
	require.ErrorIs(t, err, ErrStaleOracle)
	// the indexer runs with StaleCheck off and must not reject on age
	expiredNoCheck := loadPools(t, func(ep *entity.Pool) {
		var e Extra
		require.NoError(t, json.Unmarshal([]byte(ep.Extra), &e))
		e.Expiry = 1
		b, _ := json.Marshal(e)
		ep.Extra = string(b)
	}, false)
	_, err = expiredNoCheck[baseKey].CalcAmtOut(in)
	require.NoError(t, err)

	paused := loadPools(t, func(ep *entity.Pool) {
		var e Extra
		require.NoError(t, json.Unmarshal([]byte(ep.Extra), &e))
		e.Paused = true
		b, _ := json.Marshal(e)
		ep.Extra = string(b)
	}, false)
	_, err = paused[baseKey].CalcAmtOut(in)
	require.ErrorIs(t, err, ErrNotTriggered)
	require.Empty(t, paused[baseKey].CanSwapFrom(usdc))

	// tokenIn 4 bps under its redemption price is above swapSpreadMinBps (3): not priceable
	depegged := loadPools(t, func(ep *entity.Pool) {
		var e Extra
		require.NoError(t, json.Unmarshal([]byte(ep.Extra), &e))
		if ep.Address == baseAddr {
			e.Price[0], e.Redemption[0] = bignumber.NewUint256("999600000000000000"), bignumber.NewUint256("1000000000000000000")
		}
		b, _ := json.Marshal(e)
		ep.Extra = string(b)
	}, false)
	_, err = depegged[baseKey].CalcAmtOut(in)
	require.ErrorIs(t, err, ErrNotTriggered)
}

func TestMetaNeedsBasePool(t *testing.T) {
	t.Parallel()
	raw, _ := os.ReadFile("testdata/pools.json")
	var eps []entity.Pool
	require.NoError(t, json.Unmarshal(raw, &eps))
	_, err := NewPoolSimulator(pool.FactoryParams{EntityPool: eps[2], BasePoolMap: map[string]pool.IPoolSim{}})
	require.ErrorIs(t, err, ErrInvalidBase)
}

func TestDecodePoolCreated(t *testing.T) {
	t.Parallel()
	factory := common.HexToAddress(liveFactory)
	reserve := common.HexToAddress(baseAddr)
	ev := clearABI.Events["NewClearReserve"]
	for _, tc := range []struct {
		reserveType uint8
		tokens      []common.Address
		basePool    string
	}{
		{0, []common.Address{common.HexToAddress(usdc), common.HexToAddress(usdt)}, ""},
		{1, []common.Address{reserve, common.HexToAddress(usdg)}, baseAddr},
	} {
		data, err := ev.Inputs.NonIndexed().Pack(tc.reserveType, common.HexToAddress(pyusd),
			"n", "s", tc.tokens)
		require.NoError(t, err)
		d := NewPoolFactoryDecoder(&Config{DexID: DexType, Factory: liveFactory})
		p, err := d.DecodePoolCreated(types.Log{Address: factory, Data: data,
			Topics: []common.Hash{ev.ID, common.BigToHash(big.NewInt(0)), common.BigToHash(big.NewInt(1))}})
		require.NoError(t, err)
		require.Len(t, p.Tokens, 2)
		require.Equal(t, DexType, p.Exchange)
		var se StaticExtra
		if p.StaticExtra != "" {
			require.NoError(t, json.Unmarshal([]byte(p.StaticExtra), &se))
		}
		require.Equal(t, tc.basePool, se.BasePool)
		if tc.basePool == "" {
			require.NotContains(t, p.StaticExtra, "basePool", "the router tells base from meta by this key")
		}
	}
}

// A second swap in the same block sees the first: filling the cap leaves nothing to rebalance.
func TestSecondSwapSeesFirst(t *testing.T) {
	t.Parallel()
	base := loadPools(t, nil, false)[baseKey]
	in := pool.TokenAmt{Token: usdc, Amount: *uint256.NewInt(108007881729)} // maxRebalanceAmountIn
	res, err := base.CalcAmtOut(pool.CalcAmtOutParams{TokenAmountIn: in, TokenOut: usdt})
	require.NoError(t, err)
	base.UpdateState(pool.UpdateStateParams{TokenAmountIn: in, TokenAmountOut: *res.TokenAmountOut})
	_, err = base.CalcAmtOut(pool.CalcAmtOutParams{
		TokenAmountIn: pool.TokenAmt{Token: usdc, Amount: *uint256.NewInt(1e9)}, TokenOut: usdt})
	require.Error(t, err)
	require.Empty(t, base.CanSwapFrom(usdc))
}

func loadFile(t *testing.T, file string, baseMap map[string]pool.IPoolSim) *PoolSimulator {
	raw, err := os.ReadFile(file)
	require.NoError(t, err)
	var eps []entity.Pool
	require.NoError(t, json.Unmarshal(raw, &eps))
	sim, err := NewPoolSimulator(pool.FactoryParams{EntityPool: eps[0], BasePoolMap: baseMap})
	require.NoError(t, err)
	return sim
}

// The directions mainnet has closed (USDT, and so bLP, trade under their redemption price) were
// captured on a fork with the oracle's USDT price set to par; expected values are previewRebalance and
// maxRebalanceAmountIn from that fork (TestLiveParity).
// base_rev.json: base USDT accounted forced to 3415953640, so USDC is over-weight and USDT to USDC is
// open (cap 25991986, redemption USDT < USDC). meta_rev.json: meta USDG native balance forced to
// 10503488652 (base_par.json: the base reserve of that fork, USDT oracle price at par), so USDG is over-weight and bLP to USDG is open (tokenIn is the bLP leg, valued through
// the base reserve's convertToShares).
func TestReverseDirections(t *testing.T) {
	t.Parallel()
	base := loadFile(t, "testdata/base_rev.json", nil)
	testutil.TestCalcAmtOutIPoolSim(t, base, map[int]map[int]map[string]string{
		1: {0: {"1000000": "999400", "25991986": "25976390", "25991987": "", "1000000000": ""}},
		0: {1: {"1000000": ""}},
	})
	requireExactOutRoundTrip(t, base)

	metaBase := loadFile(t, "testdata/base_par.json", nil)
	meta := loadFile(t, "testdata/meta_rev.json", map[string]pool.IPoolSim{baseAddr: metaBase})
	testutil.TestCalcAmtOutIPoolSim(t, meta, map[int]map[int]map[string]string{
		0: {1: {"1000000000000000000": "1019192", "1000000000000000000000": "1019192809",
			"1968208052616701035739": "2005983495", "1968208052616701035740": ""}},
		1: {0: {"1000000": ""}},
	})
	requireExactOutRoundTrip(t, meta)
}

// Real NewClearReserve logs from mainnet blocks 26280856 (base reserve 0xd1b4d7.., reserve index 0) and
// 26282872 (meta reserve 0x4ff500.., index 1).
func TestDecodeRealLogs(t *testing.T) {
	t.Parallel()
	raw, err := os.ReadFile("testdata/real_logs.json")
	require.NoError(t, err)
	var logs []struct {
		Address common.Address
		Topics  []common.Hash
		Data    hexutil.Bytes
	}
	require.NoError(t, json.Unmarshal(raw, &logs))
	require.Len(t, logs, 2)
	d := NewPoolFactoryDecoder(&Config{DexID: DexType, Factory: liveFactory})
	require.True(t, d.IsEventSupported(logs[0].Topics[0]))

	base, err := d.DecodePoolCreated(types.Log{Address: logs[0].Address, Topics: logs[0].Topics, Data: logs[0].Data})
	require.NoError(t, err)
	require.Equal(t, baseAddr, base.Address)
	require.Equal(t, DexType, base.Exchange)
	require.Equal(t, []string{usdc, usdt}, []string{base.Tokens[0].Address, base.Tokens[1].Address})
	require.Empty(t, base.StaticExtra, "a base reserve has no basePool")

	meta, err := d.DecodePoolCreated(types.Log{Address: logs[1].Address, Topics: logs[1].Topics, Data: logs[1].Data})
	require.NoError(t, err)
	require.Equal(t, "0x4ff500233d1898ae2ac5ad61296780ba35dcaed4", meta.Address)
	require.Equal(t, []string{baseAddr, pyusd}, []string{meta.Tokens[0].Address, meta.Tokens[1].Address})
	require.JSONEq(t, `{"basePool":"`+baseAddr+`"}`, meta.StaticExtra)
}

// requireExactOutRoundTrip checks CalcAmtIn for sample outputs: paying the quoted input yields at least the wanted
// output, unless the cap left a remainder.
func requireExactOutRoundTrip(t *testing.T, sim *PoolSimulator) {
	t.Helper()
	for _, tokenIn := range sim.GetTokens() {
		for _, tokenOut := range sim.CanSwapFrom(tokenIn) {
			for _, exp := range []uint64{3, 4, 6, 9} {
				var want uint256.Int
				want.Exp(uint256.NewInt(10), uint256.NewInt(exp))
				in, err := sim.CalcAmtIn(pool.CalcAmtInParams{TokenIn: tokenIn,
					TokenAmountOut: pool.TokenAmt{Token: tokenOut, Amount: want}})
				if err != nil || in.RemainingTokenAmountOut != nil {
					continue
				}
				out, err := sim.CalcAmtOut(pool.CalcAmtOutParams{TokenAmountIn: *in.TokenAmountIn, TokenOut: tokenOut})
				require.NoError(t, err)
				require.False(t, out.TokenAmountOut.Amount.Lt(&want), "%s->%s want %s got %s", tokenIn, tokenOut,
					&want, &out.TokenAmountOut.Amount)
			}
		}
	}
}
