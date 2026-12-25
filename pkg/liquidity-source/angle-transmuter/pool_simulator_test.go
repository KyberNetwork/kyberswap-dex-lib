package angletransmuter

import (
	"math/big"
	"testing"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/goccy/go-json"
	"github.com/holiman/uint256"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/testutil"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/valueobject"
)

func setUInt(s string) *uint256.Int {
	bigInt, ok := big.NewInt(0).SetString(s, 10)
	if !ok {
		return nil
	}
	return uint256.MustFromBig(bigInt)
}

func decBig(s string) *big.Int { v, _ := new(big.Int).SetString(s, 10); return v }

// Ethereum agEUR transmuter, tx 0x4d103fff4e73fc78533cde4aa4fe2cce1da044b4fc4d9439d4f0fd997b2f1e02.
func getPool() PoolSimulator {
	return PoolSimulator{
		Sim: pool.Sim{Info: pool.SimInfo{
			Tokens: []string{"0x1abaea1f7c830bd89acc67ec4af516284b1bc33c", "0x1a7e4e63778b4f12a199c062f3efdd288afcbce8"},
		}},
		Decimals: []uint8{6, 18},
		Transmuter: TransmuterState{
			TotalStablecoinIssued: setUInt("11600921906778307242249332"),
			Collaterals: map[string]CollateralState{
				"0x1abaea1f7c830bd89acc67ec4af516284b1bc33c": {
					IsManaged:                 false,
					IsBurnLive:                true,
					IsMintLive:                true,
					StablecoinsIssued:         setUInt("11600921906778307242249332"),
					StablecoinsFromCollateral: setUInt("2404480312662610902608440"),
					Balance:                   setUInt("10000000000000000000000"),
					NormalizedStables:         setUInt("2937103992038868395710"),
					Fees: Fees{
						XFeeMint: []*uint256.Int{
							uint256.NewInt(0), uint256.NewInt(690000000), uint256.NewInt(700000000),
						},
						YFeeMint: []*uint256.Int{
							uint256.NewInt(0), uint256.NewInt(0), uint256.NewInt(999999999999),
						},
						XFeeBurn: []*uint256.Int{uint256.NewInt(1000000000)},
						YFeeBurn: []*uint256.Int{uint256.NewInt(0)},
					},
					Config: Oracle{
						TargetType: STABLE,
						OracleType: PYTH,
						Hyperparameters: Hyperparameters{
							UserDeviation:      uint256.NewInt(1000000000000000),
							BurnRatioDeviation: uint256.NewInt(0),
						},
						TargetFeed: OracleFeed{},
						OracleFeed: OracleFeed{
							IsPyth: true,
							Pyth: &Pyth{
								FeedIds:      []string{"0x76fa85158bf14ede77087fe3ae472f66213f6ea2f5b411cb2de472794990fa5c", "0xa995d00bb36a63cef7fd2c287dc105fc8f3d93779f062f09551b0af3e81ec30b"},
								IsMultiplied: []uint8{1, 0},
								StalePeriods: []uint32{60, 60},
								PythState: []PythState{
									{
										Price:     uint256.NewInt(115186038),
										Expo:      uint256.MustFromBig(big.NewInt(-8)),
										Timestamp: uint256.NewInt(uint64(time.Now().Unix())), // fresh: staleness never trips in pricing tests
									},
									{
										Price:     uint256.NewInt(115218),
										Expo:      uint256.MustFromBig(big.NewInt(-5)),
										Timestamp: uint256.NewInt(uint64(time.Now().Unix())),
									},
								},
							},
						},
					},
				},
				"0x2f123cf3f37ce3328cc9b5b8415f9ec5109b45e7": {
					IsManaged:                 false,
					IsBurnLive:                true,
					IsMintLive:                true,
					StablecoinsIssued:         setUInt("11600921906778307242249332"),
					StablecoinsFromCollateral: setUInt("2404480312662610902608440"),
					Balance:                   setUInt("10000000000000000000000"),
					NormalizedStables:         setUInt("2937103992038868395710"),
					Config: Oracle{
						TargetType: MAX,
						OracleType: CHAINLINK_FEEDS,
						Hyperparameters: Hyperparameters{
							UserDeviation:      uint256.NewInt(0),
							BurnRatioDeviation: uint256.NewInt(1000000000000000),
						},
						TargetFeed: OracleFeed{
							Max: setUInt("124535000000000000000"),
						},
						OracleFeed: OracleFeed{
							IsChainLink: true,
							Chainlink: &Chainlink{
								CircuitChainlink: []common.Address{
									common.HexToAddress("0x6E27A25999B3C665E44D903B2139F5a4Be2B6C26"),
								},
								CircuitChainIsMultiplied: []uint8{1},
								Answers:                  []*uint256.Int{setUInt("12429000000")},
								ChainlinkDecimals:        []uint8{8},
								StalePeriods:             []uint32{86400},
								UpdatedAt:                []uint64{uint64(time.Now().Unix())}, // fresh: staleness never trips in pricing tests
							},
						},
					},
				},
				"0x3f95aa88ddbb7d9d484aa3d482bf0a80009c52c9": {
					IsManaged:                 false,
					IsBurnLive:                true,
					IsMintLive:                true,
					StablecoinsIssued:         setUInt("11600921906778307242249332"),
					StablecoinsFromCollateral: setUInt("2404480312662610902608440"),
					Balance:                   setUInt("10000000000000000000000"),
					NormalizedStables:         setUInt("2937103992038868395710"),
					Config: Oracle{
						TargetType: MAX,
						OracleType: CHAINLINK_FEEDS,
						Hyperparameters: Hyperparameters{
							UserDeviation:      uint256.NewInt(0),
							BurnRatioDeviation: uint256.NewInt(2000000000000000),
						},
						TargetFeed: OracleFeed{
							Max: setUInt("5462000000000000000"),
						},
						OracleFeed: OracleFeed{
							IsChainLink: true,
							Chainlink: &Chainlink{
								CircuitChainlink: []common.Address{
									common.HexToAddress("0x475855DAe09af1e3f2d380d766b9E630926ad3CE"),
								},
								CircuitChainIsMultiplied: []uint8{1},
								Answers:                  []*uint256.Int{setUInt("546200000")},
								ChainlinkDecimals:        []uint8{8},
								StalePeriods:             []uint32{86400},
								UpdatedAt:                []uint64{uint64(time.Now().Unix())},
							},
						},
					},
				},
				"0x3ee320c9f73a84d1717557af00695a34b26d1f1d": {
					IsManaged:                 false,
					IsBurnLive:                true,
					IsMintLive:                true,
					StablecoinsIssued:         setUInt("11600921906778307242249332"),
					StablecoinsFromCollateral: setUInt("2404480312662610902608440"),
					Balance:                   setUInt("10000000000000000000000"),
					NormalizedStables:         setUInt("2937103992038868395710"),
					Config: Oracle{
						TargetType: MORPHO_ORACLE,
						OracleType: NO_ORACLE,
						Hyperparameters: Hyperparameters{
							UserDeviation:      uint256.NewInt(0),
							BurnRatioDeviation: uint256.NewInt(0),
						},
						TargetFeed: OracleFeed{
							IsMorpho: true,
							Morpho: &Morpho{
								NormalizationFactor: setUInt("1000000000000000000"),
								Price:               setUInt("1030046000000000000000000000000000000"),
							},
						},
						OracleFeed: OracleFeed{},
					},
				},
				"0x5f7827fdeb7c20b443265fc2f40845b715385ff2": {
					IsManaged:                 false,
					IsBurnLive:                true,
					IsMintLive:                true,
					StablecoinsIssued:         setUInt("11600921906778307242249332"),
					StablecoinsFromCollateral: setUInt("2404480312662610902608440"),
					Balance:                   setUInt("10000000000000000000000"),
					NormalizedStables:         setUInt("2937103992038868395710"),
					Config: Oracle{
						TargetType:      STABLE,
						OracleType:      NO_ORACLE,
						Hyperparameters: Hyperparameters{UserDeviation: uint256.NewInt(0), BurnRatioDeviation: uint256.NewInt(0)},
						TargetFeed:      OracleFeed{},
						OracleFeed:      OracleFeed{},
					},
				},
			},
		},
	}
}

