package baibaiv2

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"math/big"
	"math/rand"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/KyberNetwork/ethrpc"
	"github.com/KyberNetwork/int256"
	"github.com/KyberNetwork/msgpack/v5"
	"github.com/ethereum/go-ethereum/accounts/abi"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/ethereum/go-ethereum/core/types"
	"github.com/ethereum/go-ethereum/rpc"
	"github.com/goccy/go-json"
	"github.com/holiman/uint256"
	"github.com/samber/lo"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/swaplimit"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/testutil"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/valueobject"
)

const (
	testBase     = "0x1111111111111111111111111111111111111111"
	testQuote    = "0x2222222222222222222222222222222222222222"
	testVault    = "0x3333333333333333333333333333333333333333"
	testExecutor = "0x4444444444444444444444444444444444444444"
)

// Real Base mainnet BaiBai v2.2 majorsVault (WETH/USDC) snapshot at block 64716853
// (vault 0x96386042B06da6886a0d815c56Dc52f5500c3F5c), pinned with exact-block
// executionLagBlocks=0 and priorityTipWei=1 (<= priorityTipFloorWei) so
// CalcAmountOut matches on-chain PropVault.quote() at block 64716853 to the wei.
func baseMainnetPoolSim(t *testing.T) *PoolSimulator {
	t.Helper()
	// Build programmatically to avoid escaped-JSON typos while keeping the exact
	// Base mainnet block 64716853 on-chain snapshot values.
	lag := uint64(0)
	word, err := uint256.FromHex("0x3db8025027200b503966ca1675e6bd50011fffffffffffc98ed040000000000")
	require.NoError(t, err)
	extra := Extra{
		Word:                     *word,
		BlockTimestamp:           1796133746,
		RefSqrtX96:               decU256(t, "3262755036762992388550430"),
		BandPpm:                  25000,
		OffsetStepPpb:            625,
		RefEpoch:                 4,
		Lot:                      decU256(t, "100000000000000"),
		MinCliffBlocks:           17,
		MaxAgeBlocks:             24,
		AgeStepPips:              200,
		AgeSlopePipsPerBlock:     200,
		ProtocolFeePips:          0,
		CallerSurchargePips:      0,
		ExecutionLagBlocks:       &lag,
		PriorityTipWei:           1,
		PriorityTipFloorWei:      25_000_000,
		PrioritySlopePipsPerMwei: 100,
		PriorityCapPips:          2500,
		Executor:                 "0x0000000000000000000000000000000000001234",
		CumAtoms:                 decI256(t, "-12644420222372186932"),
		FreeBaseBalance:          decU256(t, "27524723414654227625"),
		FreeQuoteBalance:         decU256(t, "41369038768"),
		BaseBucketAvail:          decU256(t, "10355968749985736369"),
		QuoteBucketAvail:         decU256(t, "40000000000"),
	}
	vault := common.HexToAddress("0x96386042B06da6886a0d815c56Dc52f5500c3F5c")
	weth := common.HexToAddress("0x4200000000000000000000000000000000000006")
	usdc := common.HexToAddress("0x833589fCD6eDb6E08f4c7C32D4f71b54bdA02913")
	extraJSON, err := json.Marshal(&extra)
	require.NoError(t, err)
	staticJSON, err := json.Marshal(StaticExtra{Vault: hexutil.Encode(vault[:])})
	require.NoError(t, err)
	ep := entity.Pool{
		Address:     pairAddress(vault, weth),
		Exchange:    DexType,
		Type:        DexType,
		Timestamp:   1796133746,
		BlockNumber: 64716853,
		Reserves:    entity.PoolReserves{"10355968749985736369", "40000000000"},
		Tokens: []*entity.PoolToken{
			{Address: hexutil.Encode(weth[:]), Symbol: "WETH", Decimals: 18, Swappable: true},
			{Address: hexutil.Encode(usdc[:]), Symbol: "USDC", Decimals: 6, Swappable: true},
		},
		Extra:       string(extraJSON),
		StaticExtra: string(staticJSON),
	}
	return lo.Must(NewPoolSimulator(pool.FactoryParams{EntityPool: ep, ChainID: valueobject.ChainIDBase}))
}

func TestPoolSimulator_CalcAmountOut(t *testing.T) {
	t.Parallel()
	poolSim := baseMainnetPoolSim(t)
	// Exact on-chain PropVault.quote() outputs on Base mainnet block 64716853.
	testutil.TestCalcAmountOut(t, poolSim, map[int]map[int]map[string]string{
		0: { // WETH -> USDC
			1: {
				"1000000000000000":     "1695866",
				"100000000000000000":   "169586364",
				"1000000000000000000":  "1695832245",
				"10000000000000000000": "16957621325",
				"23589782828003552728": "40000000000",
				"23589782828003552729": "",
			},
		},
		1: { // USDC -> WETH
			0: {
				"1000000":     "589020840286279",
				"100000000":   "58902011124134945",
				"1000000000":  "589013483642948476",
				"10000000000": "5889472158610577562",
				"17585533085": "10355968749455270639",
				"17585533086": "",
			},
		},
	})
}

func TestPoolSimulator_CalcAmountIn(t *testing.T) {
	t.Parallel()
	t.Run("base mainnet snapshot", func(t *testing.T) {
		t.Parallel()
		testutil.TestCalcAmountIn(t, baseMainnetPoolSim(t))
	})
	t.Run("fixture with protocol fee and surcharge", func(t *testing.T) {
		t.Parallel()
		testutil.TestCalcAmountIn(t, simulatorFromState(t, fixtureState(), testBase, 100))
	})
}

