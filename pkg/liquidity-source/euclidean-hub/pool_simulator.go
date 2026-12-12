package euclideanhub

import (
	"fmt"
	"math/big"
	"strings"

	"github.com/goccy/go-json"
	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
)

type PoolSimulator struct {
	pool.Pool

	BlockNumber         uint64
	BlockTimestamp      uint64
	QuoteToken          string
	SwapsPaused         bool
	RebalFloorBps       uint16
	MaxHalfSpreadBps    uint16
	ProtocolFeeShareBps uint16
	Assets              map[string]*AssetState
}

var _ = pool.RegisterFactory(DexType, NewPoolSimulator)

func NewPoolSimulator(params pool.FactoryParams) (*PoolSimulator, error) {
	return NewPoolSimulatorFromEntity(params.EntityPool)
}

func NewPoolSimulatorFromEntity(ep entity.Pool) (*PoolSimulator, error) {
	var extra Extra
	if err := json.Unmarshal([]byte(ep.Extra), &extra); err != nil {
		return nil, err
	}
	if extra.QuoteToken == "" || len(extra.Assets) == 0 {
		return nil, ErrAssetNotActive
	}

	tokens := make([]string, len(ep.Tokens))
	reserves := make([]*big.Int, len(ep.Tokens))
	assets := make(map[string]*AssetState, len(extra.Assets))

	for _, a := range extra.Assets {
		if a == nil {
			continue
		}
		k := strings.ToLower(a.Token)
		cp := a.clone()
		cp.Token = k
		assets[k] = cp
	}

	for i, tok := range ep.Tokens {
		addr := strings.ToLower(tok.Address)
		tokens[i] = addr
		if a, ok := assets[addr]; ok {
			tot := new(uint256.Int).Add(a.HotReserve, a.LastVaultAssets)
			reserves[i] = tot.ToBig()
		} else {
			reserves[i] = big.NewInt(0)
		}
	}

	return &PoolSimulator{
		Pool: pool.Pool{
			Info: pool.PoolInfo{
				Address:     strings.ToLower(ep.Address),
				Exchange:    ep.Exchange,
				Type:        ep.Type,
				Tokens:      tokens,
				Reserves:    reserves,
				BlockNumber: extra.BlockNumber,
			},
		},
		BlockNumber:         extra.BlockNumber,
		BlockTimestamp:      extra.BlockTimestamp,
		QuoteToken:          strings.ToLower(extra.QuoteToken),
		SwapsPaused:         extra.SwapsPaused,
		RebalFloorBps:       extra.RebalFloorBps,
		MaxHalfSpreadBps:    extra.MaxHalfSpreadBps,
		ProtocolFeeShareBps: extra.ProtocolFeeShareBps,
		Assets:              assets,
	}, nil
}

func (s *PoolSimulator) CloneState() pool.IPoolSimulator {
	cloned := *s
	cloned.Info.Reserves = make([]*big.Int, len(s.Info.Reserves))
	for i, r := range s.Info.Reserves {
		if r != nil {
			cloned.Info.Reserves[i] = new(big.Int).Set(r)
		}
	}
	cloned.Assets = make(map[string]*AssetState, len(s.Assets))
	for k, a := range s.Assets {
		cloned.Assets[k] = a.clone()
	}
	return &cloned
}

func (s *PoolSimulator) GetMetaInfo(_, _ string) any {
	return PoolMeta{
		BlockNumber:     s.BlockNumber,
		ApprovalAddress: s.Info.Address,
	}
}

func (s *PoolSimulator) GetApprovalAddress(_, _ string) string {
	return s.Info.Address
}