// Single-collateral view of getPool, tx 0x0138aa67f964465cdfc6dcac3581471c63ac044f7dce3d283e75ce23790c7093.
func getMintPool() PoolSimulator {
	p := getPool()
	collat := p.Transmuter.Collaterals["0x1abaea1f7c830bd89acc67ec4af516284b1bc33c"]
	p.Transmuter.Collaterals = map[string]CollateralState{"0x1abaea1f7c830bd89acc67ec4af516284b1bc33c": collat}
	return p
}

// Tx on chain: 0xd1462167e4f79bdd69dcccdc9ff9c0b6fed665b2e44de993ebd8285fb0079411
func getMintPoolUSD() PoolSimulator {
	return PoolSimulator{
		Sim: pool.Sim{Info: pool.SimInfo{
			Tokens: []string{"0xbeef01735c132ada46aa9aa4c54623caa92a64cb", "0x0000206329b97db379d5e1bf586bbdb969c63274"},
		}},
		Decimals: []uint8{18, 18},
		Transmuter: TransmuterState{
			TotalStablecoinIssued: setUInt("12394643135438408381545155"),
			Collaterals: map[string]CollateralState{
				"0xbeef01735c132ada46aa9aa4c54623caa92a64cb": {
					IsManaged:                 false,
					IsBurnLive:                true,
					IsMintLive:                true,
					StablecoinsIssued:         setUInt("12394643135438408381545155"),
					StablecoinsFromCollateral: setUInt("11160955122463689430059999"),
					NormalizedStables:         setUInt("2937103992038868395710"),
					Fees: Fees{
						XFeeMint: []*uint256.Int{
							uint256.NewInt(0), uint256.NewInt(940000000), uint256.NewInt(950000000),
						},
						YFeeMint: []*uint256.Int{
							uint256.NewInt(500000), uint256.NewInt(500000), uint256.NewInt(999999999999),
						},
						XFeeBurn: []*uint256.Int{uint256.NewInt(1000000000), uint256.NewInt(310000000), uint256.NewInt(300000000)},
						YFeeBurn: []*uint256.Int{uint256.NewInt(500000), uint256.NewInt(500000), uint256.NewInt(999000000)},
					},
					Config: Oracle{
						TargetType: MAX,
						OracleType: MORPHO_ORACLE,
						Hyperparameters: Hyperparameters{
							UserDeviation:      uint256.NewInt(0),
							BurnRatioDeviation: uint256.NewInt(500000000000000),
						},
						TargetFeed: OracleFeed{
							Max: setUInt("1089431838480000000"),
						},
						OracleFeed: OracleFeed{
							IsMorpho: true,
							Morpho: &Morpho{
								NormalizationFactor: setUInt("1000000000000000000"),
								Price:               setUInt("1089563197304690000000000000000000000"),
							},
						},
					},
				},
			},
		},
	}
}

// Sonic USDp transmuter, txs 0x6ac61aca988adfddc56f7a792ae39597c7e25c152f6b0a3d60ecbe2d0507afe5
// and 0x95922b141227ccc542727f9a1501c91dface2c14bd3d52b63807ef25266c0a59.
func getParallelPool() PoolSimulator {
	return PoolSimulator{
		Sim: pool.Sim{Info: pool.SimInfo{
			Tokens: []string{
				"0xd3DCe716f3eF535C5Ff8d041c1A41C3bd89b97aE", // scUSD
				"0xA19ebd8f9114519bF947671021c01d152c3777E4", // ygami_scUSD
				"0x08417cdb7F52a5021bB4eb6E0deAf3f295c3f182", // USDp
			},
		}},
		Decimals: []uint8{6, 6, 18},
		Transmuter: TransmuterState{
			TotalStablecoinIssued: setUInt("493987443536936298347938"),
			Collaterals: map[string]CollateralState{
				"0xd3DCe716f3eF535C5Ff8d041c1A41C3bd89b97aE": {
					IsManaged:                 false,
					IsBurnLive:                true,
					IsMintLive:                true,
					StablecoinsIssued:         setUInt("493987443536936298347938"),
					StablecoinsFromCollateral: setUInt("635900392473983000000000"),
					Balance:                   setUInt("10000000000000000000000"),
					NormalizedStables:         setUInt("2937103992038868395710"),
					Fees: Fees{
						XFeeMint: []*uint256.Int{uint256.NewInt(0)},
						YFeeMint: []*uint256.Int{uint256.NewInt(0)},
						XFeeBurn: []*uint256.Int{uint256.NewInt(1000000000)},
						YFeeBurn: []*uint256.Int{uint256.NewInt(0)},
					},
					Config: Oracle{
						TargetType: STABLE,
						OracleType: CHAINLINK_FEEDS,
						Hyperparameters: Hyperparameters{
							UserDeviation:      uint256.NewInt(500000000000000),
							BurnRatioDeviation: uint256.NewInt(0),
						},
						TargetFeed: OracleFeed{},
						OracleFeed: OracleFeed{
							IsChainLink: true,
							Chainlink: &Chainlink{
								CircuitChainlink: []common.Address{
									common.HexToAddress("0xACE5e348a341a740004304c2c228Af1A4581920F"),
								},
								CircuitChainIsMultiplied: []uint8{1},
								Answers:                  []*uint256.Int{setUInt("99860115")},
								ChainlinkDecimals:        []uint8{8},
								StalePeriods:             []uint32{90000},
								UpdatedAt:                []uint64{uint64(time.Now().Unix())},
							},
						},
					},
				},
				"0xA19ebd8f9114519bF947671021c01d152c3777E4": {
					IsManaged:                 false,
					IsBurnLive:                true,
					IsMintLive:                true,
					StablecoinsIssued:         setUInt("493987443536936298347938"),
					StablecoinsFromCollateral: setUInt("975625588650474856000000"),
					Balance:                   setUInt("10000000000000000000000"),
					NormalizedStables:         setUInt("2937103992038868395710"),
					Fees: Fees{
						XFeeMint: []*uint256.Int{uint256.NewInt(0)},
						YFeeMint: []*uint256.Int{uint256.NewInt(0)},
						XFeeBurn: []*uint256.Int{uint256.NewInt(1000000000)},
						YFeeBurn: []*uint256.Int{uint256.NewInt(500000)},
					},
					Config: Oracle{
						TargetType: MAX,
						OracleType: MORPHO_ORACLE,
						Hyperparameters: Hyperparameters{
							UserDeviation:      uint256.NewInt(0),
							BurnRatioDeviation: uint256.NewInt(500000000000000),
						},
						TargetFeed: OracleFeed{
							Max: setUInt("998767916392050000"),
						},
						OracleFeed: OracleFeed{
							IsMorpho: true,
							Morpho: &Morpho{
								NormalizationFactor: setUInt("1000000000000000000"),
								Price:               setUInt("998775905201250000000000000000000000"),
							},
						},
					},
				},
			},
		},
	}
}