func TestCalcAmountInLimitsAndPartialFills(t *testing.T) {
	t.Parallel()
	sim := baseMainnetPoolSim(t)
	weth, usdc := sim.Info.Tokens[0], sim.Info.Tokens[1]

	// Exact-out beyond bucket cap returns maximal fillable output and positive remaining shortfall.
	for _, tc := range []struct {
		name     string
		tokenIn  string
		tokenOut string
		wantOut  string
		maxOut   string
	}{
		{"buy beyond base bucket", usdc, weth, "20000000000000000000", "10355968749455270639"},
		{"sell beyond quote bucket", weth, usdc, "60000000000", "40000000000"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			wantOut, _ := new(big.Int).SetString(tc.wantOut, 10)
			maxOut, _ := new(big.Int).SetString(tc.maxOut, 10)
			res, err := sim.CalcAmountIn(pool.CalcAmountInParams{
				TokenIn:        tc.tokenIn,
				TokenAmountOut: pool.TokenAmount{Token: tc.tokenOut, Amount: wantOut},
			})
			require.NoError(t, err)
			require.NotNil(t, res.RemainingTokenAmountOut)
			filled := new(big.Int).Sub(wantOut, res.RemainingTokenAmountOut.Amount)
			assert.Equal(t, maxOut.String(), filled.String())

			// Round trip must cover filledOut, and 1 wei less must fall short.
			fwd, err := sim.CalcAmountOut(pool.CalcAmountOutParams{
				TokenAmountIn: *res.TokenAmountIn,
				TokenOut:      tc.tokenOut,
			})
			require.NoError(t, err)
			assert.GreaterOrEqual(t, fwd.TokenAmountOut.Amount.Cmp(filled), 0)
			if res.TokenAmountIn.Amount.Cmp(big.NewInt(1)) > 0 {
				lessIn := new(big.Int).Sub(res.TokenAmountIn.Amount, big.NewInt(1))
				prev, err := sim.CalcAmountOut(pool.CalcAmountOutParams{
					TokenAmountIn: pool.TokenAmount{Token: tc.tokenIn, Amount: lessIn},
					TokenOut:      tc.tokenOut,
				})
				if err == nil {
					assert.Less(t, prev.TokenAmountOut.Amount.Cmp(filled), 0)
				}
			}

			// Re-querying for exactly filled leaves zero remaining.
			exact, err := sim.CalcAmountIn(pool.CalcAmountInParams{
				TokenIn:        tc.tokenIn,
				TokenAmountOut: pool.TokenAmount{Token: tc.tokenOut, Amount: filled},
			})
			require.NoError(t, err)
			assert.Zero(t, exact.RemainingTokenAmountOut.Amount.Sign())
			assert.Equal(t, res.TokenAmountIn.Amount.String(), exact.TokenAmountIn.Amount.String())
		})
	}

	// Shared SwapLimit caps sell output and reports RemainingTokenAmountOut accurately.
	t.Run("shared SwapLimit caps sell", func(t *testing.T) {
		e := fixtureState()
		e.QuoteBucketAvail = *uint256.NewInt(40_000)
		s := simulatorFromState(t, e, testBase, 100)
		other := simulatorFromState(t, e, "0x5555555555555555555555555555555555555555", 100)
		limit := swaplimit.NewInventory(DexType, s.CalculateLimit())
		// Consume most of the shared quote bucket via the other pair first.
		drain, err := other.CalcAmountOut(quoteParams(other, false, 30_000, limit))
		require.NoError(t, err)
		other.UpdateBalance(pool.UpdateBalanceParams{SwapInfo: drain.SwapInfo, SwapLimit: limit})
		leftBucket := other.Extra.QuoteBucketAvail.ToBig()
		require.Positive(t, leftBucket.Sign())

		want := new(big.Int).Add(leftBucket, big.NewInt(50_000))
		res, err := s.CalcAmountIn(pool.CalcAmountInParams{
			TokenIn:        s.Info.Tokens[0],
			TokenAmountOut: pool.TokenAmount{Token: s.Info.Tokens[1], Amount: want},
			Limit:          limit,
		})
		require.NoError(t, err)
		filled := new(big.Int).Sub(want, res.RemainingTokenAmountOut.Amount)
		assert.Equal(t, leftBucket.String(), filled.String())
		fwd, err := s.CalcAmountOut(pool.CalcAmountOutParams{
			TokenAmountIn: *res.TokenAmountIn,
			TokenOut:      s.Info.Tokens[1],
			Limit:         limit,
		})
		require.NoError(t, err)
		assert.Equal(t, filled.String(), fwd.TokenAmountOut.Amount.String())
	})

	// Zero bucket / zero free inventory errors cleanly rather than returning a zero fill.
	t.Run("zero bucket errors", func(t *testing.T) {
		e := fixtureState()
		e.QuoteBucketAvail.Clear()
		s := simulatorFromState(t, e, testBase, 100)
		_, err := s.CalcAmountIn(pool.CalcAmountInParams{
			TokenIn:        s.Info.Tokens[0],
			TokenAmountOut: pool.TokenAmount{Token: s.Info.Tokens[1], Amount: big.NewInt(1000)},
		})
		assert.ErrorIs(t, err, ErrOutflowBucket)
	})
}

func TestPoolSimulator_CloneIsolation(t *testing.T) {
	t.Parallel()
	sim := baseMainnetPoolSim(t)
	weth, usdc := sim.Info.Tokens[0], sim.Info.Tokens[1]
	testutil.TestCloneIsolation(t, sim, map[string]testutil.CloneOp{
		"buy": testutil.SwapOp(pool.CalcAmountOutParams{
			TokenAmountIn: pool.TokenAmount{Token: usdc, Amount: big.NewInt(1_000_000_000)},
			TokenOut:      weth,
		}),
		"sell": testutil.SwapOp(pool.CalcAmountOutParams{
			TokenAmountIn: pool.TokenAmount{Token: weth, Amount: big.NewInt(1_000_000_000_000_000_000)},
			TokenOut:      usdc,
		}),
	})
}

func packTestWord(w QuoteWord) uint256.Int {
	return uint256.Int{
		uint64(w.AckCumLots)<<48 | uint64(w.RefEpoch)<<40 | uint64(w.Flags)<<32 | uint64(w.Reserved),
		uint64(w.CliffBlocks)<<48 | uint64(w.AckCumLots)>>16,
		uint64(w.BidFeePips)<<48 | uint64(w.L1Float)<<32 | uint64(w.L2Float)<<16 | uint64(w.KinkFloat),
		uint64(w.BlockStamp)<<32 | uint64(uint16(w.SqrtOffset))<<16 | uint64(w.AskFeePips),
	}
}

func fixtureState() Extra {
	return Extra{
		Word: packTestWord(QuoteWord{
			BlockStamp: 100, L1Float: 5500, L2Float: 4988, KinkFloat: 2161,
			AskFeePips: 123, BidFeePips: 101, CliffBlocks: 2, RefEpoch: 7,
		}),
		RefSqrtX96: *uQ96, BandPpm: 100_000, OffsetStepPpb: 625,
		RefEpoch: 7, Lot: *uint256.NewInt(7), MinCliffBlocks: 4, MaxAgeBlocks: 12,
		AgeStepPips: 200, AgeSlopePipsPerBlock: 80, ProtocolFeePips: 600, CallerSurchargePips: 257,
		Executor: testExecutor, ProtocolFeesOwed: *uint256.NewInt(30),
		FreeBaseBalance: *uint256.NewInt(200_000), FreeQuoteBalance: *uint256.NewInt(190_000),
		BaseBucketAvail: *uint256.NewInt(130_000), QuoteBucketAvail: *uint256.NewInt(110_000),
	}
}

