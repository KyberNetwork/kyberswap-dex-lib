package metricpropamm

import (
	"os"
	"sync"
	"testing"
	"time"

	"github.com/goccy/go-json"
	"github.com/holiman/uint256"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/big256"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/bignumber"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/testutil"
)

func TestPoolSimulator(t *testing.T) {
	file, err := os.ReadFile("./pool_state_test.json")
	assert.NoError(t, err)

	var poolState PairData

	err = json.Unmarshal(file, &poolState)
	assert.NoError(t, err)

	extra, reserves, err := convertPoolState(poolState, &Config{MaxAge: 60, IsV2: true})
	assert.NoError(t, err)

	WETH := "0x4200000000000000000000000000000000000006"
	USDC := "0x833589fcd6edb6e08f4c7c32d4f71b54bda02913"

	poolSimulator := &PoolSimulator{
		Sim: pool.Sim{Info: pool.SimInfo{
			Address:  "0xa07938ea73e9d8eb23535816d073c2731ea24946",
			Exchange: DexType,
			Type:     DexType,
			Tokens:   []string{WETH, USDC},
			Reserves: []uint256.Int{*uint256.MustFromDecimal(reserves[0]), *uint256.MustFromDecimal(reserves[1])},
		}},
		poolTimestamp: time.Now().Unix(),
		extra:         extra,
		decimalsDiff:  12,
	}

	testCases := []struct {
		params            testutil.CalcAmountOutParams
		expectedAmountOut string
		expectedErr       error
	}{
		{
			params: testutil.CalcAmountOutParams{
				TokenAmountIn: pool.TokenAmount{
					Token:  WETH,
					Amount: bignumber.NewBig("10000000000000000"), // 0.01 WETH
				},
				TokenOut: USDC,
			},
			expectedAmountOut: "20634466",
			expectedErr:       nil,
		},
		{
			params: testutil.CalcAmountOutParams{
				TokenAmountIn: pool.TokenAmount{
					Token:  WETH,
					Amount: bignumber.NewBig("100000000000000000"), // 0.1 WETH
				},
				TokenOut: USDC,
			},
			expectedAmountOut: "206343731",
			expectedErr:       nil,
		},
		{
			params: testutil.CalcAmountOutParams{
				TokenAmountIn: pool.TokenAmount{
					Token:  WETH,
					Amount: bignumber.NewBig("1000000000000000000"), // 1 WETH
				},
				TokenOut: USDC,
			},
			expectedAmountOut: "2063376444",
			expectedErr:       nil,
		},
		{
			params: testutil.CalcAmountOutParams{
				TokenAmountIn: pool.TokenAmount{
					Token:  WETH,
					Amount: bignumber.NewBig("5000000000000000000"), // 5 WETH
				},
				TokenOut: USDC,
			},
			expectedAmountOut: "10316183125",
			expectedErr:       nil,
		},
		{
			params: testutil.CalcAmountOutParams{
				TokenAmountIn: pool.TokenAmount{
					Token:  WETH,
					Amount: bignumber.NewBig("10000000000000000000"), // 10 WETH
				},
				TokenOut: USDC,
			},
			expectedAmountOut: "20630685281",
			expectedErr:       nil,
		},
		{
			params: testutil.CalcAmountOutParams{
				TokenAmountIn: pool.TokenAmount{
					Token:  USDC,
					Amount: bignumber.NewBig("100000000"), // 100 USDC
				},
				TokenOut: WETH,
			},
			expectedAmountOut: "48458452787303089",
			expectedErr:       nil,
		},
		{
			params: testutil.CalcAmountOutParams{
				TokenAmountIn: pool.TokenAmount{
					Token:  USDC,
					Amount: bignumber.NewBig("500000000"), // 500 USDC
				},
				TokenOut: WETH,
			},
			expectedAmountOut: "242291145383660839",
			expectedErr:       nil,
		},
		{
			params: testutil.CalcAmountOutParams{
				TokenAmountIn: pool.TokenAmount{
					Token:  USDC,
					Amount: bignumber.NewBig("1000000000"), // 1000 USDC
				},
				TokenOut: WETH,
			},
			expectedAmountOut: "484579494414231635",
			expectedErr:       nil,
		},
		{
			params: testutil.CalcAmountOutParams{
				TokenAmountIn: pool.TokenAmount{
					Token:  USDC,
					Amount: bignumber.NewBig("5000000000"), // 5000 USDC
				},
				TokenOut: WETH,
			},
			expectedAmountOut: "2422793122048649375",
			expectedErr:       nil,
		},
		{
			params: testutil.CalcAmountOutParams{
				TokenAmountIn: pool.TokenAmount{
					Token:  WETH,
					Amount: bignumber.NewBig("30000000000000000000"), // 30 WETH
				},
				TokenOut: USDC,
			},
			expectedAmountOut: "",
			expectedErr:       ErrInsufficientLiquidity,
		},
	}

	for _, tc := range testCases {
		result, err := testutil.LegacySim{IPoolSim: poolSimulator}.CalcAmountOut(tc.params)
		assert.Equal(t, tc.expectedErr, err)
		if tc.expectedErr == nil {
			assert.Equal(t, tc.expectedAmountOut, result.TokenAmountOut.Amount.String())
		}
	}
}