func (s *PoolSimulator) CalcAmountOut(params pool.CalcAmountOutParams) (*pool.CalcAmountOutResult, error) {
	if s.SwapsPaused {
		return nil, ErrSwapsPaused
	}
	if params.TokenAmountIn.Amount == nil || params.TokenAmountIn.Amount.Sign() <= 0 {
		return nil, ErrZeroAmount
	}
	amountIn, overflow := uint256.FromBig(params.TokenAmountIn.Amount)
	if overflow || amountIn.IsZero() {
		return nil, ErrInvalidAmountIn
	}

	tIn := strings.ToLower(params.TokenAmountIn.Token)
	tOut := strings.ToLower(params.TokenOut)
	if tIn == tOut {
		return nil, ErrSameToken
	}

	aIn, okIn := s.Assets[tIn]
	aOut, okOut := s.Assets[tOut]
	if !okIn || !okOut || !aIn.Active || !aOut.Active {
		return nil, ErrAssetNotActive
	}

	outTotal := new(uint256.Int).Add(aOut.HotReserve, aOut.LastVaultAssets)
	if outTotal.IsZero() {
		return nil, ErrInsufficientLiquidity
	}

	inMidWad := uWAD
	outMidWad := uWAD
	var legIn, legOut *legEval
	var err error

	if tIn != s.QuoteToken {
		legIn, err = s.evalVolatileLeg(aIn, true)
		if err != nil {
			return nil, err
		}
		inMidWad = legIn.midWad
	}
	if tOut != s.QuoteToken {
		legOut, err = s.evalVolatileLeg(aOut, false)
		if err != nil {
			return nil, err
		}
		outMidWad = legOut.midWad
	}

	unitIn := pow10U256(aIn.Decimals)
	unitOut := pow10U256(aOut.Decimals)

	usdIn := mulDivDown(amountIn, inMidWad, unitIn)
	rawOutAtMid := mulDivDown(usdIn, unitOut, outMidWad)
	if rawOutAtMid.IsZero() {
		return nil, ErrZeroAmount
	}

	outTradePpm := mulDivUp(rawOutAtMid, uPPM, outTotal)
	if outTradePpm.Gt(uMaxSingleTradePPM) {
		return nil, ErrTradeSizeExceeded
	}
	outTradePpmU64 := outTradePpm.Uint64()

	maxRegimePpm := uint64(s.MaxHalfSpreadBps) * 100
	var regimePpm uint64
	var impactPpm uint64

	if tIn == s.QuoteToken {
		legOut.flowPpm = uint32(outTradePpmU64)
		impactPpm = s.calcImpactPpm(aOut, false, outTradePpmU64)
		legOut.impactPpm = impactPpm
		regimePpm = legOut.basePlusSkewPpm + legOut.perpLeadPpm
	} else if tOut == s.QuoteToken {
		legIn.flowPpm = uint32(outTradePpmU64)
		impactPpm = s.calcImpactPpm(aIn, true, outTradePpmU64)
		legIn.impactPpm = impactPpm
		regimePpm = legIn.basePlusSkewPpm + legIn.perpLeadPpm
	} else {
		inTotal := new(uint256.Int).Add(aIn.HotReserve, aIn.LastVaultAssets)
		inTradePpmU64 := outTradePpmU64
		if !inTotal.IsZero() {
			inTrade := mulDivUp(amountIn, uPPM, inTotal)
			if inTrade.Gt(uMaxSingleTradePPM) {
				return nil, ErrTradeSizeExceeded
			}
			inTradePpmU64 = inTrade.Uint64()
		}
		legIn.flowPpm = uint32(inTradePpmU64)
		legOut.flowPpm = uint32(outTradePpmU64)
		legIn.impactPpm = s.calcImpactPpm(aIn, true, inTradePpmU64)
		legOut.impactPpm = s.calcImpactPpm(aOut, false, outTradePpmU64)
		impactPpm = legIn.impactPpm + legOut.impactPpm

		bA := legIn.basePlusSkewPpm
		bB := legOut.basePlusSkewPpm
		var compositeBase uint64
		if bA >= bB {
			compositeBase = bA + bB/2
		} else {
			compositeBase = bB + bA/2
		}
		regimePpm = compositeBase + legIn.perpLeadPpm + legOut.perpLeadPpm
	}

	if regimePpm > maxRegimePpm {
		regimePpm = maxRegimePpm
	}
	spreadPpmU64 := regimePpm + impactPpm
	if spreadPpmU64 > uMaxTotalSpreadPPM.Uint64() {
		spreadPpmU64 = uMaxTotalSpreadPPM.Uint64()
	}

	uSpread := uint256.NewInt(spreadPpmU64)
	uKeep := new(uint256.Int).Sub(uPPM, uSpread)
	amountOut := mulDivDown(rawOutAtMid, uKeep, uPPM)
	if amountOut.IsZero() || !amountOut.Lt(outTotal) {
		return nil, ErrInsufficientLiquidity
	}

	totalSpreadIn := mulDivDown(amountIn, uSpread, uPPM)
	protoFeeIn := mulDivDown(totalSpreadIn, uint256.NewInt(uint64(s.ProtocolFeeShareBps)), uBPS)

	gas := defaultGasOneHop
	if tIn != s.QuoteToken && tOut != s.QuoteToken {
		gas = defaultGasCross
	}
	if amountOut.Gt(aOut.HotReserve) {
		gas += defaultGasJitVault
	}

	return &pool.CalcAmountOutResult{
		TokenAmountOut: &pool.TokenAmount{
			Token:  params.TokenOut,
			Amount: amountOut.ToBig(),
		},
		Fee: &pool.TokenAmount{
			Token:  params.TokenAmountIn.Token,
			Amount: totalSpreadIn.ToBig(),
		},
		Gas: gas,
		SwapInfo: &SwapInfo{
			SpreadPpm:  spreadPpmU64,
			ProtoFeeIn: protoFeeIn,
			legIn:      legIn,
			legOut:     legOut,
		},
	}, nil
}

