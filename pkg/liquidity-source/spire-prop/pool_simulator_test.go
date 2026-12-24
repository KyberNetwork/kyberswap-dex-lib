package spireprop

import (
	"math/big"
	"os"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/holiman/uint256"

	"github.com/goccy/go-json"
	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/swaplimit"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/testutil"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/valueobject"
)

// loadFixture reads the Base snapshot: pool state tracked at block N plus
// vault.quoteAt results (taker = executor, tip 0) at several blocks.
func loadFixture(t testing.TB) []PoolFixture {
	t.Helper()
	raw, err := os.ReadFile("testdata/base-fixture.json")
	require.NoError(t, err)
	var fixture []PoolFixture
	require.NoError(t, json.Unmarshal(raw, &fixture))
	require.Len(t, fixture, 3)
	return fixture
}

func simOf(t testing.TB, p entity.Pool, mutate func(*Extra)) *PoolSimulator {
	t.Helper()
	var extra Extra
	require.NoError(t, json.Unmarshal([]byte(p.Extra), &extra))
	if mutate != nil {
		mutate(&extra)
	}
	raw, err := json.Marshal(&extra)
	require.NoError(t, err)
	p.Extra = string(raw)
	sim, err := NewPoolSimulator(pool.FactoryParams{EntityPool: p}) // StaleCheck off: the snapshot is old
	require.NoError(t, err)
	return sim
}

func quoteIn(sim *PoolSimulator, idxIn int, amount string) (*pool.CalcAmountOutResult, error) {
	a, _ := new(big.Int).SetString(amount, 10)
	return testutil.LegacySim{IPoolSim: sim}.CalcAmountOut(pool.CalcAmountOutParams{
		TokenAmountIn: pool.TokenAmount{Token: sim.Info.Tokens[idxIn], Amount: a}, TokenOut: sim.Info.Tokens[1-idxIn]})
}

// The simulator must equal the deployed vault to the wei at every block offset,
// including the age-fee steps past the cliff and the expiry, in both directions.
func TestMatchesVaultQuoteAt(t *testing.T) {
	t.Parallel()
	matched, rejected := 0, 0
	for _, pf := range loadFixture(t) {
		sim := simOf(t, pf.Pool, nil)
		for _, c := range pf.Quotes {
			a, _ := new(big.Int).SetString(c.AmountIn, 10)
			res, err := sim.QuoteAt(pool.CalcAmtOutParams{
				TokenAmountIn: pool.TokenAmt{Token: sim.Info.Tokens[c.IndexIn], Amount: *uint256.MustFromBig(a)}, TokenOut: sim.Info.Tokens[1-c.IndexIn]}, c.Block)
			if c.AmountOut == "" || c.AmountOut == "0" {
				require.Error(t, err, "%s %+v", pf.Pool.Address, c)
				rejected++
				continue
			}
			require.NoError(t, err, "%s %+v", pf.Pool.Address, c)
			require.Equal(t, c.AmountOut, res.TokenAmountOut.Amount.Dec(), "%s %+v", pf.Pool.Address, c)
			matched++
		}
	}
	require.Greater(t, matched, 100)
	require.Greater(t, rejected, 5)
}

// CalcAmountOut projects the quote ExecutionLagBlocks ahead: its result is the
// vault's quote at snapshot block + lag, which is what the swap pays when it lands.
func TestCalcAmountOutProjectsExecutionLag(t *testing.T) {
	t.Parallel()
	pf := loadFixture(t)[0]
	var extra Extra
	require.NoError(t, json.Unmarshal([]byte(pf.Pool.Extra), &extra))
	require.EqualValues(t, 2, extra.ExecutionLagBlocks)
	expected := map[int]map[int]map[string]string{0: {1: {}}, 1: {0: {}}}
	for _, c := range pf.Quotes {
		if c.Block == pf.Pool.BlockNumber+2 {
			expected[c.IndexIn][1-c.IndexIn][c.AmountIn] = c.AmountOut
		}
	}
	require.NotEmpty(t, expected[0][1])
	require.NotEmpty(t, expected[1][0])
	testutil.TestCalcAmountOut(t, testutil.LegacySim{IPoolSim: simOf(t, pf.Pool, nil)}, expected)
}