// Burn oracle read pins per collateral: raw target/oracle reads, UserDeviation-adjusted
// spot/target, and the BurnRatioDeviation-adjusted burn ratio. Ethereum tx
// 0x4d103fff4e73fc78533cde4aa4fe2cce1da044b4fc4d9439d4f0fd997b2f1e02 (traces 25.6/32/58/72/84),
// Sonic txs 0x6ac61aca... and 0x95922b14....
func TestReadBurnChainPins(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name       string
		sonic      bool
		collateral string
		target     string
		oracle     string
		spot       string
		targetAdj  string
		ratio      string
	}{
		{"EURC pyth", false, "0x1abaea1f7c830bd89acc67ec4af516284b1bc33c",
			"1000000000000000000", "999722595427797739", "1000000000000000000", "1000000000000000000", "1000000000000000000"},
		{"collat2 chainlink", false, "0x2f123cf3f37ce3328cc9b5b8415f9ec5109b45e7",
			"124535000000000000000", "124290000000000000000", "124290000000000000000", "124535000000000000000", "998032681575460713"},
		{"collat3 chainlink", false, "0x3f95aa88ddbb7d9d484aa3d482bf0a80009c52c9",
			"5462000000000000000", "5462000000000000000", "5462000000000000000", "5462000000000000000", "1000000000000000000"},
		{"collat4 morpho", false, "0x3ee320c9f73a84d1717557af00695a34b26d1f1d",
			"1030046000000000000", "1030046000000000000", "1030046000000000000", "1030046000000000000", "1000000000000000000"},
		{"collat5 stable", false, "0x5f7827fdeb7c20b443265fc2f40845b715385ff2",
			"1000000000000000000", "1000000000000000000", "1000000000000000000", "1000000000000000000", "1000000000000000000"},
		{"scUSD chainlink", true, "0xd3DCe716f3eF535C5Ff8d041c1A41C3bd89b97aE",
			"1000000000000000000", "998601150000000000", "998601150000000000", "1000000000000000000", "998601150000000000"},
		{"ygami morpho", true, "0xA19ebd8f9114519bF947671021c01d152c3777E4",
			"998767916392050000", "998775905201250000", "998775905201250000", "998767916392050000", "1000000000000000000"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			p := getPool()
			if tc.sonic {
				p = getParallelPool()
			}
			cfg := p.Transmuter.Collaterals[tc.collateral].Config
			targetPrice, err := p._read(cfg.TargetType, cfg.TargetFeed, BASE_18)
			require.NoError(t, err)
			require.Equal(t, tc.target, targetPrice.Dec())
			oraclePrice, err := p._read(cfg.OracleType, cfg.OracleFeed, targetPrice)
			require.NoError(t, err)
			require.Equal(t, tc.oracle, oraclePrice.Dec())

			spot, target, err := p._readSpotAndTarget(tc.collateral)
			require.NoError(t, err)
			require.Equal(t, tc.spot, spot.Dec())
			require.Equal(t, tc.targetAdj, target.Dec())

			oracleValue, ratio, err := p._readBurn(tc.collateral)
			require.NoError(t, err)
			require.Equal(t, spot, oracleValue)
			require.Equal(t, tc.ratio, ratio.Dec())
		})
	}
}

// Mint oracle read pins: UserDeviation-adjusted spot/target and the mint oracle value.
// Ethereum txs 0x0138aa67... and 0xd1462167... (trace 14.1), Sonic txs 0x28591d1a... and 0x3e38ff09....
func TestReadMintChainPins(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name       string
		pool       func() PoolSimulator
		collateral string
		spot       string
		target     string
		mint       string
	}{
		{"EURC pyth", getMintPool, "0x1abaea1f7c830bd89acc67ec4af516284b1bc33c",
			"1000000000000000000", "1000000000000000000", "1000000000000000000"},
		{"USD morpho", getMintPoolUSD, "0xbeef01735c132ada46aa9aa4c54623caa92a64cb",
			"1089563197304690000", "1089431838480000000", "1089431838480000000"},
		{"scUSD chainlink", getParallelPool, "0xd3DCe716f3eF535C5Ff8d041c1A41C3bd89b97aE",
			"998601150000000000", "1000000000000000000", "998601150000000000"},
		{"ygami morpho", getParallelPool, "0xA19ebd8f9114519bF947671021c01d152c3777E4",
			"998775905201250000", "998767916392050000", "998767916392050000"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			p := tc.pool()
			spot, target, err := p._readSpotAndTarget(tc.collateral)
			require.NoError(t, err)
			require.Equal(t, tc.spot, spot.Dec())
			require.Equal(t, tc.target, target.Dec())
			oracleValue, err := p._readMint(tc.collateral)
			require.NoError(t, err)
			require.Equal(t, tc.mint, oracleValue.Dec())
		})
	}
}

func TestGetBurnOracleChainPins(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name       string
		pool       func() PoolSimulator
		collateral string
		oracle     string
		minRatio   string
	}{
		{"EURC", getPool, "0x1abaea1f7c830bd89acc67ec4af516284b1bc33c",
			"1000000000000000000", "998032681575460713"},
		{"scUSD", getParallelPool, "0xd3DCe716f3eF535C5Ff8d041c1A41C3bd89b97aE",
			"998601150000000000", "998601150000000000"},
		{"ygami", getParallelPool, "0xA19ebd8f9114519bF947671021c01d152c3777E4",
			"998775905201250000", "998601150000000000"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			p := tc.pool()
			oracleValue, minRatio, err := p._getBurnOracle(tc.collateral)
			require.NoError(t, err)
			require.Equal(t, tc.oracle, oracleValue.Dec())
			require.Equal(t, tc.minRatio, minRatio.Dec())
		})
	}
}

// End-to-end burn quotes pinned on chain: Ethereum tx 0x4d103fff..., Sonic txs 0x6ac61aca... / 0x95922b14....
func TestCalcAmountOutChainPins(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name     string
		pool     func() PoolSimulator
		tokenIn  string
		tokenOut string
		amountIn string
		expected string
	}{
		{"agEUR to EURC", getPool, "0x1a7e4e63778b4f12a199c062f3efdd288afcbce8", "0x1abaea1f7c830bd89acc67ec4af516284b1bc33c",
			"3390079323519859415728", "3383409958"},
		{"USDp to scUSD", getParallelPool, "0x08417cdb7F52a5021bB4eb6E0deAf3f295c3f182", "0xd3DCe716f3eF535C5Ff8d041c1A41C3bd89b97aE",
			"3390079323519859415728", "3390079323"},
		{"USDp to ygami", getParallelPool, "0x08417cdb7F52a5021bB4eb6E0deAf3f295c3f182", "0xA19ebd8f9114519bF947671021c01d152c3777E4",
			"3390079323519859415728", "3387791420"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			p := tc.pool()
			res, err := testutil.LegacySim{IPoolSim: &p}.CalcAmountOut(testutil.CalcAmountOutParams{
				TokenAmountIn: pool.TokenAmount{Token: tc.tokenIn, Amount: setUInt(tc.amountIn).ToBig()},
				TokenOut:      tc.tokenOut,
			})
			require.NoError(t, err)
			require.Equal(t, tc.expected, res.TokenAmountOut.Amount.String())
		})
	}
}

func TestCalcAmountOut_InvalidTokensRejected(t *testing.T) {
	const (
		collateral = "0x1abaea1f7c830bd89acc67ec4af516284b1bc33c"
		agToken    = "0x1a7e4e63778b4f12a199c062f3efdd288afcbce8"
	)

	testCases := []struct {
		name     string
		mutate   func(p *PoolSimulator)
		tokenIn  string
		tokenOut string
	}{
		{name: "agToken to itself", tokenIn: agToken, tokenOut: agToken},
		{name: "collateral to itself", tokenIn: collateral, tokenOut: collateral},
		{
			name:     "collateral missing from state",
			mutate:   func(p *PoolSimulator) { delete(p.Transmuter.Collaterals, collateral) },
			tokenIn:  collateral,
			tokenOut: agToken,
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			p := getPool()
			if tc.mutate != nil {
				tc.mutate(&p)
			}

			var res *testutil.CalcAmountOutResult
			var err error
			require.NotPanics(t, func() {
				res, err = testutil.LegacySim{IPoolSim: &p}.CalcAmountOut(testutil.CalcAmountOutParams{
					TokenAmountIn: pool.TokenAmount{Token: tc.tokenIn, Amount: setUInt("1000000000000000000").ToBig()},
					TokenOut:      tc.tokenOut,
				})
			})
			require.Nil(t, res)
			require.ErrorIs(t, err, ErrInvalidToken)
		})
	}
}

