package unipoolv3

import (
	"encoding/hex"
	"fmt"
	"sort"
	"strconv"

	"github.com/holiman/uint256"

	sdk "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/unipool/v3/internal/unipoolv3"
)

// stateDoc is a pair state as one JSON document: the storage fields under their Solidity names, every integer a
// decimal string (signed fields carry their sign), addresses in lowercase hex, the grids and cells keyed by their
// tick. It is the simulator's state (sdk.State) spelled field for field; stateOf and docOf convert without loss.
type stateDoc struct {
	ReadAt blockDoc           `json:"readAt"`
	Pair   pairDoc            `json:"pair"`
	Token0 tokenDoc           `json:"token0"`
	Token1 tokenDoc           `json:"token1"`
	Exec   execGridsDoc       `json:"exec"`
	Loans  loanGridsDoc       `json:"loans"`
	Cells  map[string]cellDoc `json:"cells"`
}

type blockDoc struct {
	Number    string `json:"number"`
	Timestamp string `json:"timestamp"`
}

// pairDoc is IUniPoolPairCore.Storage's scalars, then lockedLiquidity, lpSupply and the two surplus advances.
type pairDoc struct {
	Factory                  string      `json:"factory"`
	CapacityModel            string      `json:"capacityModel"`
	MaxBorrowPerTickBps      string      `json:"maxBorrowPerTickBps"`
	MaxBorrowPerTickRangeBps string      `json:"maxBorrowPerTickRangeBps"`
	LiquidationPenaltyBps    string      `json:"liquidationPenaltyBps"`
	TickBuffer               string      `json:"tickBuffer"`
	FeeCollector             string      `json:"feeCollector"`
	BurnFeePips              string      `json:"burnFeePips"`
	MakerFeeLentPips         string      `json:"makerFeeLentPips"`
	MakerFeeNonLentPips      string      `json:"makerFeeNonLentPips"`
	ProtocolFeeThresholds    string      `json:"protocolFeeThresholds"`
	Precision0               string      `json:"precision0"`
	Precision1               string      `json:"precision1"`
	BorrowLimitBps           string      `json:"borrowLimitBps"`
	LendBorrowBps            string      `json:"lendBorrowBps"`
	SwapFeeGamma             string      `json:"swapFeeGamma"`
	SwapPriceToleranceBps    string      `json:"swapPriceToleranceBps"`
	MaxFillTicks             string      `json:"maxFillTicks"`
	InvariantDAnn            string      `json:"invariantDAnn"`
	InvariantDGamma          string      `json:"invariantDGamma"`
	LpSwapFeePips            string      `json:"lpSwapFeePips"`
	LpSwapOutFeePips         string      `json:"lpSwapOutFeePips"`
	ProtocolSwapFeePips      string      `json:"protocolSwapFeePips"`
	UtilizationFeeMaxPips    string      `json:"utilizationFeeMaxPips"`
	UtilizationKinkBps       string      `json:"utilizationKinkBps"`
	MinFillTicks             string      `json:"minFillTicks"`
	FutureAnn                string      `json:"futureAnn"`
	FutureGamma              string      `json:"futureGamma"`
	FutureAGammaTime         string      `json:"futureAGammaTime"`
	PriceDecay               string      `json:"priceDecay"`
	PriceTimestamp           string      `json:"priceTimestamp"`
	LastStepTimestamp        string      `json:"lastStepTimestamp"`
	MaTime                   string      `json:"maTime"`
	AllowedExtraProfit       string      `json:"allowedExtraProfit"`
	AdjustmentStep           string      `json:"adjustmentStep"`
	InitialAnn               string      `json:"initialAnn"`
	InitialGamma             string      `json:"initialGamma"`
	InitialAGammaTime        string      `json:"initialAGammaTime"`
	LentOrderFactorBps       string      `json:"lentOrderFactorBps"`
	PriceScale               string      `json:"priceScale"`
	InvariantD               string      `json:"invariantD"`
	PriceOracle              string      `json:"priceOracle"`
	LastPrices               string      `json:"lastPrices"`
	XcpProfit                string      `json:"xcpProfit"`
	VirtualPrice             string      `json:"virtualPrice"`
	PriceBuy                 string      `json:"priceBuy"`
	PriceSell                string      `json:"priceSell"`
	MinTokenAmount0          string      `json:"minTokenAmount0"`
	MinTokenAmount1          string      `json:"minTokenAmount1"`
	NextOrderID              string      `json:"nextOrderId"`
	LastUpdateTimestamp      string      `json:"lastUpdateTimestamp"`
	PausedMask               string      `json:"pausedMask"`
	TickGrid                 tickGridDoc `json:"tickGrid"`
	NextLoanID               string      `json:"nextLoanId"`
	LockedLiquidity          string      `json:"lockedLiquidity"`
	LpSupply                 string      `json:"lpSupply"`
	SurplusAdvance0          string      `json:"surplusAdvance0"`
	SurplusAdvance1          string      `json:"surplusAdvance1"`
}