func simulatorFromState(t *testing.T, e Extra, base string, block uint64) *PoolSimulator {
	t.Helper()
	static, err := json.Marshal(StaticExtra{Vault: testVault})
	if err != nil {
		t.Fatal(err)
	}
	extra, err := json.Marshal(&e)
	if err != nil {
		t.Fatal(err)
	}
	sim, err := NewPoolSimulator(pool.FactoryParams{EntityPool: entity.Pool{
		Address: base, Exchange: DexType, Type: DexType, BlockNumber: block,
		Tokens:      []*entity.PoolToken{{Address: base}, {Address: testQuote}},
		StaticExtra: string(static), Extra: string(extra),
	}})
	if err != nil {
		t.Fatal(err)
	}
	return sim
}

func quoteParams(s *PoolSimulator, buy bool, in int64, limit pool.SwapLimit) pool.CalcAmountOutParams {
	i := 0
	if buy {
		i = 1
	}
	return pool.CalcAmountOutParams{
		TokenAmountIn: pool.TokenAmount{Token: s.Info.Tokens[i], Amount: big.NewInt(in)},
		TokenOut:      s.Info.Tokens[1-i], Limit: limit,
	}
}

func checkBig(t *testing.T, name string, got *big.Int, want int64) {
	t.Helper()
	if got.Cmp(big.NewInt(want)) != 0 {
		t.Fatalf("%s = %s, want %d", name, got, want)
	}
}

func checkU256(t *testing.T, name string, got uint256.Int, want uint64) {
	t.Helper()
	if got.Cmp(uint256.NewInt(want)) != 0 {
		t.Fatalf("%s = %s, want %d", name, got.Dec(), want)
	}
}

func checkI256(t *testing.T, name string, got int256.Int, want int64) {
	t.Helper()
	if got.Cmp(int256.NewInt(want)) != 0 {
		t.Fatalf("%s = %s, want %d", name, got.Dec(), want)
	}
}

func TestMultiSwapUpdateBalance(t *testing.T) {
	rng := rand.New(rand.NewSource(0xba1ba102))
	swaps, fullKinkCrossings := 0, 0
	for sequence := 0; sequence < 500; sequence++ {
		buy := sequence%2 == 0
		block := uint64(100 + rng.Intn(13-defaultExecutionLagBlocks))
		e := fixtureState()
		w := UnpackWord(&e.Word)
		w.AckCumLots = int64(rng.Intn(3000) - 1500)
		e.Word = packTestWord(w)

		net := int64(15_000 + rng.Intn(3000))
		if buy {
			net = -net
		}
		cum := net + w.AckCumLots*int64(e.Lot.Uint64())
		e.CumAtoms = *int256.NewInt(cum)
		baseFree, quoteFree := e.FreeBaseBalance.Uint64(), e.FreeQuoteBalance.Uint64()
		baseBucket, quoteBucket := e.BaseBucketAvail.Uint64(), e.QuoteBucketAvail.Uint64()
		owed := e.ProtocolFeesOwed.Uint64()

		s := simulatorFromState(t, e, testBase, block)
		original := s.CloneState().(*PoolSimulator)
		var limit pool.SwapLimit
		if sequence%3 != 0 {
			limit = swaplimit.NewInventory(DexType, s.CalculateLimit())
		}
		totalIn := int64(37_000 + rng.Intn(8000))
		combined, err := s.CalcAmountOut(quoteParams(s, buy, totalIn, limit))
		if err != nil {
			t.Fatalf("sequence %d combined: %v", sequence, err)
		}

		size := 3 + rng.Intn(4)
		splitOut := int64(0)
		remaining := totalIn
		fee := uint32(w.BidFeePips) + e.CallerSurchargePips + uint32(e.ProtocolFeePips)
		quote := s.curve.SellBase
		if buy {
			fee = uint32(w.AskFeePips) + e.CallerSurchargePips + uint32(e.ProtocolFeePips)
			quote = s.curve.BuyBase
		}
		if age := uint32(block + defaultExecutionLagBlocks - 100); age >= 4 {
			fee += 200 + (age-4)*80
		}
		for part := 0; part < size; part++ {
			amount := remaining
			if part+1 < size {
				partsLeft := int64(size - part)
				upper := min(remaining-500*(partsLeft-1), 2*remaining/partsLeft)
				amount = 500 + rng.Int63n(upper-499)
			}
			remaining -= amount
			want, err := quote(int256.NewInt(net), uint256.NewInt(uint64(amount)), fee, e.ProtocolFeePips)
			if err != nil {
				t.Fatalf("sequence %d part %d reference: %v", sequence, part, err)
			}
			previousCum := cum
			params := quoteParams(s, buy, amount, limit)
			got, err := s.CalcAmountOut(params)
			if err != nil {
				t.Fatalf("sequence %d part %d: %v", sequence, part, err)
			}
			si := got.SwapInfo.(swapInfo)
			if got.TokenAmountOut.Amount.Cmp(want.Out.ToBig()) != 0 || got.Fee.Amount.Cmp(want.TotalFee.ToBig()) != 0 ||
				!si.protoFee.Eq(&want.ProtoFee) || got.Fee.Token != testQuote || got.Gas != defaultGas {
				t.Fatalf("sequence %d part %d differs from reference: %+v", sequence, part, got)
			}

			out, proto := want.Out.Uint64(), want.ProtoFee.Uint64()
			if buy {
				baseFree, quoteFree = baseFree-out, quoteFree+uint64(amount)-proto
				baseBucket -= out
				cum += int64(out)
			} else {
				baseFree, quoteFree = baseFree+uint64(amount), quoteFree-out-proto
				quoteBucket -= out
				cum -= amount
			}
			net, owed = want.EndNet.Int64(), owed+proto
			checkI256(t, "CalcAmountOut did not mutate cumAtoms", s.Extra.CumAtoms, previousCum)

			update := pool.UpdateBalanceParams{SwapInfo: got.SwapInfo, SwapLimit: limit}
			s.UpdateBalance(update)
			s.UpdateBalance(update) // A stale result cannot be applied twice.
			checkI256(t, "cumAtoms", s.Extra.CumAtoms, cum)
			checkU256(t, "free base", s.Extra.FreeBaseBalance, baseFree)
			checkU256(t, "free quote", s.Extra.FreeQuoteBalance, quoteFree)
			checkU256(t, "base bucket", s.Extra.BaseBucketAvail, baseBucket)
			checkU256(t, "quote bucket", s.Extra.QuoteBucketAvail, quoteBucket)
			checkU256(t, "protocol fees owed", s.Extra.ProtocolFeesOwed, owed)
			checkBig(t, "base reserve", s.Info.Reserves[0], int64(min(baseFree, baseBucket)))
			checkBig(t, "quote reserve", s.Info.Reserves[1], int64(min(quoteFree, quoteBucket)))
			swaps++
			splitOut += int64(out)
		}
		if big.NewInt(splitOut).Cmp(combined.TokenAmountOut.Amount) > 0 {
			t.Fatalf("sequence %d split output %d exceeds combined %s", sequence, splitOut, combined.TokenAmountOut.Amount)
		}
		kink := s.curve.anchors[2].position.Int64()
		if (buy && net > kink) || (!buy && net < -kink) {
			fullKinkCrossings++
		}
		checkI256(t, "clone cumAtoms", original.Extra.CumAtoms, e.CumAtoms.Int64())
		checkBig(t, "clone quote reserve", original.Info.Reserves[1], int64(e.QuoteBucketAvail.Uint64()))
	}
	if fullKinkCrossings != 500 {
		t.Fatalf("only %d/500 sequences crossed both kinks", fullKinkCrossings)
	}
	t.Logf("500/500 sequences matched across %d swaps; all 500 crossed both kinks", swaps)
}