// Regression test for the Plasma/Arbitrum-style rail with zero mint history.
// Arbitrum USDA transmuter 0xd253b62108d1831aed298fc2434a5a8e4e418053 holds USDC as its
// only collateral with getIssuedByCollateral(USDC) = 0; every burn size reverts on-chain
// in Swapper._swap with an arithmetic underflow on normalizedStables.
func TestCalcAmountOut_burn_zero_issuance_rejected(t *testing.T) {
	const (
		usdc = "0xaf88d065e77c8cc2239327c5edb3a432268e5831"
		usda = "0x0000206329b97db379d5e1bf586bbdb969c63274"
	)
	p := PoolSimulator{
		Sim: pool.Sim{Info: pool.SimInfo{
			Tokens: []string{usdc, usda},
		}},
		Decimals: []uint8{6, 18},
		Transmuter: TransmuterState{
			// Values mirror the router-api snapshot of pool 0xd253b62108d1831aed298fc2434a5a8e4e418053:
			// totalStablecoinIssued=0, USDC collateral stablecoinsIssued=0, normalizedStables=0, balance=2215112.
			TotalStablecoinIssued: uint256.NewInt(0),
			Collaterals: map[string]CollateralState{
				usdc: {
					IsBurnLive:        true,
					IsMintLive:        true,
					StablecoinsIssued: uint256.NewInt(0),
					NormalizedStables: uint256.NewInt(0),
					Balance:           setUInt("2215112"),
					Fees: Fees{
						XFeeBurn: []*uint256.Int{uint256.NewInt(0)},
						YFeeBurn: []*uint256.Int{uint256.NewInt(0)},
					},
					Config: Oracle{
						OracleType: STABLE,
						TargetType: STABLE,
						Hyperparameters: Hyperparameters{
							UserDeviation:      uint256.NewInt(0),
							BurnRatioDeviation: uint256.NewInt(0),
						},
					},
				},
			},
		},
	}

	amountIn := setUInt("1372531263530234068")

	collatInfo := p.Transmuter.Collaterals[usdc]
	amountOut, err := _quoteBurnExactInput(
		newBASE18(),
		newBASE18(),
		amountIn,
		&collatInfo,
		&p.Transmuter,
		p.Decimals[0],
	)
	assert.Nil(t, err)
	assert.Equal(t, setUInt("1372531"), amountOut)

	res, err := testutil.LegacySim{IPoolSim: &p}.CalcAmountOut(testutil.CalcAmountOutParams{
		TokenAmountIn: pool.TokenAmount{Token: usda, Amount: amountIn.ToBig()},
		TokenOut:      usdc,
	})
	assert.Nil(t, res)
	assert.ErrorIs(t, err, ErrInsufficientStablecoinIssued)
}

const (
	susdeTransmuter = "0x6efeddf9269c3683ba516cb0e2124fe335f262a2"
	susde           = "0x9d39a5de30e57443bff2a8307a4256c8797a3497"
	usdp            = "0x9b3a8f7cec208e247d97dee13313690977e24459"
)

// susdeCollateral mirrors the verified Ethereum sUSDe rail at block 26589900 (Sourcify facet
// 0x6c58bD89F3a50A97AE39136d4044b70034CfCE24). mintLive toggles the flag the fork override set
// so the mint pricing path can be exercised against on-chain quoteIn pins.
func susdeCollateral(mintLive bool) CollateralState {
	return CollateralState{
		IsBurnLive:                true,
		IsMintLive:                mintLive,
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
	}
}

func susdeSimulator(t *testing.T, mintLive bool) *PoolSimulator {
	t.Helper()
	extra, err := json.Marshal(Extra{Transmuter: TransmuterState{
		TotalStablecoinIssued: setUInt("162985279892224952533950"),
		Collaterals:           map[string]CollateralState{susde: susdeCollateral(mintLive)},
	}})
	require.NoError(t, err)
	sim, err := NewPoolSimulator(entity.Pool{
		Address:  susdeTransmuter,
		Exchange: string(valueobject.ExchangeParallelParallelizer),
		Type:     DexType,
		Tokens: []*entity.PoolToken{
			{Address: susde, Decimals: 18},
			{Address: usdp, Decimals: 18},
		},
		Reserves:    []string{"28275925196538917881392", defaultReserve},
		BlockNumber: 26589900,
		Extra:       string(extra),
	})
	require.NoError(t, err)
	return sim
}

func susdeBurnParams(amount string) testutil.CalcAmountOutParams {
	return testutil.CalcAmountOutParams{
		TokenAmountIn: pool.TokenAmount{Token: usdp, Amount: setUInt(amount).ToBig()},
		TokenOut:      susde,
	}
}

// Burn quotes from the parallelizer incident, pinned on chain at block 26589900; the boundary
// pair straddles the MAX_BURN_FEE revert.
func TestParallelizerBurnMatchesIncidentQuotes(t *testing.T) {
	t.Parallel()
	testutil.TestCalcAmountOut(t, testutil.LegacySim{IPoolSim: susdeSimulator(t, false)}, map[int]map[int]map[string]string{
		1: {0: {
			"1000000000000000000":    "791852803571686335",
			"100000000000000000000":  "79185280357168633527",
			"1000000000000000000000": "764886309417391092639",
			"2657491125351967732872": "1301626674616625027591",
			"2657491125351967732873": "",
		}},
	})
}

// A burn must drift the per-collateral exposure exactly as Swapper.sol:302-307 decrements
// collatInfo.normalizedStables and ts.normalizedStables. Pins are anvil fork quoteIn(1000 USDp)
// before and after applying the contract's post-burn storage deltas.
func TestUpdateBalanceBurnExposureDrift(t *testing.T) {
	t.Parallel()
	sim := susdeSimulator(t, false)

	first, err := testutil.LegacySim{IPoolSim: sim}.CalcAmountOut(susdeBurnParams("1000000000000000000000"))
	require.NoError(t, err)
	require.Equal(t, "764886309417391092639", first.TokenAmountOut.Amount.String())

	testutil.LegacySim{IPoolSim: sim}.UpdateBalance(testutil.UpdateBalanceParams{
		TokenAmountIn:  pool.TokenAmount{Token: usdp, Amount: setUInt("1000000000000000000000").ToBig()},
		TokenAmountOut: *first.TokenAmountOut,
		Fee:            *first.Fee,
	})

	second, err := testutil.LegacySim{IPoolSim: sim}.CalcAmountOut(susdeBurnParams("1000000000000000000000"))
	require.NoError(t, err)
	assert.Equal(t, "451967935245755696701", second.TokenAmountOut.Amount.String(),
		"post-burn quote must match on-chain quoteIn after normalizedStables drift")
}

// Mint mid-fee sqrt rounds up (Swapper.sol:543) then /2 floors (:545); ac4 uses Ceil (:533-535).
// Pins are anvil fork quoteIn with isMintLive=1 at block 26589900.
func TestMintExactInputCeilRounding(t *testing.T) {
	t.Parallel()
	testutil.TestCalcAmountOut(t, testutil.LegacySim{IPoolSim: susdeSimulator(t, true)}, map[int]map[int]map[string]string{
		0: {1: {
			"1565791266346117018238684": "1975414362896879275556032",
			"1578791266346117018238684": "1978201273095188839835914",
			// Radicand lands one wei below a perfect square: ac4 must round up (Swapper.sol
			// mulDiv Ceil) or the sqrt — and the quote — comes out 428 wei too high.
			"1564791266346455806799931": "1974718570333175718916932",
		}},
	})
}

