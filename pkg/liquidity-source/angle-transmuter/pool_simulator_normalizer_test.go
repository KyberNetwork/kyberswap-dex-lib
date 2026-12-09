package angletransmuter

import (
	"math/big"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/goccy/go-json"
	"github.com/holiman/uint256"
	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	utilabi "github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/abi"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/testutil"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/valueobject"
)

// r4 fixture: the verified Ethereum sUSDe rail at block 26589900 with ts.normalizer forced to
// 0.7e27 via anvil_setStorageAt (slot TRANSMUTER_STORAGE_POSITION+1). Denormalized mirrors are
// floor(normalized * 0.7). Quote pins come from cast quoteIn on that fork (_brief/r4-pins.json).
// The normalizer fields are injected as raw JSON so this test compiles against the pre-fix
// state struct (which silently drops them) and fails on the quote pins.
const (
	r4Normalizer    = "700000000000000000000000000"
	r4TotalNorm     = "162985279892224952533950"
	r4CollatNorm    = "34723048878726564693087"
	r4TotalIssued   = "114089695924557466773765"
	r4CollatIssued  = "24306134215108595285160"
	r4CollatBalance = "28275925196538917881392"
)

func r4Simulator(t *testing.T) *PoolSimulator {
	t.Helper()
	collat := r3Collateral(true)
	collat.NormalizedStables = setUInt(r4CollatNorm)
	collat.StablecoinsIssued = setUInt(r4CollatIssued)
	collat.StablecoinsFromCollateral = setUInt(r4CollatIssued)
	collat.Balance = setUInt(r4CollatBalance)
	extra, err := json.Marshal(Extra{Transmuter: TransmuterState{
		TotalStablecoinIssued: setUInt(r4TotalIssued),
		Collaterals:           map[string]CollateralState{r3Susde: collat},
	}})
	require.NoError(t, err)
	var raw map[string]json.RawMessage
	require.NoError(t, json.Unmarshal(extra, &raw))
	var ts map[string]json.RawMessage
	require.NoError(t, json.Unmarshal(raw["transmuter"], &ts))
	ts["normalizer"] = json.RawMessage(`"` + r4Normalizer + `"`)
	ts["normalizedStables"] = json.RawMessage(`"` + r4TotalNorm + `"`)
	raw["transmuter"], err = json.Marshal(ts)
	require.NoError(t, err)
	extra, err = json.Marshal(raw)
	require.NoError(t, err)
	sim, err := NewPoolSimulator(entity.Pool{
		Address:  r3Transmuter,
		Exchange: string(valueobject.ExchangeParallelParallelizer),
		Type:     DexType,
		Tokens: []*entity.PoolToken{
			{Address: r3Susde, Decimals: 18},
			{Address: r3Usdp, Decimals: 18},
		},
		Reserves: []string{r4CollatBalance, defaultReserve},
		Extra:    string(extra),
	})
	require.NoError(t, err)
	return sim
}

func TestNormalizerQuotePinsWithNonBase27Normalizer(t *testing.T) {
	t.Parallel()
	testutil.TestCalcAmountOut(t, r4Simulator(t), map[int]map[int]map[string]string{
		0: {1: { // mint sUSDe -> USDp, quoteIn pins
			"1":                        "1",
			"1000000":                  "1261969",
			"1000000000000000":         "1261969320000000",
			"1000000000000000000":      "1261969320000000000",
			"3000000000000000000":      "3785907960000000000",
			"100000000000000000000":    "126196932000000000000",
			"1000000000000000000000":   "1261969320000000000000",
			"10000000000000000000000":  "12619693200000000000000",
			"20000000000000000000000":  "25239386400000000000000",
			"22300000000000000000000":  "28141915836000000000000",
			"22333000000000000000000":  "28183560823560000000000",
			"114089695924557466773764": "143977695984920557645409",
			"114089695924557466773765": "143977695984920557645410",
		}},
		1: {0: { // burn USDp -> sUSDe, quoteIn pins; "" = on-chain revert / zero out
			"1":                        "",
			"1000000":                  "791852",
			"1000000000000000":         "791852803571686",
			"1000000000000000000":      "791852803571686335",
			"3000000000000000000":      "2375558410715059005",
			"100000000000000000000":    "79185280357168633527",
			"1000000000000000000000":   "704421162413595578624",
			"10000000000000000000000":  "",
			"20000000000000000000000":  "",
			"22300000000000000000000":  "",
			"22333000000000000000000":  "",
			"114089695924557466773764": "",
			"114089695924557466773765": "",
		}},
	})
}

