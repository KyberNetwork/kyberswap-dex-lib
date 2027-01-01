package uniswapv2

import (
	"fmt"
	"math/big"
	"testing"

	"github.com/KyberNetwork/blockchain-toolkit/number"
	"github.com/goccy/go-json"
	"github.com/holiman/uint256"
	"github.com/samber/lo"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/bignumber"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/testutil"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/tokentax"
)

var (
	poolEncoded = `{"address":"0x9eb0bc7a207f77811ee365729d00152622a745b7","exchange":"pancake","type":"uniswap-v2","timestamp":1739501947,"reserves":["5789592094546501478373016","793623036600773033475"],"tokens":[{"address":"0x6d5ad1592ed9d6d1df9b93c793ab759573ed6714","name":"","symbol":"","decimals":0,"weight":0,"swappable":true},{"address":"0xbb4cdb9cbd36b01bd1cbaebf2de08d9173bc095c","name":"","symbol":"","decimals":0,"weight":0,"swappable":true}],"extra":"{\"fee\":25,\"feePrecision\":10000}"}`
	poolEntity  entity.Pool
	_           = lo.Must(0, json.Unmarshal([]byte(poolEncoded), &poolEntity))
	poolSim     = lo.Must(NewPoolSimulator(poolEntity))
)

func TestNewPoolSimulator_ExtraWithoutTaxInfo(t *testing.T) {
	t.Parallel()
	assert.Equal(t, tokentax.Handler{}, poolSim.taxHandler)
}

func TestPoolSimulator_CalcAmountOut(t *testing.T) {
	t.Parallel()
	testCases := []struct {
		name              string
		poolSimulator     PoolSimulator
		tokenAmountIn     pool.TokenAmount
		tokenOut          string
		expectedAmountOut *big.Int
		expectedSwapInfo  bool
		expectedError     error
	}{
		{
			name: "[swap0to1] it should return correct amountOut and fee",
			poolSimulator: PoolSimulator{
				Pool: pool.Pool{
					Info: pool.PoolInfo{
						Address: "0x3041cbd36888becc7bbcbc0045e3b1f144466f5f",
						Tokens: []string{"0xa0b86991c6218b36c1d19d4a2e9eb0ce3606eb48",
							"0xdac17f958d2ee523a2206206994597c13d831ec7"},
						Reserves: []*big.Int{bignumber.NewBig("10089138480746"), bignumber.NewBig("10066716097576")},
					},
				},
				reserves: []*uint256.Int{uint256.MustFromDecimal("10089138480746"),
					uint256.MustFromDecimal("10066716097576")},
				fee:          number.NewUint256("3"),
				feePrecision: number.NewUint256("1000"),
				taxHandler:   tokentax.Handler{},
			},
			tokenAmountIn: pool.TokenAmount{
				Amount: bignumber.NewBig("125224746"),
				Token:  "0xa0b86991c6218b36c1d19d4a2e9eb0ce3606eb48",
			},
			tokenOut:          "0xdac17f958d2ee523a2206206994597c13d831ec7",
			expectedAmountOut: bignumber.NewBig("124570062"),
			expectedError:     nil,
		},
		{
			name: "[swap1to0] it should return correct amountOut and fee",
			poolSimulator: PoolSimulator{
				Pool: pool.Pool{
					Info: pool.PoolInfo{
						Address: "0x576cea6d4461fcb3a9d43e922c9b54c0f791599a",
						Tokens: []string{"0x32a7c02e79c4ea1008dd6564b35f131428673c41",
							"0xdac17f958d2ee523a2206206994597c13d831ec7"},
						Reserves: []*big.Int{bignumber.NewBig("70361282326226590645832"),
							bignumber.NewBig("54150601005")},
					},
				},
				reserves: []*uint256.Int{uint256.MustFromDecimal("70361282326226590645832"),
					uint256.MustFromDecimal("54150601005")},
				fee:          number.NewUint256("3"),
				feePrecision: number.NewUint256("1000"),
				taxHandler:   tokentax.Handler{},
			},
			tokenAmountIn: pool.TokenAmount{
				Amount: bignumber.NewBig("124570062"),
				Token:  "0xdac17f958d2ee523a2206206994597c13d831ec7",
			},
			tokenOut:          "0x32a7c02e79c4ea1008dd6564b35f131428673c41",
			expectedAmountOut: bignumber.NewBig("161006857684289764421"),
			expectedError:     nil,
		},
		{
			// VIRTUAL => REPPO with 1% buy tax on REPPO
			// Verified against on-chain tx output: 31404648971357222354
			name: "[swap0to1] token-tax buy: VIRTUAL=>REPPO exact match",
			poolSimulator: PoolSimulator{
				Pool: pool.Pool{
					Info: pool.PoolInfo{
						Address: "0x70000c1cb3ee34a7323211607ac3162665b49549",
						Tokens: []string{
							"0x0b3e328455c4059eeb9e3f84b5543f74e24e7e1b",
							"0xff8104251e7761163fac3211ef5583fb3f8583d6",
						},
						Reserves: []*big.Int{
							bignumber.NewBig("64759685176877841920"),
							bignumber.NewBig("2092201468546951388637"),
						},
					},
				},
				reserves: []*uint256.Int{
					uint256.MustFromDecimal("64759685176877841920"),
					uint256.MustFromDecimal("2092201468546951388637"),
				},
				fee:          number.NewUint256("3"),
				feePrecision: number.NewUint256("1000"),
				taxHandler: tokentax.NewHandler(&tokentax.TaxInfo{ProbeVersion: tokentax.CurrentProbeVersion,
					Token:      "0xff8104251e7761163fac3211ef5583fb3f8583d6",
					BuyTaxBps:  uint256.NewInt(100),
					SellTaxBps: uint256.NewInt(100),
				}),
			},
			tokenAmountIn: pool.TokenAmount{
				Amount: bignumber.NewBig("1000000000000000000"),
				Token:  "0x0b3e328455c4059eeb9e3f84b5543f74e24e7e1b",
			},
			tokenOut:          "0xff8104251e7761163fac3211ef5583fb3f8583d6",
			expectedAmountOut: bignumber.NewBig("31404648971357222354"),
			expectedSwapInfo:  true,
			expectedError:     nil,
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			result, err := testutil.MustConcurrentSafe(t, func() (*pool.CalcAmountOutResult, error) {
				return tc.poolSimulator.CalcAmountOut(pool.CalcAmountOutParams{
					TokenAmountIn: tc.tokenAmountIn,
					TokenOut:      tc.tokenOut,
					Limit:         nil,
				})
			})

			if tc.expectedError != nil {
				assert.ErrorIs(t, tc.expectedError, err)
			} else {
				assert.Equal(t, tc.expectedAmountOut, result.TokenAmountOut.Amount)
				native, err := tc.poolSimulator.CalcAmtOut(pool.CalcAmtOutParams{
					TokenAmountIn: pool.TokenAmt{Token: tc.tokenAmountIn.Token, Amount: *uint256.MustFromBig(tc.tokenAmountIn.Amount)},
					TokenOut:      tc.tokenOut,
				})
				require.NoError(t, err)
				assert.Equal(t, result.TokenAmountOut.Amount.String(), native.TokenAmountOut.Amount.Dec(),
					"native CalcAmtOut must match CalcAmountOut")
				assert.Equal(t, result.Gas, native.Gas, "native gas must match")
				assert.Equal(t, result.SwapInfo, native.SwapInfo, "native SwapInfo must match")
				if tc.expectedSwapInfo {
					assert.IsType(t, SwapInfo{}, result.SwapInfo)
				} else {
					assert.Nil(t, result.SwapInfo)
				}
			}
		})
	}
}

