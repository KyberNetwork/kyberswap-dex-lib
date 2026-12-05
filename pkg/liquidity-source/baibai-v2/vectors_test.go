package baibaiv2

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/KyberNetwork/int256"
	"github.com/holiman/uint256"
)

type canonicalVector struct {
	ID                                                              int
	Market                                                          string
	IsBuy                                                           bool
	RefSqrt                                                         string
	BandPpm, OffsetStepPpb                                          uint32
	SqrtOffset                                                      int16
	L1Float, L2Float, KinkFloat                                     uint16
	StartNet, AmountIn                                              string
	FeePips                                                         uint32
	ProtoFeePips                                                    uint16
	ExpectedOut, ExpectedTotalFee, ExpectedProtoFee, ExpectedEndNet string
	PosMin, PosMax                                                  string
}

func decU256(t *testing.T, s string) uint256.Int {
	t.Helper()
	var n uint256.Int
	if err := n.SetFromDecimal(s); err != nil {
		t.Fatalf("invalid uint256 fixture %q: %v", s, err)
	}
	return n
}

func decI256(t *testing.T, s string) int256.Int {
	t.Helper()
	var n int256.Int
	if err := n.SetFromDec(s); err != nil {
		t.Fatalf("invalid int256 fixture %q: %v", s, err)
	}
	return n
}

func TestCanonicalVectors(t *testing.T) {
	path := os.Getenv("BAIBAI_V2_VECTORS_FILE")
	if path == "" {
		path = filepath.Join("testdata", "vectors.json")
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var vectors []canonicalVector
	if err = json.Unmarshal(data, &vectors); err != nil {
		t.Fatal(err)
	}
	if len(vectors) == 0 {
		t.Fatal("no canonical vectors loaded")
	}

	inverseChecked := 0
	for _, v := range vectors {
		refSqrt := decU256(t, v.RefSqrt)
		c, err := NewCurveV2(&refSqrt, v.BandPpm, v.OffsetStepPpb, QuoteWord{
			SqrtOffset: v.SqrtOffset, L1Float: v.L1Float, L2Float: v.L2Float, KinkFloat: v.KinkFloat,
		})
		if err != nil {
			t.Fatalf("vector %d (%s): %v", v.ID, v.Market, err)
		}
		quote := c.SellBase
		if v.IsBuy {
			quote = c.BuyBase
		}
		start, in := decI256(t, v.StartNet), decU256(t, v.AmountIn)
		got, err := quote(&start, &in, v.FeePips, v.ProtoFeePips)
		if err != nil {
			t.Fatalf("vector %d (%s): %v", v.ID, v.Market, err)
		}
		minPos, maxPos := c.DomainBounds()
		for _, check := range []struct {
			name string
			got  string
			want string
		}{
			{"out", got.Out.Dec(), v.ExpectedOut},
			{"total fee", got.TotalFee.Dec(), v.ExpectedTotalFee},
			{"protocol fee", got.ProtoFee.Dec(), v.ExpectedProtoFee},
			{"end net", got.EndNet.Dec(), v.ExpectedEndNet},
			{"minimum position", minPos.Dec(), v.PosMin},
			{"maximum position", maxPos.Dec(), v.PosMax},
		} {
			if check.got != check.want {
				t.Fatalf("vector %d (%s) %s: got %s, want %s", v.ID, v.Market, check.name, check.got, check.want)
			}
		}

		// Verify MinInForOut is the exact minimal inverse on every positive-output vector.
		if !got.Out.IsZero() {
			minIn, ok, err := c.MinInForOut(&start, &got.Out, v.IsBuy, v.FeePips, v.ProtoFeePips)
			if err != nil || !ok {
				t.Fatalf("vector %d (%s) MinInForOut failed: ok=%v err=%v", v.ID, v.Market, ok, err)
			}
			if minIn.Gt(&in) {
				t.Fatalf("vector %d (%s) MinInForOut=%s > known valid in=%s", v.ID, v.Market, minIn.Dec(), in.Dec())
			}
			roundTrip, err := quote(&start, &minIn, v.FeePips, v.ProtoFeePips)
			if err != nil || roundTrip.Out.Lt(&got.Out) {
				t.Fatalf("vector %d (%s) MinInForOut=%s gave out=%s < want=%s (err=%v)",
					v.ID, v.Market, minIn.Dec(), roundTrip.Out.Dec(), got.Out.Dec(), err)
			}
			if minIn.Gt(uOne) {
				var less uint256.Int
				less.SubUint64(&minIn, 1)
				if prev, err := quote(&start, &less, v.FeePips, v.ProtoFeePips); err == nil && !prev.Out.Lt(&got.Out) {
					t.Fatalf("vector %d (%s) MinInForOut=%s not minimal: %s already gives out=%s >= %s",
						v.ID, v.Market, minIn.Dec(), less.Dec(), prev.Out.Dec(), got.Out.Dec())
				}
			}
			inverseChecked++
		}
	}
	t.Logf("%d/%d canonical vectors matched exactly (0 wei); %d exact inverses verified", len(vectors), len(vectors), inverseChecked)
}

func TestPackedWordAndSignedMath(t *testing.T) {
	word, err := uint256.FromHex("0x12345678a9bacbde0f12132435465768fffeeffedcbafedcba98765432011234")
	if err != nil {
		t.Fatal(err)
	}
	want := QuoteWord{
		BlockStamp: 0x12345678, SqrtOffset: -22086, AskFeePips: 0xcbde,
		BidFeePips: 0x0f12, L1Float: 0x1324, L2Float: 0x3546, KinkFloat: 0x5768,
		CliffBlocks: 0xfffe, AckCumLots: -1153241758862361960, RefEpoch: 0x76, Flags: 0x54, Reserved: 0x32011234,
	}
	if got := UnpackWord(word); got != want {
		t.Fatalf("packed word: got %+v, want %+v", got, want)
	}
	lot := uint256.NewInt(10)
	for _, tc := range []struct {
		cum  string
		ack  int64
		want int64
	}{
		{"-101", -10, -1},
		{"-101", -9, -11},
		{"92233720368547758083", 9223372036854775807, 13},
		{"-92233720368547758093", -9223372036854775808, -13},
	} {
		cum := decI256(t, tc.cum)
		got := NetAtomsFromAck(&cum, tc.ack, lot)
		if got.Cmp(int256.NewInt(tc.want)) != 0 {
			t.Fatalf("net from %s / %d: got %s, want %d", tc.cum, tc.ack, got.Dec(), tc.want)
		}
	}
}
