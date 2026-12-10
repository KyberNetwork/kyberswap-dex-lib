package dexT1

import (
	"crypto/sha256"
	"fmt"
	"math/big"
	"math/rand"
	"strings"
	"testing"
	"time"

	"github.com/samber/lo"
	"github.com/stretchr/testify/require"

	poolpkg "github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
)

// goldenDigest pins the current quote amounts for snapshots without ChainState (legacy path).
// A quote must keep returning the same amounts and the same SwapInfo, and must never touch the pool state.
// origin/main amounts stay pinned by TestCalcAmountOutEquivalence_OriginMain below; the intentional
// differences between the two are enumerated in TestCalcAmountOutEquivalence_LegacyChangedCases.
const goldenDigest = "2a85c5644fef93b0b848398ee05a893477c38048514d58d46e47bd93a40cf08b"

// originMainDigest is the digest recorded on origin/main (commit 418511fbc). It is re-derived here
// from the verbatim origin/main legacy core kept in legacy_swap_in_test.go, so any drift in that
// reference or in the corpus fails this pin.
const originMainDigest = "25eb718fd7b01910f2d3cda4437eb61ba6fef62bf55ce553d65a7c5e959acc76"

func equivalencePools() []*PoolSimulator {
	var pools []*PoolSimulator
	for mode := range 3 { // 0 both pools, 1 collateral only, 2 debt only
		p := newSplitRoutingPool()
		p.SyncTimestamp = time.Now().Unix()
		switch mode {
		case 1:
			p.DebtReserves = DebtReserves{Token0Debt: new(big.Int), Token1Debt: new(big.Int), Token0RealReserves: new(big.Int),
				Token1RealReserves: new(big.Int), Token0ImaginaryReserves: new(big.Int), Token1ImaginaryReserves: new(big.Int)}
		case 2:
			p.CollateralReserves = CollateralReserves{Token0RealReserves: new(big.Int), Token1RealReserves: new(big.Int),
				Token0ImaginaryReserves: new(big.Int), Token1ImaginaryReserves: new(big.Int)}
		}
		pools = append(pools, p)
	}
	return pools
}

func TestCalcAmountOutEquivalence(t *testing.T) {
	rng := rand.New(rand.NewSource(1))
	h := sha256.New()
	for _, p := range equivalencePools() {
		before := fmt.Sprint(p.CollateralReserves, p.DebtReserves, p.DexLimits, p.Info.Reserves)
		for i := range 400 {
			in, out := p.Info.Tokens[i%2], p.Info.Tokens[1-i%2]
			amt := new(big.Int).Rand(rng, new(big.Int).Lsh(big.NewInt(1), uint(40+rng.Intn(18))))
			tin := poolpkg.TokenAmount{Token: in, Amount: amt}
			res, err := p.CalcAmountOut(poolpkg.CalcAmountOutParams{TokenAmountIn: tin, TokenOut: out})
			if err != nil {
				_, _ = fmt.Fprintln(h, "err", err)
				continue
			}
			_, _ = fmt.Fprintln(h, res.TokenAmountOut.Amount, res.Fee.Amount, res.Gas, res.SwapInfo)
			if i%3 == 0 {
				p.UpdateBalance(poolpkg.UpdateBalanceParams{TokenAmountIn: tin, TokenAmountOut: *res.TokenAmountOut, SwapInfo: res.SwapInfo})
			}
			// a quote must not touch the state: a clone taken now must still match after a later quote
			c := p.CloneState().(*PoolSimulator)
			snap := fmt.Sprint(c.CollateralReserves, c.DebtReserves, c.DexLimits)
			_, _ = p.CalcAmountOut(poolpkg.CalcAmountOutParams{TokenAmountIn: tin, TokenOut: out})
			require.Equal(t, snap, fmt.Sprint(p.CollateralReserves, p.DebtReserves, p.DexLimits))
		}
		_, _ = fmt.Fprintln(h, before, p.CollateralReserves, p.DebtReserves, p.DexLimits, p.Info.Reserves)
	}
	got := fmt.Sprintf("%x", h.Sum(nil))
	if goldenDigest == "" {
		t.Fatalf("record digest: %s", got)
	}
	require.Equal(t, goldenDigest, got)
}