func TestPoolSimulator_CalcAmountIn(t *testing.T) {
	t.Parallel()
	testCases := []struct {
		name             string
		poolSimulator    PoolSimulator
		tokenAmountOut   pool.TokenAmount
		tokenIn          string
		expectedAmountIn *big.Int
		expectedError    error
	}{
		{
			name: "[swap0to1] it should return correct amountIn and fee",
			poolSimulator: PoolSimulator{
				Pool: pool.Pool{
					Info: pool.PoolInfo{
						Address: "0x3041cbd36888becc7bbcbc0045e3b1f144466f5f",
						Tokens: []string{"0xa0b86991c6218b36c1d19d4a2e9eb0ce3606eb48",
							"0xdac17f958d2ee523a2206206994597c13d831ec7"},
						Reserves: []*big.Int{bignumber.NewBig("100000000"), bignumber.NewBig("100000000")},
					},
				},
				reserves: []*uint256.Int{uint256.MustFromDecimal("100000000"),
					uint256.MustFromDecimal("100000000")},
				fee:          number.NewUint256("3"),
				feePrecision: number.NewUint256("1000"),
			},
			tokenAmountOut: pool.TokenAmount{
				Amount: bignumber.NewBig("20000000"),
				Token:  "0xa0b86991c6218b36c1d19d4a2e9eb0ce3606eb48",
			},
			tokenIn:          "0xdac17f958d2ee523a2206206994597c13d831ec7",
			expectedAmountIn: bignumber.NewBig("25075226"),
			expectedError:    nil,
		},
		{
			name: "[swap1to0] it should return correct amountIn and fee",
			poolSimulator: PoolSimulator{
				Pool: pool.Pool{
					Info: pool.PoolInfo{
						Address: "0x576cea6d4461fcb3a9d43e922c9b54c0f791599a",
						Tokens: []string{"0x32a7c02e79c4ea1008dd6564b35f131428673c41",
							"0xdac17f958d2ee523a2206206994597c13d831ec7"},
						Reserves: []*big.Int{bignumber.NewBig("100000000000000000000"), bignumber.NewBig("100000000")},
					},
				},
				reserves: []*uint256.Int{uint256.MustFromDecimal("100000000000000000000"),
					uint256.MustFromDecimal("100000000")},
				fee:          number.NewUint256("3"),
				feePrecision: number.NewUint256("1000"),
			},
			tokenAmountOut: pool.TokenAmount{
				Amount: bignumber.NewBig("20000000"),
				Token:  "0xdac17f958d2ee523a2206206994597c13d831ec7",
			},
			tokenIn:          "0x32a7c02e79c4ea1008dd6564b35f131428673c41",
			expectedAmountIn: bignumber.NewBig("25075225677031093280"),
			expectedError:    nil,
		},
		{
			// Inverse of the VIRTUAL=>REPPO buy-tax case in TestPoolSimulator_CalcAmountOut: asking
			// for the exact net amountOut produced there must gross up to (at least) the original amountIn.
			name: "[swap0to1] token-tax buy: VIRTUAL=>REPPO grosses up amountIn",
			poolSimulator: PoolSimulator{
				Pool: pool.Pool{
					Info: pool.PoolInfo{
						Address: "0x70000c1cb3ee34a7323211607ac3162665b49549",
						Tokens: []string{
							"0x0b3e328455c4059eeb9e3f84b5543f74e24e7e1b",
							"0xff8104251e7761163fac3211ef5583fb3f8583d6",
						},
						Reserves: []*big.Int{
							bignumber.NewBig("64759685176877841920"),
							bignumber.NewBig("2092201468546951388637"),
						},
					},
				},
				reserves: []*uint256.Int{
					uint256.MustFromDecimal("64759685176877841920"),
					uint256.MustFromDecimal("2092201468546951388637"),
				},
				fee:          number.NewUint256("3"),
				feePrecision: number.NewUint256("1000"),
				taxHandler: tokentax.NewHandler(&tokentax.TaxInfo{ProbeVersion: tokentax.CurrentProbeVersion,
					Token:      "0xff8104251e7761163fac3211ef5583fb3f8583d6",
					BuyTaxBps:  uint256.NewInt(100),
					SellTaxBps: uint256.NewInt(100),
				}),
			},
			tokenAmountOut: pool.TokenAmount{
				Amount: bignumber.NewBig("31404648971357222354"),
				Token:  "0xff8104251e7761163fac3211ef5583fb3f8583d6",
			},
			tokenIn:          "0x0b3e328455c4059eeb9e3f84b5543f74e24e7e1b",
			expectedAmountIn: bignumber.NewBig("1000000000000000000"),
			expectedError:    nil,
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			result, err := tc.poolSimulator.CalcAmountIn(pool.CalcAmountInParams{
				TokenAmountOut: tc.tokenAmountOut,
				TokenIn:        tc.tokenIn,
				Limit:          nil,
			})

			if tc.expectedError != nil {
				assert.ErrorIs(t, tc.expectedError, err)
			} else {
				assert.True(t, result.TokenAmountIn.Amount.Cmp(tc.expectedAmountIn) >= 0,
					"expected amountIn >= %s, got %s", tc.expectedAmountIn, result.TokenAmountIn.Amount)

				// Round-trip: feeding the grossed-up amountIn back through CalcAmountOut must
				// deliver at least the originally requested net amountOut.
				outResult, err := tc.poolSimulator.CalcAmountOut(pool.CalcAmountOutParams{
					TokenAmountIn: pool.TokenAmount{Token: tc.tokenIn, Amount: result.TokenAmountIn.Amount},
					TokenOut:      tc.tokenAmountOut.Token,
				})
				assert.NoError(t, err)
				assert.True(t, outResult.TokenAmountOut.Amount.Cmp(tc.tokenAmountOut.Amount) >= 0,
					"round-trip amountOut %s must be >= requested %s",
					outResult.TokenAmountOut.Amount, tc.tokenAmountOut.Amount)
			}
		})
	}

	testutil.TestCalcAmountIn(t, poolSim)

	taxPoolSim := &PoolSimulator{
		Info: pool.PoolInfo{
			Address: "0x70000c1cb3ee34a7323211607ac3162665b49549",
			Tokens: []string{
				"0x0b3e328455c4059eeb9e3f84b5543f74e24e7e1b",
				"0xff8104251e7761163fac3211ef5583fb3f8583d6",
			},
		},
		reserves: []*uint256.Int{
			uint256.MustFromDecimal("64759685176877841920"),
			uint256.MustFromDecimal("2092201468546951388637"),
		},
		fee:          number.NewUint256("3"),
		feePrecision: number.NewUint256("1000"),
		taxHandler: tokentax.NewHandler(&tokentax.TaxInfo{ProbeVersion: tokentax.CurrentProbeVersion,
			Token:      "0xff8104251e7761163fac3211ef5583fb3f8583d6",
			BuyTaxBps:  uint256.NewInt(100),
			SellTaxBps: uint256.NewInt(100),
		}),
	}
	testutil.TestCalcAmountIn(t, taxPoolSim)
}