func TestCalcAmountIn(t *testing.T) {
	t.Parallel()
	testutil.TestCalcAmountIn(t, testutil.LegacySim{IPoolSim: simOf(t, loadFixture(t)[0].Pool, nil)})
}

// A second swap in the same block must see the first one: a buy moves the curve
// up, and a SwapInfo quoted before the update is not applied twice.
func TestSecondSwapSameBlock(t *testing.T) {
	t.Parallel()
	sim := simOf(t, loadFixture(t)[0].Pool, nil)
	const amount = "100000000" // 100 USDC
	first, err := quoteIn(sim, 1, amount)
	require.NoError(t, err)
	update := pool.UpdateStateParams{SwapInfo: first.SwapInfo}
	untouched := sim.CloneState().(*PoolSimulator)
	sim.UpdateState(update)
	second, err := quoteIn(sim, 1, amount)
	require.NoError(t, err)
	require.Equal(t, -1, second.TokenAmountOut.Amount.Cmp(first.TokenAmountOut.Amount), "buying again must cost more per unit")
	before := sim.Info.Reserves[0]
	sim.UpdateState(update) // stale SwapInfo: ignored
	require.Equal(t, before, sim.Info.Reserves[0])
	again, err := quoteIn(untouched, 1, amount)
	require.NoError(t, err)
	require.Equal(t, first.TokenAmountOut.Amount, again.TokenAmountOut.Amount, "the clone taken before the swap is unaffected")
}

func TestRejectsUnexecutableStates(t *testing.T) {
	t.Parallel()
	pf := loadFixture(t)[0]
	const amount = "100000000"
	for name, mutate := range map[string]func(*Extra){
		"pair paused, unlisted, custom pricer or vault no longer approved": func(e *Extra) { e.Paused = true },
		"B20 paused or multiplier changed":                                 func(e *Extra) { e.B20Paused = true },
		"no quote posted":                                                  func(e *Extra) { e.Word.Clear() },
		"reference epoch moved":                                            func(e *Extra) { e.RefEpoch++ },
		"expired by the lag projection": func(e *Extra) {
			e.ExecutionLagBlocks = uint64(e.MaxAgeBlocks) + 1000
		},
		"fee at the 50% ceiling": func(e *Extra) {
			e.MaxAgeBlocks, e.AgeStepPips, e.AgeSlopePipsPerBlock, e.ExecutionLagBlocks = 1000, 65535, 65535, 40
		},
		"quote bucket empty (sell)": func(e *Extra) {
			e.QuoteBucketAvail.Clear()
		},
	} {
		t.Run(name, func(t *testing.T) {
			sim := simOf(t, pf.Pool, mutate)
			_, errBuy := quoteIn(sim, 1, amount)
			_, errSell := quoteIn(sim, 0, "10000000000000000")
			if name == "quote bucket empty (sell)" {
				require.Error(t, errSell)
				require.NoError(t, errBuy, "an empty quote bucket must not block buying")
				return
			}
			require.Error(t, errBuy)
			require.Error(t, errSell)
		})
	}
}

// Fees the executor pays change the quote: a caller surcharge lowers the output.
func TestCallerSurchargeLowersQuote(t *testing.T) {
	t.Parallel()
	pf := loadFixture(t)[0]
	base, err := quoteIn(simOf(t, pf.Pool, nil), 1, "100000000")
	require.NoError(t, err)
	surcharged, err := quoteIn(simOf(t, pf.Pool, func(e *Extra) { e.CallerSurchargePips = 10_000 }), 1, "100000000")
	require.NoError(t, err)
	require.Equal(t, 1, base.TokenAmountOut.Amount.Cmp(surcharged.TokenAmountOut.Amount))
}

