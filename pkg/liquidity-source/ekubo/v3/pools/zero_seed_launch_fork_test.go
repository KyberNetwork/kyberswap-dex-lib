package pools

import (
	"encoding/json"
	"math/big"
	"os"
	"strconv"
	"testing"

	"github.com/KyberNetwork/int256"
	"github.com/ethereum/go-ethereum/common"
	"github.com/holiman/uint256"
	"github.com/stretchr/testify/require"

	ekubomath "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/ekubo/v3/math"
)

// forkFixture is recorded from a pinned Ethereum mainnet fork of the deployed Core, ZeroSeedLaunch and periphery.
// Each step was executed as an aggregator hop would be: Core.forward(extension, abi.encode(poolKey, params)) with
// the quote's price limit and skip-ahead.
type forkFixture struct {
	ChainId     uint64         `json:"chainId"`
	BlockNumber uint64         `json:"blockNumber"`
	Extension   common.Address `json:"extension"`
	Scenarios   []struct {
		Name            string `json:"name"`
		Order           string `json:"order"`
		Dec             string `json:"dec"`
		TickSpacing     uint32 `json:"tickSpacing"`
		TickLower       int32  `json:"tickLower"`
		TickUpper       int32  `json:"tickUpper"`
		InitialTick     int32  `json:"initialTick"`
		Liquidity       string `json:"liquidity"`
		ActiveLiquidity string `json:"activeLiquidity"`
		Launch          struct {
			TradingStart uint64 `json:"tradingStart,string"`
			DecayRateX32 uint64 `json:"decayRateX32,string"`
			InitialFee   uint64 `json:"initialFee,string"`
			FinalFee     uint64 `json:"finalFee,string"`
		} `json:"launch"`
		Steps []struct {
			TimestampOffset string `json:"timestampOffset"`
			Amount          string `json:"amount"`
			IsToken1        bool   `json:"isToken1"`
			PriceLimit      string `json:"priceLimit"`
			SqrtRatioBefore string `json:"sqrtRatioBefore"`
			Reverted        bool   `json:"reverted"`
			Consumed        string `json:"consumed"`
			Calculated      string `json:"calculated"`
			Fee             string `json:"fee"`
			SqrtRatioAfter  string `json:"sqrtRatioAfter"`
			LiquidityAfter  string `json:"liquidityAfter"`
		} `json:"steps"`
	} `json:"scenarios"`
}

func signed256(t *testing.T, s string) *uint256.Int {
	t.Helper()
	b, ok := new(big.Int).SetString(s, 10)
	require.True(t, ok, s)
	abs, overflow := uint256.FromBig(new(big.Int).Abs(b))
	require.False(t, overflow, s)
	if b.Sign() < 0 {
		abs.Neg(abs)
	}
	return abs
}

func TestZeroSeedLaunchEthereumFork(t *testing.T) {
	data, err := os.ReadFile("../testdata/zero-seed-launch-ethereum-fork.json")
	require.NoError(t, err)
	var fixture forkFixture
	require.NoError(t, json.Unmarshal(data, &fixture))
	require.Equal(t, uint64(1), fixture.ChainId)
	require.Equal(t, common.HexToAddress("0x517621Ea1bf51F31826819b118fa4dfEb4D198D2"), fixture.Extension)

	_, frozen := frozenLaunchPools(t)
	reverted, partial := 0, 0
	for _, sc := range fixture.Scenarios {
		t.Run(sc.Name, func(t *testing.T) {
			// The deployed contracts installed exactly the frozen fixture's range and liquidity.
			found := false
			for _, c := range frozen.Create {
				if c.Order == sc.Order && c.Decimals == sc.Dec {
					require.Equal(t, c.Spacing, sc.TickSpacing)
					require.Equal(t, c.Lower, sc.TickLower)
					require.Equal(t, c.Upper, sc.TickUpper)
					require.Equal(t, c.Initial, sc.InitialTick)
					require.Equal(t, c.Liquidity, sc.Liquidity)
					found = true
				}
			}
			require.True(t, found)

			key := NewPoolKey(common.Address{}, common.HexToAddress("0x100"), NewPoolConfig(fixture.Extension, 0, NewConcentratedPoolTypeConfig(sc.TickSpacing)))
			liquidity := signed256(t, sc.Liquidity)
			delta := (*int256.Int)(liquidity.Clone())
			ticks := []Tick{{Number: sc.TickLower, LiquidityDelta: delta}, {Number: sc.TickUpper, LiquidityDelta: new(int256.Int).Neg(delta)}}
			index := 0
			if sc.InitialTick == sc.TickUpper {
				index = 1
			}
			active := signed256(t, sc.ActiveLiquidity)
			state := NewConcentratedPoolState(NewConcentratedPoolSwapState(ekubomath.ToSqrtRatio(sc.InitialTick), active, index), ticks, [2]int32{sc.TickLower, sc.TickUpper}, sc.InitialTick)
			launch := Launch{Controller: common.HexToAddress("0x123"), TradingStart: sc.Launch.TradingStart, DecayRateX32: sc.Launch.DecayRateX32,
				InitialFee: sc.Launch.InitialFee, FinalFee: sc.Launch.FinalFee, TickLower: sc.TickLower, TickUpper: sc.TickUpper}
			p, err := NewZeroSeedLaunchPool(key.ToConcentrated(NewConcentratedPoolTypeConfig(sc.TickSpacing)), &ZeroSeedLaunchPoolState{state, launch, sc.Launch.TradingStart})
			require.NoError(t, err)

			for i, st := range sc.Steps {
				offset, err := strconv.ParseInt(st.TimestampOffset, 10, 64)
				require.NoError(t, err)
				p.blockTimestamp = uint64(int64(sc.Launch.TradingStart) + offset)
				require.Equal(t, st.SqrtRatioBefore, ekubomath.FixedSqrtRatioToFloat(p.ConcentratedPoolState.SqrtRatio, false).String(), "step %d price before", i)

				amount := signed256(t, st.Amount)
				q, err := p.Quote(amount, st.IsToken1)
				if st.Reverted {
					require.Error(t, err, "step %d reverted on chain", i)
					reverted++
					continue
				}
				require.NoError(t, err, "step %d", i)
				require.Equal(t, signed256(t, st.Consumed), q.ConsumedAmount, "step %d consumed", i)
				calculated := signed256(t, st.Calculated)
				require.Equal(t, new(uint256.Int).Abs(calculated), q.CalculatedAmount, "step %d calculated", i)
				require.Equal(t, st.Fee, q.FeesPaid.String(), "step %d fee", i)
				require.Equal(t, st.PriceLimit, q.SwapInfo.PriceLimit.String(), "step %d price limit", i)
				require.Equal(t, fixture.Extension, *q.SwapInfo.Forward)
				require.Equal(t, uint32(1), q.SwapInfo.SkipAhead)
				if !q.ConsumedAmount.Eq(amount) {
					partial++
				}

				p.SetSwapState(q.SwapInfo.SwapStateAfter)
				after := q.SwapInfo.SwapStateAfter.(*ConcentratedPoolSwapState)
				require.Equal(t, st.SqrtRatioAfter, ekubomath.FixedSqrtRatioToFloat(after.SqrtRatio, false).String(), "step %d price after", i)
				require.Equal(t, st.LiquidityAfter, after.Liquidity.String(), "step %d liquidity after", i)
			}
		})
	}
	require.Positive(t, reverted, "fixture covers reverting steps")
	require.Positive(t, partial, "fixture covers partial fills")
}
