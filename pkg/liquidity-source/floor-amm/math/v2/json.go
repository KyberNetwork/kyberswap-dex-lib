package floorv2

import (
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
)

// The book as JSON. The book is golden/v2's `book_json`, byte for byte: every integer but the small ones a
// decimal string, the band arrays BidsMax (+ 1) wide. A pool's Extra carries these, so the
// decoder refuses anything the math could not hold (a money value past u128, a band or range count past its bound).

var ErrBookJSON = errors.New("floorv2: malformed book")

func dec(v U) string        { return `"` + v.Dec() + `"` }
func dec64(v uint64) string { return `"` + strconv.FormatUint(v, 10) + `"` }

func decs[T any](a []T, f func(T) string) string {
	p := make([]string, len(a))
	for i, v := range a {
		p[i] = f(v)
	}
	return "[" + strings.Join(p, ",") + "]"
}

// MarshalJSON prints golden/v2's book_json.
func (b Book) MarshalJSON() ([]byte, error) {
	rs := make([]string, b.NRanges)
	for i := range rs {
		r := &b.Ranges[i]
		rs[i] = fmt.Sprintf(`{"sqrt_a":%s,"sqrt_b":%s,"tokens":%s,"ask_left":%s,"back":%s,"place":%s,"theta_bps":%d,"psi_bps":%d,"kind":%d,"class":%d}`,
			dec(r.SqrtA), dec(r.SqrtB), dec64(r.Tokens), dec64(r.AskLeft), dec64(r.Back), dec(r.Place),
			r.ThetaBps, r.PsiBps, r.Kind, r.Class)
	}
	return []byte(fmt.Sprintf(`{"sqrt_p":%s,"sqrt_f":%s,"sqrt_l_max":%s,"floor":%s,"floor_tokens":%s,"n_bands":%d,"n_c":%d,"band_edge":%s,"band_money":%s,"band_tokens":%s,"band_f":%s,"band_f_claim":%s,"ck_at_f":%s,"ck_floor_tokens":%s,"kpot":%t,"k_at_f":%s,"k_floor_tokens":%s,"fee_ppm":%s%s,"graduated":%t%s,"n_ranges":%d,"ranges":[%s]}`,
		dec(b.SqrtP), dec(b.SqrtF), dec(b.SqrtLMax), dec(b.Floor), dec64(b.FloorTokens), b.NBands, b.NC,
		decs(b.BandEdge[:], dec), decs(b.BandMoney[:], dec), decs(b.BandTokens[:], dec64), decs(b.BandF[:], dec),
		decs(b.BandFClaim[:], dec), dec(b.CkAtF), dec64(b.CkFloorTokens), b.Kpot, dec(b.KAtF), dec64(b.KFloorTokens),
		decs(b.FeePpm[:], func(v uint32) string { return dec64(uint64(v)) }), b.curveJSON(), b.Graduated, b.ownFeesJSON(), b.NRanges, strings.Join(rs, ","))), nil
}

// ownFeesJSON prints own_fees only when set (golden/v2 never prints it: every golden book is false).
func (b Book) ownFeesJSON() string {
	if b.OwnFees {
		return `,"own_fees":true`
	}
	return ""
}

// curveJSON prints the fee curve as golden/v2 does: nothing when the book has none.
func (b Book) curveJSON() string {
	if b.FeeStartPpm == [FeeLegs]uint32{} && isZ(b.SqrtFeeA) && isZ(b.SqrtFeeB) {
		return ""
	}
	return `,"fee_start_ppm":` + decs(b.FeeStartPpm[:], func(v uint32) string { return dec64(uint64(v)) }) +
		`,"sqrt_fee_a":` + dec(b.SqrtFeeA) + `,"sqrt_fee_b":` + dec(b.SqrtFeeB)
}

// num is a decimal string that fits u128.
type num U

func (x *num) UnmarshalJSON(raw []byte) error {
	var s string
	if err := json.Unmarshal(raw, &s); err != nil {
		return ErrBookJSON
	}
	var v U
	if err := v.SetFromDecimal(s); err != nil || v.BitLen() > 128 {
		return ErrBookJSON
	}
	*x = num(v)
	return nil
}

// num64 is a decimal string that fits u64.
type num64 uint64

func (x *num64) UnmarshalJSON(raw []byte) error {
	var s string
	if err := json.Unmarshal(raw, &s); err != nil {
		return ErrBookJSON
	}
	v, err := strconv.ParseUint(s, 10, 64)
	if err != nil {
		return ErrBookJSON
	}
	*x = num64(v)
	return nil
}