func (s *PoolSimulator) UpdateBalance(params pool.UpdateBalanceParams) {
	swapInfo, ok := params.SwapInfo.(*SwapInfo)
	if !ok || swapInfo == nil {
		return
	}
	amountIn, overflowIn := uint256.FromBig(params.TokenAmountIn.Amount)
	amountOut, overflowOut := uint256.FromBig(params.TokenAmountOut.Amount)
	if overflowIn || overflowOut {
		return
	}

	tIn := strings.ToLower(params.TokenAmountIn.Token)
	tOut := strings.ToLower(params.TokenAmountOut.Token)
	aIn, okIn := s.Assets[tIn]
	aOut, okOut := s.Assets[tOut]
	if !okIn || !okOut {
		return
	}

	if swapInfo.legIn != nil {
		s.commitAssetState(aIn, swapInfo.legIn, true)
	}
	if swapInfo.legOut != nil {
		s.commitAssetState(aOut, swapInfo.legOut, false)
	}

	netIn := new(uint256.Int).Sub(amountIn, swapInfo.ProtoFeeIn)
	aIn.HotReserve = new(uint256.Int).Add(aIn.HotReserve, netIn)

	if !amountOut.Gt(aOut.HotReserve) {
		aOut.HotReserve = new(uint256.Int).Sub(aOut.HotReserve, amountOut)
	} else {
		deficit := new(uint256.Int).Sub(amountOut, aOut.HotReserve)
		aOut.HotReserve = new(uint256.Int)
		if aOut.LastVaultAssets.Gt(deficit) {
			aOut.LastVaultAssets = new(uint256.Int).Sub(aOut.LastVaultAssets, deficit)
		} else {
			aOut.LastVaultAssets = new(uint256.Int)
		}
	}

	if idx := s.GetTokenIndex(tIn); idx >= 0 && idx < len(s.Info.Reserves) {
		s.Info.Reserves[idx] = new(uint256.Int).Add(aIn.HotReserve, aIn.LastVaultAssets).ToBig()
	}
	if idx := s.GetTokenIndex(tOut); idx >= 0 && idx < len(s.Info.Reserves) {
		s.Info.Reserves[idx] = new(uint256.Int).Add(aOut.HotReserve, aOut.LastVaultAssets).ToBig()
	}
}