type tickGridDoc struct {
	LnBase    string `json:"lnBase"`
	MinTick   string `json:"minTick"`
	MaxTick   string `json:"maxTick"`
	RangeSize string `json:"rangeSize"`
}

// tokenDoc is TokenStorage's scalars plus the pair's balanceOf in that token.
type tokenDoc struct {
	TokenAddress            string `json:"tokenAddress"`
	ProtocolLoanFeePips     string `json:"protocolLoanFeePips"`
	ProtocolInterestFeePips string `json:"protocolInterestFeePips"`
	OptimalPointBps         string `json:"optimalPointBps"`
	LendFactorBps           string `json:"lendFactorBps"`
	InterestRateBaseBps     string `json:"interestRateBaseBps"`
	InterestRateOptimalBps  string `json:"interestRateOptimalBps"`
	InterestRateAddBps      string `json:"interestRateAddBps"`
	LowestTick              string `json:"lowestTick"`
	PricingReserve          string `json:"pricingReserve"`
	SurplusAdvanced         bool   `json:"surplusAdvanced"`
	ProtocolFeesAccumulated string `json:"protocolFeesAccumulated"`
	UnrealizedInterestCut   string `json:"unrealizedInterestCut"`
	InterestMultiplier      string `json:"interestMultiplier"`
	InterestCutFraction     string `json:"interestCutFraction"`
	ScaledBorrow            string `json:"scaledBorrow"`
	TotalBorrowed           string `json:"totalBorrowed"`
	FrontedYield            string `json:"frontedYield"`
	SupplyIndex             string `json:"supplyIndex"`
	ReserveDustFraction     string `json:"reserveDustFraction"`
	TotalSupplyShares       string `json:"totalSupplyShares"`
	ReserveShares           string `json:"reserveShares"`
	ReserveDust             string `json:"reserveDust"`
	SupplyBalance           string `json:"supplyBalance"`
	SupplyPositionShares    string `json:"supplyPositionShares"`
	LentCollatTotal         string `json:"lentCollatTotal"`
	CollateralBalance       string `json:"collateralBalance"`
	LentOrderTotal          string `json:"lentOrderTotal"`
	OrderBalance            string `json:"orderBalance"`
	FillClaimsOwed          string `json:"fillClaimsOwed"`
	BalanceOf               string `json:"balanceOf"`
}

type execGridsDoc struct {
	Token0 map[string]execTickDoc `json:"token0"`
	Token1 map[string]execTickDoc `json:"token1"`
}

type execTickDoc struct {
	Populated bool         `json:"populated"`
	Lent      subBucketDoc `json:"lent"`
	Dead      subBucketDoc `json:"dead"`
}

type subBucketDoc struct {
	Version string        `json:"version"`
	Tag     string        `json:"tag"`
	Bucket  execBucketDoc `json:"bucket"`
}

type execBucketDoc struct {
	OrderNormShares         string `json:"orderNormShares"`
	RemainingFactor         string `json:"remainingFactor"`
	Count                   string `json:"count"`
	Scale                   string `json:"scale"`
	OutputOwed              string `json:"outputOwed"`
	FilledYieldValue        string `json:"filledYieldValue"`
	OrderFixedNorm          string `json:"orderFixedNorm"`
	RestingShares           string `json:"restingShares"`
	OrderYieldPrincipalNorm string `json:"orderYieldPrincipalNorm"`
	PotNorm                 string `json:"potNorm"`
	YieldFillAcc            string `json:"yieldFillAcc"`
}

type loanGridsDoc struct {
	Token0 map[string]loanTickDoc `json:"token0"`
	Token1 map[string]loanTickDoc `json:"token1"`
}

type loanTickDoc struct {
	Populated bool        `json:"populated"`
	Version   string      `json:"version"`
	Data      tickDataDoc `json:"data"`
}

type tickDataDoc struct {
	Loans            string `json:"loans"`
	ScaledDebt       string `json:"scaledDebt"`
	Amount           string `json:"amount"`
	Collateral       string `json:"collateral"`
	LentCollateral   string `json:"lentCollateral"`
	CollateralShares string `json:"collateralShares"`
}