// With zero total issuance the deployed facet early-returns the flat yFee[0]
// (Swapper.sol:446-448). Mint yFeeMint[0]=0 -> amountOut == oracle*amountIn/1e18.
// Pin is anvil fork quoteIn(1 sUSDe) with ts.normalizedStables forced to 0.
func TestZeroIssuanceMintEarlyReturn(t *testing.T) {
	t.Parallel()
	sim := susdeSimulator(t, true)
	sim.Transmuter.TotalStablecoinIssued = uint256.NewInt(0)
	collat := sim.Transmuter.Collaterals[susde]
	collat.NormalizedStables = uint256.NewInt(0)
	collat.StablecoinsIssued = uint256.NewInt(0)
	collat.StablecoinsFromCollateral = uint256.NewInt(0)
	sim.Transmuter.Collaterals[susde] = collat

	res, err := testutil.LegacySim{IPoolSim: sim}.CalcAmountOut(testutil.CalcAmountOutParams{
		TokenAmountIn: pool.TokenAmount{Token: susde, Amount: setUInt("1000000000000000000").ToBig()},
		TokenOut:      usdp,
	})
	require.NoError(t, err)
	assert.Equal(t, "1261969320000000000", res.TokenAmountOut.Amount.String())
}

// Fork fixture: the verified Ethereum sUSDe rail at block 26589900 with ts.normalizer forced to
// 0.7e27 via anvil_setStorageAt (slot TRANSMUTER_STORAGE_POSITION+1). Denormalized mirrors are
// floor(normalized * 0.7). Quote pins come from cast quoteIn on that fork.
const (
	forkNormalizer    = "700000000000000000000000000"
	forkTotalNorm     = "162985279892224952533950"
	forkCollatNorm    = "34723048878726564693087"
	forkTotalIssued   = "114089695924557466773765"
	forkCollatIssued  = "24306134215108595285160"
	forkCollatBalance = "28275925196538917881392"
)

func forkNormalizerSimulator(t *testing.T) *PoolSimulator {
	t.Helper()
	collat := susdeCollateral(true)
	collat.NormalizedStables = setUInt(forkCollatNorm)
	collat.StablecoinsIssued = setUInt(forkCollatIssued)
	collat.StablecoinsFromCollateral = setUInt(forkCollatIssued)
	collat.Balance = setUInt(forkCollatBalance)
	extra, err := json.Marshal(Extra{Transmuter: TransmuterState{
		Normalizer:            setUInt(forkNormalizer),
		NormalizedStables:     setUInt(forkTotalNorm),
		TotalStablecoinIssued: setUInt(forkTotalIssued),
		Collaterals:           map[string]CollateralState{susde: collat},
	}})
	require.NoError(t, err)
	sim, err := NewPoolSimulator(entity.Pool{
		Address:  susdeTransmuter,
		Exchange: string(valueobject.ExchangeParallelParallelizer),
		Type:     DexType,
		Tokens: []*entity.PoolToken{
			{Address: susde, Decimals: 18},
			{Address: usdp, Decimals: 18},
		},
		Reserves: []string{forkCollatBalance, defaultReserve},
		Extra:    string(extra),
	})
	require.NoError(t, err)
	return sim
}

func TestNormalizerQuotePinsWithNonBase27Normalizer(t *testing.T) {
	t.Parallel()
	testutil.TestCalcAmountOut(t, testutil.LegacySim{IPoolSim: forkNormalizerSimulator(t)}, map[int]map[int]map[string]string{
		0: {1: { // mint sUSDe -> USDp, quoteIn pins
			"1":                        "1",
			"1000000000000000000":      "1261969320000000000",
			"22333000000000000000000":  "28183560823560000000000",
			"114089695924557466773764": "143977695984920557645409",
			"114089695924557466773765": "143977695984920557645410",
		}},
		1: {0: { // burn USDp -> sUSDe, quoteIn pins; "" = on-chain revert / zero out
			"1":                        "",
			"1000000000000000000":      "791852803571686335",
			"1000000000000000000000":   "704421162413595578624",
			"10000000000000000000000":  "",
			"114089695924557466773765": "",
		}},
	})
}

// UpdateBalance applies Swapper._swap's storage deltas: mint changeAmount = ceil(out * 1e27 /
// normalizer), burn changeAmount = floor(in * 1e27 / normalizer), then the denormalized mirrors are
// rederived. StablecoinsIssued is the tracker's getIssuedByCollateral mirror; nothing reads it in
// the simulator, so UpdateBalance must leave it at the snapshot value.
func TestNormalizerUpdateBalanceNormalizerDeltas(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name                                                            string
		in, out                                                         string // token addresses
		collatNorm, totalNorm, collatIssued, totalIssued, collatBalance string
	}{
		{"mint 1e18 sUSDe", susde, usdp, "34724851692040850407373", "162987082705539238248236",
			"24307396184428595285161", "114090957893877466773765", "28276925196538917881392"},
		{"burn 1e18 USDp", usdp, susde, "34721620307297993264516", "162983851320796381105379",
			"24305134215108595285161", "114088695924557466773765", "28275133343735346195057"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			sim := forkNormalizerSimulator(t)
			quote, err := testutil.LegacySim{IPoolSim: sim}.CalcAmountOut(testutil.CalcAmountOutParams{
				TokenAmountIn: pool.TokenAmount{Token: tc.in, Amount: big.NewInt(1e18)},
				TokenOut:      tc.out,
			})
			require.NoError(t, err)
			testutil.LegacySim{IPoolSim: sim}.UpdateBalance(testutil.UpdateBalanceParams{
				TokenAmountIn:  pool.TokenAmount{Token: tc.in, Amount: big.NewInt(1e18)},
				TokenAmountOut: *quote.TokenAmountOut,
			})
			collat := sim.Transmuter.Collaterals[susde]
			require.Equal(t, tc.collatNorm, collat.NormalizedStables.Dec())
			require.Equal(t, tc.totalNorm, sim.Transmuter.NormalizedStables.Dec())
			require.Equal(t, forkCollatIssued, collat.StablecoinsIssued.Dec())
			require.Equal(t, tc.collatIssued, collat.StablecoinsFromCollateral.Dec())
			require.Equal(t, tc.totalIssued, sim.Transmuter.TotalStablecoinIssued.Dec())
			require.Equal(t, tc.collatBalance, collat.Balance.Dec())
		})
	}
}

func TestNormalizerBurnBoundariesWithNormalizer(t *testing.T) {
	t.Parallel()
	sim := forkNormalizerSimulator(t)
	// Single-segment burn curve (n==1 early return, Swapper.sol:446-448) so the quote succeeds
	// and the swap reaches the changeAmount checks; the 3-segment curve hits MAX_BURN_FEE
	// (InvalidSwap) first at these sizes, exactly as the chain does.
	collat := sim.Transmuter.Collaterals[susde]
	collat.Fees.XFeeBurn = []*uint256.Int{uint256.NewInt(1_000_000_000)}
	collat.Fees.YFeeBurn = []*uint256.Int{uint256.NewInt(500_000)}
	sim.Transmuter.Collaterals[susde] = collat
	// floor(amountIn * 10/7) == ts.normalizedStables -> CannotBurnAllStableIssued on-chain
	_, err := testutil.LegacySim{IPoolSim: sim}.CalcAmountOut(testutil.CalcAmountOutParams{
		TokenAmountIn: pool.TokenAmount{Token: usdp, Amount: decBig(forkTotalIssued)},
		TokenOut:      susde,
	})
	require.ErrorIs(t, err, ErrCannotBurnAllStableIssued)
	// floor(amountIn * 10/7) > collat.normalizedStables (but < ts) -> per-collateral underflow
	_, err = testutil.LegacySim{IPoolSim: sim}.CalcAmountOut(testutil.CalcAmountOutParams{
		TokenAmountIn: pool.TokenAmount{Token: usdp, Amount: decBig("24306134215108595285162")},
		TokenOut:      susde,
	})
	require.ErrorIs(t, err, ErrInsufficientStablecoinIssued)
}

const (
	trackedTransmuter = "0x222222fd79264bbe280b4986f6fefbc3524d0137"
	trackedCollat     = "0xa0b86991c6218b36c1d19d4a2e9eb0ce3606eb48"
	trackedStable     = "0x9b3a8f7cec208e247d97dee13313690977e24459"
)

