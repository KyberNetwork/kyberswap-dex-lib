package unipoolv3

import (
	"math"

	sdk "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/unipool/v3/internal/unipoolv3"
)

// The gas of one swapWithHint call to the pair (the call, its cold account access and everything the pair runs; not
// the transaction's intrinsic or calldata gas), as a linear model of what the swap did, read off the state it left:
// the scalars it wrote, the wall sub-buckets it filled, the cells and loan ticks it touched, the bitmap bits it
// flipped, whether it accrued, priced a curve leg, filled a wall or repegged, the out side's book and the swap's
// count of in-path walls (its plan).
//
// It is fitted by least squares on gas measured on the deployed pairs: 5 358 unhinted and 1 072 hinted first swaps of
// a transaction, cold, on Ethereum and Arbitrum, live states and states reached by real calls on forks (the call's
// gas in a fork run, or eth_estimateGas net of the intrinsic and calldata gas and of the 1/64 each of the two nested
// calls keeps back). Within 10% of the measure: 58.9% unhinted, 71.2% hinted; within 20%: 85.9% and 93.9%; worst
// error 647 872 gas (45.8%) unhinted and 500 387 (36.0%) hinted, both on a swap that rescales its wall buckets;
// worst relative error 57.7% unhinted.
//
// The hint never changes the output or the state the swap leaves, only the boundary search's gas: the hinted call
// (kStar = the plan) costs more than the unhinted one for a plan of 1 on every measured case (149), less for 2 in 35
// of 67 cases, and less for 3 and more in 280 of 284. The simulator hints from a plan of 2 (464 of 500 measured pairs
// of calls picked right).

// gas features, in the coefficient tables' order.
const (
	fConst = iota
	fAccrual
	fCurveLeg
	fRepeg
	fPairFields
	fTokenFields
	fSubBuckets
	fVersionBumps
	fCells
	fBitmapBits
	fLoanTicks
	fPlan
	fPlanPos
	fOutBook
	fWallFill
	nGasFeatures
)

type gasFeatures [nGasFeatures]float64

// gasModel holds the fitted coefficients of the unhinted (0) and the hinted (1) call.
var gasModel = [2]gasFeatures{
	{
		fConst: 75304.3, fAccrual: -59607.2, fCurveLeg: 49942.4, fRepeg: -55569.3, fPairFields: 27672.1,
		fTokenFields: 10860.5, fSubBuckets: 32472.2, fVersionBumps: -10226.2, fCells: 28902.3, fBitmapBits: 4242.8,
		fLoanTicks: 43578.3, fPlan: 12503.6, fPlanPos: 260431.3, fOutBook: 4176.7, fWallFill: 31669.4,
	},
	{
		fConst: 314752.4, fAccrual: -84148.3, fCurveLeg: 9611.9, fPairFields: 50370.8, fTokenFields: 7693.4,
		fSubBuckets: 19420.1, fVersionBumps: -4920.3, fCells: 21334.4, fBitmapBits: 5418.8, fLoanTicks: 43886.6,
		fPlan: 26683.8, fOutBook: 7959.4, fWallFill: -81842.4,
	},
}

// hintFromPlan is the smallest plan the encoder passes as swapWithHint's hint.
const hintFromPlan = 2

// swapGas is the gas of the call the encoder makes for the swap res simulated on pre, and the hint it passes.
func swapGas(pre *sdk.State, res *sdk.SwapResult, isToken0Out bool) (int64, uint16) {
	f := featuresOf(pre, &res.Post, &res.Flow, isToken0Out, res.KStar)
	if res.KStar >= hintFromPlan {
		return int64(math.Ceil(f.eval(&gasModel[1]))), res.KStar
	}
	return int64(math.Ceil(f.eval(&gasModel[0]))), 0
}

func (f *gasFeatures) eval(c *gasFeatures) float64 {
	var g float64
	for i := range f {
		g += f[i] * c[i]
	}
	return g
}