func TestQuoteGatesAndAge(t *testing.T) {
	e := fixtureState()
	w := UnpackWord(&e.Word)
	w.BlockStamp = ^uint32(0) - 1
	e.Word = packTestWord(w)
	e.PriorityTipFloorWei, e.PrioritySlopePipsPerMwei, e.PriorityCapPips = 1_000_000, 100, 500_000
	s := simulatorFromState(t, e, testBase, uint64(w.BlockStamp))
	in := quoteParams(s, false, 30_000, nil)
	for _, tc := range []struct {
		age  uint32
		pips uint32
	}{
		{0, 958}, {3, 958}, {4, 1158}, {5, 1238}, {12, 1798},
	} {
		block := s.Info.BlockNumber + uint64(tc.age)
		result, err := s.QuoteAt(in, block, 1_259_999)
		if err != nil {
			t.Fatalf("age %d: %v", tc.age, err)
		}
		var zeroI int256.Int
		amtU, _ := uint256.FromBig(in.TokenAmountIn.Amount)
		want, err := s.curve.SellBase(&zeroI, amtU, tc.pips+25, e.ProtocolFeePips)
		if err != nil || result.TokenAmountOut.Amount.Cmp(want.Out.ToBig()) != 0 || result.Fee.Amount.Cmp(want.TotalFee.ToBig()) != 0 {
			t.Fatalf("age %d did not model fee %d + priority fee: %+v, %v", tc.age, tc.pips, result, err)
		}
	}
	if _, err := s.QuoteAt(in, s.Info.BlockNumber+13, 0); !errors.Is(err, ErrExpired) {
		t.Fatalf("expiry: %v", err)
	}
	if _, err := s.QuoteAt(in, s.Info.BlockNumber+12, ^uint64(0)); !errors.Is(err, ErrFee) {
		t.Fatalf("fee ceiling: %v", err)
	}
	// The remaining checks isolate other quote gates from the priority fee ceiling.
	e.PriorityCapPips = 0
	for _, tc := range []struct {
		name   string
		change func(*Extra)
		want   error
	}{
		{"pair paused", func(e *Extra) { e.Paused = true }, ErrPaused},
		{"B20 paused or multiplier stale", func(e *Extra) { e.B20Paused = true }, ErrB20Paused},
		{"empty quote word", func(e *Extra) { e.Word.Clear() }, ErrNoQuote},
		{"reference changed", func(e *Extra) { e.RefEpoch++ }, ErrRefEpoch},
		{"reserved bits", func(e *Extra) { e.Word[0] |= 1 }, ErrInvalidQuote},
		{"unknown flags", func(e *Extra) { e.Word[0] |= 4 << 32 }, ErrInvalidQuote},
		{"bid paused", func(e *Extra) { e.Word[0] |= bidPausedFlag << 32 }, ErrPaused},
		{"quote bucket", func(e *Extra) { e.QuoteBucketAvail = *uint256.NewInt(1) }, ErrOutflowBucket},
		{"free quote", func(e *Extra) { e.FreeQuoteBalance = *uint256.NewInt(1) }, pool.ErrNotEnoughInventory},
		{"fee debt overflow", func(e *Extra) { e.ProtocolFeesOwed = *uMaxUint128 }, ErrOverflow},
	} {
		t.Run(tc.name, func(t *testing.T) {
			changed := e
			tc.change(&changed)
			s := simulatorFromState(t, changed, testBase, uint64(w.BlockStamp))
			if _, err := s.CalcAmountOut(in); !errors.Is(err, tc.want) {
				t.Fatalf("got %v, want %v", err, tc.want)
			}
		})
	}
	noAsk := e
	noAsk.Word[0] |= askPausedFlag << 32
	s = simulatorFromState(t, noAsk, testBase, uint64(w.BlockStamp))
	if _, err := s.CalcAmountOut(quoteParams(s, true, 30_000, nil)); !errors.Is(err, ErrPaused) {
		t.Fatalf("ask pause: %v", err)
	}
	if _, err := s.CalcAmountOut(quoteParams(s, false, 1, nil)); !errors.Is(err, ErrZeroOutput) {
		t.Fatalf("zero output: %v", err)
	}
	meta := s.GetMetaInfo(testQuote, testBase).(PoolMeta)
	if meta.ApprovalAddress != testVault || meta.Vault != testVault || meta.BlockNumber != s.Info.BlockNumber ||
		meta.Executor != testExecutor || s.GetApprovalAddress(testBase, testQuote) != testVault {
		t.Fatalf("invalid swap destination: %+v", meta)
	}
}

func TestExecutionLagPricesCliff(t *testing.T) {
	for _, tt := range []struct {
		name   string
		config string
		lag    uint64
	}{
		{"default", "{}", 2},
		{"exact block", `{"executionLagBlocks":0}`, 0},
	} {
		t.Run(tt.name, func(t *testing.T) {
			var config Config
			if err := json.Unmarshal([]byte(tt.config), &config); err != nil {
				t.Fatal(err)
			}
			if config.ExecutionLagBlocks != tt.lag {
				t.Fatalf("lag = %d, want %d", config.ExecutionLagBlocks, tt.lag)
			}
			e := fixtureState()
			e.ExecutionLagBlocks = &config.ExecutionLagBlocks
			s := simulatorFromState(t, e, testBase, 102)
			params := quoteParams(s, false, 30_000, nil)
			got, err := s.CalcAmountOut(params)
			if err != nil {
				t.Fatal(err)
			}
			want, err := s.QuoteAt(params, 102+tt.lag, 0)
			if err != nil {
				t.Fatal(err)
			}
			if got.TokenAmountOut.Amount.Cmp(want.TokenAmountOut.Amount) != 0 || got.Fee.Amount.Cmp(want.Fee.Amount) != 0 {
				t.Fatalf("projected quote output/fee = %s/%s, want %s/%s",
					got.TokenAmountOut.Amount, got.Fee.Amount, want.TokenAmountOut.Amount, want.Fee.Amount)
			}
			if tt.lag != 0 {
				beforeCliff, err := s.QuoteAt(params, 102, 0)
				if err != nil || got.TokenAmountOut.Amount.Cmp(beforeCliff.TokenAmountOut.Amount) >= 0 {
					t.Fatalf("projected quote did not price the age cliff: %v", err)
				}
			}
		})
	}
	t.Run("expires during lag", func(t *testing.T) {
		s := simulatorFromState(t, fixtureState(), testBase, 111)
		params := quoteParams(s, false, 30_000, nil)
		if _, err := s.CalcAmountOut(params); !errors.Is(err, ErrExpired) {
			t.Fatalf("projected expiry: %v", err)
		}
		if _, err := s.QuoteAt(params, 111, 0); err != nil {
			t.Fatalf("exact block should still quote: %v", err)
		}
	})
}

