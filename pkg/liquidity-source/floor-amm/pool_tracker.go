package flooramm

import (
	"context"
	"math/big"
	"time"

	"github.com/KyberNetwork/ethrpc"
	"github.com/goccy/go-json"
	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	floorv2 "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/floor-amm/math/v2"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	pooltrack "github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool/tracker"
)

var _ = pooltrack.RegisterFactoryCE0(DexType, NewPoolTracker)

// bookRangeV is FloorBookTypes.BookRange as go-ethereum decodes it.
type bookRangeV struct {
	SqrtA    *big.Int
	SqrtB    *big.Int
	Tokens   uint64
	AskLeft  uint64
	Back     uint64
	Place    *big.Int
	ThetaBps uint16
	PsiBps   uint16
	Kind     uint8
	Class    uint8
}

// launchBookV is FloorBookTypes.LaunchBook.
type launchBookV struct {
	SqrtP         *big.Int
	SqrtF         *big.Int
	F             *big.Int
	BandMoney     []*big.Int
	NRanges       uint8
	Ranges        [floorv2.RangesMax]bookRangeV
	SqrtLMax      *big.Int
	FloorTokens   uint64
	BandTokens    []uint64
	BandEdge      []*big.Int
	NBands        uint8
	NC            uint8
	BandF         []*big.Int
	BandFClaim    []*big.Int
	CkAtF         *big.Int
	CkFloorTokens uint64
	Graduated     bool
	FeePpm        [floorv2.FeeLegs]uint32
	// K own pot (appended): K's parts of CkAtF / CkFloorTokens, and whether the book keeps two pots
	KAtF         *big.Int
	KFloorTokens uint64
	Kpot         bool
}

// u128 is a view's money or √p: nil is 0; past u128 is refused (the math holds u128 only).
func u128(x *big.Int) (uint256.Int, error) {
	var v uint256.Int
	if x == nil {
		return v, nil
	}
	if x.Sign() < 0 || x.BitLen() > 128 {
		return v, ErrViewShape
	}
	v.SetFromBig(x)
	return v, nil
}

// feeCurveV is FloorBookTypes.FeeCurve: each leg's start rate and the knots' √ (`SqrtFeeB` 0 = no curve).
type feeCurveV struct {
	FeeStartPpm [floorv2.FeeLegs]uint32
	SqrtFeeA    *big.Int
	SqrtFeeB    *big.Int
}

// extraOf maps one block's launchBook and launchFeeCurve onto the simulator's state. The book's band arrays are the
// storage's band slots wide (at most BidsMax, the edges one more). `FeePpm` is the curve's end; the curve's start and
// knots are launchFeeCurve's, so a curve launch prices exactly.
func extraOf(bv *launchBookV, cv *feeCurveV) (Extra, error) {
	var ex Extra
	b := &ex.Book
	if int(bv.NRanges) > floorv2.RangesMax || int(bv.NBands) > floorv2.BidsMax || bv.NC > bv.NBands || len(bv.BandMoney) > floorv2.BidsMax ||
		len(bv.BandTokens) > floorv2.BidsMax || len(bv.BandEdge) > floorv2.BidsMax+1 || len(bv.BandF) > floorv2.BidsMax ||
		len(bv.BandFClaim) > floorv2.BidsMax {
		return ex, ErrViewShape
	}
	var err error
	set := func(dst *uint256.Int, x *big.Int) {
		if err == nil {
			*dst, err = u128(x)
		}
	}
	set(&b.SqrtP, bv.SqrtP)
	set(&b.SqrtF, bv.SqrtF)
	set(&b.SqrtLMax, bv.SqrtLMax)
	set(&b.Floor, bv.F)
	set(&b.CkAtF, bv.CkAtF)
	set(&b.KAtF, bv.KAtF)
	b.KFloorTokens, b.Kpot = bv.KFloorTokens, bv.Kpot
	set(&b.SqrtFeeA, cv.SqrtFeeA)
	set(&b.SqrtFeeB, cv.SqrtFeeB)
	b.FeeStartPpm = cv.FeeStartPpm
	for i, x := range bv.BandMoney {
		set(&b.BandMoney[i], x)
	}
	for i, x := range bv.BandF {
		set(&b.BandF[i], x)
	}
	for i, x := range bv.BandFClaim {
		set(&b.BandFClaim[i], x)
	}
	for i, x := range bv.BandEdge {
		set(&b.BandEdge[i], x)
	}
	copy(b.BandTokens[:], bv.BandTokens)
	b.FloorTokens, b.CkFloorTokens, b.NBands, b.NC, b.Graduated, b.FeePpm = bv.FloorTokens, bv.CkFloorTokens, bv.NBands, bv.NC, bv.Graduated, bv.FeePpm
	b.NRanges = bv.NRanges
	for i := range bv.Ranges[:bv.NRanges] {
		r, o := &bv.Ranges[i], &b.Ranges[i]
		set(&o.SqrtA, r.SqrtA)
		set(&o.SqrtB, r.SqrtB)
		set(&o.Place, r.Place)
		o.Tokens, o.AskLeft, o.Back = r.Tokens, r.AskLeft, r.Back
		o.ThetaBps, o.PsiBps, o.Kind, o.Class = r.ThetaBps, r.PsiBps, r.Kind, r.Class
	}
	if err != nil {
		return ex, err
	}
	if err := b.Check(); err != nil {
		return ex, ErrInvalidSnapshot
	}
	return ex, nil
}