func (s *PoolSimulator) evalVolatileLeg(a *AssetState, sellingIntoHub bool) (*legEval, error) {
	if !a.OracleHealthy || a.SpotMidWad == nil || a.SpotMidWad.IsZero() {
		return nil, ErrOracleUnavailable
	}
	if a.L1SpreadBps > uint64(a.MaxOracleSpreadBps) {
		return nil, fmt.Errorf("%w: %d bps", ErrOracleSpreadTooWide, a.L1SpreadBps)
	}

	spotMid := a.SpotMidWad
	decayedJump := uint64(a.EwmaJumpPpm)
	var dt uint64
	if s.BlockTimestamp > a.LastUpdateTs {
		dt = s.BlockTimestamp - a.LastUpdateTs
	}
	if dt >= jumpDecayWindow {
		decayedJump = 0
	} else if dt > 0 {
		decayedJump = (decayedJump * (jumpDecayWindow - dt)) / jumpDecayWindow
	}

	var instantJump uint64
	if a.LastSpotMidWad != nil && !a.LastSpotMidWad.IsZero() && !spotMid.Eq(a.LastSpotMidWad) {
		var diff *uint256.Int
		if spotMid.Gt(a.LastSpotMidWad) {
			diff = new(uint256.Int).Sub(spotMid, a.LastSpotMidWad)
		} else {
			diff = new(uint256.Int).Sub(a.LastSpotMidWad, spotMid)
		}
		j := mulDivDown(diff, uPPM, a.LastSpotMidWad)
		if j.GtUint64(maxInstantJumpPPM) {
			instantJump = maxInstantJumpPPM
		} else {
			instantJump = j.Uint64()
		}
	}
	newJump := decayedJump
	if instantJump > 0 {
		newJump = (decayedJump + instantJump) / 2
	}
	if instantJump > newJump {
		newJump = instantJump
	}

	var perpLeadPpm uint64
	newBasis := int64(a.EwmaBasisPpm)
	if a.PerpMidWad != nil && !a.PerpMidWad.IsZero() {
		var rawBasis int64
		if a.PerpMidWad.Gt(spotMid) {
			diff := new(uint256.Int).Sub(a.PerpMidWad, spotMid)
			rawBasis = int64(mulDivDown(diff, uPPM, spotMid).Uint64())
		} else if spotMid.Gt(a.PerpMidWad) {
			diff := new(uint256.Int).Sub(spotMid, a.PerpMidWad)
			rawBasis = -int64(mulDivDown(diff, uPPM, spotMid).Uint64())
		}
		clamped := rawBasis
		if clamped > maxBasisTrackPPM {
			clamped = maxBasisTrackPPM
		} else if clamped < -maxBasisTrackPPM {
			clamped = -maxBasisTrackPPM
		}
		div := rawBasis - int64(a.EwmaBasisPpm)
		if sellingIntoHub && div < -100 {
			perpLeadPpm = uint64(-div)
		} else if !sellingIntoHub && div > 100 {
			perpLeadPpm = uint64(div)
		}
		newBasis = (int64(a.EwmaBasisPpm)*7 + clamped) / 8
	}

	l1FloorPpm := (a.L1SpreadBps*100)/2 + 200
	basePpm := uint64(a.BaseHalfSpreadBps) * 100
	adaptiveBase := basePpm
	if l1FloorPpm > adaptiveBase {
		adaptiveBase = l1FloorPpm
	}
	adaptiveBase += newJump / 2

	qMag, qNeg := s.computeAssetSkewWad(a, spotMid)
	skewMag := mulDivDown(uint256.NewInt(uint64(a.SkewBps)*100), qMag, uWAD).Uint64()
	skewAdj := int64(skewMag)
	if qNeg {
		skewAdj = -skewAdj
	}

	var signedSpread int64
	if sellingIntoHub {
		signedSpread = int64(adaptiveBase) + skewAdj
	} else {
		signedSpread = int64(adaptiveBase) - skewAdj
	}
	floorPpm := int64(s.RebalFloorBps) * 100
	if signedSpread < floorPpm {
		signedSpread = floorPpm
	}

	return &legEval{
		midWad:          spotMid,
		basePlusSkewPpm: uint64(signedSpread),
		perpLeadPpm:     perpLeadPpm,
		newJumpPpm:      uint32(newJump),
		newBasisPpm:     int32(newBasis),
	}, nil
}