func TestPriorityCapPricesUnknownAndAboveFloorTips(t *testing.T) {
	for _, tt := range []struct {
		name    string
		tip     uint64
		wantTip uint64
	}{
		{"unknown", 0, ^uint64(0)},
		{"above floor but below cap", 1_100_000, ^uint64(0)},
		{"fixed at floor", 1_000_000, 1_000_000},
		{"fixed below floor", 500_000, 500_000},
	} {
		t.Run(tt.name, func(t *testing.T) {
			e := fixtureState()
			e.PriorityTipWei = tt.tip
			e.PriorityTipFloorWei, e.PrioritySlopePipsPerMwei, e.PriorityCapPips = 1_000_000, 100, 4000
			s := simulatorFromState(t, e, testBase, 100)
			params := quoteParams(s, false, 30_000, nil)
			got, err := s.CalcAmountOut(params)
			if err != nil {
				t.Fatal(err)
			}
			want, err := s.QuoteAt(params, 102, tt.wantTip)
			if err != nil {
				t.Fatal(err)
			}
			if got.TokenAmountOut.Amount.Cmp(want.TokenAmountOut.Amount) != 0 || got.Fee.Amount.Cmp(want.Fee.Amount) != 0 {
				t.Fatalf("conservative quote output/fee = %s/%s, want %s/%s",
					got.TokenAmountOut.Amount, got.Fee.Amount, want.TokenAmountOut.Amount, want.Fee.Amount)
			}
		})
	}
}

func TestBucketDepletionAndSharedQuoteAccounting(t *testing.T) {
	e := fixtureState()
	s := simulatorFromState(t, e, testBase, 100)
	otherBase := "0x5555555555555555555555555555555555555555"
	first, err := s.CalcAmountOut(quoteParams(s, false, 20_000, nil))
	if err != nil {
		t.Fatal(err)
	}
	pfee := first.SwapInfo.(swapInfo).protoFee
	firstOut, _ := uint256.FromBig(first.TokenAmountOut.Amount)
	e.QuoteBucketAvail = *firstOut
	e.FreeQuoteBalance.Add(firstOut, &pfee)
	s = simulatorFromState(t, e, testBase, 100)
	other := simulatorFromState(t, e, otherBase, 100)
	limit := swaplimit.NewInventory(DexType, s.CalculateLimit())

	first, err = s.CalcAmountOut(quoteParams(s, false, 20_000, limit))
	if err != nil {
		t.Fatal(err)
	}
	s.UpdateBalance(pool.UpdateBalanceParams{SwapInfo: first.SwapInfo, SwapLimit: limit})
	checkU256(t, "depleted quote bucket", s.Extra.QuoteBucketAvail, 0)
	checkU256(t, "quote fee consumes free liquidity", s.Extra.FreeQuoteBalance, 0)

	buy, err := other.CalcAmountOut(quoteParams(other, true, 10_000, limit))
	if err != nil {
		t.Fatal(err)
	}
	buyInfo := buy.SwapInfo.(swapInfo)
	buyFee := buyInfo.protoFee.Uint64()
	other.UpdateBalance(pool.UpdateBalanceParams{SwapInfo: buy.SwapInfo, SwapLimit: limit})
	checkU256(t, "quote incoming free net of fee", other.Extra.FreeQuoteBalance, 10_000-buyFee)
	checkU256(t, "quote debt shared across bases", other.Extra.ProtocolFeesOwed, e.ProtocolFeesOwed.Uint64()+pfee.Uint64()+buyFee)
	checkU256(t, "inflow does not refill bucket", other.Extra.QuoteBucketAvail, 0)
	if _, err = other.CalcAmountOut(quoteParams(other, false, 5_000, limit)); !errors.Is(err, ErrOutflowBucket) {
		t.Fatalf("shared bucket leaked: %v", err)
	}

	e.FreeQuoteBalance.SubUint64(&e.FreeQuoteBalance, 1)
	s = simulatorFromState(t, e, testBase, 100)
	if _, err = s.CalcAmountOut(quoteParams(s, false, 20_000, nil)); !errors.Is(err, pool.ErrNotEnoughInventory) {
		t.Fatalf("protocol fee underfunding: %v", err)
	}

	e = fixtureState()
	s = simulatorFromState(t, e, testBase, 100)
	buy, err = s.CalcAmountOut(quoteParams(s, true, 10_000, nil))
	if err != nil {
		t.Fatal(err)
	}
	buyOut, _ := uint256.FromBig(buy.TokenAmountOut.Amount)
	e.BaseBucketAvail = *buyOut
	s = simulatorFromState(t, e, testBase, 100)
	buy, err = s.CalcAmountOut(quoteParams(s, true, 10_000, nil))
	if err != nil {
		t.Fatal(err)
	}
	s.UpdateBalance(pool.UpdateBalanceParams{SwapInfo: buy.SwapInfo})
	checkU256(t, "depleted base bucket", s.Extra.BaseBucketAvail, 0)
	if _, err = s.CalcAmountOut(quoteParams(s, true, 5_000, nil)); !errors.Is(err, ErrOutflowBucket) {
		t.Fatalf("depleted base bucket leaked: %v", err)
	}
}