func TestPoolSimulator_UpdateBalance(t *testing.T) {
	t.Parallel()
	testCases := []struct {
		name             string
		poolSimulator    PoolSimulator
		params           pool.UpdateBalanceParams
		expectedReserves []*uint256.Int
	}{
		{
			name: "[swap0to1] it should return correct amountOut and fee",
			poolSimulator: PoolSimulator{
				Pool: pool.Pool{
					Info: pool.PoolInfo{
						Address: "0x3041cbd36888becc7bbcbc0045e3b1f144466f5f",
						Tokens: []string{"0xa0b86991c6218b36c1d19d4a2e9eb0ce3606eb48",
							"0xdac17f958d2ee523a2206206994597c13d831ec7"},
						Reserves: []*big.Int{bignumber.NewBig("10089138480746"), bignumber.NewBig("10066716097576")},
					},
				},
				reserves: []*uint256.Int{uint256.MustFromDecimal("10089138480746"),
					uint256.MustFromDecimal("10066716097576")},
				fee:          number.NewUint256("3"),
				feePrecision: number.NewUint256("1000"),
			},
			params: pool.UpdateBalanceParams{
				TokenAmountIn: pool.TokenAmount{Token: "0xa0b86991c6218b36c1d19d4a2e9eb0ce3606eb48",
					Amount: bignumber.NewBig("125224746")},
				TokenAmountOut: pool.TokenAmount{Token: "0xdac17f958d2ee523a2206206994597c13d831ec7",
					Amount: bignumber.NewBig("124570062")},
				Fee: pool.TokenAmount{Token: "0xa0b86991c6218b36c1d19d4a2e9eb0ce3606eb48",
					Amount: bignumber.NewBig("375674")},
			},
			expectedReserves: []*uint256.Int{uint256.MustFromDecimal("10089263705492"),
				uint256.MustFromDecimal("10066591527514")},
		},
		{
			name: "[swap1to0] it should return correct amountOut and fee",
			poolSimulator: PoolSimulator{
				Pool: pool.Pool{
					Info: pool.PoolInfo{
						Address: "0x576cea6d4461fcb3a9d43e922c9b54c0f791599a",
						Tokens: []string{"0x32a7c02e79c4ea1008dd6564b35f131428673c41",
							"0xdac17f958d2ee523a2206206994597c13d831ec7"},
						Reserves: []*big.Int{bignumber.NewBig("70361282326226590645832"),
							bignumber.NewBig("54150601005")},
					},
				},
				reserves: []*uint256.Int{uint256.MustFromDecimal("70361282326226590645832"),
					uint256.MustFromDecimal("54150601005")},
				fee:          number.NewUint256("3"),
				feePrecision: number.NewUint256("1000"),
			},
			params: pool.UpdateBalanceParams{
				TokenAmountIn: pool.TokenAmount{Token: "0xdac17f958d2ee523a2206206994597c13d831ec7",
					Amount: bignumber.NewBig("124570062")},
				TokenAmountOut: pool.TokenAmount{Token: "0x32a7c02e79c4ea1008dd6564b35f131428673c41",
					Amount: bignumber.NewBig("161006857684289764421")},
			},
			expectedReserves: []*uint256.Int{uint256.MustFromDecimal("70200275468542300881411"),
				uint256.MustFromDecimal("54275171067")},
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			tc.poolSimulator.UpdateBalance(tc.params)

			assert.Equal(t, tc.expectedReserves[0], tc.poolSimulator.reserves[0])
			assert.Equal(t, tc.expectedReserves[1], tc.poolSimulator.reserves[1])
		})
	}
}