type cellDoc struct {
	TotalShares string `json:"totalShares"`
	Generation  string `json:"generation"`
	Idle0       string `json:"idle0"`
	Idle1       string `json:"idle1"`
}

// decoder collects the first malformed value, so a conversion reads as a flat list of fields. A value that does
// not fit its field (a uint24 past 2^24, a word past 2^256) is an error, never truncated.
type decoder struct {
	err  error
	path string
}

func (d *decoder) fail(field, format string, args ...any) {
	if d.err == nil {
		d.err = fmt.Errorf("%s.%s: %s", d.path, field, fmt.Sprintf(format, args...))
	}
}

func (d *decoder) word(field, s string) uint256.Int {
	v, err := uint256.FromDecimal(s)
	if err != nil {
		d.fail(field, "not a uint256: %q", s)
		return uint256.Int{}
	}
	return *v
}

// signed reads a signed decimal as its two's-complement word; its magnitude must fit int256.
func (d *decoder) signed(field, s string) uint256.Int {
	neg := len(s) > 0 && s[0] == '-'
	if neg {
		s = s[1:]
	}
	v := d.word(field, s)
	// |int256| is at most 2^255 - 1, or 2^255 for a negative value
	if v.Gt(minInt256Magnitude) || (!neg && v.Eq(minInt256Magnitude)) {
		d.fail(field, "not an int256: %q", s)
	}
	if neg {
		v.Neg(&v)
	}
	return v
}

var minInt256Magnitude = new(uint256.Int).Lsh(uint256.NewInt(1), 255)

func (d *decoder) uint(field, s string, bits int) uint64 {
	v, err := strconv.ParseUint(s, 10, bits)
	if err != nil {
		d.fail(field, "not a uint%d: %q", bits, s)
	}
	return v
}

func (d *decoder) int(field, s string, bits int) int64 {
	v, err := strconv.ParseInt(s, 10, bits)
	if err != nil {
		d.fail(field, "not an int%d: %q", bits, s)
	}
	return v
}

func (d *decoder) address(field, s string) (a sdk.Address) {
	if len(s) != 42 || s[:2] != "0x" {
		d.fail(field, "not an address: %q", s)
		return a
	}
	if _, err := hex.Decode(a[:], []byte(s[2:])); err != nil {
		d.fail(field, "not an address: %q", s)
	}
	return a
}