func TestMaxIn(t *testing.T) {
	e := fixtureState()
	s := simulatorFromState(t, e, testBase, 100)
	w := UnpackWord(&e.Word)
	for _, buy := range []bool{false, true} {
		quote := s.curve.SellBase
		if buy {
			quote = s.curve.BuyBase
		}
		fee, err := e.totalFee(w, 100, buy, 0)
		if err != nil {
			t.Fatal(err)
		}
		for _, caps := range [][2]uint64{{900, 40_000}, {40_000, 900}, {1_000_000, 1_000_000}, {0, 0}} {
			var start int256.Int
			bucket, free := uint256.NewInt(caps[0]), uint256.NewInt(caps[1])
			got, err := s.curve.MaxIn(&start, buy, fee, e.ProtocolFeePips, bucket, free)
			if err != nil {
				t.Fatal(err)
			}
			fits := func(in uint256.Int) bool {
				tr, err := quote(&start, &in, fee, e.ProtocolFeePips)
				if err != nil || tr.Out.IsZero() || tr.Out.Gt(bucket) {
					return false
				}
				debit := tr.Out
				if !buy {
					debit.Add(&debit, &tr.ProtoFee)
				}
				return !debit.Gt(free)
			}
			var gotPlus1 uint256.Int
			gotPlus1.AddUint64(&got, 1)
			if (!got.IsZero() && !fits(got)) || fits(gotPlus1) {
				t.Fatalf("buy=%v caps=%v: invalid MaxIn %s", buy, caps, got.Dec())
			}
			if (caps[0] != 0) != (!got.IsZero()) {
				t.Fatalf("buy=%v caps=%v: unexpected zero status of MaxIn %s", buy, caps, got.Dec())
			}
		}
	}
}

var testMulticallABI = mustABI(`[{"type":"function","name":"aggregate","inputs":[{"name":"calls","type":"tuple[]","components":[{"name":"target","type":"address"},{"name":"callData","type":"bytes"}]}],"outputs":[{"name":"blockNumber","type":"uint256"},{"name":"returnData","type":"bytes[]"}]}]`)

var (
	testRouter      = common.HexToAddress("0x6666666666666666666666666666666666666666")
	testFactory     = common.HexToAddress("0x7777777777777777777777777777777777777777")
	testMulticall   = common.HexToAddress("0x8888888888888888888888888888888888888888")
	testSecondVault = common.HexToAddress("0x9999999999999999999999999999999999999999")
	testSecondBase  = common.HexToAddress("0xaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa")
)

type vaultRPCFixture struct {
	header              *types.Header
	state               rpcPairState
	addedBase           atomic.Bool
	b20Paused           atomic.Bool
	trackerMulticalls   atomic.Int32
	secondVaultCurated  bool
	approvalUnavailable bool
}

func (f *vaultRPCFixture) GetBlockByNumber(_ context.Context, number rpc.BlockNumber, full bool) (*types.Header, error) {
	if number != rpc.LatestBlockNumber || full {
		return nil, fmt.Errorf("unexpected header request %v/%v", number, full)
	}
	return f.header, nil
}

type testRPCCall struct {
	To    common.Address
	Input hexutil.Bytes
}

func (f *vaultRPCFixture) Call(_ context.Context, call testRPCCall, pin rpc.BlockNumberOrHash) (hexutil.Bytes, error) {
	if pin.BlockHash == nil || *pin.BlockHash != f.header.Hash() {
		return nil, fmt.Errorf("call did not pin to header %s", f.header.Hash())
	}
	if call.To == testFactory && bytes.Equal(call.Input, factoryABI.Methods["vaults"].ID) {
		return factoryABI.Methods["vaults"].Outputs.Pack([]common.Address{common.HexToAddress(testVault), testSecondVault})
	}
	aggregate := testMulticallABI.Methods["aggregate"]
	if call.To != testMulticall || len(call.Input) < 4 || !bytes.Equal(call.Input[:4], aggregate.ID) {
		return nil, fmt.Errorf("unexpected call %s %x", call.To, call.Input)
	}
	decoded, err := aggregate.Inputs.Unpack(call.Input[4:])
	if err != nil {
		return nil, err
	}
	calls := *abi.ConvertType(decoded[0], new([]ethrpc.MultiCallParam)).(*[]ethrpc.MultiCallParam)
	data := make([][]byte, len(calls))
	for i, sub := range calls {
		switch {
		case sub.Target == testRouter:
			method := routerABI.Methods["vaultsFor"]
			if !bytes.HasPrefix(sub.CallData, method.ID) {
				return nil, fmt.Errorf("unexpected router call %x", sub.CallData)
			}
			args, err := method.Inputs.Unpack(sub.CallData[4:])
			if err != nil {
				return nil, err
			}
			var vaults []common.Address
			switch args[0] {
			case common.HexToAddress(testBase):
				vaults = append(vaults, common.HexToAddress(testVault))
				if f.secondVaultCurated {
					vaults = append(vaults, testSecondVault)
				}
			case testSecondBase:
				if f.addedBase.Load() {
					vaults = append(vaults, common.HexToAddress(testVault))
				}
			default:
				return nil, fmt.Errorf("unexpected configured base %v", args[0])
			}
			data[i], err = method.Outputs.Pack(vaults)
			if err != nil {
				return nil, err
			}
		case sub.Target == testFactory:
			method := factoryABI.Methods["isApprovedVault"]
			if f.approvalUnavailable || !bytes.HasPrefix(sub.CallData, method.ID) {
				return nil, fmt.Errorf("factory approval read unavailable")
			}
			args, err := method.Inputs.Unpack(sub.CallData[4:])
			if err != nil {
				return nil, err
			}
			data[i], err = method.Outputs.Pack(args[0] == common.HexToAddress(testVault))
			if err != nil {
				return nil, err
			}
		case sub.Target == testSecondVault && !f.secondVaultCurated:
			return nil, fmt.Errorf("uncurated vault queried: %s", sub.Target)
		case bytes.Equal(sub.CallData, vaultABI.Methods["listedBases"].ID):
			bases := []common.Address{common.HexToAddress(testBase)}
			if sub.Target == common.HexToAddress(testVault) && f.addedBase.Load() {
				bases = append(bases, testSecondBase)
			}
			data[i], err = vaultABI.Methods["listedBases"].Outputs.Pack(bases)
		case bytes.Equal(sub.CallData, vaultABI.Methods["QUOTE_TOKEN"].ID):
			data[i], err = vaultABI.Methods["QUOTE_TOKEN"].Outputs.Pack(common.HexToAddress(testQuote))
		default:
			method, methodErr := vaultABI.MethodById(sub.CallData)
			if methodErr != nil || sub.Target != common.HexToAddress(testVault) || len(calls) != 2 {
				return nil, fmt.Errorf("unexpected tracker multicall")
			}
			args, argsErr := method.Inputs.Unpack(sub.CallData[4:])
			if argsErr != nil {
				return nil, argsErr
			}
			switch method.Name {
			case "getPairState":
				if args[0] != common.HexToAddress(testBase) {
					return nil, fmt.Errorf("incorrect base in %s", method.Name)
				}
				f.trackerMulticalls.Add(1)
				state := f.state
				state.B20Paused = f.b20Paused.Load()
				data[i], err = method.Outputs.Pack(state)
			case "callerSurchargePips":
				if args[0] != common.HexToAddress(testExecutor) || args[1] != common.HexToAddress(testBase) {
					return nil, fmt.Errorf("incorrect executor or base in %s", method.Name)
				}
				data[i], err = method.Outputs.Pack(uint32(257))
			default:
				return nil, fmt.Errorf("unexpected tracker call %s", method.Name)
			}
		}
		if err != nil {
			return nil, err
		}
	}
	return aggregate.Outputs.Pack(f.header.Number, data)
}

