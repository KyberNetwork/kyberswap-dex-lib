package dsp

import (
	"fmt"
	"math/big"
	"testing"

	"github.com/goccy/go-json"
	"github.com/samber/lo"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/dodo/libv2"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/bignumber"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/testutil"
)

func TestPoolSimulator_CalcAmountOut(t *testing.T) {
	t.Parallel()
	pools := []string{
		// Pool data at block https://arbiscan.io/block/215792414

		// https://arbiscan.io/address/0xa6ec95be503f803bce9e7dd498602f1b28c9a02a#code
		"{\"address\":\"0xa6ec95be503f803bce9e7dd498602f1b28c9a02a\",\"swapFee\":100000000000000,\"exchange\":\"dodo-dsp\",\"type\":\"dodo-dsp\",\"timestamp\":1716870877,\"reserves\":[\"33336489800302\",\"1888512\"],\"tokens\":[{\"address\":\"0x82af49447d8a07e3bd95bd0d56f35241523fbab1\",\"name\":\"Wrapped Ether\",\"symbol\":\"WETH\",\"decimals\":18,\"weight\":50,\"swappable\":true},{\"address\":\"0xfd086bc7cd5c481dcc9c85ebe478a1c0b69fcbb9\",\"name\":\"Tether USD\",\"symbol\":\"USDT\",\"decimals\":6,\"weight\":50,\"swappable\":true}],\"extra\":\"{\\\"i\\\":\\\"3723935145\\\",\\\"K\\\":\\\"100000000000000\\\",\\\"B\\\":\\\"33336489800302\\\",\\\"Q\\\":\\\"1888512\\\",\\\"B0\\\":\\\"270192202826890\\\",\\\"Q0\\\":\\\"1005850\\\",\\\"R\\\":\\\"1\\\",\\\"mtFeeRate\\\":\\\"20000000000000\\\",\\\"lpFeeRate\\\":\\\"80000000000000\\\",\\\"swappable\\\":true}\",\"staticExtra\":\"{\\\"poolId\\\":\\\"0xa6ec95be503f803bce9e7dd498602f1b28c9a02a\\\",\\\"lpToken\\\":\\\"0xa6ec95be503f803bce9e7dd498602f1b28c9a02a\\\",\\\"type\\\":\\\"DSP\\\",\\\"tokens\\\":[\\\"0x82af49447d8a07e3bd95bd0d56f35241523fbab1\\\",\\\"0xfd086bc7cd5c481dcc9c85ebe478a1c0b69fcbb9\\\"],\\\"dodoV1SellHelper\\\":\\\"0xa5f36e822540efd11fcd77ec46626b916b217c3e\\\"}\"}",

		// https://arbiscan.io/address/0xd55128cbdba933bcf9b5f508108129ffe7e2e9bb#code
		"{\"address\":\"0xd55128cbdba933bcf9b5f508108129ffe7e2e9bb\",\"swapFee\":3000000000000000,\"exchange\":\"dodo-dsp\",\"type\":\"dodo-dsp\",\"timestamp\":1716870877,\"reserves\":[\"233467\",\"1117670600914973\"],\"tokens\":[{\"address\":\"0xfd086bc7cd5c481dcc9c85ebe478a1c0b69fcbb9\",\"name\":\"Tether USD\",\"symbol\":\"USDT\",\"decimals\":6,\"weight\":50,\"swappable\":true},{\"address\":\"0x0c1cf6883efa1b496b01f654e247b9b419873054\",\"name\":\"SushiSwap LP Token\",\"symbol\":\"SLP\",\"decimals\":18,\"weight\":50,\"swappable\":true}],\"extra\":\"{\\\"i\\\":\\\"538000000000000000000000000\\\",\\\"K\\\":\\\"100000000000000000\\\",\\\"B\\\":\\\"233467\\\",\\\"Q\\\":\\\"1117670600914973\\\",\\\"B0\\\":\\\"1036546\\\",\\\"Q0\\\":\\\"536995355922673\\\",\\\"R\\\":\\\"1\\\",\\\"mtFeeRate\\\":\\\"600000000000000\\\",\\\"lpFeeRate\\\":\\\"2400000000000000\\\",\\\"swappable\\\":true}\",\"staticExtra\":\"{\\\"poolId\\\":\\\"0xd55128cbdba933bcf9b5f508108129ffe7e2e9bb\\\",\\\"lpToken\\\":\\\"0xd55128cbdba933bcf9b5f508108129ffe7e2e9bb\\\",\\\"type\\\":\\\"DSP\\\",\\\"tokens\\\":[\\\"0xfd086bc7cd5c481dcc9c85ebe478a1c0b69fcbb9\\\",\\\"0x0c1cf6883efa1b496b01f654e247b9b419873054\\\"],\\\"dodoV1SellHelper\\\":\\\"0xa5f36e822540efd11fcd77ec46626b916b217c3e\\\"}\"}",
	}

	testcases := []struct {
		poolIdx                   int
		tokenIn                   string
		tokenOut                  string
		amountIn                  *big.Int
		expectedAmountOut         *big.Int
		expectedRemainingAmountIn *big.Int
		expectedFee               *big.Int
		expectedErr               error
	}{
		// 0.01 WETH -> ? USDT
		{
			0,
			"0x82af49447d8a07e3bd95bd0d56f35241523fbab1",
			"0xfd086bc7cd5c481dcc9c85ebe478a1c0b69fcbb9",
			bignumber.NewBig10("10000000000000000"),
			bignumber.NewBig10("1888321"),
			bignumber.NewBig10("0"),
			bignumber.NewBig10("188"),
			nil,
		},

		// 0.1 WETH -> ? USDT
		{
			0,
			"0x82af49447d8a07e3bd95bd0d56f35241523fbab1",
			"0xfd086bc7cd5c481dcc9c85ebe478a1c0b69fcbb9",
			bignumber.NewBig10("100000000000000000"),
			nil,
			nil,
			nil,
			libv2.ErrShouldNotBeZero,
		},

		// 10 USDT -> ? WETH
		{
			0,
			"0xfd086bc7cd5c481dcc9c85ebe478a1c0b69fcbb9",
			"0x82af49447d8a07e3bd95bd0d56f35241523fbab1",
			bignumber.NewBig10("10000000"),
			bignumber.NewBig10("33330403871110"),
			bignumber.NewBig10("0"),
			bignumber.NewBig10("3333373723"),
			nil,
		},

		// 100 USDT -> ? WETH
		{
			0,
			"0xfd086bc7cd5c481dcc9c85ebe478a1c0b69fcbb9",
			"0x82af49447d8a07e3bd95bd0d56f35241523fbab1",
			bignumber.NewBig10("100000000"),
			bignumber.NewBig10("33332883981369"),
			bignumber.NewBig10("0"),
			bignumber.NewBig10("3333621760"),
			nil,
		},

		// 10 USDT -> ? SLP
		{
			1,
			"0xfd086bc7cd5c481dcc9c85ebe478a1c0b69fcbb9",
			"0x0c1cf6883efa1b496b01f654e247b9b419873054",
			bignumber.NewBig10("10000000"),
			bignumber.NewBig10("1107962735102249"),
			bignumber.NewBig10("0"),
			bignumber.NewBig10("3333889874931"),
			nil,
		},

		// 100 USDT -> ? SLP
		{
			1,
			"0xfd086bc7cd5c481dcc9c85ebe478a1c0b69fcbb9",
			"0x0c1cf6883efa1b496b01f654e247b9b419873054",
			bignumber.NewBig10("100000000"),
			bignumber.NewBig10("1113774511602268"),
			bignumber.NewBig10("0"),
			bignumber.NewBig10("3351377667810"),
			nil,
		},

		// 10 SLP -> ? USDT
		{
			1,
			"0x0c1cf6883efa1b496b01f654e247b9b419873054",
			"0xfd086bc7cd5c481dcc9c85ebe478a1c0b69fcbb9",
			bignumber.NewBig10("10000000000000000000"),
			bignumber.NewBig10("232761"),
			bignumber.NewBig10("0"),
			bignumber.NewBig10("700"),
			nil,
		},

		// 100 SLP -> ? USDT
		{
			1,
			"0x0c1cf6883efa1b496b01f654e247b9b419873054",
			"0xfd086bc7cd5c481dcc9c85ebe478a1c0b69fcbb9",
			bignumber.NewBig10("100000000000000000000"),
			bignumber.NewBig10("232766"),
			bignumber.NewBig10("0"),
			bignumber.NewBig10("700"),
			nil,
		},

		// 100 SLP -> ? USDT
		{
			1,
			"0x0c1cf6883efa1b496b01f654e247b9b419873054",
			"0xfd086bc7cd5c481dcc9c85ebe478a1c0b69fcbb9",
			bignumber.NewBig10("1000000000000000000000"),
			nil,
			nil,
			nil,
			libv2.ErrShouldNotBeZero,
		},
	}

	sims := lo.Map(pools, func(poolRedis string, _ int) *PoolSimulator {
		var poolEntity entity.Pool
		err := json.Unmarshal([]byte(poolRedis), &poolEntity)
		require.Nil(t, err)
		p, err := NewPoolSimulator(poolEntity)
		require.Nil(t, err)
		return p
	})

	for idx, tc := range testcases {
		t.Run(fmt.Sprintf("test %d", idx+1), func(t *testing.T) {
			p := sims[tc.poolIdx]
			amountOut, err := testutil.MustConcurrentSafe(t, func() (*pool.CalcAmountOutResult, error) {
				return p.CalcAmountOut(pool.CalcAmountOutParams{
					TokenAmountIn: pool.TokenAmount{
						Token:  tc.tokenIn,
						Amount: tc.amountIn,
					},
					TokenOut: tc.tokenOut,
					Limit:    nil,
				})
			})

			if err != nil {
				assert.ErrorIsf(t, err, tc.expectedErr, "expected error %v, got %v", tc.expectedErr, err)
				return
			}

			assert.Equalf(t, tc.tokenOut, amountOut.TokenAmountOut.Token, "expected token in %v, got %v", tc.tokenOut, amountOut.TokenAmountOut.Token)
			assert.Equalf(t, tc.expectedAmountOut, amountOut.TokenAmountOut.Amount, "expected amount in %v, got %v", tc.expectedAmountOut.String(), amountOut.TokenAmountOut.Amount.String())
			assert.Equalf(t, tc.expectedRemainingAmountIn.String(), amountOut.RemainingTokenAmountIn.Amount.String(), "expected remaining amount in %v, got %v", tc.expectedRemainingAmountIn.String(), amountOut.RemainingTokenAmountIn.Amount.String())
			assert.Equalf(t, tc.expectedFee, amountOut.Fee.Amount, "expected fee %v, got %v", tc.expectedFee, amountOut.Fee.Amount)
		})
	}
}