// PoolTracker snapshots a launch's book for PoolSimulator.
type PoolTracker struct {
	config       *Config
	ethrpcClient *ethrpc.Client
}

func NewPoolTracker(config *Config, ethrpcClient *ethrpc.Client) *PoolTracker {
	return &PoolTracker{config: config, ethrpcClient: ethrpcClient}
}

// GetNewPoolState reads launchBook and launchFeeCurve at one block. Nothing pauses a buy or a sell: there is no pause flag to track.
func (t *PoolTracker) GetNewPoolState(ctx context.Context, p entity.Pool, _ pool.GetNewPoolStateParams) (entity.Pool, error) {
	var se StaticExtra
	if err := json.Unmarshal([]byte(p.StaticExtra), &se); err != nil {
		return p, err
	}
	if len(p.Tokens) != 2 || p.Tokens[1].Decimals < tokenMathDecimals {
		return p, ErrTokenDecimals
	}
	id := new(big.Int).SetUint64(se.LaunchID)
	// each view returns ONE tuple: go-ethereum unpacks a single output into the destination's first field
	var bookOut struct{ Book launchBookV }
	var curveOut struct{ Curve feeCurveV }
	res, err := t.ethrpcClient.NewRequest().SetContext(ctx).
		AddCall(&ethrpc.Call{ABI: floorAmmViewsABI, Target: se.FloorAmm, Method: methodLaunchBook, Params: []any{id}},
			[]any{&bookOut}).
		AddCall(&ethrpc.Call{ABI: floorAmmViewsABI, Target: se.FloorAmm, Method: methodFeeCurve, Params: []any{id}},
			[]any{&curveOut}).
		Aggregate()
	if err != nil {
		return p, err
	}
	ex, err := extraOf(&bookOut.Book, &curveOut.Curve)
	if err != nil {
		return p, err
	}
	extra, err := json.Marshal(ex)
	if err != nil {
		return p, err
	}
	var scale uint256.Int
	scale.Exp(uint256.NewInt(10), uint256.NewInt(uint64(p.Tokens[1].Decimals-tokenMathDecimals)))
	rs := bookReserves(&ex.Book, &scale, se.IsNative, t.config.ChainID)
	p.Extra = string(extra)
	p.Reserves = entity.PoolReserves{rs[0].String(), rs[1].String()}
	if res.BlockNumber != nil {
		p.BlockNumber = res.BlockNumber.Uint64()
	}
	p.Timestamp = time.Now().Unix()
	return p, nil
}