// newTaxPoolSim builds the VIRTUAL/agent tax pool used to verify tax-aware reserve updates.
// token0 = VIRTUAL (no tax), token1 = agent token (0xff81..., buy=sell=100bp).
func newTaxPoolSim() *PoolSimulator {
	return &PoolSimulator{
		Info: pool.PoolInfo{
			Address: "0x70000c1cb3ee34a7323211607ac3162665b49549",
			Tokens: []string{
				"0x0b3e328455c4059eeb9e3f84b5543f74e24e7e1b",
				"0xff8104251e7761163fac3211ef5583fb3f8583d6",
			},
		},
		reserves: []*uint256.Int{
			uint256.MustFromDecimal("64759685176877841920"),
			uint256.MustFromDecimal("2092201468546951388637"),
		},
		fee:          number.NewUint256("3"),
		feePrecision: number.NewUint256("1000"),
		taxHandler: tokentax.NewHandler(&tokentax.TaxInfo{ProbeVersion: tokentax.CurrentProbeVersion,
			Token:      "0xff8104251e7761163fac3211ef5583fb3f8583d6",
			BuyTaxBps:  uint256.NewInt(100),
			SellTaxBps: uint256.NewInt(100),
		}),
	}
}

// TestPoolSimulator_UpdateBalance_Tax verifies that reserves move by the pair-side amounts:
// the pair receives effectiveAmountIn (after sell tax) and sends grossAmountOut (before buy tax).
func TestPoolSimulator_UpdateBalance_Tax(t *testing.T) {
	t.Parallel()

	const (
		virtual = "0x0b3e328455c4059eeb9e3f84b5543f74e24e7e1b"
		agent   = "0xff8104251e7761163fac3211ef5583fb3f8583d6"
	)

	t.Run("sell agent: reserve grows by effectiveAmountIn, not full amountIn", func(t *testing.T) {
		s := newTaxPoolSim()
		reserveAgent0 := new(uint256.Int).Set(s.reserves[1])
		reserveVirtual0 := new(uint256.Int).Set(s.reserves[0])

		amountIn := bignumber.NewBig("1000000000000000000") // 1e18 agent
		res, err := s.CalcAmountOut(pool.CalcAmountOutParams{
			TokenAmountIn: pool.TokenAmount{Token: agent, Amount: amountIn},
			TokenOut:      virtual,
		})
		assert.NoError(t, err)

		swapInfo := res.SwapInfo.(SwapInfo)
		// sell tax 100bp: effective = 1e18 - floor(1e18*100/10000) = 0.99e18
		assert.Equal(t, bignumber.NewBig("990000000000000000"), swapInfo.EffectiveAmountIn)

		s.UpdateBalance(pool.UpdateBalanceParams{
			TokenAmountIn:  pool.TokenAmount{Token: agent, Amount: amountIn},
			TokenAmountOut: pool.TokenAmount{Token: virtual, Amount: res.TokenAmountOut.Amount},
			SwapInfo:       swapInfo,
		})

		// agent reserve += effectiveAmountIn (0.99e18), NOT full 1e18
		wantAgent := new(uint256.Int).Add(reserveAgent0, uint256.MustFromDecimal("990000000000000000"))
		assert.Equal(t, wantAgent, s.reserves[1])
		// virtual reserve -= grossAmountOut (virtual is untaxed, gross == net)
		wantVirtual := new(uint256.Int).Sub(reserveVirtual0, uint256.MustFromBig(swapInfo.GrossAmountOut))
		assert.Equal(t, wantVirtual, s.reserves[0])
	})

	t.Run("buy agent: reserve shrinks by grossAmountOut, not user net out", func(t *testing.T) {
		s := newTaxPoolSim()
		reserveAgent0 := new(uint256.Int).Set(s.reserves[1])
		reserveVirtual0 := new(uint256.Int).Set(s.reserves[0])

		amountIn := bignumber.NewBig("1000000000000000000") // 1e18 virtual
		res, err := s.CalcAmountOut(pool.CalcAmountOutParams{
			TokenAmountIn: pool.TokenAmount{Token: virtual, Amount: amountIn},
			TokenOut:      agent,
		})
		assert.NoError(t, err)

		swapInfo := res.SwapInfo.(SwapInfo)
		// virtual has no sell tax: effective == full amountIn
		assert.Equal(t, amountIn, swapInfo.EffectiveAmountIn)
		// buy tax 100bp makes user net < pair gross
		assert.True(t, swapInfo.GrossAmountOut.Cmp(res.TokenAmountOut.Amount) > 0)

		s.UpdateBalance(pool.UpdateBalanceParams{
			TokenAmountIn:  pool.TokenAmount{Token: virtual, Amount: amountIn},
			TokenAmountOut: pool.TokenAmount{Token: agent, Amount: res.TokenAmountOut.Amount},
			SwapInfo:       swapInfo,
		})

		// virtual reserve += full amountIn
		wantVirtual := new(uint256.Int).Add(reserveVirtual0, uint256.MustFromBig(amountIn))
		assert.Equal(t, wantVirtual, s.reserves[0])
		// agent reserve -= grossAmountOut (pair sends gross, not the user's net amount)
		wantAgent := new(uint256.Int).Sub(reserveAgent0, uint256.MustFromBig(swapInfo.GrossAmountOut))
		assert.Equal(t, wantAgent, s.reserves[1])
	})
}