// originSwapInfo is the origin/main SwapInfo shape (before NewChainState existed), so the digest
// below hashes exactly the same text origin/main hashed.
type originSwapInfo struct {
	HasNative             bool
	NewCollateralReserves CollateralReserves
	NewDebtReserves       DebtReserves
	NewDexLimits          DexLimits
}

// originMainQuote reproduces origin/main CalcAmountOut for a ChainState-less snapshot: one fee
// deducted in native units up front, then the verbatim legacy core kept in legacy_swap_in_test.go.
func originMainQuote(p *PoolSimulator, swap0To1 bool, amountIn *big.Int) (*big.Int, *big.Int, originSwapInfo, error) {
	fee := new(big.Int).Mul(amountIn, p.Info.SwapFee)
	fee.Div(fee, SixDecimals)
	afterFee := new(big.Int).Sub(amountIn, fee)

	inDec, outDec := int64(p.Token0Decimals), int64(p.Token1Decimals)
	if !swap0To1 {
		inDec, outDec = outDec, inDec
	}
	col, debt, limits := p.CollateralReserves.Clone(), p.DebtReserves.Clone(), p.DexLimits.Clone()
	adjusted := toAdjustedAmount(afterFee, inDec)
	if adjusted.Cmp(SixDecimals) < 0 || afterFee.Cmp(TwoDecimals) < 0 {
		return nil, nil, originSwapInfo{}, ErrAmountInTooSmall
	}
	out, err := swapInAdjusted(swap0To1, adjusted, col, debt, inDec, outDec, limits, p.CenterPrice, p.SyncTimestamp)
	if err != nil {
		return nil, nil, originSwapInfo{}, err
	}
	if out.Cmp(p.GetReserves()[lo.Ternary(swap0To1, 1, 0)]) > 0 {
		return nil, nil, originSwapInfo{}, ErrInsufficientReserve
	}
	return out, fee, originSwapInfo{p.HasNative, col, debt, limits}, nil
}

func originMainUpdate(p *PoolSimulator, inTok, outTok string, in, out *big.Int, info originSwapInfo) {
	for j := range p.Info.Tokens {
		if p.Info.Tokens[j] == inTok {
			p.Info.Reserves[j] = new(big.Int).Add(p.Info.Reserves[j], in)
		}
		if p.Info.Tokens[j] == outTok {
			p.Info.Reserves[j] = new(big.Int).Sub(p.Info.Reserves[j], out)
		}
	}
	p.CollateralReserves, p.DebtReserves, p.DexLimits = info.NewCollateralReserves, info.NewDebtReserves, info.NewDexLimits
}

func TestCalcAmountOutEquivalence_OriginMain(t *testing.T) {
	rng := rand.New(rand.NewSource(1))
	h := sha256.New()
	for _, p := range equivalencePools() {
		before := fmt.Sprint(p.CollateralReserves, p.DebtReserves, p.DexLimits, p.Info.Reserves)
		for i := range 400 {
			amt := new(big.Int).Rand(rng, new(big.Int).Lsh(big.NewInt(1), uint(40+rng.Intn(18))))
			out, fee, info, err := originMainQuote(p, i%2 == 0, amt)
			if err != nil {
				_, _ = fmt.Fprintln(h, "err", err)
				continue
			}
			_, _ = fmt.Fprintln(h, out, fee, defaultGas, info)
			if i%3 == 0 {
				originMainUpdate(p, p.Info.Tokens[i%2], p.Info.Tokens[1-i%2], amt, out, info)
			}
		}
		_, _ = fmt.Fprintln(h, before, p.CollateralReserves, p.DebtReserves, p.DexLimits, p.Info.Reserves)
	}
	require.Equal(t, originMainDigest, fmt.Sprintf("%x", h.Sum(nil)))
}

