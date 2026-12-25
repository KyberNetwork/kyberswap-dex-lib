package liquid

import (
	"math/big"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/goccy/go-json"
	"github.com/holiman/uint256"
	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/big256"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/bignumber"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/testutil"
)

const (
	lhype          = "0x5748ae796ae46a4f1348a1693de4b50560485562"
	whype          = "0x5555555555555555555555555555555555555555"
	lhypeDepositor = "0x6e358dd1204c3fb1d24e569df0899f48fabe5337"
	sthype         = "0xffaa4a3d97fe9107cef8a3f48c069f577ff76cc1"
	// accountant.getRateInQuoteSafe(WHYPE) on hyperevm at block 49190448.
	lhypeRate = "1030663339500000000"
)

func newLHypeSim(t *testing.T, mutate func(*Extra)) *PoolSimulator {
	rate := big256.New(lhypeRate)
	extra := Extra{AssetData: []Asset{{AllowDeposits: true}}, RateInQuote: []*uint256.Int{rate}}
	if mutate != nil {
		mutate(&extra)
	}
	extraBytes, _ := json.Marshal(extra)
	staticBytes, _ := json.Marshal(StaticExtra{
		Teller:        hexAddr("0xfd83c1ca0c04e096d129275126fade1dc45bf4f0"),
		SimpleTeller:  true,
		Depositor:     hexAddr(lhypeDepositor),
		Accountant:    hexAddr("0xce621a3ca6f72706678cff0572ae8d15e5f001c3"),
		CommunityCode: "kyberswap",
	})
	sim, err := NewPoolSimulator(entity.Pool{
		Address:     lhype,
		Exchange:    "etherfi-liquid",
		Type:        DexType,
		Reserves:    []string{unlimitedReserve, unlimitedReserve},
		Tokens:      []*entity.PoolToken{{Address: lhype, Decimals: 18}, {Address: whype, Decimals: 18}},
		Extra:       string(extraBytes),
		StaticExtra: string(staticBytes),
	})
	require.NoError(t, err)
	return sim
}

func calc(sim *PoolSimulator, amt string) (*testutil.CalcAmountOutResult, error) {
	in, _ := new(big.Int).SetString(amt, 10)
	return testutil.LegacySim{IPoolSim: sim}.CalcAmountOut(testutil.CalcAmountOutParams{
		TokenAmountIn: pool.TokenAmount{Token: whype, Amount: in},
		TokenOut:      lhype,
	})
}

// Expected shares are the on-chain teller.deposit results (anvil fork of hyperevm block 49190448).
func TestCalcAmountOut_MatchesOnChainTeller(t *testing.T) {
	sim := newLHypeSim(t, nil)
	for in, want := range map[string]string{
		"1000000000000000000": "970248927729518800",
		"1000000000000000001": "970248927729518801", // floors, not rounds
		"7":                   "6",
	} {
		res, err := calc(sim, in)
		require.NoError(t, err)
		require.Equal(t, want, res.TokenAmountOut.Amount.String(), "in=%s", in)
		require.Equal(t, simpleTellerGas, res.Gas)
	}
}

func TestCalcAmountOut_RejectsWhatTellerReverts(t *testing.T) {
	for name, mutate := range map[string]func(*Extra){
		"teller paused":    func(e *Extra) { e.IsTellerPaused = true },
		"share lock":       func(e *Extra) { e.ShareLockPeriod = 1 },
		"asset removed":    func(e *Extra) { e.AssetData[0].AllowDeposits = false },
		"accountant pause": func(e *Extra) { e.RateInQuote[0] = nil },
	} {
		t.Run(name, func(t *testing.T) {
			_, err := calc(newLHypeSim(t, mutate), "1000000000000000000")
			require.Error(t, err)
		})
	}
}

// Only deposits exist; an exact-out route search still quotes share -> asset. Share -> share reaches the asset
// lookup with index 0 unless tokenIn itself is rejected.
func TestCalcAmountOut_ShareTokenInIsRejected(t *testing.T) {
	sim := newLHypeSim(t, nil)
	for _, tokenOut := range []string{whype, lhype} {
		t.Run(tokenOut, func(t *testing.T) {
			require.NotPanics(t, func() {
				res, err := testutil.LegacySim{IPoolSim: sim}.CalcAmountOut(testutil.CalcAmountOutParams{
					TokenAmountIn: pool.TokenAmount{Token: lhype, Amount: bignumber.NewBig10("1000000000000000000")},
					TokenOut:      tokenOut,
				})
				require.ErrorIs(t, err, ErrInvalidToken)
				require.Nil(t, res)
			})
		})
	}
}

func TestCalcAmountOut_NonShareTokenOutIsRejected(t *testing.T) {
	sim := newLHypeSim(t, nil)
	for _, tokenOut := range []string{
		whype, // the asset itself
		sthype,
		"0x1111111111111111111111111111111111111111",
	} {
		t.Run(tokenOut, func(t *testing.T) {
			require.NotPanics(t, func() {
				res, err := testutil.LegacySim{IPoolSim: sim}.CalcAmountOut(testutil.CalcAmountOutParams{
					TokenAmountIn: pool.TokenAmount{Token: whype, Amount: bignumber.NewBig10("1000000000000000000")},
					TokenOut:      tokenOut,
				})
				require.ErrorIs(t, err, ErrInvalidToken)
				require.Nil(t, res)
			})
		})
	}
}

func TestSimpleTellerRouting(t *testing.T) {
	sim := newLHypeSim(t, nil)
	require.Equal(t, []string{whype}, sim.CanSwapTo(lhype))
	require.Equal(t, []string{lhype}, sim.CanSwapFrom(whype))
	require.Nil(t, sim.CanSwapFrom(lhype))
	// The executor calls Depositor.deposit, which pulls the asset, so the Depositor is approved.
	meta := sim.GetMetaInfo(whype, lhype).(MetaInfo)
	require.Equal(t, hexAddr(lhypeDepositor), meta.ApprovalAddress)
	require.Equal(t, hexAddr(lhypeDepositor), meta.Depositor)
	require.Equal(t, "kyberswap", meta.CommunityCode)
	require.Equal(t, hexAddr("0xfd83c1ca0c04e096d129275126fade1dc45bf4f0"), meta.Teller)
	require.Equal(t, hexAddr("0x0"), meta.LiquidRefer)
}

func hexAddr(s string) common.Address { return common.HexToAddress(s) }