// Real bsc pools whose input-side reserve sits at the 2^112-1 uint112 cap
// (reserveIn decoded from getReserves() at the pool's stored block).
const (
	grimex   = "0x89671544190ee39e469c8393009875df6565457a"
	cerberus = "0x8b3268a23131dafbd77165690767f285c1aac6c5"
	wbnb     = "0xbb4cdb9cbd36b01bd1cbaebf2de08d9173bc095c"

	// pool 0xc69eb845f8b6ff661662e5221d3456b256834bec at block 129779318
	grimexReserveIn  = "5192296858506341833872111247107717"
	grimexReserveOut = "11739047184173395082"
	grimexHeadroom   = "28485794658385082112378" // 2^112-1 - reserveIn

	// pool 0xe1204dc80c7024a81ac686252d74d8c0e310e87b at block 130293679
	cerberusReserveIn  = "5192295996538253138108296683024756"
	cerberusReserveOut = "531571818567058080"
)

// newCapPoolSim builds a pancake-fee (25/10000) pool with the reserves of the real bsc pairs above.
func newCapPoolSim(token0, token1, reserve0, reserve1 string) PoolSimulator {
	return PoolSimulator{
		Pool: pool.Pool{
			Info: pool.PoolInfo{
				Address: "0xc69eb845f8b6ff661662e5221d3456b256834bec",
				Tokens:  []string{token0, token1},
			},
		},
		reserves:     []*uint256.Int{uint256.MustFromDecimal(reserve0), uint256.MustFromDecimal(reserve1)},
		fee:          number.NewUint256("25"),
		feePrecision: number.NewUint256("10000"),
	}
}