func (s *PoolSimulator) computeAssetSkewWad(a *AssetState, midWad *uint256.Int) (*uint256.Int, bool) {
	q := s.Assets[s.QuoteToken]
	totA := new(uint256.Int).Add(a.HotReserve, a.LastVaultAssets)
	totQ := new(uint256.Int).Add(q.HotReserve, q.LastVaultAssets)

	vA := mulDivDown(totA, midWad, pow10U256(a.Decimals))
	vQ := mulDivDown(totQ, uWAD, pow10U256(q.Decimals))

	wA := new(uint256.Int).Mul(vA, uint256.NewInt(uint64(q.TargetWeightBps)))
	wQ := new(uint256.Int).Mul(vQ, uint256.NewInt(uint64(a.TargetWeightBps)))
	wTot := new(uint256.Int).Add(wA, wQ)
	if wTot.IsZero() {
		return new(uint256.Int), false
	}
	if !wA.Lt(wQ) {
		diff := new(uint256.Int).Sub(wA, wQ)
		return mulDivDown(diff, uWAD, wTot), false
	}
	diff := new(uint256.Int).Sub(wQ, wA)
	return mulDivDown(diff, uWAD, wTot), true
}

func (s *PoolSimulator) calcImpactPpm(a *AssetState, sellingIntoHub bool, tradePpm uint64) uint64 {
	var prior uint64
	if s.BlockNumber == a.LastSwapBlock {
		if sellingIntoHub {
			prior = uint64(a.BlockInFlowPpm)
		} else {
			prior = uint64(a.BlockOutFlowPpm)
		}
	}
	num := new(uint256.Int).Mul(
		uint256.NewInt(uint64(a.SizeImpactBps)),
		uint256.NewInt(2*prior+tradePpm),
	)
	num.Add(num, uOneNineNine)
	num.Div(num, uTwoHundred)
	return num.Uint64()
}

func (s *PoolSimulator) commitAssetState(a *AssetState, leg *legEval, sellingIntoHub bool) {
	a.LastSpotMidWad = cloneU256(leg.midWad)
	a.LastUpdateTs = s.BlockTimestamp
	a.EwmaJumpPpm = leg.newJumpPpm
	a.EwmaBasisPpm = leg.newBasisPpm

	if s.BlockNumber != a.LastSwapBlock {
		a.LastSwapBlock = s.BlockNumber
		if sellingIntoHub {
			a.BlockInFlowPpm = leg.flowPpm
			a.BlockOutFlowPpm = 0
		} else {
			a.BlockInFlowPpm = 0
			a.BlockOutFlowPpm = leg.flowPpm
		}
	} else if sellingIntoHub {
		n := uint64(a.BlockInFlowPpm) + uint64(leg.flowPpm)
		if n > 1_000_000 {
			n = 1_000_000
		}
		a.BlockInFlowPpm = uint32(n)
	} else {
		n := uint64(a.BlockOutFlowPpm) + uint64(leg.flowPpm)
		if n > 1_000_000 {
			n = 1_000_000
		}
		a.BlockOutFlowPpm = uint32(n)
	}
}

func mulDivDown(x, y, d *uint256.Int) *uint256.Int {
	var res uint256.Int
	res.MulDivOverflow(x, y, d)
	return &res
}

func mulDivUp(x, y, d *uint256.Int) *uint256.Int {
	if x.IsZero() || y.IsZero() {
		return new(uint256.Int)
	}
	var q, r uint256.Int
	q.MulDivOverflow(x, y, d)
	r.MulMod(x, y, d)
	if !r.IsZero() {
		q.AddUint64(&q, 1)
	}
	return &q
}

func pow10U256(dec uint8) *uint256.Int {
	ten := uint256.NewInt(10)
	return new(uint256.Int).Exp(ten, uint256.NewInt(uint64(dec)))
}