// trackedState builds a minimal tracked state: 18-decimal collateral, flat zero fees, STABLE/STABLE
// oracle (price 1e18), normalizer 1e27 unless overridden.
func trackedState(isAngle bool) TransmuterState {
	return TransmuterState{
		IsAngle:               isAngle,
		Normalizer:            new(uint256.Int).Set(BASE_27),
		NormalizedStables:     uint256.MustFromDecimal("100000000000000000000"),
		TotalStablecoinIssued: uint256.MustFromDecimal("100000000000000000000"),
		Collaterals: map[string]CollateralState{
			trackedCollat: {
				IsMintLive:        true,
				IsBurnLive:        true,
				Balance:           uint256.MustFromDecimal("1000000000000000000000"),
				NormalizedStables: uint256.MustFromDecimal("100000000000000000000"),
				StablecoinsIssued: uint256.MustFromDecimal("100000000000000000000"),
				// main's tracker shape: per-collateral issuance here, total in StablecoinsIssued.
				StablecoinsFromCollateral: uint256.MustFromDecimal("100000000000000000000"),
				Fees: Fees{
					XFeeMint: []*uint256.Int{uint256.NewInt(0)},
					YFeeMint: []*uint256.Int{uint256.NewInt(0)},
					XFeeBurn: []*uint256.Int{uint256.NewInt(1_000_000_000)},
					YFeeBurn: []*uint256.Int{uint256.NewInt(0)},
				},
				Config: Oracle{
					OracleType:      STABLE,
					TargetType:      STABLE,
					Hyperparameters: Hyperparameters{UserDeviation: uint256.NewInt(0), BurnRatioDeviation: uint256.NewInt(0)},
				},
			},
		},
	}
}

func newTrackedSim(t testing.TB, ts TransmuterState) *PoolSimulator {
	t.Helper()
	extra, err := json.Marshal(Extra{Transmuter: ts})
	require.NoError(t, err)
	sim, err := NewPoolSimulator(entity.Pool{
		Address: trackedTransmuter, Exchange: "angle-transmuter-usd", Type: DexType,
		Tokens: []*entity.PoolToken{
			{Address: trackedCollat, Decimals: 18},
			{Address: trackedStable, Decimals: 18},
		},
		Reserves: []string{"0", "0"},
		Extra:    string(extra),
	})
	require.NoError(t, err)
	return sim
}

// Angle's _swap has no CannotBurnAllStableIssued guard: burning exactly all issued only underflows
// when changeAmount > ts.normalizedStables. Parallel reverts on >=.
func TestBurnAllIssuedGuardPerFamily(t *testing.T) {
	t.Parallel()
	burn := testutil.CalcAmountOutParams{
		TokenAmountIn: pool.TokenAmount{Token: trackedStable, Amount: decBig("100000000000000000000")},
		TokenOut:      trackedCollat,
	}
	angle := newTrackedSim(t, trackedState(true))
	out, err := testutil.LegacySim{IPoolSim: angle}.CalcAmountOut(burn)
	require.NoError(t, err)
	require.Equal(t, "100000000000000000000", out.TokenAmountOut.Amount.String())

	parallel := newTrackedSim(t, trackedState(false))
	_, err = testutil.LegacySim{IPoolSim: parallel}.CalcAmountOut(burn)
	require.ErrorIs(t, err, ErrCannotBurnAllStableIssued)
}

// Angle's _checkHardCaps prices the mint output denormalized:
// amountOut + normalizedStables*normalizer/BASE_27 > cap. Parallel normalizes the delta first
// (ceil), which rejects one wei earlier when the normalizer does not divide the output.
func TestMintCapFormulaPerFamily(t *testing.T) {
	t.Parallel()
	mint := testutil.CalcAmountOutParams{
		TokenAmountIn: pool.TokenAmount{Token: trackedCollat, Amount: big.NewInt(51)},
		TokenOut:      trackedStable,
	}
	setup := func(isAngle bool) *PoolSimulator {
		ts := trackedState(isAngle)
		ts.Normalizer = uint256.MustFromDecimal("2000000000000000000000000000") // 2x: denormalized issuance 200, ceil delta rounds up
		c := ts.Collaterals[trackedCollat]
		c.NormalizedStables = uint256.NewInt(100)
		c.StablecoinCap = uint256.NewInt(251)
		ts.Collaterals[trackedCollat] = c
		return newTrackedSim(t, ts)
	}
	// Angle: 51 + floor(100*2e27/1e27) = 251 <= 251 -> accepted.
	out, err := testutil.LegacySim{IPoolSim: setup(true)}.CalcAmountOut(mint)
	require.NoError(t, err)
	require.Equal(t, "51", out.TokenAmountOut.Amount.String())
	// Parallel: (100 + ceil(51/2)) * 2 = 252 > 251 -> rejected.
	_, err = testutil.LegacySim{IPoolSim: setup(false)}.CalcAmountOut(mint)
	require.ErrorIs(t, err, ErrInvalidSwap)

	// Live arb/base Angle deployments carry cap 0: every mint reverts InvalidSwap on-chain.
	zeroCap := trackedState(true)
	zc := zeroCap.Collaterals[trackedCollat]
	zc.StablecoinCap = uint256.NewInt(0)
	zeroCap.Collaterals[trackedCollat] = zc
	_, err = testutil.LegacySim{IPoolSim: newTrackedSim(t, zeroCap)}.CalcAmountOut(mint)
	require.ErrorIs(t, err, ErrInvalidSwap)
}

// Swapper._swap burn reverts NotWhitelisted when onlyWhitelisted > 0 and `to` is not whitelisted;
// the executor is not whitelisted. Mint has no such check.
func TestWhitelistedBurnRejected(t *testing.T) {
	t.Parallel()
	ts := trackedState(true)
	collat := ts.Collaterals[trackedCollat]
	collat.OnlyWhitelisted = true
	ts.Collaterals[trackedCollat] = collat
	sim := newTrackedSim(t, ts)
	_, err := testutil.LegacySim{IPoolSim: sim}.CalcAmountOut(testutil.CalcAmountOutParams{
		TokenAmountIn: pool.TokenAmount{Token: trackedStable, Amount: big.NewInt(1e18)},
		TokenOut:      trackedCollat,
	})
	require.ErrorIs(t, err, ErrNotWhitelisted)
	_, err = testutil.LegacySim{IPoolSim: sim}.CalcAmountOut(testutil.CalcAmountOutParams{
		TokenAmountIn: pool.TokenAmount{Token: trackedCollat, Amount: big.NewInt(1e18)},
		TokenOut:      trackedStable,
	})
	require.NoError(t, err)
}

// Legacy snapshots (no tracked normalizer) come from main's tracker: StablecoinsIssued holds the
// TOTAL issuance (second return of getIssuedByCollateral) and StablecoinsFromCollateral the
// per-collateral issuance. Exposure must use the latter: at 10% exposure this burn sits in the
// last segment (fee >= MAX_BURN_FEE) and reverts InvalidSwap on chain; reading the total gives
// 100% exposure, segment 0 and a 0.05% quote.
func TestLegacyExposureUsesPerCollateralIssuance(t *testing.T) {
	t.Parallel()
	ts := trackedState(false)
	ts.Normalizer, ts.NormalizedStables = nil, nil
	ts.TotalStablecoinIssued = uint256.MustFromDecimal("1000000000000000000000")
	collat := ts.Collaterals[trackedCollat]
	collat.StablecoinsIssued = uint256.MustFromDecimal("1000000000000000000000")
	collat.StablecoinsFromCollateral = uint256.MustFromDecimal("100000000000000000000")
	collat.NormalizedStables = uint256.MustFromDecimal("777000000000000000000") // must not be read
	collat.Fees = Fees{
		XFeeMint: []*uint256.Int{uint256.NewInt(0)},
		YFeeMint: []*uint256.Int{uint256.NewInt(0)},
		XFeeBurn: []*uint256.Int{uint256.NewInt(1_000_000_000), uint256.NewInt(210_000_000), uint256.NewInt(200_000_000)},
		YFeeBurn: []*uint256.Int{uint256.NewInt(500_000), uint256.NewInt(500_000), uint256.NewInt(999_000_000)},
	}
	ts.Collaterals[trackedCollat] = collat
	_, err := testutil.LegacySim{IPoolSim: newTrackedSim(t, ts)}.CalcAmountOut(testutil.CalcAmountOutParams{
		TokenAmountIn: pool.TokenAmount{Token: trackedStable, Amount: big.NewInt(1e18)},
		TokenOut:      trackedCollat,
	})
	require.ErrorIs(t, err, ErrInvalidSwap)
}