// featuresOf reads the features of the swap that took pre to post.
func featuresOf(pre, post *sdk.State, flow *sdk.SwapFlow, isToken0Out bool, plan uint16) gasFeatures {
	var f gasFeatures
	f[fConst] = 1
	if pre.Pair.LastUpdateTimestamp != post.Pair.LastUpdateTimestamp {
		f[fAccrual] = 1
	}
	if !flow.ResidualOut.IsZero() {
		f[fCurveLeg] = 1
	}
	if !pre.Pair.PriceScale.Eq(&post.Pair.PriceScale) {
		f[fRepeg] = 1
	}
	if !flow.WallOut.IsZero() {
		f[fWallFill] = 1
	}
	f[fPairFields] = float64(pairFieldsChanged(&pre.Pair, &post.Pair))
	f[fTokenFields] = float64(tokenFieldsChanged(&pre.Token[0], &post.Token[0]) +
		tokenFieldsChanged(&pre.Token[1], &post.Token[1]))
	out := 1
	if isToken0Out {
		out = 0
	}
	for _, t := range pre.Exec[out].Ticks {
		if t.Populated {
			f[fOutBook]++
		}
	}
	for side := range 2 {
		before := pre.Exec[side].Ticks
		for _, t := range post.Exec[side].Ticks {
			old, ok := findExec(before, t.Tick)
			if !ok {
				old = sdk.ExecTick{Tick: t.Tick}
			}
			if old.Populated != t.Populated {
				f[fBitmapBits]++
			}
			for _, sb := range [2][2]*sdk.SubBucket{{&old.Lent, &t.Lent}, {&old.Dead, &t.Dead}} {
				if sb[0].Bucket != sb[1].Bucket || sb[0].Version != sb[1].Version || sb[0].Tag != sb[1].Tag {
					f[fSubBuckets]++
				}
				if sb[1].Version > sb[0].Version {
					f[fVersionBumps]++
				}
			}
		}
		for _, t := range before {
			if _, ok := findExec(post.Exec[side].Ticks, t.Tick); !ok && t.Populated {
				f[fBitmapBits]++
			}
		}
		for _, t := range post.Loans[side].Ticks {
			old, ok := findLoan(pre.Loans[side].Ticks, t.Tick)
			if !ok || old != t {
				f[fLoanTicks]++
			}
		}
	}
	for _, c := range post.Cells {
		old, ok := findCell(pre.Cells, c.Tick)
		if !ok || old != c.Cell {
			f[fCells]++
		}
	}
	f[fPlan] = float64(plan)
	if plan > 0 {
		f[fPlanPos] = 1
	}
	return f
}

// findExec finds a tick in a grid ascending by tick.
func findExec(ticks []sdk.ExecTick, tick int32) (sdk.ExecTick, bool) {
	lo, hi := 0, len(ticks)
	for lo < hi {
		m := (lo + hi) / 2
		if ticks[m].Tick < tick {
			lo = m + 1
		} else {
			hi = m
		}
	}
	if lo < len(ticks) && ticks[lo].Tick == tick {
		return ticks[lo], true
	}
	return sdk.ExecTick{}, false
}

func findLoan(ticks []sdk.LoanTick, tick int32) (sdk.LoanTick, bool) {
	for _, t := range ticks {
		if t.Tick == tick {
			return t, true
		}
	}
	return sdk.LoanTick{}, false
}

func findCell(cells []sdk.CellAt, tick int32) (sdk.FlipCell, bool) {
	for _, c := range cells {
		if c.Tick == tick {
			return c.Cell, true
		}
	}
	return sdk.FlipCell{}, false
}

func pairFieldsChanged(a, b *sdk.Pair) int {
	n := 0
	for _, eq := range [...]bool{
		a.PriceScale.Eq(&b.PriceScale), a.InvariantD.Eq(&b.InvariantD), a.PriceOracle.Eq(&b.PriceOracle),
		a.LastPrices.Eq(&b.LastPrices), a.XcpProfit.Eq(&b.XcpProfit), a.VirtualPrice.Eq(&b.VirtualPrice),
		a.PriceBuy.Eq(&b.PriceBuy), a.PriceSell.Eq(&b.PriceSell), a.LastUpdateTimestamp == b.LastUpdateTimestamp,
		a.PriceTimestamp == b.PriceTimestamp, a.LastStepTimestamp == b.LastStepTimestamp,
		a.InvariantDAnn == b.InvariantDAnn && a.InvariantDGamma == b.InvariantDGamma,
		a.LpSupply.Eq(&b.LpSupply), a.SurplusAdvance0.Eq(&b.SurplusAdvance0), a.SurplusAdvance1.Eq(&b.SurplusAdvance1),
	} {
		if !eq {
			n++
		}
	}
	return n
}

func tokenFieldsChanged(a, b *sdk.Token) int {
	n := 0
	for _, eq := range [...]bool{
		a.PricingReserve.Eq(&b.PricingReserve), a.SurplusAdvanced == b.SurplusAdvanced,
		a.ProtocolFeesAccumulated.Eq(&b.ProtocolFeesAccumulated), a.UnrealizedInterestCut.Eq(&b.UnrealizedInterestCut),
		a.InterestMultiplier.Eq(&b.InterestMultiplier), a.ScaledBorrow.Eq(&b.ScaledBorrow),
		a.TotalBorrowed.Eq(&b.TotalBorrowed), a.FrontedYield.Eq(&b.FrontedYield), a.SupplyIndex.Eq(&b.SupplyIndex),
		a.ReserveDustFraction.Eq(&b.ReserveDustFraction), a.TotalSupplyShares.Eq(&b.TotalSupplyShares),
		a.ReserveShares.Eq(&b.ReserveShares), a.ReserveDust.Eq(&b.ReserveDust), a.SupplyBalance.Eq(&b.SupplyBalance),
		a.LentCollatTotal.Eq(&b.LentCollatTotal), a.CollateralBalance.Eq(&b.CollateralBalance),
		a.LentOrderTotal.Eq(&b.LentOrderTotal), a.OrderBalance.Eq(&b.OrderBalance),
		a.FillClaimsOwed.Eq(&b.FillClaimsOwed), a.LowestTick == b.LowestTick,
	} {
		if !eq {
			n++
		}
	}
	return n
}