func TestCloneState(t *testing.T) {
	t.Parallel()
	file, err := os.ReadFile("./pool_state_test.json")
	require.NoError(t, err)

	var pairData PairData
	require.NoError(t, json.Unmarshal(file, &pairData))

	extra, reserves, err := convertPoolState(pairData, &Config{MaxAge: 3600, IsV2: true})
	require.NoError(t, err)

	WETH := "0x4200000000000000000000000000000000000006"
	USDC := "0x833589fcd6edb6e08f4c7c32d4f71b54bda02913"

	p := &PoolSimulator{
		Sim: pool.Sim{Info: pool.SimInfo{
			Address:  "0xa07938ea73e9d8eb23535816d073c2731ea24946",
			Exchange: DexType,
			Type:     DexType,
			Tokens:   []string{WETH, USDC},
			Reserves: []uint256.Int{*uint256.MustFromDecimal(reserves[0]), *uint256.MustFromDecimal(reserves[1])},
		}},
		poolTimestamp: time.Now().Unix(),
		extra:         extra,
		decimalsDiff:  12,
	}

	testutil.TestCloneState(t, testutil.LegacySim{IPoolSim: p}, testutil.CalcAmountOutParams{
		TokenAmountIn: pool.TokenAmount{
			Token:  WETH,
			Amount: bignumber.NewBig("1000000000000000000"), // 1 WETH
		},
		TokenOut: USDC,
	}, nil)
}

// Each Metric extension adds swap gas: dropping the per-extension term makes quoted gas too low.
func TestGasPerExtension(t *testing.T) {
	file, err := os.ReadFile("./pool_state_test.json")
	require.NoError(t, err)
	var state PairData
	require.NoError(t, json.Unmarshal(file, &state))
	extra, reserves, err := convertPoolState(state, &Config{MaxAge: 60, IsV2: true})
	require.NoError(t, err)

	const weth, usdc = "0x4200000000000000000000000000000000000006", "0x833589fcd6edb6e08f4c7c32d4f71b54bda02913"
	gas := func(typ string, exts int) int64 {
		extra.Extensions = exts
		sim := &PoolSimulator{
			Sim: pool.Sim{Info: pool.SimInfo{
				Type:     typ,
				Tokens:   []string{weth, usdc},
				Reserves: []uint256.Int{*uint256.MustFromDecimal(reserves[0]), *uint256.MustFromDecimal(reserves[1])},
			}},
			poolTimestamp: time.Now().Unix(),
			extra:         extra,
			decimalsDiff:  12,
		}
		res, err := testutil.LegacySim{IPoolSim: sim}.CalcAmountOut(testutil.CalcAmountOutParams{
			TokenAmountIn: pool.TokenAmount{Token: weth, Amount: bignumber.NewBig("10000000000000000")},
			TokenOut:      usdc,
		})
		require.NoError(t, err)
		return res.Gas
	}

	// literals on purpose: a changed constant must be a conscious edit
	require.Equal(t, int64(159433), gas(DexType, 0))
	require.Equal(t, int64(18650*3), gas(DexType, 3)-gas(DexType, 0))
}