// state converts the document into the simulator's state, its transient storage empty. Each grid and the cells
// come out ascending by tick, as the simulator requires.
func (doc *stateDoc) state() (sdk.State, error) {
	var st sdk.State
	d := &decoder{path: "readAt"}
	st.ReadAt = sdk.Block{Number: d.uint("number", doc.ReadAt.Number, 64), Timestamp: d.uint("timestamp", doc.ReadAt.Timestamp, 64)}
	d.path = "pair"
	p := &doc.Pair
	st.Pair = sdk.Pair{
		Factory:                  d.address("factory", p.Factory),
		CapacityModel:            d.address("capacityModel", p.CapacityModel),
		MaxBorrowPerTickBps:      uint32(d.uint("maxBorrowPerTickBps", p.MaxBorrowPerTickBps, 32)),
		MaxBorrowPerTickRangeBps: uint32(d.uint("maxBorrowPerTickRangeBps", p.MaxBorrowPerTickRangeBps, 32)),
		LiquidationPenaltyBps:    uint16(d.uint("liquidationPenaltyBps", p.LiquidationPenaltyBps, 16)),
		TickBuffer:               int16(d.int("tickBuffer", p.TickBuffer, 16)),
		FeeCollector:             d.address("feeCollector", p.FeeCollector),
		BurnFeePips:              uint32(d.uint("burnFeePips", p.BurnFeePips, 24)),
		MakerFeeLentPips:         uint32(d.uint("makerFeeLentPips", p.MakerFeeLentPips, 24)),
		MakerFeeNonLentPips:      uint32(d.uint("makerFeeNonLentPips", p.MakerFeeNonLentPips, 24)),
		ProtocolFeeThresholds:    uint32(d.uint("protocolFeeThresholds", p.ProtocolFeeThresholds, 24)),
		Precision0:               d.uint("precision0", p.Precision0, 64),
		Precision1:               d.uint("precision1", p.Precision1, 64),
		BorrowLimitBps:           uint16(d.uint("borrowLimitBps", p.BorrowLimitBps, 16)),
		LendBorrowBps:            uint16(d.uint("lendBorrowBps", p.LendBorrowBps, 16)),
		SwapFeeGamma:             d.uint("swapFeeGamma", p.SwapFeeGamma, 64),
		SwapPriceToleranceBps:    uint16(d.uint("swapPriceToleranceBps", p.SwapPriceToleranceBps, 16)),
		MaxFillTicks:             uint16(d.uint("maxFillTicks", p.MaxFillTicks, 16)),
		InvariantDAnn:            d.uint("invariantDAnn", p.InvariantDAnn, 64),
		InvariantDGamma:          d.uint("invariantDGamma", p.InvariantDGamma, 64),
		LpSwapFeePips:            uint32(d.uint("lpSwapFeePips", p.LpSwapFeePips, 24)),
		LpSwapOutFeePips:         uint32(d.uint("lpSwapOutFeePips", p.LpSwapOutFeePips, 24)),
		ProtocolSwapFeePips:      uint32(d.uint("protocolSwapFeePips", p.ProtocolSwapFeePips, 24)),
		UtilizationFeeMaxPips:    uint32(d.uint("utilizationFeeMaxPips", p.UtilizationFeeMaxPips, 24)),
		UtilizationKinkBps:       uint16(d.uint("utilizationKinkBps", p.UtilizationKinkBps, 16)),
		MinFillTicks:             uint16(d.uint("minFillTicks", p.MinFillTicks, 16)),
		FutureAnn:                d.uint("futureAnn", p.FutureAnn, 64),
		FutureGamma:              d.uint("futureGamma", p.FutureGamma, 64),
		FutureAGammaTime:         d.uint("futureAGammaTime", p.FutureAGammaTime, 64),
		PriceDecay:               d.uint("priceDecay", p.PriceDecay, 64),
		PriceTimestamp:           d.uint("priceTimestamp", p.PriceTimestamp, 40),
		LastStepTimestamp:        d.uint("lastStepTimestamp", p.LastStepTimestamp, 40),
		MaTime:                   d.uint("maTime", p.MaTime, 48),
		AllowedExtraProfit:       d.uint("allowedExtraProfit", p.AllowedExtraProfit, 64),
		AdjustmentStep:           d.uint("adjustmentStep", p.AdjustmentStep, 64),
		InitialAnn:               d.uint("initialAnn", p.InitialAnn, 64),
		InitialGamma:             d.uint("initialGamma", p.InitialGamma, 64),
		InitialAGammaTime:        d.uint("initialAGammaTime", p.InitialAGammaTime, 64),
		LentOrderFactorBps:       uint32(d.uint("lentOrderFactorBps", p.LentOrderFactorBps, 32)),
		PriceScale:               d.word("priceScale", p.PriceScale),
		InvariantD:               d.word("invariantD", p.InvariantD),
		PriceOracle:              d.word("priceOracle", p.PriceOracle),
		LastPrices:               d.word("lastPrices", p.LastPrices),
		XcpProfit:                d.word("xcpProfit", p.XcpProfit),
		VirtualPrice:             d.word("virtualPrice", p.VirtualPrice),
		PriceBuy:                 d.word("priceBuy", p.PriceBuy),
		PriceSell:                d.word("priceSell", p.PriceSell),
		MinTokenAmount0:          d.word("minTokenAmount0", p.MinTokenAmount0),
		MinTokenAmount1:          d.word("minTokenAmount1", p.MinTokenAmount1),
		NextOrderID:              d.word("nextOrderId", p.NextOrderID),
		LastUpdateTimestamp:      d.uint("lastUpdateTimestamp", p.LastUpdateTimestamp, 64),
		PausedMask:               d.uint("pausedMask", p.PausedMask, 64),
		TickGrid: sdk.TickGrid{
			LnBase:    d.uint("tickGrid.lnBase", p.TickGrid.LnBase, 64),
			MinTick:   int32(d.int("tickGrid.minTick", p.TickGrid.MinTick, 24)),
			MaxTick:   int32(d.int("tickGrid.maxTick", p.TickGrid.MaxTick, 24)),
			RangeSize: uint16(d.uint("tickGrid.rangeSize", p.TickGrid.RangeSize, 16)),
		},
		NextLoanID:      d.word("nextLoanId", p.NextLoanID),
		LockedLiquidity: d.word("lockedLiquidity", p.LockedLiquidity),
		LpSupply:        d.word("lpSupply", p.LpSupply),
		SurplusAdvance0: d.word("surplusAdvance0", p.SurplusAdvance0),
		SurplusAdvance1: d.word("surplusAdvance1", p.SurplusAdvance1),
	}
	for side, t := range []*tokenDoc{&doc.Token0, &doc.Token1} {
		d.path = fmt.Sprintf("token%d", side)
		st.Token[side] = sdk.Token{
			TokenAddress:            d.address("tokenAddress", t.TokenAddress),
			ProtocolLoanFeePips:     uint32(d.uint("protocolLoanFeePips", t.ProtocolLoanFeePips, 24)),
			ProtocolInterestFeePips: uint32(d.uint("protocolInterestFeePips", t.ProtocolInterestFeePips, 24)),
			OptimalPointBps:         uint16(d.uint("optimalPointBps", t.OptimalPointBps, 16)),
			LendFactorBps:           uint32(d.uint("lendFactorBps", t.LendFactorBps, 32)),
			InterestRateBaseBps:     uint32(d.uint("interestRateBaseBps", t.InterestRateBaseBps, 32)),
			InterestRateOptimalBps:  uint32(d.uint("interestRateOptimalBps", t.InterestRateOptimalBps, 32)),
			InterestRateAddBps:      uint32(d.uint("interestRateAddBps", t.InterestRateAddBps, 32)),
			LowestTick:              int32(d.int("lowestTick", t.LowestTick, 24)),
			PricingReserve:          d.word("pricingReserve", t.PricingReserve),
			SurplusAdvanced:         t.SurplusAdvanced,
			ProtocolFeesAccumulated: d.word("protocolFeesAccumulated", t.ProtocolFeesAccumulated),
			UnrealizedInterestCut:   d.word("unrealizedInterestCut", t.UnrealizedInterestCut),
			InterestMultiplier:      d.word("interestMultiplier", t.InterestMultiplier),
			InterestCutFraction:     d.word("interestCutFraction", t.InterestCutFraction),
			ScaledBorrow:            d.word("scaledBorrow", t.ScaledBorrow),
			TotalBorrowed:           d.word("totalBorrowed", t.TotalBorrowed),
			FrontedYield:            d.signed("frontedYield", t.FrontedYield),
			SupplyIndex:             d.word("supplyIndex", t.SupplyIndex),
			ReserveDustFraction:     d.word("reserveDustFraction", t.ReserveDustFraction),
			TotalSupplyShares:       d.word("totalSupplyShares", t.TotalSupplyShares),
			ReserveShares:           d.word("reserveShares", t.ReserveShares),
			ReserveDust:             d.word("reserveDust", t.ReserveDust),
			SupplyBalance:           d.word("supplyBalance", t.SupplyBalance),
			SupplyPositionShares:    d.word("supplyPositionShares", t.SupplyPositionShares),
			LentCollatTotal:         d.word("lentCollatTotal", t.LentCollatTotal),
			CollateralBalance:       d.word("collateralBalance", t.CollateralBalance),
			LentOrderTotal:          d.word("lentOrderTotal", t.LentOrderTotal),
			OrderBalance:            d.word("orderBalance", t.OrderBalance),
			FillClaimsOwed:          d.word("fillClaimsOwed", t.FillClaimsOwed),
			BalanceOf:               d.word("balanceOf", t.BalanceOf),
		}
	}
	for side, g := range []map[string]execTickDoc{doc.Exec.Token0, doc.Exec.Token1} {
		d.path = fmt.Sprintf("exec.token%d", side)
		ticks := make([]sdk.ExecTick, 0, len(g))
		for k, e := range g {
			ticks = append(ticks, sdk.ExecTick{Tick: int32(d.int("tick", k, 24)), Populated: e.Populated,
				Lent: d.subBucket(k+".lent", &e.Lent), Dead: d.subBucket(k+".dead", &e.Dead)})
		}
		sort.Slice(ticks, func(a, b int) bool { return ticks[a].Tick < ticks[b].Tick })
		st.Exec[side].Ticks = ticks
	}
	for side, g := range []map[string]loanTickDoc{doc.Loans.Token0, doc.Loans.Token1} {
		d.path = fmt.Sprintf("loans.token%d", side)
		ticks := make([]sdk.LoanTick, 0, len(g))
		for k, l := range g {
			ticks = append(ticks, sdk.LoanTick{Tick: int32(d.int("tick", k, 24)), Populated: l.Populated,
				Version: d.uint(k+".version", l.Version, 64),
				Data: sdk.TickData{
					Loans:            d.uint(k+".loans", l.Data.Loans, 64),
					ScaledDebt:       d.word(k+".scaledDebt", l.Data.ScaledDebt),
					Amount:           d.word(k+".amount", l.Data.Amount),
					Collateral:       d.word(k+".collateral", l.Data.Collateral),
					LentCollateral:   d.word(k+".lentCollateral", l.Data.LentCollateral),
					CollateralShares: d.word(k+".collateralShares", l.Data.CollateralShares),
				}})
		}
		sort.Slice(ticks, func(a, b int) bool { return ticks[a].Tick < ticks[b].Tick })
		st.Loans[side].Ticks = ticks
	}
	d.path = "cells"
	st.Cells = make([]sdk.CellAt, 0, len(doc.Cells))
	for k, c := range doc.Cells {
		st.Cells = append(st.Cells, sdk.CellAt{Tick: int32(d.int("tick", k, 24)), Cell: sdk.FlipCell{
			TotalShares: d.word(k+".totalShares", c.TotalShares),
			Generation:  d.uint(k+".generation", c.Generation, 64),
			Idle0:       d.word(k+".idle0", c.Idle0),
			Idle1:       d.word(k+".idle1", c.Idle1),
		}})
	}
	sort.Slice(st.Cells, func(a, b int) bool { return st.Cells[a].Tick < st.Cells[b].Tick })
	return st, d.err
}