func TestPoolSimulator_UnsyncedBalance(t *testing.T) {
	t.Parallel()

	// R = BELOW_ONE with B0 = 0: once the input crosses backToOne, sellQuote
	// calls SolveQuadraticFunctionForTrade with B0 as target.
	const extra = `{"i":"1000000","K":"100000000000000000","B":"400020000000000000","Q":"400020",` +
		`"B0":"0","Q0":"800040","R":"2","mtFeeRate":"0","lpFeeRate":"3000000000000000"}`
	tokens := [2]string{"0x0d500b1d8e8ef31e21c99d1db9a6444d3adf1270", "0x99a57e6c8558bc6689f894e068733adf83c19725"}

	newSim := func(extra string) *PoolSimulator {
		sim, err := NewPoolSimulator(entity.Pool{
			Tokens:      []*entity.PoolToken{{Address: tokens[0]}, {Address: tokens[1]}},
			Extra:       extra,
			StaticExtra: `{"type":"DSP"}`,
		})
		require.NoError(t, err)
		return sim
	}
	sell := func(sim *PoolSimulator, amountIn int64) (*pool.CalcAmountOutResult, error) {
		return sim.CalcAmountOut(pool.CalcAmountOutParams{
			TokenAmountIn: pool.TokenAmount{Token: tokens[1], Amount: big.NewInt(amountIn)},
			TokenOut:      tokens[0],
		})
	}

	_, err := sell(newSim(`{"i":"1000000","K":"100000000000000000","B":"400020000000000000","Q":"400020",`+
		`"B0":"0","Q0":"800040","R":"2","mtFeeRate":"0","lpFeeRate":"3000000000000000","qB":"7770590"}`), 113203)
	require.ErrorIs(t, err, libv2.ErrTargetIsZero)

	want, err := sell(newSim(extra), 113203)
	require.NoError(t, err)
	got, err := sell(newSim(`{"i":"1000000","K":"100000000000000000","B":"400020000000000000","Q":"400020",`+
		`"B0":"0","Q0":"800040","R":"2","mtFeeRate":"0","lpFeeRate":"3000000000000000","bB":"400020000000000000","qB":"400020"}`), 113203)
	require.NoError(t, err)
	assert.Equal(t, want.TokenAmountOut.Amount, got.TokenAmountOut.Amount)
	assert.Equal(t, want.Fee.Amount, got.Fee.Amount)
}