type rangeWire struct {
	SqrtA    num    `json:"sqrt_a"`
	SqrtB    num    `json:"sqrt_b"`
	Tokens   num64  `json:"tokens"`
	AskLeft  num64  `json:"ask_left"`
	Back     num64  `json:"back"`
	Place    num    `json:"place"`
	ThetaBps uint16 `json:"theta_bps"`
	PsiBps   uint16 `json:"psi_bps"`
	Kind     uint8  `json:"kind"`
	Class    uint8  `json:"class"`
}

type bookWire struct {
	SqrtP         num         `json:"sqrt_p"`
	SqrtF         num         `json:"sqrt_f"`
	SqrtLMax      num         `json:"sqrt_l_max"`
	Floor         num         `json:"floor"`
	FloorTokens   num64       `json:"floor_tokens"`
	NBands        uint8       `json:"n_bands"`
	NC            uint8       `json:"n_c"`
	BandEdge      []num       `json:"band_edge"`
	BandMoney     []num       `json:"band_money"`
	BandTokens    []num64     `json:"band_tokens"`
	BandF         []num       `json:"band_f"`
	BandFClaim    []num       `json:"band_f_claim"`
	CkAtF         num         `json:"ck_at_f"`
	CkFloorTokens num64       `json:"ck_floor_tokens"`
	Kpot          bool        `json:"kpot"`
	KAtF          num         `json:"k_at_f"`
	KFloorTokens  num64       `json:"k_floor_tokens"`
	FeePpm        []num64     `json:"fee_ppm"`
	FeeStartPpm   []num64     `json:"fee_start_ppm"`
	SqrtFeeA      num         `json:"sqrt_fee_a"`
	SqrtFeeB      num         `json:"sqrt_fee_b"`
	Graduated     bool        `json:"graduated"`
	OwnFees       bool        `json:"own_fees"`
	NRanges       uint8       `json:"n_ranges"`
	Ranges        []rangeWire `json:"ranges"`
}

// UnmarshalJSON reads book_json. It checks the shape only; Check is the book's own invariants.
func (b *Book) UnmarshalJSON(raw []byte) error {
	var j bookWire
	if err := json.Unmarshal(raw, &j); err != nil {
		return err
	}
	if len(j.BandEdge) != BidsMax+1 || len(j.BandMoney) != BidsMax || len(j.BandTokens) != BidsMax ||
		len(j.BandF) != BidsMax || len(j.BandFClaim) != BidsMax || int(j.NC) > int(j.NBands) || len(j.FeePpm) != FeeLegs || int(j.NBands) > BidsMax || int(j.NRanges) > RangesMax ||
		len(j.Ranges) != int(j.NRanges) {
		return ErrBookJSON
	}
	var o Book
	o.SqrtP, o.SqrtF, o.SqrtLMax, o.Floor = U(j.SqrtP), U(j.SqrtF), U(j.SqrtLMax), U(j.Floor)
	o.FloorTokens, o.NBands, o.NC = uint64(j.FloorTokens), j.NBands, j.NC
	for i := range o.BandEdge {
		o.BandEdge[i] = U(j.BandEdge[i])
	}
	for i := range o.BandMoney {
		o.BandMoney[i], o.BandTokens[i] = U(j.BandMoney[i]), uint64(j.BandTokens[i])
		o.BandF[i], o.BandFClaim[i] = U(j.BandF[i]), U(j.BandFClaim[i])
	}
	o.CkAtF, o.CkFloorTokens = U(j.CkAtF), uint64(j.CkFloorTokens)
	o.Kpot, o.KAtF, o.KFloorTokens = j.Kpot, U(j.KAtF), uint64(j.KFloorTokens)
	for i := range o.FeePpm {
		if j.FeePpm[i] > 1_000_000 {
			return ErrBookJSON
		}
		o.FeePpm[i] = uint32(j.FeePpm[i])
	}
	if len(j.FeeStartPpm) != 0 && len(j.FeeStartPpm) != FeeLegs {
		return ErrBookJSON
	}
	for i := range j.FeeStartPpm {
		if j.FeeStartPpm[i] > 1_000_000 {
			return ErrBookJSON
		}
		o.FeeStartPpm[i] = uint32(j.FeeStartPpm[i])
	}
	o.SqrtFeeA, o.SqrtFeeB = U(j.SqrtFeeA), U(j.SqrtFeeB)
	o.Graduated, o.OwnFees, o.NRanges = j.Graduated, j.OwnFees, j.NRanges
	for i, r := range j.Ranges {
		o.Ranges[i] = Range{SqrtA: U(r.SqrtA), SqrtB: U(r.SqrtB), Tokens: uint64(r.Tokens), AskLeft: uint64(r.AskLeft),
			Back: uint64(r.Back), Place: U(r.Place), ThetaBps: r.ThetaBps, PsiBps: r.PsiBps,
			Kind: r.Kind, Class: r.Class}
	}
	*b = o
	return nil
}