func (d *decoder) subBucket(field string, s *subBucketDoc) sdk.SubBucket {
	b := &s.Bucket
	return sdk.SubBucket{
		Version: d.uint(field+".version", s.Version, 60),
		Tag:     uint8(d.uint(field+".tag", s.Tag, 4)),
		Bucket: sdk.ExecBucket{
			OrderNormShares:         d.word(field+".orderNormShares", b.OrderNormShares),
			RemainingFactor:         d.word(field+".remainingFactor", b.RemainingFactor),
			Count:                   d.uint(field+".count", b.Count, 64),
			Scale:                   d.uint(field+".scale", b.Scale, 64),
			OutputOwed:              d.word(field+".outputOwed", b.OutputOwed),
			FilledYieldValue:        d.word(field+".filledYieldValue", b.FilledYieldValue),
			OrderFixedNorm:          d.word(field+".orderFixedNorm", b.OrderFixedNorm),
			RestingShares:           d.word(field+".restingShares", b.RestingShares),
			OrderYieldPrincipalNorm: d.word(field+".orderYieldPrincipalNorm", b.OrderYieldPrincipalNorm),
			PotNorm:                 d.word(field+".potNorm", b.PotNorm),
			YieldFillAcc:            d.word(field+".yieldFillAcc", b.YieldFillAcc),
		},
	}
}