func TestConfigValidation(t *testing.T) {
	t.Parallel()
	_, err := NewPoolsListUpdater(&Config{DexID: DexType}, nil)
	assert.Error(t, err)
	_, err = NewPoolsListUpdater(&Config{DexID: DexType, Router: testRouter.Hex()}, nil)
	assert.Error(t, err)
	_, err = NewPoolsListUpdater(&Config{DexID: DexType, Router: testRouter.Hex(), Bases: []string{"bad"}}, nil)
	assert.Error(t, err)
	_, err = NewPoolTracker(&Config{DexID: DexType}, nil)
	assert.Error(t, err)
}

func TestPoolDiscoveryAndPinnedTracker(t *testing.T) {
	e := fixtureState()
	f := &vaultRPCFixture{
		header:             &types.Header{Number: big.NewInt(104), Difficulty: new(big.Int), Time: 100_000},
		secondVaultCurated: true,
		state: rpcPairState{
			Config: rpcPairConfig{
				RefSqrtX96: e.RefSqrtX96.ToBig(), BandPpm: e.BandPpm, OffsetStepPpb: e.OffsetStepPpb,
				RefEpoch: e.RefEpoch, Lot: e.Lot.ToBig(), MinCliffBlocks: e.MinCliffBlocks, MaxAgeBlocks: uint16(e.MaxAgeBlocks),
				AgeStepPips: e.AgeStepPips, AgeSlopePipsPerBlock: e.AgeSlopePipsPerBlock, ProtocolFeePips: e.ProtocolFeePips,
				CachedMultiplier: new(big.Int), Listed: true, PricerVersion: 1,
				PriorityTipFloorMwei: 1, PriorityPipsPerMwei: 100, PriorityCapPips: 25,
				LastRefUpdateTs: new(big.Int),
			},
			BaseState: rpcTokenState{
				CumAtoms: e.CumAtoms.ToBig(), ProtocolFeesOwed: new(big.Int),
				BucketAvail: e.BaseBucketAvail.ToBig(), BucketCap: e.BaseBucketAvail.ToBig(),
				LastRefillTs: new(big.Int),
			},
			QuoteState: rpcTokenState{
				CumAtoms: new(big.Int), ProtocolFeesOwed: e.ProtocolFeesOwed.ToBig(),
				BucketAvail: e.QuoteBucketAvail.ToBig(), BucketCap: e.QuoteBucketAvail.ToBig(),
				LastRefillTs: new(big.Int),
			},
			Word: e.Word.ToBig(), NetAtoms: e.CumAtoms.ToBig(),
			FreeBaseBalance: e.FreeBaseBalance.ToBig(), FreeQuoteBalance: e.FreeQuoteBalance.ToBig(),
		},
	}
	server := rpc.NewServer()
	if err := server.RegisterName("eth", f); err != nil {
		t.Fatal(err)
	}
	http := httptest.NewServer(server)
	defer http.Close()
	client := ethrpc.New(http.URL).SetMulticallContract(testMulticall)
	cfg := &Config{DexID: DexType, Router: testRouter.Hex(), Bases: []string{testBase, testSecondBase.Hex()},
		Executor: testExecutor, PriorityTipWei: 1_500_000, ExecutionLagBlocks: 2}
	ctx := t.Context()

	lister, err := NewPoolsListUpdater(cfg, client)
	if err != nil {
		t.Fatal(err)
	}
	pools, metadata, err := lister.GetNewPools(ctx, nil)
	if err != nil || len(pools) != 2 {
		t.Fatalf("initial discovery got %d pools: %v", len(pools), err)
	}
	if pools[0].Address != pairAddress(common.HexToAddress(testVault), common.HexToAddress(testBase)) ||
		pools[0].Address == pools[1].Address || pools[0].Tokens[1].Address != testQuote ||
		pools[0].Reserves[0] != "0" || pools[0].Reserves[1] != "0" {
		t.Fatalf("bad discovery: %+v", pools)
	}
	f.addedBase.Store(true)
	added, metadata, err := lister.GetNewPools(ctx, metadata)
	if err != nil || len(added) != 1 || added[0].Tokens[0].Address != "0xaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa" {
		t.Fatalf("dynamic listing got %+v: %v", added, err)
	}
	again, _, err := lister.GetNewPools(ctx, metadata)
	if err != nil || len(again) != 0 {
		t.Fatalf("duplicate discovery got %+v: %v", again, err)
	}

	tracker, err := NewPoolTracker(cfg, client)
	if err != nil {
		t.Fatal(err)
	}
	tracked, err := tracker.GetNewPoolState(ctx, pools[0], pool.GetNewPoolStateParams{})
	if err != nil {
		t.Fatal(err)
	}
	if f.trackerMulticalls.Load() != 1 || tracked.BlockNumber != 104 ||
		tracked.Reserves[0] != "130000" || tracked.Reserves[1] != "110000" {
		t.Fatalf("unexpected tracked snapshot: %+v", tracked)
	}
	s, err := NewPoolSimulator(pool.FactoryParams{EntityPool: tracked})
	if err != nil {
		t.Fatal(err)
	}
	if s.Extra.CallerSurchargePips != 257 || s.Extra.Executor != testExecutor {
		t.Fatalf("bad executor fee in tracked state: %v, %v", s.Extra.CallerSurchargePips, s.Extra.Executor)
	}
	params := quoteParams(s, false, 30_000, nil)
	got, err := s.CalcAmountOut(params)
	if err != nil {
		t.Fatal(err)
	}
	var zeroI int256.Int
	amtU, _ := uint256.FromBig(params.TokenAmountIn.Amount)
	want, err := s.curve.SellBase(&zeroI, amtU, 1343, e.ProtocolFeePips)
	if err != nil || got.TokenAmountOut.Amount.Cmp(want.Out.ToBig()) != 0 {
		t.Fatalf("tracked quote = %+v, want %s (%v)", got, want.Out.Dec(), err)
	}

	f.b20Paused.Store(true)
	tracked, err = tracker.GetNewPoolState(ctx, tracked, pool.GetNewPoolStateParams{})
	if err != nil {
		t.Fatal(err)
	}
	s, err = NewPoolSimulator(pool.FactoryParams{EntityPool: tracked})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.CalcAmountOut(params); !errors.Is(err, ErrB20Paused) {
		t.Fatalf("tracked B20 pause got %v", err)
	}

	// v2.2: unknown custom pricer versions must fail closed (marked paused) so the v1 math
	// simulator never misprices a pair upgraded to a new pricer contract.
	f.b20Paused.Store(false)
	f.state.Config.PricerVersion = 2
	tracked, err = tracker.GetNewPoolState(ctx, tracked, pool.GetNewPoolStateParams{})
	if err != nil {
		t.Fatal(err)
	}
	s, err = NewPoolSimulator(pool.FactoryParams{EntityPool: tracked})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.CalcAmountOut(params); !errors.Is(err, ErrPaused) {
		t.Fatalf("pricerVersion=2 must fail closed with ErrPaused, got %v", err)
	}
}