// Indexing builds simulators with Opts.StaleCheck=false and must still quote from an aged pool.
func TestFactoryStaleCheck(t *testing.T) {
	file, err := os.ReadFile("./pool_state_test.json")
	require.NoError(t, err)
	var state PairData
	require.NoError(t, json.Unmarshal(file, &state))
	extra, reserves, err := convertPoolState(state, &Config{MaxAge: 60, IsV2: true})
	require.NoError(t, err)
	extraJSON, err := json.Marshal(extra)
	require.NoError(t, err)

	weth, usdc := "0x4200000000000000000000000000000000000006", "0x833589fcd6edb6e08f4c7c32d4f71b54bda02913"
	ep := entity.Pool{
		Address: "0xa07938ea73e9d8eb23535816d073c2731ea24946", Exchange: DexType, Type: DexType,
		Reserves: entity.PoolReserves{reserves[0], reserves[1]}, Extra: string(extraJSON), StaticExtra: "{}",
		Tokens:    []*entity.PoolToken{{Address: weth, Decimals: 18, Swappable: true}, {Address: usdc, Decimals: 6, Swappable: true}},
		Timestamp: time.Now().Unix() - 3600,
	}
	for _, staleCheck := range []bool{false, true} {
		sim, err := pool.FactoryPoolSim(DexType)(pool.FactoryParams{EntityPool: ep, Opts: pool.FactoryOpts{StaleCheck: staleCheck}})
		require.NoError(t, err)
		_, err = testutil.CalcAmountOutNative(testutil.LegacySim{IPoolSim: sim}, pool.TokenAmount{Token: weth, Amount: bignumber.NewBig("10000000000000000")}, usdc, nil)
		if staleCheck {
			assert.ErrorIs(t, err, ErrStalePoolData)
		} else {
			assert.NoError(t, err)
		}
	}
}

func convertPoolState(d PairData, c *Config) (Extra, []string, error) {
	return Extra{
		InitBid: big256.New(d.Bid), InitAsk: big256.New(d.Ask), QuoteAvailable: d.QuoteAvailable,
		MaxAge: c.MaxAge, IsV2: c.IsV2, Bids: ConvertBins(d.Depth.Bids), Asks: ConvertBins(d.Depth.Asks),
	}, []string{d.TotalToken0Available, d.TotalToken1Available}, nil
}