// Legacy UpdateBalance must not mix units: NormalizedStables (normalized units, unknown
// normalizer) is neither read nor written on the legacy path.
func TestLegacyUpdateBalanceKeepsNormalizedField(t *testing.T) {
	t.Parallel()
	ts := trackedState(false)
	ts.Normalizer, ts.NormalizedStables = nil, nil
	sim := newTrackedSim(t, ts)
	before := sim.Transmuter.Collaterals[trackedCollat].NormalizedStables.Dec()
	testutil.LegacySim{IPoolSim: sim}.UpdateBalance(testutil.UpdateBalanceParams{
		TokenAmountIn:  pool.TokenAmount{Token: trackedStable, Amount: big.NewInt(1e18)},
		TokenAmountOut: pool.TokenAmount{Token: trackedCollat, Amount: big.NewInt(1e18)},
	})
	require.Equal(t, before, sim.Transmuter.Collaterals[trackedCollat].NormalizedStables.Dec())
	require.Equal(t, "99000000000000000000", sim.Transmuter.Collaterals[trackedCollat].StablecoinsFromCollateral.Dec())
}

// LibOracle.readPythFeed: getPriceNoOlderThan rejects |now - publishTime| > stalePeriod (Pyth's
// diff is absolute, on-chain reproduced: publishTime = now + 1000 reverts StalePrice at age 999,
// passes at age 1000), then price <= 0 reverts InvalidRate.
func TestPythStalenessAndPrice(t *testing.T) {
	t.Parallel()
	const publishTime = 1796715407
	ts := trackedState(true)
	collat := ts.Collaterals[trackedCollat]
	collat.Config = Oracle{
		OracleType:      PYTH,
		TargetType:      STABLE,
		Hyperparameters: Hyperparameters{UserDeviation: uint256.NewInt(0), BurnRatioDeviation: uint256.NewInt(0)},
		OracleFeed: OracleFeed{
			IsPyth: true,
			Pyth: &Pyth{
				FeedIds:      []string{"0x76fa85158bf14ede77087fe3ae472f66213f6ea2f5b411cb2de472794990fa5c"},
				StalePeriods: []uint32{60},
				IsMultiplied: []uint8{1},
				PythState: []PythState{{
					Price:     uint256.NewInt(100000000),
					Expo:      uint256.MustFromBig(big.NewInt(-8)),
					Timestamp: uint256.NewInt(publishTime),
				}},
			},
		},
	}
	ts.Collaterals[trackedCollat] = collat
	mint := testutil.CalcAmountOutParams{
		TokenAmountIn: pool.TokenAmount{Token: trackedCollat, Amount: big.NewInt(1e18)},
		TokenOut:      trackedStable,
	}
	sim := newTrackedSim(t, ts)
	sim.quoteAt = publishTime + 60
	_, err := testutil.LegacySim{IPoolSim: sim}.CalcAmountOut(mint)
	require.NoError(t, err)
	sim.quoteAt = publishTime + 61
	_, err = testutil.LegacySim{IPoolSim: sim}.CalcAmountOut(mint)
	require.ErrorIs(t, err, ErrStalePrice)
	sim.quoteAt = publishTime - 60 // future publishTime within stalePeriod passes (absolute diff)
	_, err = testutil.LegacySim{IPoolSim: sim}.CalcAmountOut(mint)
	require.NoError(t, err)
	sim.quoteAt = publishTime - 61 // future publishTime beyond stalePeriod is stale too
	_, err = testutil.LegacySim{IPoolSim: sim}.CalcAmountOut(mint)
	require.ErrorIs(t, err, ErrStalePrice)

	collat.Config.OracleFeed.Pyth.PythState[0].Price = uint256.NewInt(0)
	ts.Collaterals[trackedCollat] = collat
	sim = newTrackedSim(t, ts)
	sim.quoteAt = publishTime
	_, err = testutil.LegacySim{IPoolSim: sim}.CalcAmountOut(mint)
	require.ErrorIs(t, err, ErrInvalidRate)
}

// _quoteFees consumes its amount across burn breakpoints; it must not shrink the caller's
// amountIn, which checkAmounts reads afterwards. Burning above the collateral's issuance
// underflows on chain (Swapper `_swap`), even when the curve's last fee is below the max.
func TestBurnAboveIssuanceAcrossBreakpointRejected(t *testing.T) {
	t.Parallel()
	ts := trackedState(false)
	ts.NormalizedStables = uint256.MustFromDecimal("1000000000000000000000")
	ts.TotalStablecoinIssued = uint256.MustFromDecimal("1000000000000000000000")
	collat := ts.Collaterals[trackedCollat]
	collat.NormalizedStables = uint256.MustFromDecimal("100000000000000000000")
	collat.StablecoinsIssued = uint256.MustFromDecimal("1000000000000000000000")
	collat.StablecoinsFromCollateral = uint256.MustFromDecimal("100000000000000000000")
	collat.Fees.XFeeBurn = []*uint256.Int{uint256.NewInt(1_000_000_000), uint256.NewInt(50_000_000)}
	collat.Fees.YFeeBurn = []*uint256.Int{uint256.NewInt(0), uint256.NewInt(10_000_000)}
	ts.Collaterals[trackedCollat] = collat
	_, err := testutil.LegacySim{IPoolSim: newTrackedSim(t, ts)}.CalcAmountOut(testutil.CalcAmountOutParams{
		TokenAmountIn: pool.TokenAmount{Token: trackedStable, Amount: decBig("100000000000000000001")},
		TokenOut:      trackedCollat,
	})
	require.ErrorIs(t, err, ErrInsufficientStablecoinIssued)
}

// Legacy snapshot in main's tracker shape (StablecoinsIssued = total): the burn issuance check
// and the mint cap must use the per-collateral issuance (StablecoinsFromCollateral).
func TestLegacyChecksUsePerCollateralIssuance(t *testing.T) {
	t.Parallel()
	build := func() *PoolSimulator {
		ts := trackedState(false)
		ts.Normalizer, ts.NormalizedStables = nil, nil
		ts.TotalStablecoinIssued = uint256.MustFromDecimal("1000000000000000000000")
		collat := ts.Collaterals[trackedCollat]
		collat.StablecoinsIssued = uint256.MustFromDecimal("1000000000000000000000")
		collat.StablecoinsFromCollateral = uint256.MustFromDecimal("100000000000000000000")
		collat.StablecoinCap = uint256.MustFromDecimal("150000000000000000000")
		ts.Collaterals[trackedCollat] = collat
		return newTrackedSim(t, ts)
	}
	e18 := func(n int64) *big.Int { return new(big.Int).Mul(big.NewInt(n), big.NewInt(1e18)) }
	// Burning above the collateral's issuance underflows on chain.
	_, err := testutil.LegacySim{IPoolSim: build()}.CalcAmountOut(testutil.CalcAmountOutParams{
		TokenAmountIn: pool.TokenAmount{Token: trackedStable, Amount: e18(101)},
		TokenOut:      trackedCollat,
	})
	require.ErrorIs(t, err, ErrInsufficientStablecoinIssued)
	// 100 issued + 40 minted <= cap 150: the chain accepts it.
	_, err = testutil.LegacySim{IPoolSim: build()}.CalcAmountOut(testutil.CalcAmountOutParams{
		TokenAmountIn: pool.TokenAmount{Token: trackedCollat, Amount: e18(40)},
		TokenOut:      trackedStable,
	})
	require.NoError(t, err)
}