func TestPoolDiscoveryExcludesUncuratedFactoryVault(t *testing.T) {
	for _, tt := range []struct {
		name                string
		router              string
		approvalUnavailable bool
	}{
		{name: "router registry", router: testRouter.Hex()},
		{name: "factory approvals"},
		{name: "factory without approval method", approvalUnavailable: true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			f := &vaultRPCFixture{
				header:              &types.Header{Number: big.NewInt(104), Difficulty: new(big.Int)},
				approvalUnavailable: tt.approvalUnavailable,
			}
			server := rpc.NewServer()
			if err := server.RegisterName("eth", f); err != nil {
				t.Fatal(err)
			}
			http := httptest.NewServer(server)
			defer http.Close()
			client := ethrpc.New(http.URL).SetMulticallContract(testMulticall)
			lister, err := NewPoolsListUpdater(&Config{
				DexID: DexType, Router: tt.router, Factory: testFactory.Hex(), Bases: []string{testBase},
			}, client)
			if err != nil {
				t.Fatal(err)
			}
			pools, metadata, err := lister.GetNewPools(t.Context(), nil)
			if tt.approvalUnavailable {
				if err == nil || len(pools) != 0 || len(metadata) != 0 {
					t.Fatalf("discovery without approval read returned %d pools, metadata %s, error %v", len(pools), metadata, err)
				}
				return
			}
			if err != nil || len(pools) != 1 ||
				pools[0].Address != pairAddress(common.HexToAddress(testVault), common.HexToAddress(testBase)) {
				t.Fatalf("discovery returned %+v, %v", pools, err)
			}
		})
	}
}

func TestSimulatorMessagePack(t *testing.T) {
	s := simulatorFromState(t, fixtureState(), testBase, 104)
	var buffer bytes.Buffer
	encoder := msgpack.NewEncoder(&buffer)
	encoder.IncludeUnexported(true)
	encoder.SetForceAsArray(true)
	if err := encoder.Encode(s); err != nil {
		t.Fatal(err)
	}
	var decoded PoolSimulator
	decoder := msgpack.NewDecoder(&buffer)
	decoder.IncludeUnexported(true)
	decoder.SetForceAsArray(true)
	if err := decoder.Decode(&decoded); err != nil {
		t.Fatal(err)
	}
	params := quoteParams(s, false, 30_000, nil)
	before, err := s.CalcAmountOut(params)
	if err != nil {
		t.Fatal(err)
	}
	after, err := decoded.CalcAmountOut(params)
	if err != nil {
		t.Fatal(err)
	}
	if before.TokenAmountOut.Amount.Cmp(after.TokenAmountOut.Amount) != 0 || before.Fee.Amount.Cmp(after.Fee.Amount) != 0 {
		t.Fatalf("decoded quote differs: %+v / %+v", before, after)
	}
}

// TestStaleCheck: route finding rejects a snapshot whose block is older than maxStateAge by wall
// clock, falls back to the tracking time for old snapshots without a block timestamp, rechecks
// wall-clock staleness on cached simulators when StaleCheck=true, and never rejects on age when
// StaleCheck=false.
func TestStaleCheck(t *testing.T) {
	now := time.Now()
	build := func(blockTs uint64, trackedAt int64, staleCheck bool) (*PoolSimulator, error) {
		e := fixtureState()
		e.BlockTimestamp = blockTs
		static, _ := json.Marshal(StaticExtra{Vault: testVault})
		extra, _ := json.Marshal(&e)
		return NewPoolSimulator(pool.FactoryParams{EntityPool: entity.Pool{
			Address: testBase, Exchange: DexType, Type: DexType, BlockNumber: 100, Timestamp: trackedAt,
			Tokens:      []*entity.PoolToken{{Address: testBase}, {Address: testQuote}},
			StaticExtra: string(static), Extra: string(extra),
		}, Opts: pool.FactoryOpts{StaleCheck: staleCheck}})
	}
	fresh, old := uint64(now.Add(-5*time.Second).Unix()), uint64(now.Add(-maxStateAge-5*time.Second).Unix())
	for _, c := range []struct {
		name      string
		blockTs   uint64
		trackedAt int64
		check     bool
		want      error
	}{
		{"fresh block", fresh, now.Unix(), true, nil},
		{"old block, recently re-tracked", old, now.Unix(), true, ErrStale},
		{"old block, indexing", old, now.Unix(), false, nil},
		{"no block timestamp, fresh tracking", 0, int64(fresh), true, nil},
		{"no block timestamp, old tracking", 0, int64(old), true, ErrStale},
	} {
		sim, err := build(c.blockTs, c.trackedAt, c.check)
		if !errors.Is(err, c.want) {
			t.Errorf("%s: err = %v, want %v", c.name, err, c.want)
		}
		if err == nil && !c.check {
			// StaleCheck=false must also allow CalcAmountOut and CalcAmountIn on old snapshots.
			out, err := sim.CalcAmountOut(quoteParams(sim, false, 30_000, nil))
			require.NoError(t, err)
			_, err = sim.CalcAmountIn(pool.CalcAmountInParams{
				TokenIn:        sim.Info.Tokens[0],
				TokenAmountOut: *out.TokenAmountOut,
			})
			require.NoError(t, err)
		}
	}
	// A cached simulator constructed with StaleCheck=true stops quoting once its snapshot ages out.
	cached, err := build(fresh, now.Unix(), true)
	require.NoError(t, err)
	cached.Extra.BlockTimestamp = old
	_, err = cached.CalcAmountOut(quoteParams(cached, false, 30_000, nil))
	assert.ErrorIs(t, err, ErrStale)
	_, err = cached.CalcAmountIn(pool.CalcAmountInParams{
		TokenIn:        cached.Info.Tokens[0],
		TokenAmountOut: pool.TokenAmount{Token: cached.Info.Tokens[1], Amount: big.NewInt(1000)},
	})
	assert.ErrorIs(t, err, ErrStale)

	if isStale(fresh, 0, now) || !isStale(fresh, 0, now.Add(maxStateAge+10*time.Second)) {
		t.Fatal("isStale boundary")
	}
}
