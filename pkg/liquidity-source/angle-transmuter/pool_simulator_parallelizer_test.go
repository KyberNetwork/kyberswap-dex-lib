package angletransmuter

import (
	"testing"

	"github.com/goccy/go-json"
	"github.com/holiman/uint256"
	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/testutil"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/valueobject"
)

func TestParallelizerBurnMatchesIncidentQuotes(t *testing.T) {
	t.Parallel()

	const (
		transmuter = "0x6efeddf9269c3683ba516cb0e2124fe335f262a2"
		susde      = "0x9d39a5de30e57443bff2a8307a4256c8797a3497"
		usdp       = "0x9b3a8f7cec208e247d97dee13313690977e24459"
	)
	extra, err := json.Marshal(Extra{Transmuter: TransmuterState{
		TotalStablecoinIssued: setUInt("162985279892224952533950"),
		Collaterals: map[string]CollateralState{
			susde: {
				IsBurnLive:                true,
				Balance:                   setUInt("28275925196538917881392"),
				NormalizedStables:         setUInt("34723048878726564693087"),
				StablecoinsFromCollateral: setUInt("34723048878726564693087"),
				StablecoinsIssued:         setUInt("34723048878726564693087"),
				StablecoinCap:             setUInt("3500000000000000000000000"),
				Fees: Fees{
					XFeeMint: []*uint256.Int{uint256.NewInt(0), uint256.NewInt(940_000_000), uint256.NewInt(950_000_000)},
					YFeeMint: []*uint256.Int{uint256.NewInt(0), uint256.NewInt(0), setUInt("999999999999")},
					XFeeBurn: []*uint256.Int{uint256.NewInt(1_000_000_000), uint256.NewInt(210_000_000), uint256.NewInt(200_000_000)},
					YFeeBurn: []*uint256.Int{uint256.NewInt(500_000), uint256.NewInt(500_000), uint256.NewInt(999_000_000)},
				},
				Config: Oracle{
					OracleType: MAX,
					TargetType: MAX,
					OracleFeed: OracleFeed{Max: setUInt("1262229540000000000")},
					TargetFeed: OracleFeed{Max: setUInt("1261969320000000000")},
					Hyperparameters: Hyperparameters{
						UserDeviation:      uint256.NewInt(0),
						BurnRatioDeviation: setUInt("500000000000000"),
					},
				},
			},
		},
	}})
	require.NoError(t, err)
	simulator, err := NewPoolSimulator(entity.Pool{
		Address:  transmuter,
		Exchange: string(valueobject.ExchangeParallelParallelizer),
		Type:     DexType,
		Tokens: []*entity.PoolToken{
			{Address: susde, Decimals: 18},
			{Address: usdp, Decimals: 18},
		},
		Reserves:    []string{"28275925196538917881392", defaultReserve},
		Extra:       string(extra),
		BlockNumber: 26589900,
	})
	require.NoError(t, err)

	testutil.TestCalcAmountOut(t, simulator, map[int]map[int]map[string]string{
		1: {0: {
			"1000000000000000000":     "791852803571686335",
			"100000000000000000000":   "79185280357168633527",
			"1000000000000000000000":  "764886309417391092639",
			"2657491125351967732872":  "1301626674616625027591",
			"2657491125351967732873":  "",
			"3000000000000000000000":  "",
			"12244230000000000000000": "",
		}},
	})
}
