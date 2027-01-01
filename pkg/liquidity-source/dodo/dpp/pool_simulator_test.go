package dpp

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
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/dodo/shared"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/bignumber"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/testutil"
)

func TestPoolSimulator_CalcAmountOut(t *testing.T) {
	t.Parallel()
	pools := []string{
		// Pool data at block https://arbiscan.io/block/215783877

		// https://arbiscan.io/address/0x8f11519f4f7c498e1f940b9de187d9c390321016#code
		"{\"address\":\"0x8f11519f4f7c498e1f940b9de187d9c390321016\",\"swapFee\":3000000000000000,\"exchange\":\"dodo-dpp\",\"type\":\"dodo-dpp\",\"timestamp\":1716868655,\"reserves\":[\"5682349893627314\",\"18472539\"],\"tokens\":[{\"address\":\"0x82af49447d8a07e3bd95bd0d56f35241523fbab1\",\"name\":\"Wrapped Ether\",\"symbol\":\"WETH\",\"decimals\":18,\"weight\":50,\"swappable\":true},{\"address\":\"0xfd086bc7cd5c481dcc9c85ebe478a1c0b69fcbb9\",\"name\":\"Tether USD\",\"symbol\":\"USDT\",\"decimals\":6,\"weight\":50,\"swappable\":true}],\"extra\":\"{\\\"i\\\":\\\"1200000000\\\",\\\"K\\\":\\\"1000000000000000000\\\",\\\"B\\\":\\\"5682349893627314\\\",\\\"Q\\\":\\\"18472539\\\",\\\"B0\\\":\\\"10116304445839343\\\",\\\"Q0\\\":\\\"9000000\\\",\\\"R\\\":\\\"1\\\",\\\"mtFeeRate\\\":\\\"0\\\",\\\"lpFeeRate\\\":\\\"3000000000000000\\\",\\\"swappable\\\":true}\",\"staticExtra\":\"{\\\"poolId\\\":\\\"0x8f11519f4f7c498e1f940b9de187d9c390321016\\\",\\\"lpToken\\\":\\\"\\\",\\\"type\\\":\\\"DPP\\\",\\\"tokens\\\":[\\\"0x82af49447d8a07e3bd95bd0d56f35241523fbab1\\\",\\\"0xfd086bc7cd5c481dcc9c85ebe478a1c0b69fcbb9\\\"],\\\"dodoV1SellHelper\\\":\\\"0xa5f36e822540efd11fcd77ec46626b916b217c3e\\\"}\"}",

		// https://arbiscan.io/address/0xb7392c0d85676de049121771c1edb31edd446336#code
		"{\"address\":\"0xb7392c0d85676de049121771c1edb31edd446336\",\"swapFee\":500000000000000,\"exchange\":\"dodo-dpp\",\"type\":\"dodo-dpp\",\"timestamp\":1716868655,\"reserves\":[\"900000000000000000\",\"100000\"],\"tokens\":[{\"address\":\"0xfea7a6a0b346362bf88a9e4a88416b77a57d6c2a\",\"name\":\"Magic Internet Money\",\"symbol\":\"MIM\",\"decimals\":18,\"weight\":50,\"swappable\":true},{\"address\":\"0xaf88d065e77c8cc2239327c5edb3a432268e5831\",\"name\":\"USD Coin\",\"symbol\":\"USDC\",\"decimals\":6,\"weight\":50,\"swappable\":true}],\"extra\":\"{\\\"i\\\":\\\"1000000\\\",\\\"K\\\":\\\"250000000000000\\\",\\\"B\\\":\\\"900000000000000000\\\",\\\"Q\\\":\\\"100000\\\",\\\"B0\\\":\\\"900000000000000000\\\",\\\"Q0\\\":\\\"100000\\\",\\\"R\\\":\\\"0\\\",\\\"mtFeeRate\\\":\\\"0\\\",\\\"lpFeeRate\\\":\\\"500000000000000\\\",\\\"swappable\\\":true}\",\"staticExtra\":\"{\\\"poolId\\\":\\\"0xb7392c0d85676de049121771c1edb31edd446336\\\",\\\"lpToken\\\":\\\"\\\",\\\"type\\\":\\\"DPP\\\",\\\"tokens\\\":[\\\"0xfea7a6a0b346362bf88a9e4a88416b77a57d6c2a\\\",\\\"0xaf88d065e77c8cc2239327c5edb3a432268e5831\\\"],\\\"dodoV1SellHelper\\\":\\\"0xa5f36e822540efd11fcd77ec46626b916b217c3e\\\"}\"}",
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
			bignumber.NewBig10("13266558"),
			bignumber.NewBig10("0"),
			bignumber.NewBig10("39919"),
			nil,
		},

		// 0.1 WETH -> ? USDT
		{
			0,
			"0x82af49447d8a07e3bd95bd0d56f35241523fbab1",
			"0xfd086bc7cd5c481dcc9c85ebe478a1c0b69fcbb9",
			bignumber.NewBig10("100000000000000000"),
			bignumber.NewBig10("17764167"),
			bignumber.NewBig10("0"),
			bignumber.NewBig10("53452"),
			nil,
		},

		// 10 USDT -> ? WETH
		{
			0,
			"0xfd086bc7cd5c481dcc9c85ebe478a1c0b69fcbb9",
			"0x82af49447d8a07e3bd95bd0d56f35241523fbab1",
			bignumber.NewBig10("10000000"),
			bignumber.NewBig10("1792130882496387"),
			bignumber.NewBig10("0"),
			bignumber.NewBig10("5392570358564"),
			nil,
		},

		// 100 USDT -> ? WETH
		{
			0,
			"0xfd086bc7cd5c481dcc9c85ebe478a1c0b69fcbb9",
			"0x82af49447d8a07e3bd95bd0d56f35241523fbab1",
			bignumber.NewBig10("100000000"),
			bignumber.NewBig10("4658502436846346"),
			bignumber.NewBig10("0"),
			bignumber.NewBig10("14017559990510"),
			nil,
		},

		// 10 MIM -> ? USDC
		{
			1,
			"0xfea7a6a0b346362bf88a9e4a88416b77a57d6c2a",
			"0xaf88d065e77c8cc2239327c5edb3a432268e5831",
			bignumber.NewBig10("10000000000000000000"),
			nil,
			nil,
			nil,
			libv2.ErrShouldNotBeZero,
		},

		// 10 USDC -> ? MIM
		{
			1,
			"0xaf88d065e77c8cc2239327c5edb3a432268e5831",
			"0xfea7a6a0b346362bf88a9e4a88416b77a57d6c2a",
			bignumber.NewBig10("10000000"),
			bignumber.NewBig10("899527759533293638"),
			bignumber.NewBig10("0"),
			bignumber.NewBig10("449988874203748"),
			nil,
		},

		// 100 USDC -> ? MIM
		{
			1,
			"0xaf88d065e77c8cc2239327c5edb3a432268e5831",
			"0xfea7a6a0b346362bf88a9e4a88416b77a57d6c2a",
			bignumber.NewBig10("100000000"),
			bignumber.NewBig10("899547957640496812"),
			bignumber.NewBig10("0"),
			bignumber.NewBig10("449998978309403"),
			nil,
		},

		// 1000 USDC -> ? MIM
		{
			1,
			"0xaf88d065e77c8cc2239327c5edb3a432268e5831",
			"0xfea7a6a0b346362bf88a9e4a88416b77a57d6c2a",
			bignumber.NewBig10("1000000000"),
			bignumber.NewBig10("899549797419018319"),
			bignumber.NewBig10("0"),
			bignumber.NewBig10("449999898658838"),
			nil,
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

func TestPoolSimulator_MinSwapAmount(t *testing.T) {
	t.Parallel()

	poolRedis := "{\"address\":\"0xa7548448f4c774e3c3005bcfe81cd21b5925e91a\",\"swapFee\":673452870000000,\"exchange\":\"dodo-dpp\",\"type\":\"dodo-dpp\",\"timestamp\":1783052459,\"reserves\":[\"271642564\",\"107968931941\"],\"tokens\":[{\"address\":\"0x152b9d0fdc40c096757f570a51e494bd4b943e50\",\"symbol\":\"BTC.b\",\"decimals\":8,\"swappable\":true},{\"address\":\"0xb97ef9ef8734c71904d8002f8b6bc66dd9c48a6e\",\"symbol\":\"USDC\",\"decimals\":6,\"swappable\":true}],\"extra\":\"{\\\"i\\\":\\\"613303610000000000000\\\",\\\"K\\\":\\\"1000000000000000\\\",\\\"B\\\":\\\"271642564\\\",\\\"Q\\\":\\\"107968931941\\\",\\\"B0\\\":\\\"222879308\\\",\\\"Q0\\\":\\\"137867333514\\\",\\\"R\\\":\\\"2\\\",\\\"mtFeeRate\\\":\\\"0\\\",\\\"lpFeeRate\\\":\\\"673452870000000\\\",\\\"mB\\\":\\\"1000\\\",\\\"mQ\\\":\\\"1000000\\\"}\",\"staticExtra\":\"{\\\"poolId\\\":\\\"0xa7548448f4c774e3c3005bcfe81cd21b5925e91a\\\",\\\"type\\\":\\\"DPP\\\",\\\"dodoV1SellHelper\\\":\\\"0xf7c5311b618e6dfbbc34210c92d2c9675d7eddca\\\"}\"}"

	var poolEntity entity.Pool
	err := json.Unmarshal([]byte(poolRedis), &poolEntity)
	require.NoError(t, err)
	sim, err := NewPoolSimulator(poolEntity)
	require.NoError(t, err)

	_, err = sim.CalcAmountOut(pool.CalcAmountOutParams{
		TokenAmountIn: pool.TokenAmount{
			Token:  "0xb97ef9ef8734c71904d8002f8b6bc66dd9c48a6e",
			Amount: bignumber.NewBig10("786892"),
		},
		TokenOut: "0x152b9d0fdc40c096757f570a51e494bd4b943e50",
	})
	require.ErrorIs(t, err, shared.ErrQuoteSwapAmountTooSmall)

	amountOut, err := sim.CalcAmountOut(pool.CalcAmountOutParams{
		TokenAmountIn: pool.TokenAmount{
			Token:  "0xb97ef9ef8734c71904d8002f8b6bc66dd9c48a6e",
			Amount: bignumber.NewBig10("1000000"),
		},
		TokenOut: "0x152b9d0fdc40c096757f570a51e494bd4b943e50",
	})
	require.NoError(t, err)
	assert.Equal(t, bignumber.NewBig10("1630"), amountOut.TokenAmountOut.Amount)
}

// Two polygon pools quoting sLGNS, a rebasing token: the pools' sLGNS balances grew far above
// their reserves. The contract swaps balance - reserve, so the surplus joins the user's amount
// and reaches a zero target. Numbers are from chain (getPMMStateForCall, balanceOf, querySell*).
const (
	sLGNSPool1 = `{"address":"0xd4eebbdb8e8bae79bf0f2210f7915cbb7f345475","exchange":"dodo-dpp","type":"dodo-dpp",` +
		`"tokens":[{"address":"0x99a57e6c8558bc6689f894e068733adf83c19725"},{"address":"0xc2132d05d31c914a87c6611c10748aeb04b58e8f"}],` +
		`"extra":"{\"i\":\"14000000000000000\",\"K\":\"10000000000000000\",\"B\":\"30386752\",\"Q\":\"9165\",\"B0\":\"31041253\",\"Q0\":\"0\",\"R\":\"1\",\"mtFeeRate\":\"0\",\"lpFeeRate\":\"100000000000000000\"%s}",` +
		`"staticExtra":"{\"poolId\":\"0xd4eebbdb8e8bae79bf0f2210f7915cbb7f345475\",\"type\":\"DPP\"}"}`
	sLGNSPool2 = `{"address":"0x49964e1ec7a3861053e6334ff0cfa415c441906c","exchange":"dodo-dpp","type":"dodo-dpp",` +
		`"tokens":[{"address":"0x0d500b1d8e8ef31e21c99d1db9a6444d3adf1270"},{"address":"0x99a57e6c8558bc6689f894e068733adf83c19725"}],` +
		`"extra":"{\"i\":\"13997175\",\"K\":\"200000000000000000\",\"B\":\"30619877020013478\",\"Q\":\"400020\",\"B0\":\"0\",\"Q0\":\"762807\",\"R\":\"2\",\"mtFeeRate\":\"0\",\"lpFeeRate\":\"80000000000000000\"%s}",` +
		`"staticExtra":"{\"poolId\":\"0x49964e1ec7a3861053e6334ff0cfa415c441906c\",\"type\":\"DPP\"}"}`

	sLGNS  = "0x99a57e6c8558bc6689f894e068733adf83c19725"
	usdt   = "0xc2132d05d31c914a87c6611c10748aeb04b58e8f"
	wmatic = "0x0d500b1d8e8ef31e21c99d1db9a6444d3adf1270"
)

func sLGNSPool(t *testing.T, tmpl, baseBalance, quoteBalance string) *PoolSimulator {
	t.Helper()
	balances := ""
	if baseBalance != "" {
		balances = fmt.Sprintf(`,\"bB\":\"%s\",\"qB\":\"%s\"`, baseBalance, quoteBalance)
	}
	var ep entity.Pool
	require.NoError(t, json.Unmarshal([]byte(fmt.Sprintf(tmpl, balances)), &ep))
	sim, err := NewPoolSimulator(ep)
	require.NoError(t, err)
	return sim
}

func sell(sim *PoolSimulator, tokenIn, tokenOut string, amountIn int64) (*pool.CalcAmountOutResult, error) {
	return sim.CalcAmountOut(pool.CalcAmountOutParams{
		TokenAmountIn: pool.TokenAmount{Token: tokenIn, Amount: big.NewInt(amountIn)},
		TokenOut:      tokenOut,
	})
}

func TestPoolSimulator_UnsyncedBalance(t *testing.T) {
	t.Parallel()

	t.Run("sell base with the on-chain surplus reverts TARGET_IS_ZERO", func(t *testing.T) {
		_, err := sell(sLGNSPool(t, sLGNSPool1, "370244037", "9165"), sLGNS, usdt, 305514)
		require.ErrorIs(t, err, libv2.ErrTargetIsZero)
	})

	t.Run("sell quote with the on-chain surplus reverts TARGET_IS_ZERO", func(t *testing.T) {
		_, err := sell(sLGNSPool(t, sLGNSPool2, "30619877020013478", "7770590"), sLGNS, wmatic, 113203)
		require.ErrorIs(t, err, libv2.ErrTargetIsZero)
	})

	t.Run("without balances, or with balances equal to reserves, the quote is unchanged", func(t *testing.T) {
		for _, sim := range []*PoolSimulator{
			sLGNSPool(t, sLGNSPool1, "", ""), sLGNSPool(t, sLGNSPool1, "30386752", "9165"),
		} {
			got, err := sell(sim, sLGNS, usdt, 305514)
			require.NoError(t, err)
			assert.Equal(t, "3851", got.TokenAmountOut.Amount.String()) // querySellBase(305514)
		}
		for _, sim := range []*PoolSimulator{
			sLGNSPool(t, sLGNSPool2, "", ""), sLGNSPool(t, sLGNSPool2, "30619877020013478", "400020"),
		} {
			got, err := sell(sim, sLGNS, wmatic, 113203)
			require.NoError(t, err)
			assert.Equal(t, "10170154468634298", got.TokenAmountOut.Amount.String()) // querySellQuote(113203)
		}
	})

	t.Run("a surplus that does not hit a zero target is swapped with the amount", func(t *testing.T) {
		got, err := sell(sLGNSPool(t, sLGNSPool2, "30619877020013478", "500020"), sLGNS, wmatic, 113203)
		require.NoError(t, err)
		assert.Equal(t, "17858784075009475", got.TokenAmountOut.Amount.String()) // querySellQuote(213203)
	})

	t.Run("UpdateBalance consumes the surplus like the contract's sync", func(t *testing.T) {
		sim := sLGNSPool(t, sLGNSPool2, "30619877020013478", "500020")
		got, err := sell(sim, sLGNS, wmatic, 113203)
		require.NoError(t, err)
		sim.UpdateBalance(pool.UpdateBalanceParams{
			TokenAmountIn: pool.TokenAmount{Token: sLGNS, Amount: big.NewInt(113203)}, TokenAmountOut: *got.TokenAmountOut, Fee: *got.Fee, SwapInfo: got.SwapInfo,
		})

		synced := sLGNSPool(t, sLGNSPool2, "", "")
		want, err := sell(synced, sLGNS, wmatic, 213203)
		require.NoError(t, err)
		synced.UpdateBalance(pool.UpdateBalanceParams{
			TokenAmountIn: pool.TokenAmount{Token: sLGNS, Amount: big.NewInt(213203)}, TokenAmountOut: *want.TokenAmountOut, Fee: *want.Fee, SwapInfo: want.SwapInfo,
		})

		assert.Equal(t, synced.Info.Reserves, sim.Info.Reserves)
		for _, next := range []struct {
			tokenIn, tokenOut string
			amountIn          int64
		}{{sLGNS, wmatic, 1000}, {wmatic, sLGNS, 1e15}} {
			got, err := sell(sim, next.tokenIn, next.tokenOut, next.amountIn)
			want, wantErr := sell(synced, next.tokenIn, next.tokenOut, next.amountIn)
			assert.Equal(t, wantErr, err)
			if wantErr == nil {
				assert.Equal(t, want.TokenAmountOut.Amount, got.TokenAmountOut.Amount)
			}
		}
	})
}