// CloneState is shallow and UpdateBalance copy-on-write: a mint and a burn on a clone must
// leave the original's state untouched, on the normalizer path and on the legacy path.
func TestCloneStateUpdateBalanceLeavesOriginal(t *testing.T) {
	t.Parallel()
	for _, legacy := range []bool{false, true} {
		ts := trackedState(false)
		if legacy {
			ts.Normalizer, ts.NormalizedStables = nil, nil
		}
		sim := newTrackedSim(t, ts)
		before, err := json.Marshal(sim.Transmuter)
		require.NoError(t, err)
		mint := testutil.UpdateBalanceParams{
			TokenAmountIn:  pool.TokenAmount{Token: trackedCollat, Amount: big.NewInt(1e18)},
			TokenAmountOut: pool.TokenAmount{Token: trackedStable, Amount: big.NewInt(1e18)},
		}
		burn := testutil.UpdateBalanceParams{
			TokenAmountIn:  pool.TokenAmount{Token: trackedStable, Amount: big.NewInt(5e17)},
			TokenAmountOut: pool.TokenAmount{Token: trackedCollat, Amount: big.NewInt(5e17)},
		}
		for _, order := range [][2]testutil.UpdateBalanceParams{{mint, burn}, {burn, mint}} {
			clone := sim.CloneState().(*PoolSimulator)
			testutil.LegacySim{IPoolSim: clone}.UpdateBalance(order[0])
			testutil.LegacySim{IPoolSim: clone}.UpdateBalance(order[1])
			after, err := json.Marshal(sim.Transmuter)
			require.NoError(t, err)
			require.JSONEq(t, string(before), string(after), "legacy=%v", legacy)
			moved, err := json.Marshal(clone.Transmuter)
			require.NoError(t, err)
			require.NotEqual(t, string(before), string(moved), "legacy=%v", legacy)
		}
	}
}

const (
	staleScUSD = "0xd3DCe716f3eF535C5Ff8d041c1A41C3bd89b97aE"
	staleUSDp  = "0x08417cdb7F52a5021bB4eb6E0deAf3f295c3f182"
)

func staleQuoteParams() (mint, burn testutil.CalcAmountOutParams) {
	return testutil.CalcAmountOutParams{
			TokenAmountIn: pool.TokenAmount{Token: staleScUSD, Amount: uint256.NewInt(1e6).ToBig()},
			TokenOut:      staleUSDp,
		}, testutil.CalcAmountOutParams{
			TokenAmountIn: pool.TokenAmount{Token: staleUSDp, Amount: uint256.NewInt(1e18).ToBig()},
			TokenOut:      staleScUSD,
		}
}

// LibOracle.readChainlinkFeed reverts when block.timestamp - updatedAt > stalePeriod (strictly
// greater). Both mint and burn must reject exactly there; burn reads every collateral's feed.
func TestChainlinkStalenessBoundary(t *testing.T) {
	t.Parallel()
	base := getParallelPool()
	feed := base.Transmuter.Collaterals[staleScUSD].Config.OracleFeed.Chainlink
	updatedAt, stalePeriod := feed.UpdatedAt[0], uint64(feed.StalePeriods[0])
	mint, burn := staleQuoteParams()

	for _, tc := range []struct {
		name    string
		quoteAt int64
		stale   bool
	}{
		{"exactly at stalePeriod succeeds", int64(updatedAt + stalePeriod), false},
		{"one second past stalePeriod rejects", int64(updatedAt + stalePeriod + 1), true},
		{"updatedAt in the future rejects", int64(updatedAt - 1), true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			sim := base
			sim.quoteAt = tc.quoteAt
			for _, params := range []testutil.CalcAmountOutParams{mint, burn} {
				out, err := testutil.LegacySim{IPoolSim: &sim}.CalcAmountOut(params)
				if tc.stale {
					require.ErrorIs(t, err, ErrInvalidChainlinkRate)
				} else {
					require.NoError(t, err)
					require.Positive(t, out.TokenAmountOut.Amount.Sign())
				}
			}
		})
	}
}

// Same revert line also covers ratio <= 0.
func TestChainlinkNonPositiveAnswer(t *testing.T) {
	t.Parallel()
	sim := getParallelPool()
	collat := sim.Transmuter.Collaterals[staleScUSD]
	collat.Config.OracleFeed.Chainlink.Answers[0] = uint256.NewInt(0)
	sim.Transmuter.Collaterals[staleScUSD] = collat
	sim.quoteAt = int64(collat.Config.OracleFeed.Chainlink.UpdatedAt[0])

	mint, burn := staleQuoteParams()
	for _, params := range []testutil.CalcAmountOutParams{mint, burn} {
		_, err := testutil.LegacySim{IPoolSim: &sim}.CalcAmountOut(params)
		require.ErrorIs(t, err, ErrInvalidChainlinkRate)
	}
}

// The factory wires pool.QuoteTime: indexing (StaleCheck=false) quotes at the snapshot time even
// when the feed is stale against the wall clock; route finding keeps the wall clock and rejects.
func TestFactoryQuoteTimeStaleness(t *testing.T) {
	t.Parallel()
	state := getParallelPool()
	collat := state.Transmuter.Collaterals[staleScUSD]
	collat.Config.OracleFeed.Chainlink.UpdatedAt[0] = 1700000000
	state.Transmuter.Collaterals[staleScUSD] = collat
	extra, err := json.Marshal(Extra{Transmuter: state.Transmuter})
	require.NoError(t, err)
	ep := entity.Pool{
		Address: "0x6efeddf9269c3683ba516cb0e2124fe335f262a2",
		Type:    DexType,
		Tokens: []*entity.PoolToken{
			{Address: staleScUSD, Decimals: 6},
			{Address: "0xA19ebd8f9114519bF947671021c01d152c3777E4", Decimals: 6},
			{Address: staleUSDp, Decimals: 18},
		},
		Reserves:  []string{"0", "0", defaultReserve},
		Extra:     string(extra),
		Timestamp: 1700000100,
	}
	mint, _ := staleQuoteParams()

	indexed, err := pool.FactoryPoolSim(DexType)(pool.FactoryParams{EntityPool: ep})
	require.NoError(t, err)
	out, err := testutil.QuoteOut(indexed, mint)
	require.NoError(t, err)
	require.Positive(t, out.TokenAmountOut.Amount.Sign())

	routing, err := pool.FactoryPoolSim(DexType)(pool.FactoryParams{
		EntityPool: ep, Opts: pool.FactoryOpts{StaleCheck: true},
	})
	require.NoError(t, err)
	_, err = testutil.QuoteOut(routing, mint)
	require.ErrorIs(t, err, ErrInvalidChainlinkRate)

	ep.Timestamp = 0
	noSnapshot, err := pool.FactoryPoolSim(DexType)(pool.FactoryParams{EntityPool: ep})
	require.NoError(t, err)
	_, err = testutil.QuoteOut(noSnapshot, mint)
	require.ErrorIs(t, err, ErrInvalidChainlinkRate)
}

// A quote spends a fixed, small allocation budget: it fails if the result or the math regresses
// to per-field allocation.
func TestCalcAmountOutResultAllocation(t *testing.T) {
	sim := newTrackedSim(t, trackedState(true))
	params := pool.CalcAmtOutParams{
		TokenAmountIn: pool.TokenAmt{Token: trackedCollat, Amount: *uint256.NewInt(1e18)},
		TokenOut:      trackedStable,
	}
	allocs := testing.AllocsPerRun(200, func() { _, _ = sim.CalcAmtOut(params) })
	require.LessOrEqual(t, allocs, float64(7))
}