// TestPoolSimulator_CalcAmountOut_Uint112Overflow covers the pair's uint112 balance cap:
// _update reverts with "<NAME>: OVERFLOW" when reserveIn + effectiveAmountIn exceeds 2^112-1.
func TestPoolSimulator_CalcAmountOut_Uint112Overflow(t *testing.T) {
	t.Parallel()
	testCases := []struct {
		name              string
		poolSimulator     PoolSimulator
		tokenAmountIn     pool.TokenAmount
		tokenOut          string
		expectedAmountOut *big.Int
		expectedError     error
	}{
		{
			name:          "GRIMEX=>WBNB: real router request when reserveIn is at the cap should return ErrUint112Overflow",
			poolSimulator: newCapPoolSim(grimex, wbnb, grimexReserveIn, grimexReserveOut),
			tokenAmountIn: pool.TokenAmount{
				Amount: bignumber.NewBig("399746421784028250112000000000000"),
				Token:  grimex,
			},
			tokenOut:      wbnb,
			expectedError: ErrUint112Overflow,
		},
		{
			name:          "GRIMEX=>WBNB: amountIn that puts the input balance exactly at the cap should swap",
			poolSimulator: newCapPoolSim(grimex, wbnb, grimexReserveIn, grimexReserveOut),
			tokenAmountIn: pool.TokenAmount{
				Amount: bignumber.NewBig(grimexHeadroom), // balance0 == 2^112-1 passes the on-chain <= check
				Token:  grimex,
			},
			tokenOut:          wbnb,
			expectedAmountOut: bignumber.NewBig("64241337"),
		},
		{
			name:          "GRIMEX=>WBNB: amountIn one wei over the cap should return ErrUint112Overflow",
			poolSimulator: newCapPoolSim(grimex, wbnb, grimexReserveIn, grimexReserveOut),
			tokenAmountIn: pool.TokenAmount{
				Amount: new(big.Int).Add(bignumber.NewBig(grimexHeadroom), big.NewInt(1)),
				Token:  grimex,
			},
			tokenOut:      wbnb,
			expectedError: ErrUint112Overflow,
		},
		{
			name:          "GRIMEX=>WBNB: small amountIn with headroom should still swap",
			poolSimulator: newCapPoolSim(grimex, wbnb, grimexReserveIn, grimexReserveOut),
			tokenAmountIn: pool.TokenAmount{
				Amount: bignumber.NewBig("100000000000000000000"),
				Token:  grimex,
			},
			tokenOut:          wbnb,
			expectedAmountOut: bignumber.NewBig("225520"),
		},
		{
			// CERBERUS has a 9% sell tax: the pair receives only 91% of amountIn, so the
			// cap check must use effectiveAmountIn — the tax cannot push it under the cap.
			name: "CERBERUS=>WBNB: 9% sell tax, raw amountIn whose effective amount crosses the cap should return ErrUint112Overflow",
			poolSimulator: func() PoolSimulator {
				s := newCapPoolSim(cerberus, wbnb, cerberusReserveIn, cerberusReserveOut)
				s.taxHandler = tokentax.NewHandler(&tokentax.TaxInfo{ProbeVersion: tokentax.CurrentProbeVersion,
					Token:      cerberus,
					SellTaxBps: uint256.NewInt(900),
				})
				return s
			}(),
			tokenAmountIn: pool.TokenAmount{
				Amount: bignumber.NewBig("339463138900289775527830724651785"), // effectiveAmountIn 3.09e32 >> headroom 8.62e26
				Token:  cerberus,
			},
			tokenOut:      wbnb,
			expectedError: ErrUint112Overflow,
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			result, err := testutil.MustConcurrentSafe(t, func() (*pool.CalcAmountOutResult, error) {
				return tc.poolSimulator.CalcAmountOut(pool.CalcAmountOutParams{
					TokenAmountIn: tc.tokenAmountIn,
					TokenOut:      tc.tokenOut,
					Limit:         nil,
				})
			})

			if tc.expectedError != nil {
				assert.ErrorIs(t, err, tc.expectedError)
			} else {
				assert.NoError(t, err)
				assert.Equal(t, tc.expectedAmountOut, result.TokenAmountOut.Amount)
			}
		})
	}
}

// TestPoolSimulator_CalcAmountIn_Uint112Overflow covers the pair's uint112 balance cap
// in the exact-out direction: the chargeable effectiveAmountIn must also fit under 2^112-1.
func TestPoolSimulator_CalcAmountIn_Uint112Overflow(t *testing.T) {
	t.Parallel()
	testCases := []struct {
		name             string
		poolSimulator    PoolSimulator
		tokenAmountOut   pool.TokenAmount
		tokenIn          string
		expectedAmountIn *big.Int
		expectedError    error
	}{
		{
			// reserveOut-1 passes the grossAmountOut < reserveOut check, but the fee-bear
			// effectiveAmountIn needed to move the reserve pushes the uint112 balance over the cap.
			name:          "GRIMEX<=WBNB: amountOut whose required input exceeds the cap headroom should return ErrUint112Overflow",
			poolSimulator: newCapPoolSim(grimex, wbnb, grimexReserveIn, grimexReserveOut),
			tokenAmountOut: pool.TokenAmount{
				Amount: bignumber.NewBig("11739047184173395081"), // reserveOut - 1
				Token:  wbnb,
			},
			tokenIn:       grimex,
			expectedError: ErrUint112Overflow,
		},
		{
			name:          "GRIMEX<=WBNB: amountOut whose required input stays under the cap should swap",
			poolSimulator: newCapPoolSim(grimex, wbnb, grimexReserveIn, grimexReserveOut),
			tokenAmountOut: pool.TokenAmount{
				Amount: big.NewInt(6000),
				Token:  wbnb,
			},
			tokenIn:          grimex,
			expectedAmountIn: bignumber.NewBig("2660510713778587847"),
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			result, err := tc.poolSimulator.CalcAmountIn(pool.CalcAmountInParams{
				TokenAmountOut: tc.tokenAmountOut,
				TokenIn:        tc.tokenIn,
				Limit:          nil,
			})

			if tc.expectedError != nil {
				assert.ErrorIs(t, err, tc.expectedError)
			} else {
				assert.NoError(t, err)
				assert.Equal(t, 0, tc.expectedAmountIn.Cmp(result.TokenAmountIn.Amount),
					"expected amountIn == %s, got %s", tc.expectedAmountIn, result.TokenAmountIn.Amount)
			}
		})
	}
}