func uintStr(v uint64) string       { return strconv.FormatUint(v, 10) }
func intStr(v int64) string         { return strconv.FormatInt(v, 10) }
func wordStr(v *uint256.Int) string { return v.Dec() }
func addrStr(v sdk.Address) string  { return "0x" + hex.EncodeToString(v[:]) }
func tickKey(t int32) string        { return strconv.FormatInt(int64(t), 10) }
func signedWord(v uint256.Int) string {
	if v.Sign() < 0 {
		v.Neg(&v)
		return "-" + v.Dec()
	}
	return v.Dec()
}

// docOf spells the state as a document. The transient storage is not part of it: a tracked state is read between
// transactions, where the chain holds none.
func docOf(st *sdk.State) *stateDoc {
	p := &st.Pair
	doc := &stateDoc{
		ReadAt: blockDoc{Number: uintStr(st.ReadAt.Number), Timestamp: uintStr(st.ReadAt.Timestamp)},
		Pair: pairDoc{
			Factory:                  addrStr(p.Factory),
			CapacityModel:            addrStr(p.CapacityModel),
			MaxBorrowPerTickBps:      uintStr(uint64(p.MaxBorrowPerTickBps)),
			MaxBorrowPerTickRangeBps: uintStr(uint64(p.MaxBorrowPerTickRangeBps)),
			LiquidationPenaltyBps:    uintStr(uint64(p.LiquidationPenaltyBps)),
			TickBuffer:               intStr(int64(p.TickBuffer)),
			FeeCollector:             addrStr(p.FeeCollector),
			BurnFeePips:              uintStr(uint64(p.BurnFeePips)),
			MakerFeeLentPips:         uintStr(uint64(p.MakerFeeLentPips)),
			MakerFeeNonLentPips:      uintStr(uint64(p.MakerFeeNonLentPips)),
			ProtocolFeeThresholds:    uintStr(uint64(p.ProtocolFeeThresholds)),
			Precision0:               uintStr(p.Precision0),
			Precision1:               uintStr(p.Precision1),
			BorrowLimitBps:           uintStr(uint64(p.BorrowLimitBps)),
			LendBorrowBps:            uintStr(uint64(p.LendBorrowBps)),
			SwapFeeGamma:             uintStr(p.SwapFeeGamma),
			SwapPriceToleranceBps:    uintStr(uint64(p.SwapPriceToleranceBps)),
			MaxFillTicks:             uintStr(uint64(p.MaxFillTicks)),
			InvariantDAnn:            uintStr(p.InvariantDAnn),
			InvariantDGamma:          uintStr(p.InvariantDGamma),
			LpSwapFeePips:            uintStr(uint64(p.LpSwapFeePips)),
			LpSwapOutFeePips:         uintStr(uint64(p.LpSwapOutFeePips)),
			ProtocolSwapFeePips:      uintStr(uint64(p.ProtocolSwapFeePips)),
			UtilizationFeeMaxPips:    uintStr(uint64(p.UtilizationFeeMaxPips)),
			UtilizationKinkBps:       uintStr(uint64(p.UtilizationKinkBps)),
			MinFillTicks:             uintStr(uint64(p.MinFillTicks)),
			FutureAnn:                uintStr(p.FutureAnn),
			FutureGamma:              uintStr(p.FutureGamma),
			FutureAGammaTime:         uintStr(p.FutureAGammaTime),
			PriceDecay:               uintStr(p.PriceDecay),
			PriceTimestamp:           uintStr(p.PriceTimestamp),
			LastStepTimestamp:        uintStr(p.LastStepTimestamp),
			MaTime:                   uintStr(p.MaTime),
			AllowedExtraProfit:       uintStr(p.AllowedExtraProfit),
			AdjustmentStep:           uintStr(p.AdjustmentStep),
			InitialAnn:               uintStr(p.InitialAnn),
			InitialGamma:             uintStr(p.InitialGamma),
			InitialAGammaTime:        uintStr(p.InitialAGammaTime),
			LentOrderFactorBps:       uintStr(uint64(p.LentOrderFactorBps)),
			PriceScale:               wordStr(&p.PriceScale),
			InvariantD:               wordStr(&p.InvariantD),
			PriceOracle:              wordStr(&p.PriceOracle),
			LastPrices:               wordStr(&p.LastPrices),
			XcpProfit:                wordStr(&p.XcpProfit),
			VirtualPrice:             wordStr(&p.VirtualPrice),
			PriceBuy:                 wordStr(&p.PriceBuy),
			PriceSell:                wordStr(&p.PriceSell),
			MinTokenAmount0:          wordStr(&p.MinTokenAmount0),
			MinTokenAmount1:          wordStr(&p.MinTokenAmount1),
			NextOrderID:              wordStr(&p.NextOrderID),
			LastUpdateTimestamp:      uintStr(p.LastUpdateTimestamp),
			PausedMask:               uintStr(p.PausedMask),
			TickGrid: tickGridDoc{
				LnBase:    uintStr(p.TickGrid.LnBase),
				MinTick:   intStr(int64(p.TickGrid.MinTick)),
				MaxTick:   intStr(int64(p.TickGrid.MaxTick)),
				RangeSize: uintStr(uint64(p.TickGrid.RangeSize)),
			},
			NextLoanID:      wordStr(&p.NextLoanID),
			LockedLiquidity: wordStr(&p.LockedLiquidity),
			LpSupply:        wordStr(&p.LpSupply),
			SurplusAdvance0: wordStr(&p.SurplusAdvance0),
			SurplusAdvance1: wordStr(&p.SurplusAdvance1),
		},
	}
	for side, dst := range []*tokenDoc{&doc.Token0, &doc.Token1} {
		t := &st.Token[side]
		*dst = tokenDoc{
			TokenAddress:            addrStr(t.TokenAddress),
			ProtocolLoanFeePips:     uintStr(uint64(t.ProtocolLoanFeePips)),
			ProtocolInterestFeePips: uintStr(uint64(t.ProtocolInterestFeePips)),
			OptimalPointBps:         uintStr(uint64(t.OptimalPointBps)),
			LendFactorBps:           uintStr(uint64(t.LendFactorBps)),
			InterestRateBaseBps:     uintStr(uint64(t.InterestRateBaseBps)),
			InterestRateOptimalBps:  uintStr(uint64(t.InterestRateOptimalBps)),
			InterestRateAddBps:      uintStr(uint64(t.InterestRateAddBps)),
			LowestTick:              intStr(int64(t.LowestTick)),
			PricingReserve:          wordStr(&t.PricingReserve),
			SurplusAdvanced:         t.SurplusAdvanced,
			ProtocolFeesAccumulated: wordStr(&t.ProtocolFeesAccumulated),
			UnrealizedInterestCut:   wordStr(&t.UnrealizedInterestCut),
			InterestMultiplier:      wordStr(&t.InterestMultiplier),
			InterestCutFraction:     wordStr(&t.InterestCutFraction),
			ScaledBorrow:            wordStr(&t.ScaledBorrow),
			TotalBorrowed:           wordStr(&t.TotalBorrowed),
			FrontedYield:            signedWord(t.FrontedYield),
			SupplyIndex:             wordStr(&t.SupplyIndex),
			ReserveDustFraction:     wordStr(&t.ReserveDustFraction),
			TotalSupplyShares:       wordStr(&t.TotalSupplyShares),
			ReserveShares:           wordStr(&t.ReserveShares),
			ReserveDust:             wordStr(&t.ReserveDust),
			SupplyBalance:           wordStr(&t.SupplyBalance),
			SupplyPositionShares:    wordStr(&t.SupplyPositionShares),
			LentCollatTotal:         wordStr(&t.LentCollatTotal),
			CollateralBalance:       wordStr(&t.CollateralBalance),
			LentOrderTotal:          wordStr(&t.LentOrderTotal),
			OrderBalance:            wordStr(&t.OrderBalance),
			FillClaimsOwed:          wordStr(&t.FillClaimsOwed),
			BalanceOf:               wordStr(&t.BalanceOf),
		}
	}
	grids := [2]map[string]execTickDoc{{}, {}}
	loans := [2]map[string]loanTickDoc{{}, {}}
	for side := range 2 {
		for _, t := range st.Exec[side].Ticks {
			grids[side][tickKey(t.Tick)] = execTickDoc{Populated: t.Populated, Lent: subBucketOf(&t.Lent), Dead: subBucketOf(&t.Dead)}
		}
		for _, t := range st.Loans[side].Ticks {
			dd := &t.Data
			loans[side][tickKey(t.Tick)] = loanTickDoc{Populated: t.Populated, Version: uintStr(t.Version), Data: tickDataDoc{
				Loans:            uintStr(dd.Loans),
				ScaledDebt:       wordStr(&dd.ScaledDebt),
				Amount:           wordStr(&dd.Amount),
				Collateral:       wordStr(&dd.Collateral),
				LentCollateral:   wordStr(&dd.LentCollateral),
				CollateralShares: wordStr(&dd.CollateralShares),
			}}
		}
	}
	doc.Exec = execGridsDoc{Token0: grids[0], Token1: grids[1]}
	doc.Loans = loanGridsDoc{Token0: loans[0], Token1: loans[1]}
	doc.Cells = make(map[string]cellDoc, len(st.Cells))
	for _, c := range st.Cells {
		doc.Cells[tickKey(c.Tick)] = cellDoc{TotalShares: wordStr(&c.Cell.TotalShares), Generation: uintStr(c.Cell.Generation),
			Idle0: wordStr(&c.Cell.Idle0), Idle1: wordStr(&c.Cell.Idle1)}
	}
	return doc
}

func subBucketOf(s *sdk.SubBucket) subBucketDoc {
	b := &s.Bucket
	return subBucketDoc{Version: uintStr(s.Version), Tag: uintStr(uint64(s.Tag)), Bucket: execBucketDoc{
		OrderNormShares:         wordStr(&b.OrderNormShares),
		RemainingFactor:         wordStr(&b.RemainingFactor),
		Count:                   uintStr(b.Count),
		Scale:                   uintStr(b.Scale),
		OutputOwed:              wordStr(&b.OutputOwed),
		FilledYieldValue:        wordStr(&b.FilledYieldValue),
		OrderFixedNorm:          wordStr(&b.OrderFixedNorm),
		RestingShares:           wordStr(&b.RestingShares),
		OrderYieldPrincipalNorm: wordStr(&b.OrderYieldPrincipalNorm),
		PotNorm:                 wordStr(&b.PotNorm),
		YieldFillAcc:            wordStr(&b.YieldFillAcc),
	}}
}
