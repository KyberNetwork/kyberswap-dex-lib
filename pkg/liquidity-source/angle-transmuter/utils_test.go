package angletransmuter

import (
	"testing"

	"github.com/holiman/uint256"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// BurnExactInput quote pins: fee application then oracle/ratio conversion, to the wei.
// Ethereum tx 0x4d103fff4e73fc78533cde4aa4fe2cce1da044b4fc4d9439d4f0fd997b2f1e02 (trace 0.0.1.1.0.1.1),
// Sonic txs 0x6ac61aca988adfddc56f7a792ae39597c7e25c152f6b0a3d60ecbe2d0507afe5 and
// 0x95922b141227ccc542727f9a1501c91dface2c14bd3d52b63807ef25266c0a59.
func TestQuoteBurnExactInputChainPins(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name       string
		pool       func() PoolSimulator
		collateral string
		amountIn   string
		oracle     string
		minRatio   string
		afterFee   string
		expected   string
	}{
		{"EURC", getPool, "0x1abaea1f7c830bd89acc67ec4af516284b1bc33c",
			"3390079323519859415728", "1000000000000000000", "998032681575460713",
			"3390079323519859415728", "3383409958"},
		{"scUSD", getParallelPool, "0xd3DCe716f3eF535C5Ff8d041c1A41C3bd89b97aE",
			"13600000000000000", "998601150000000000", "998601150000000000",
			"13600000000000000", "13600"},
		{"ygami", getParallelPool, "0xA19ebd8f9114519bF947671021c01d152c3777E4",
			"27400000000000000", "998775905201250000", "998601150000000000",
			"27386300000000000", "27381"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			p := tc.pool()
			amountIn := setUInt(tc.amountIn)
			oracleValue, minRatio, err := p._getBurnOracle(tc.collateral)
			require.NoError(t, err)
			require.Equal(t, tc.oracle, oracleValue.Dec())
			require.Equal(t, tc.minRatio, minRatio.Dec())
			collatInfo := p.Transmuter.Collaterals[tc.collateral]

			amountOutAfterFee, err := _quoteFees(&collatInfo, BurnExactInput, amountIn, &p.Transmuter)
			require.NoError(t, err)
			require.Equal(t, tc.afterFee, amountOutAfterFee.Dec())

			amountOut, err := _quoteBurnExactInput(oracleValue, minRatio, amountIn, &collatInfo, &p.Transmuter, 6)
			require.NoError(t, err)
			require.Equal(t, tc.expected, amountOut.Dec())
		})
	}
}

// MintExactInput quote pins. Ethereum txs 0x0138aa67f964465cdfc6dcac3581471c63ac044f7dce3d283e75ce23790c7093
// and 0xd1462167e4f79bdd69dcccdc9ff9c0b6fed665b2e44de993ebd8285fb0079411, Sonic txs
// 0x28591d1a220f6998ee9e0015fbf1bb1593bc490d384845f11125a011241c4e55 and
// 0x3e38ff0952e64133410ec7f3dc1c34c624118b5fca680048220c50433c3e8580.
func TestQuoteMintExactInputChainPins(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name       string
		pool       func() PoolSimulator
		collateral string
		amountIn   string
		oracle     string
		decimals   uint8
		expected   string
	}{
		{"EURC", getMintPool, "0x1abaea1f7c830bd89acc67ec4af516284b1bc33c",
			"6783333924", "1000000000000000000", 6, "6783333924000000000000"},
		{"USD", getMintPoolUSD, "0xbeef01735c132ada46aa9aa4c54623caa92a64cb",
			"1198444191209609591202505", "1089431838480000000", 18, "1304970773158582340816377"},
		{"scUSD", getParallelPool, "0xd3DCe716f3eF535C5Ff8d041c1A41C3bd89b97aE",
			"8910", "998601150000000000", 6, "8897536246500000"},
		{"ygami", getParallelPool, "0xA19ebd8f9114519bF947671021c01d152c3777E4",
			"5930", "998767916392050000", 6, "5922693744204856"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			p := tc.pool()
			oracleValue, err := p._readMint(tc.collateral)
			require.NoError(t, err)
			require.Equal(t, tc.oracle, oracleValue.Dec())
			collatInfo := p.Transmuter.Collaterals[tc.collateral]
			amountOut, err := _quoteMintExactInput(oracleValue, setUInt(tc.amountIn), &collatInfo, &p.Transmuter, nil, tc.decimals)
			require.NoError(t, err)
			require.Equal(t, tc.expected, amountOut.Dec())
		})
	}
}

// Swapper.sol _invertFeeMint: amountOut.mulDiv(BASE_9 + fees, BASE_9, Ceil); fees >= BASE_12
// are infinite fees and revert InvalidSwap.
func TestInvertFeeMintCeilRounding(t *testing.T) {
	t.Parallel()
	got, err := _invertFeeMint(uint256.NewInt(1), uint256.NewInt(1))
	require.NoError(t, err)
	require.Equal(t, "2", got.Dec())
	_, err = _invertFeeMint(uint256.NewInt(1), BASE_12)
	require.ErrorIs(t, err, ErrInvalidSwap)
}

// Burn exact-output inversion rounds up (Swapper.sol _invertFeeBurn:752,754). Pins are anvil
// fork quoteOut(collateral amount) for the sUSDe rail at block 26589900.
func TestBurnExactOutputCeilRounding(t *testing.T) {
	t.Parallel()
	collat := susdeCollateral(false)
	other := setUInt("128262231013498387840863")
	total := setUInt("162985279892224952533950")
	oracle := setUInt("1262229540000000000")
	ratio := newBASE18()
	collat.StablecoinsIssued = new(uint256.Int).Sub(total, other)
	ts := &TransmuterState{TotalStablecoinIssued: total}

	for _, tc := range []struct{ out, in string }{
		{"764886309417391092639", "999999999999999999998"},
		{"1301626674616625027591", "2657491125351967732869"},
		{"1000000000000000000000", "1415477633907929676482"},
		{"1301626674616625027592", "2657491125351967732871"},
	} {
		got, err := _quoteBurnExactOutput(oracle, ratio, setUInt(tc.out), &collat, ts)
		require.NoError(t, err)
		assert.Equal(t, tc.in, got.String(), "quoteOut(%s)", tc.out)
	}
}