// r4StateMirror reads the post-update state through JSON so it compiles pre-fix.
type r4StateMirror struct {
	Normalizer            string `json:"normalizer"`
	NormalizedStables     string `json:"normalizedStables"`
	TotalStablecoinIssued string `json:"totalStablecoinIssued"`
	Collaterals           map[string]struct {
		NormalizedStables         string `json:"normalizedStables"`
		StablecoinsIssued         string `json:"stablecoinsIssued"`
		StablecoinsFromCollateral string `json:"stablecoinsFromCollateral"`
		Balance                   string `json:"balance"`
	} `json:"collaterals"`
}

func r4Mirror(t *testing.T, sim *PoolSimulator) r4StateMirror {
	t.Helper()
	b, err := json.Marshal(Extra{Transmuter: sim.Transmuter})
	require.NoError(t, err)
	var raw struct {
		Transmuter r4StateMirror `json:"transmuter"`
	}
	require.NoError(t, json.Unmarshal(b, &raw))
	return raw.Transmuter
}

func TestNormalizerUpdateBalanceNormalizerDeltas(t *testing.T) {
	t.Parallel()

	// mint 1e18 sUSDe -> 1261969320000000000 USDp; changeAmount = ceil(out * 1e27 / 0.7e27)
	sim := r4Simulator(t)
	out, err := sim.CalcAmountOut(pool.CalcAmountOutParams{
		TokenAmountIn: pool.TokenAmount{Token: r3Susde, Amount: big.NewInt(1e18)},
		TokenOut:      r3Usdp,
	})
	require.NoError(t, err)
	sim.UpdateBalance(pool.UpdateBalanceParams{
		TokenAmountIn:  pool.TokenAmount{Token: r3Susde, Amount: big.NewInt(1e18)},
		TokenAmountOut: *out.TokenAmountOut,
	})
	m := r4Mirror(t, sim)
	require.Equal(t, "34724851692040850407373", m.Collaterals[r3Susde].NormalizedStables)
	require.Equal(t, "162987082705539238248236", m.NormalizedStables)
	require.Equal(t, "114090957893877466773765", m.Collaterals[r3Susde].StablecoinsIssued) // total, as the getter returns
	require.Equal(t, "24307396184428595285161", m.Collaterals[r3Susde].StablecoinsFromCollateral)
	require.Equal(t, "114090957893877466773765", m.TotalStablecoinIssued)
	require.Equal(t, "28276925196538917881392", m.Collaterals[r3Susde].Balance)

	// burn 1e18 USDp -> 791852803571686335 sUSDe; changeAmount = floor(in * 1e27 / 0.7e27)
	sim = r4Simulator(t)
	out, err = sim.CalcAmountOut(pool.CalcAmountOutParams{
		TokenAmountIn: pool.TokenAmount{Token: r3Usdp, Amount: big.NewInt(1e18)},
		TokenOut:      r3Susde,
	})
	require.NoError(t, err)
	sim.UpdateBalance(pool.UpdateBalanceParams{
		TokenAmountIn:  pool.TokenAmount{Token: r3Usdp, Amount: big.NewInt(1e18)},
		TokenAmountOut: *out.TokenAmountOut,
	})
	m = r4Mirror(t, sim)
	require.Equal(t, "34721620307297993264516", m.Collaterals[r3Susde].NormalizedStables)
	require.Equal(t, "162983851320796381105379", m.NormalizedStables)
	require.Equal(t, "24305134215108595285161", m.Collaterals[r3Susde].StablecoinsFromCollateral)
	require.Equal(t, "114088695924557466773765", m.Collaterals[r3Susde].StablecoinsIssued)
	require.Equal(t, "114088695924557466773765", m.TotalStablecoinIssued)
	require.Equal(t, "28275133343735346195057", m.Collaterals[r3Susde].Balance)
}