// Reproduces the 2026-12-09 Arbitrum incident on GSP 0x2e50e3e18c19c7d80b81888a961a13aee49b962e
// (indexed as dodo-dsp / staticExtra.type "DSP"). Without mfB/mfQ, the accrued maintainer fees
// (1,026,821,690 USDT / 1,034,710,636 USDC) are treated as swap input and 1455 wei USDC quotes
// ~113.26M wei USDT instead of ~1455 wei USDT.
func TestPoolSimulator_IncidentArbitrumGSPMislabelledDSP(t *testing.T) {
	t.Parallel()

	const (
		usdt = "0xfd086bc7cd5c481dcc9c85ebe478a1c0b69fcbb9"
		usdc = "0xaf88d065e77c8cc2239327c5edb3a432268e5831"
	)
	newSim := func(extra string) *PoolSimulator {
		sim, err := NewPoolSimulator(entity.Pool{
			Address:  "0x2e50e3e18c19c7d80b81888a961a13aee49b962e",
			Exchange: "dodo-dsp",
			Type:     "dodo-dsp",
			Tokens: []*entity.PoolToken{
				{Address: usdt, Decimals: 6, Swappable: true},
				{Address: usdc, Decimals: 6, Swappable: true},
			},
			Extra:       extra,
			StaticExtra: `{"poolId":"0x2e50e3e18c19c7d80b81888a961a13aee49b962e","type":"DSP"}`,
		})
		require.NoError(t, err)
		return sim
	}

	// Buggy extra (no mfB/mfQ): reproduces the ~113.26M fake quote from tx 0x42a3cce6...
	const buggyExtra = `{"i":"1000000000000000000","K":"80000000000000","B":"113265323","Q":"25106607",` +
		`"B0":"69192665","Q0":"69173077","R":"2","mtFeeRate":"10000000000000","lpFeeRate":"0",` +
		`"bB":"1140087013","qB":"1059817243"}`
	buggyOut, err := newSim(buggyExtra).CalcAmountOut(pool.CalcAmountOutParams{
		TokenAmountIn: pool.TokenAmount{Token: usdc, Amount: big.NewInt(1455)},
		TokenOut:      usdt,
	})
	require.NoError(t, err)
	assert.Equal(t, big.NewInt(113263775), buggyOut.TokenAmountOut.Amount, "missing mfB/mfQ reproduces the incident fake quote")

	// Fixed extra (with mfB/mfQ populated by the tracker probe): 1455 wei USDC quotes ~1455 wei USDT minus fee.
	const fixedExtra = `{"i":"1000000000000000000","K":"80000000000000","B":"113265323","Q":"25106607",` +
		`"B0":"69192665","Q0":"69173077","R":"2","mtFeeRate":"10000000000000","lpFeeRate":"0",` +
		`"bB":"1140087013","qB":"1059817243","mfB":"1026821690","mfQ":"1034710636"}`
	fixedOut, err := newSim(fixedExtra).CalcAmountOut(pool.CalcAmountOutParams{
		TokenAmountIn: pool.TokenAmount{Token: usdc, Amount: big.NewInt(1455)},
		TokenOut:      usdt,
	})
	require.NoError(t, err)
	assert.Equal(t, big.NewInt(1455), fixedOut.TokenAmountOut.Amount)
	assert.Zero(t, fixedOut.Fee.Amount.Sign())
}