func TestStaleCheckHonoursOpts(t *testing.T) {
	t.Parallel()
	pf := loadFixture(t)[0] // the fixture block is older than maxStateAge
	_, err := NewPoolSimulator(pool.FactoryParams{EntityPool: pf.Pool, Opts: pool.FactoryOpts{StaleCheck: true}})
	require.ErrorIs(t, err, ErrStale)
	_, err = NewPoolSimulator(pool.FactoryParams{EntityPool: pf.Pool})
	require.NoError(t, err, "the indexer runs with StaleCheck=false and must never reject on age")
}

// Pairs of one vault spend the same quote balance: a sell on one pair lowers what
// another pair of that vault can pay out, while a pair of another vault is unaffected.
func TestSharedQuoteLimit(t *testing.T) {
	t.Parallel()
	fixture := loadFixture(t)
	a := simOf(t, fixture[0].Pool, nil)
	sibling := fixture[0].Pool
	sibling.Address = pairAddress(common.HexToAddress(a.StaticExtra.Vault), common.HexToAddress("0x1111111111111111111111111111111111111111"))
	b := simOf(t, sibling, nil)
	other := simOf(t, fixture[1].Pool, nil)
	require.Equal(t, a.quoteLimitKey(), b.quoteLimitKey())
	require.NotEqual(t, a.quoteLimitKey(), other.quoteLimitKey())

	limits := map[string]*uint256.Int{}
	for _, s := range []*PoolSimulator{a, b} {
		pool.MergeSwapLimits(limits, pool.AsIPoolSim(s))
	}
	b.Extra.FreeQuoteBalance.SetUint64(1) // a staler, smaller snapshot wins the merge
	pool.MergeSwapLimits(limits, pool.AsIPoolSim(b))
	require.Equal(t, uint256.NewInt(1), limits[a.quoteLimitKey()])

	limit := swaplimit.NewInventory(valueobject.ExchangeSpireProp, a.CalcLimit())
	sell, err := a.CalcAmtOut(pool.CalcAmtOutParams{TokenAmountIn: pool.TokenAmt{Token: a.Info.Tokens[0], Amount: *uint256.NewInt(1e16)},
		TokenOut: a.Info.Tokens[1], Limit: limit})
	require.NoError(t, err)
	before := limit.GetLimit(a.quoteLimitKey()).Clone()
	a.UpdateState(pool.UpdateStateParams{SwapInfo: sell.SwapInfo, SwapLimit: limit})
	require.Equal(t, -1, limit.GetLimit(a.quoteLimitKey()).Cmp(before), "the sell must lower the shared limit")
	// Drain the shared limit: the sibling pair can no longer pay out quote.
	_, _, err = limit.UpdateLimit(a.quoteLimitKey(), a.quoteLimitKey(), limit.GetLimit(a.quoteLimitKey()).Clone(), new(uint256.Int))
	require.NoError(t, err)
	_, err = b.CalcAmtOut(pool.CalcAmtOutParams{TokenAmountIn: pool.TokenAmt{Token: b.Info.Tokens[0], Amount: *uint256.NewInt(1e16)},
		TokenOut: b.Info.Tokens[1], Limit: limit})
	require.Error(t, err)
}

// The executor calls vault.swap directly, and the vault pulls tokenIn with transferFrom, so
// the vault is the allowance target and the meta the encoder reads.
func TestMetaTargetsTheVault(t *testing.T) {
	t.Parallel()
	for _, pf := range loadFixture(t) {
		sim := simOf(t, pf.Pool, nil)
		meta, ok := sim.GetMetaInfo("", "").(PoolMeta)
		require.True(t, ok)
		require.Equal(t, sim.StaticExtra.Vault, meta.Vault)
		require.Equal(t, meta.Vault, meta.ApprovalAddress)
		require.Equal(t, meta.Vault, sim.GetApprovalAddress("", ""))
		require.Equal(t, sim.Info.Tokens[0], meta.Base)
	}
}