// legacyChangedCases enumerates every corpus quote whose output amount intentionally differs from
// origin/main (pool:iteration, corpus of TestCalcAmountOutEquivalence). Two systematic causes, both
// introduced with the wei-exact chain port and pinned by the differential/reuse tests:
//  1. Fee rounding order: origin/main deducted one fee in native units before routing; the chain
//     applies (1e6-fee)/1e6 per leg in 1e12-adjusted units, which the legacy branch now mirrors
//     (±1..4 adjusted units on a fresh snapshot).
//  2. Reserve evolution: the chain deposits the full routed input and takes the fee from the output
//     (it stays in the pool); origin/main deposited the after-fee input. Across the i%3==0
//     UpdateBalance steps the reserve drift accumulates (up to 70 adjusted units, ≤1.7e-6 relative).
//
// Errors and reported fees are identical in every case; SwapInfo additionally prints a trailing
// <nil> for the new NewChainState field (formatting only).
const legacyChangedCases = "0:0,0:2,0:4,0:6,0:12,0:14,0:18,0:24,0:26,0:28,0:32,0:34,0:40,0:42,0:44,0:46,0:48,0:52,0:54,0:56,0:58,0:62,0:64,0:66,0:68,0:70,0:72,0:76,0:78,0:80,0:82,0:84,0:86,0:88,0:90,0:92,0:94,0:96,0:98,0:102,0:106,0:108,0:110,0:112,0:114,0:116,0:118,0:120,0:122,0:124,0:128,0:130,0:132,0:134,0:138,0:142,0:144,0:146,0:148,0:152,0:154,0:156,0:158,0:160,0:162,0:164,0:166,0:172,0:176,0:178,0:180,0:184,0:186,0:188,0:190,0:192,0:194,0:196,0:198,0:200,0:202,0:204,0:206,0:208,0:210,0:212,0:214,0:216,0:218,0:220,0:222,0:226,0:228,0:230,0:232,0:234,0:236,0:240,0:242,0:244,0:246,0:248,0:250,0:252,0:256,0:258,0:260,0:262,0:264,0:266,0:268,0:270,0:272,0:274,0:276,0:278,0:280,0:282,0:284,0:286,0:288,0:292,0:294,0:296,0:298,0:302,0:304,0:306,0:308,0:310,0:312,0:314,0:316,0:322,0:324,0:326,0:328,0:330,0:332,0:334,0:336,0:338,0:340,0:342,0:344,0:348,0:350,0:354,0:356,0:360,0:362,0:368,0:372,0:374,0:376,0:378,0:380,0:382,0:384,0:388,0:390,0:396,0:398,1:0,1:4,1:8,1:14,1:16,1:18,1:20,1:22,1:26,1:28,1:30,1:32,1:34,1:38,1:40,1:48,1:50,1:56,1:60,1:62,1:64,1:66,1:70,1:78,1:80,1:84,1:86,1:90,1:92,1:94,1:96,1:98,1:102,1:106,1:108,1:110,1:112,1:114,1:118,1:120,1:122,1:124,1:126,1:128,1:130,1:132,1:134,1:136,1:138,1:140,1:142,1:146,1:148,1:154,1:156,1:158,1:162,1:164,1:166,1:168,1:174,1:176,1:178,1:180,1:182,1:184,1:186,1:202,1:204,1:206,1:208,1:210,1:214,1:216,1:220,1:222,1:226,1:228,1:232,1:236,1:242,1:248,1:250,1:252,1:254,1:256,1:258,1:262,1:264,1:268,1:270,1:272,1:274,1:276,1:278,1:280,1:284,1:288,1:290,1:292,1:294,1:298,1:304,1:306,1:316,1:318,1:322,1:324,1:328,1:332,1:334,1:338,1:340,1:342,1:344,1:346,1:350,1:352,1:354,1:358,1:360,1:364,1:366,1:370,1:374,1:378,1:382,1:384,1:388,2:0,2:2,2:6,2:8,2:14,2:20,2:22,2:32,2:42,2:44,2:46,2:48,2:52,2:54,2:56,2:62,2:70,2:72,2:78,2:80,2:82,2:84,2:90,2:94,2:96,2:98,2:100,2:102,2:104,2:106,2:108,2:110,2:112,2:114,2:116,2:126,2:128,2:130,2:132,2:142,2:144,2:146,2:150,2:152,2:154,2:158,2:162,2:164,2:166,2:172,2:174,2:182,2:184,2:192,2:194,2:196,2:198,2:200,2:202,2:204,2:206,2:208,2:210,2:212,2:214,2:220,2:222,2:224,2:230,2:232,2:234,2:236,2:240,2:248,2:250,2:252,2:254,2:256,2:258,2:262,2:268,2:270,2:274,2:276,2:278,2:280,2:282,2:284,2:286,2:292,2:294,2:302,2:306,2:308,2:310,2:314,2:316,2:320,2:322,2:324,2:326,2:328,2:332,2:336,2:338,2:342,2:344,2:348,2:350,2:352,2:354,2:356,2:362,2:364,2:366,2:368,2:372,2:374,2:378,2:380,2:382,2:386,2:388,2:392,2:394,2:398"