func TestPoolSimulator_getAmountOut(t *testing.T) {
	t.Parallel()
	testCases := []struct {
		name              string
		poolSimulator     PoolSimulator
		reserveIn         *uint256.Int
		reserveOut        *uint256.Int
		amountIn          *uint256.Int
		expectedAmountOut *uint256.Int
	}{
		{
			name:              "it should return correct amountOut",
			poolSimulator:     PoolSimulator{fee: uint256.NewInt(3), feePrecision: uint256.NewInt(1000)},
			reserveIn:         number.NewUint256("10089138480746"),
			reserveOut:        number.NewUint256("10066716097576"),
			amountIn:          number.NewUint256("125224746"),
			expectedAmountOut: number.NewUint256("124570062"),
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			amountOut := tc.poolSimulator.getAmountOut(tc.amountIn, tc.reserveIn, tc.reserveOut)

			assert.Equal(t, 0, tc.expectedAmountOut.Cmp(amountOut))
		})
	}
}

func TestPoolSimulator_getAmountIn(t *testing.T) {
	t.Parallel()
	testCases := []struct {
		name             string
		poolSimulator    PoolSimulator
		reserveIn        *uint256.Int
		reserveOut       *uint256.Int
		amountOut        *uint256.Int
		expectedAmountIn *uint256.Int
		expectedErr      error
	}{
		{
			name:             "it should return correct amountIn",
			poolSimulator:    PoolSimulator{fee: uint256.NewInt(3), feePrecision: uint256.NewInt(1000)},
			reserveIn:        number.NewUint256("100000000"),
			reserveOut:       number.NewUint256("100000000000000000000"),
			amountOut:        number.NewUint256("20000000000000000000"),
			expectedAmountIn: number.NewUint256("25075226"),
			expectedErr:      nil,
		},
		{
			name:             "it should return correct ErrDSMathSubUnderflow error",
			poolSimulator:    PoolSimulator{fee: uint256.NewInt(3), feePrecision: uint256.NewInt(1000)},
			reserveIn:        number.NewUint256("1160689189059097452"),
			reserveOut:       number.NewUint256("1161607"),
			amountOut:        number.NewUint256("500000000"),
			expectedAmountIn: nil,
			expectedErr:      ErrDSMathSubUnderflow,
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			amountIn, err := tc.poolSimulator.getAmountIn(tc.amountOut, tc.reserveIn, tc.reserveOut)
			assert.ErrorIs(t, err, tc.expectedErr)

			if err == nil {
				fmt.Printf("amountIn: %s\n", amountIn.String())
				assert.Equal(t, 0, tc.expectedAmountIn.Cmp(amountIn))
			}
		})
	}
}

func BenchmarkPoolSimulatorCalcAmountOut(b *testing.B) {
	testCases := []struct {
		name              string
		poolSimulator     PoolSimulator
		tokenAmountIn     pool.TokenAmount
		tokenOut          string
		expectedAmountOut *big.Int
		expectedError     error
	}{
		{
			name: "[swap0to1] it should return correct amountOut and fee",
			poolSimulator: PoolSimulator{
				Pool: pool.Pool{
					Info: pool.PoolInfo{
						Address: "0x3041cbd36888becc7bbcbc0045e3b1f144466f5f",
						Tokens: []string{"0xa0b86991c6218b36c1d19d4a2e9eb0ce3606eb48",
							"0xdac17f958d2ee523a2206206994597c13d831ec7"},
						Reserves: []*big.Int{bignumber.NewBig("10089138480746"), bignumber.NewBig("10066716097576")},
					},
				},
				reserves: []*uint256.Int{uint256.MustFromDecimal("10089138480746"),
					uint256.MustFromDecimal("10066716097576")},
				fee:          number.NewUint256("3"),
				feePrecision: number.NewUint256("1000"),
			},
			tokenAmountIn: pool.TokenAmount{
				Amount: bignumber.NewBig("125224746"),
				Token:  "0xa0b86991c6218b36c1d19d4a2e9eb0ce3606eb48",
			},
			tokenOut: "0xdac17f958d2ee523a2206206994597c13d831ec7",
		},
		{
			name: "[swap1to0] it should return correct amountOut and fee",
			poolSimulator: PoolSimulator{
				Pool: pool.Pool{
					Info: pool.PoolInfo{
						Address: "0x576cea6d4461fcb3a9d43e922c9b54c0f791599a",
						Tokens: []string{"0x32a7c02e79c4ea1008dd6564b35f131428673c41",
							"0xdac17f958d2ee523a2206206994597c13d831ec7"},
						Reserves: []*big.Int{bignumber.NewBig("70361282326226590645832"),
							bignumber.NewBig("54150601005")},
					},
				},
				reserves: []*uint256.Int{uint256.MustFromDecimal("70361282326226590645832"),
					uint256.MustFromDecimal("54150601005")},
				fee:          number.NewUint256("3"),
				feePrecision: number.NewUint256("1000"),
			},
			tokenAmountIn: pool.TokenAmount{
				Amount: bignumber.NewBig("124570062"),
				Token:  "0xdac17f958d2ee523a2206206994597c13d831ec7",
			},
			tokenOut: "0x32a7c02e79c4ea1008dd6564b35f131428673c41",
		},
	}

	for _, tc := range testCases {
		b.Run(tc.name, func(b *testing.B) {
			for i := 0; i < b.N; i++ {
				_, _ = tc.poolSimulator.CalcAmountOut(pool.CalcAmountOutParams{
					TokenAmountIn: tc.tokenAmountIn,
					TokenOut:      tc.tokenOut,
					Limit:         nil,
				})
			}
		})
	}
}