func TestCloneStateConcurrentIsolation(t *testing.T) {
	t.Parallel()
	file, err := os.ReadFile("./pool_state_test.json")
	require.NoError(t, err)
	var pairData PairData
	require.NoError(t, json.Unmarshal(file, &pairData))

	const weth, usdc = "0x4200000000000000000000000000000000000006", "0x833589fcd6edb6e08f4c7c32d4f71b54bda02913"
	buildSim := func(withCumulativeInput bool) *PoolSimulator {
		extra, reserves, err := convertPoolState(pairData, &Config{MaxAge: 3600, IsV2: true})
		require.NoError(t, err)
		if !withCumulativeInput {
			for i := range extra.Bids {
				extra.Bids[i].CumulativeInput = nil
			}
			for i := range extra.Asks {
				extra.Asks[i].CumulativeInput = nil
			}
		} else {
			for i := range extra.Bids {
				extra.Bids[i].CumulativeInput = uint256.NewInt(uint64(i+1) * 5e17)
			}
			for i := range extra.Asks {
				extra.Asks[i].CumulativeInput = uint256.NewInt(uint64(i+1) * 1e9)
			}
		}
		return &PoolSimulator{
			Sim: pool.Sim{Info: pool.SimInfo{
				Address:  "0xa07938ea73e9d8eb23535816d073c2731ea24946",
				Exchange: DexType,
				Type:     DexType,
				Tokens:   []string{weth, usdc},
				Reserves: []uint256.Int{*uint256.MustFromDecimal(reserves[0]), *uint256.MustFromDecimal(reserves[1])},
			}},
			poolTimestamp: time.Now().Unix(),
			extra:         extra,
			decimalsDiff:  12,
		}
	}

	for _, tc := range []struct {
		name      string
		withInput bool
	}{
		{name: "legacy", withInput: false},
		{name: "cumulative_depth", withInput: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			orig := buildSim(tc.withInput)
			bidIn := pool.TokenAmount{Token: weth, Amount: bignumber.NewBig("200000000000000000")}
			askIn := pool.TokenAmount{Token: usdc, Amount: bignumber.NewBig("400000000")}

			wantBid, err := testutil.LegacySim{IPoolSim: orig}.CalcAmountOut(testutil.CalcAmountOutParams{TokenAmountIn: bidIn, TokenOut: usdc})
			require.NoError(t, err)
			wantAsk, err := testutil.LegacySim{IPoolSim: orig}.CalcAmountOut(testutil.CalcAmountOutParams{TokenAmountIn: askIn, TokenOut: weth})
			require.NoError(t, err)
			origRes0, origRes1 := orig.Info.Reserves[0].ToBig(), orig.Info.Reserves[1].ToBig()

			var wg sync.WaitGroup
			for range 16 {
				wg.Go(func() {
					c := orig.CloneState().(*PoolSimulator)
					for step := range 3 {
						in, outTok := bidIn, usdc
						if step%2 == 1 {
							in, outTok = askIn, weth
						}
						res, err := testutil.LegacySim{IPoolSim: c}.CalcAmountOut(testutil.CalcAmountOutParams{TokenAmountIn: in, TokenOut: outTok})
						if !assert.NoError(t, err) {
							return
						}
						testutil.LegacySim{IPoolSim: c}.UpdateBalance(testutil.UpdateBalanceParams{
							TokenAmountIn:  in,
							TokenAmountOut: *res.TokenAmountOut,
							Fee:            *res.Fee,
							SwapInfo:       res.SwapInfo,
						})
					}
					// Sibling clone after updates must still quote cleanly.
					sibling := c.CloneState()
					_, err := testutil.QuoteOut(testutil.LegacySim{IPoolSim: sibling}, testutil.CalcAmountOutParams{TokenAmountIn: bidIn, TokenOut: usdc})
					assert.NoError(t, err)
				})
			}
			wg.Wait()

			gotBid, err := testutil.LegacySim{IPoolSim: orig}.CalcAmountOut(testutil.CalcAmountOutParams{TokenAmountIn: bidIn, TokenOut: usdc})
			require.NoError(t, err)
			gotAsk, err := testutil.LegacySim{IPoolSim: orig}.CalcAmountOut(testutil.CalcAmountOutParams{TokenAmountIn: askIn, TokenOut: weth})
			require.NoError(t, err)
			require.Equal(t, wantBid.TokenAmountOut.Amount.String(), gotBid.TokenAmountOut.Amount.String())
			require.Equal(t, wantAsk.TokenAmountOut.Amount.String(), gotAsk.TokenAmountOut.Amount.String())
			require.Equal(t, origRes0.String(), orig.Info.Reserves[0].String())
			require.Equal(t, origRes1.String(), orig.Info.Reserves[1].String())
		})
	}
}

var cloneStateSink pool.IPoolSim

func BenchmarkCloneState(b *testing.B) {
	file, err := os.ReadFile("./pool_state_test.json")
	require.NoError(b, err)
	var pairData PairData
	require.NoError(b, json.Unmarshal(file, &pairData))
	extra, reserves, err := convertPoolState(pairData, &Config{MaxAge: 3600, IsV2: true})
	require.NoError(b, err)
	for i := range extra.Bids {
		extra.Bids[i].CumulativeInput = uint256.NewInt(uint64(i+1) * 5e17)
	}
	for i := range extra.Asks {
		extra.Asks[i].CumulativeInput = uint256.NewInt(uint64(i+1) * 1e9)
	}
	p := &PoolSimulator{
		Sim: pool.Sim{Info: pool.SimInfo{
			Address:  "0xa07938ea73e9d8eb23535816d073c2731ea24946",
			Exchange: DexType,
			Type:     DexType,
			Tokens:   []string{"0x4200000000000000000000000000000000000006", "0x833589fcd6edb6e08f4c7c32d4f71b54bda02913"},
			Reserves: []uint256.Int{*uint256.MustFromDecimal(reserves[0]), *uint256.MustFromDecimal(reserves[1])},
		}},
		poolTimestamp: time.Now().Unix(),
		extra:         extra,
		decimalsDiff:  12,
	}
	b.ReportAllocs()
	for b.Loop() {
		cloneStateSink = p.CloneState()
	}
}