func TestNormalizerBurnBoundariesWithNormalizer(t *testing.T) {
	t.Parallel()
	sim := r4Simulator(t)
	// Single-segment burn curve (n==1 early return, Swapper.sol:446-448) so the quote succeeds
	// and the swap reaches the changeAmount checks; the 3-segment r3 curve hits MAX_BURN_FEE
	// (InvalidSwap) first at these sizes, exactly as the chain does.
	collat := sim.Transmuter.Collaterals[r3Susde]
	collat.Fees.XFeeBurn = []*uint256.Int{uint256.NewInt(1_000_000_000)}
	collat.Fees.YFeeBurn = []*uint256.Int{uint256.NewInt(500_000)}
	sim.Transmuter.Collaterals[r3Susde] = collat
	// floor(amountIn * 10/7) == ts.normalizedStables -> CannotBurnAllStableIssued on-chain
	bigAmt, _ := new(big.Int).SetString("114089695924557466773765", 10)
	_, err := sim.CalcAmountOut(pool.CalcAmountOutParams{
		TokenAmountIn: pool.TokenAmount{Token: r3Usdp, Amount: bigAmt},
		TokenOut:      r3Susde,
	})
	require.ErrorIs(t, err, ErrCannotBurnAllStableIssued)
	// floor(amountIn * 10/7) > collat.normalizedStables (but < ts) -> per-collateral underflow
	overCollat, _ := new(big.Int).SetString("24306134215108595285162", 10)
	_, err = sim.CalcAmountOut(pool.CalcAmountOutParams{
		TokenAmountIn: pool.TokenAmount{Token: r3Usdp, Amount: overCollat},
		TokenOut:      r3Susde,
	})
	require.ErrorIs(t, err, ErrInsufficientStablecoinIssued)
}
func TestNormalizerTrackerReadsNormalizerSlot(t *testing.T) {
	t.Parallel()
	const (
		transmuter = "0x1250304f66404cd153fa39388ddcdaec7e0f1707"
		usde       = "0x5d3a1ff2b6bab83b63cd9ad0787074081a52ef34"
		usdp       = "0xbe65f0f410a72bec163dc65d46c83699e957d588"
	)
	nst, _ := new(big.Int).SetString("341614003100762111500864", 10)
	hyperparameters, err := HyperparametersArgument.Pack(big.NewInt(0), big.NewInt(0))
	require.NoError(t, err)
	packed := new(uint256.Int).Lsh(uint256.MustFromDecimal(r4Normalizer), 128)
	packed.Or(packed, uint256.MustFromBig(nst))

	responder := testutil.NewMethodResponder(t, transmuterABI, utilabi.Erc20ABI, storageReaderABI)
	responder.Set("getCollateralList", []common.Address{common.HexToAddress(usde)}).
		Set("getCollateralInfo", CollateralInfo{
			IsMintLive: 1, IsBurnLive: 1, Decimals: 18, NormalizedStables: nst,
			XFeeMint: []uint64{0}, YFeeMint: []int64{0}, XFeeBurn: []uint64{1_000_000_000}, YFeeBurn: []int64{0},
			ManagerData: ManagerData{SubCollaterals: []common.Address{}},
		}).
		Set("getOracle", uint8(EXTERNAL), uint8(STABLE), []byte{}, []byte{}, hyperparameters).
		Set("getIssuedByCollateral", nst, nst).
		Set("getStablecoinCap", big.NewInt(1)).
		Set("balanceOf", big.NewInt(1)).
		Set("getTotalIssued", nst).
		Set("extsload", [2][32]byte{packed.Bytes32(), {}})
	node := testutil.NewNodeStub(t, 999, 53407824, func(c testutil.NodeCall) ([]byte, error) {
		ret, _, err := testutil.Multicall(*c.To, c.Data, c.Block, 1, responder.Respond)
		return ret, err
	})
	poolIn := entity.Pool{
		Address: transmuter, Exchange: string(valueobject.ExchangeParallelParallelizer), Type: DexType,
		Tokens:   []*entity.PoolToken{{Address: usdp, Decimals: 18}},
		Reserves: []string{"0"},
	}
	tracked, err := NewPoolTracker(&Config{Transmuter: transmuter}, node.Client()).GetNewPoolState(
		t.Context(), poolIn, pool.GetNewPoolStateParams{},
	)
	require.NoError(t, err)
	var extra Extra
	require.NoError(t, json.Unmarshal([]byte(tracked.Extra), &extra))
	require.Equal(t, r4Normalizer, extra.Transmuter.Normalizer.Dec())
	require.Equal(t, "341614003100762111500864", extra.Transmuter.NormalizedStables.Dec())

	// zero slot (missing/corrupt read) must fall back to BASE_27 behaviour
	responder.Set("extsload", [2][32]byte{})
	tracked, err = NewPoolTracker(&Config{Transmuter: transmuter}, node.Client()).GetNewPoolState(
		t.Context(), poolIn, pool.GetNewPoolStateParams{},
	)
	require.NoError(t, err)
	extra = Extra{}
	require.NoError(t, json.Unmarshal([]byte(tracked.Extra), &extra))
	require.Nil(t, extra.Transmuter.Normalizer)
	require.Nil(t, extra.Transmuter.NormalizedStables)
	sim, err := NewPoolSimulator(tracked)
	require.NoError(t, err)
	require.Equal(t, BASE_27, sim.Transmuter.getNormalizer())
}