func BenchmarkPoolSimulatorCalcAmountIn(b *testing.B) {
	testCases := []struct {
		name             string
		poolSimulator    PoolSimulator
		tokenAmountOut   pool.TokenAmount
		tokenIn          string
		expectedAmountIn *big.Int
		expectedError    error
	}{
		{
			name: "[swap0to1] it should return correct amountIn and fee",
			poolSimulator: PoolSimulator{
				Pool: pool.Pool{
					Info: pool.PoolInfo{
						Address: "0x3041cbd36888becc7bbcbc0045e3b1f144466f5f",
						Tokens: []string{"0xa0b86991c6218b36c1d19d4a2e9eb0ce3606eb48",
							"0xdac17f958d2ee523a2206206994597c13d831ec7"},
						Reserves: []*big.Int{bignumber.NewBig("100000000"), bignumber.NewBig("100000000")},
					},
				},
				reserves: []*uint256.Int{uint256.MustFromDecimal("100000000"),
					uint256.MustFromDecimal("100000000")},
				fee:          number.NewUint256("3"),
				feePrecision: number.NewUint256("1000"),
			},
			tokenAmountOut: pool.TokenAmount{
				Amount: bignumber.NewBig("20000000"),
				Token:  "0xa0b86991c6218b36c1d19d4a2e9eb0ce3606eb48",
			},
			tokenIn:          "0xdac17f958d2ee523a2206206994597c13d831ec7",
			expectedAmountIn: bignumber.NewBig("25075226"),
			expectedError:    nil,
		},
		{
			name: "[swap1to0] it should return correct amountIn and fee",
			poolSimulator: PoolSimulator{
				Pool: pool.Pool{
					Info: pool.PoolInfo{
						Address: "0x576cea6d4461fcb3a9d43e922c9b54c0f791599a",
						Tokens: []string{"0x32a7c02e79c4ea1008dd6564b35f131428673c41",
							"0xdac17f958d2ee523a2206206994597c13d831ec7"},
						Reserves: []*big.Int{bignumber.NewBig("100000000000000000000"), bignumber.NewBig("100000000")},
					},
				},
				reserves: []*uint256.Int{uint256.MustFromDecimal("100000000000000000000"),
					uint256.MustFromDecimal("100000000")},
				fee:          number.NewUint256("3"),
				feePrecision: number.NewUint256("1000"),
			},
			tokenAmountOut: pool.TokenAmount{
				Amount: bignumber.NewBig("20000000"),
				Token:  "0xdac17f958d2ee523a2206206994597c13d831ec7",
			},
			tokenIn:          "0x32a7c02e79c4ea1008dd6564b35f131428673c41",
			expectedAmountIn: bignumber.NewBig("25075225677031093280"),
			expectedError:    nil,
		},
	}

	for _, tc := range testCases {
		b.Run(tc.name, func(b *testing.B) {
			for i := 0; i < b.N; i++ {
				_, _ = tc.poolSimulator.CalcAmountIn(pool.CalcAmountInParams{
					TokenAmountOut: tc.tokenAmountOut,
					TokenIn:        tc.tokenIn,
					Limit:          nil,
				})
			}
		})
	}
}

// A tax of 100%, as an older record holds for a sell that reverted in the probe, never fails a quote:
// the pool is quoted as untaxed, exact-in and exact-out alike.
func TestPoolSimulator_WholeAmountTaxed(t *testing.T) {
	t.Parallel()
	const tokenA, tokenB = "0x0b3e328455c4059eeb9e3f84b5543f74e24e7e1b", "0xff8104251e7761163fac3211ef5583fb3f8583d6"
	sim := &PoolSimulator{
		Pool: pool.Pool{Info: pool.PoolInfo{Address: "0x70000c1cb3ee34a7323211607ac3162665b49549",
			Tokens: []string{tokenA, tokenB}}},
		reserves:     []*uint256.Int{uint256.MustFromDecimal("64759685176877841920"), uint256.MustFromDecimal("2092201468546951388637")},
		fee:          number.NewUint256("3"),
		feePrecision: number.NewUint256("1000"),
		taxHandler: tokentax.NewHandler(&tokentax.TaxInfo{ProbeVersion: tokentax.CurrentProbeVersion, Token: tokenB, BuyTaxBps: uint256.NewInt(10000),
			SellTaxBps: uint256.NewInt(10000)}),
	}
	untaxed := *sim
	untaxed.taxHandler = tokentax.Handler{}
	for _, dir := range [][2]string{{tokenB, tokenA}, {tokenA, tokenB}} {
		in := pool.CalcAmountInParams{TokenAmountOut: pool.TokenAmount{Token: dir[1], Amount: big.NewInt(1e15)}, TokenIn: dir[0]}
		got, err := sim.CalcAmountIn(in)
		require.NoError(t, err)
		want, err := untaxed.CalcAmountIn(in)
		require.NoError(t, err)
		assert.Equal(t, want, got, "exact-out, %s in", dir[0])

		out := pool.CalcAmountOutParams{TokenAmountIn: pool.TokenAmount{Token: dir[0], Amount: big.NewInt(1e15)}, TokenOut: dir[1]}
		gotOut, err := sim.CalcAmountOut(out)
		require.NoError(t, err)
		wantOut, err := untaxed.CalcAmountOut(out)
		require.NoError(t, err)
		assert.Equal(t, wantOut, gotOut, "exact-in, %s in", dir[0])
	}
}