func TestCalcAmountOutEquivalence_LegacyChangedCases(t *testing.T) {
	rng := rand.New(rand.NewSource(1))
	var changed []string
	maxDelta := new(big.Int).Mul(big.NewInt(70), big.NewInt(1_000_000)) // 70 adjusted units, 18-dec tokens
	for pi, p := range equivalencePools() {
		ref := p.CloneState().(*PoolSimulator)
		for i := range 400 {
			in, out := p.Info.Tokens[i%2], p.Info.Tokens[1-i%2]
			amt := new(big.Int).Rand(rng, new(big.Int).Lsh(big.NewInt(1), uint(40+rng.Intn(18))))
			tin := poolpkg.TokenAmount{Token: in, Amount: amt}
			res, err := p.CalcAmountOut(poolpkg.CalcAmountOutParams{TokenAmountIn: tin, TokenOut: out})
			rOut, rFee, rInfo, rErr := originMainQuote(ref, i%2 == 0, amt)
			require.Equal(t, rErr == nil, err == nil, "pool %d iter %d", pi, i)
			if err != nil {
				require.Equal(t, rErr.Error(), err.Error(), "pool %d iter %d", pi, i)
				continue
			}
			require.Equal(t, rFee.String(), res.Fee.Amount.String(), "pool %d iter %d fee", pi, i)
			if res.TokenAmountOut.Amount.Cmp(rOut) != 0 {
				changed = append(changed, fmt.Sprintf("%d:%d", pi, i))
				delta := new(big.Int).Abs(new(big.Int).Sub(res.TokenAmountOut.Amount, rOut))
				require.LessOrEqual(t, delta.Cmp(maxDelta), 0, "pool %d iter %d delta %s", pi, i, delta)
			}
			if i%3 == 0 {
				p.UpdateBalance(poolpkg.UpdateBalanceParams{TokenAmountIn: tin, TokenAmountOut: *res.TokenAmountOut, SwapInfo: res.SwapInfo})
				originMainUpdate(ref, in, out, amt, rOut, rInfo)
			}
		}
	}
	require.Equal(t, legacyChangedCases, strings.Join(changed, ","))
}

func BenchmarkCalcAmountOut(b *testing.B) {
	for i, name := range []string{"both", "collateral", "debt"} {
		p := equivalencePools()[i]
		param := poolpkg.CalcAmountOutParams{
			TokenAmountIn: poolpkg.TokenAmount{Token: p.Info.Tokens[0], Amount: big.NewInt(300_000_000_000_000_000)},
			TokenOut:      p.Info.Tokens[1],
		}
		b.Run(name, func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				if _, err := p.CalcAmountOut(param); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}
