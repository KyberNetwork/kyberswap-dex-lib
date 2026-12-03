package curve

import (
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/unipool/v3/internal/cases"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/unipool/v3/internal/unipoolv3/revert"
)

// The implementation whose unit vectors this package answers (unipoolv3.Implementation; not imported, the parent
// package depends on this one).
const implementation = "0xe9a6bec51b484f5eb55b0528616e4378fa3080d7"

type in = map[string]json.RawMessage
type out = map[string]any
type unitFn func(in) out

func word(raw json.RawMessage) uint256.Int {
	var s string
	if err := json.Unmarshal(raw, &s); err != nil {
		panic(fmt.Sprintf("not a decimal string: %s", raw))
	}
	neg := strings.HasPrefix(s, "-")
	v := uint256.MustFromDecimal(strings.TrimPrefix(s, "-"))
	if neg {
		v.Neg(v)
	}
	return *v
}

func w(m in, k string) *uint256.Int {
	raw, ok := m[k]
	if !ok {
		panic("missing input " + k)
	}
	v := word(raw)
	return &v
}

func u8(m in, k string) uint8 {
	v := w(m, k)
	if !v.IsUint64() || v.Uint64() > 255 {
		panic("coin index out of uint8: " + v.Dec())
	}
	return uint8(v.Uint64())
}

func u64of(m in, k string) uint64 {
	v := w(m, k)
	if !v.IsUint64() {
		panic("not a uint64: " + v.Dec())
	}
	return v.Uint64()
}

func flag(m in, k string) bool {
	var b bool
	if err := json.Unmarshal(m[k], &b); err != nil {
		panic(fmt.Sprintf("not a bool: %s", m[k]))
	}
	return b
}

func obj(m in, k string) in {
	var o in
	if err := json.Unmarshal(m[k], &o); err != nil {
		panic(fmt.Sprintf("not an object: %s", m[k]))
	}
	return o
}

func stateOf(o in) *State {
	return &State{Ann: *w(o, "ann"), Gamma: *w(o, "gamma"), PriceScale: *w(o, "priceScale"), D: *w(o, "d"),
		Precision0: *w(o, "precision0"), Precision1: *w(o, "precision1"), Reserve0: *w(o, "reserve0"), Reserve1: *w(o, "reserve1")}
}

func stateOut(s State) out {
	return out{"ann": s.Ann.Dec(), "gamma": s.Gamma.Dec(), "priceScale": s.PriceScale.Dec(), "d": s.D.Dec(),
		"precision0": s.Precision0.Dec(), "precision1": s.Precision1.Dec(), "reserve0": s.Reserve0.Dec(), "reserve1": s.Reserve1.Dec()}
}

func bracketOf(o in) Bracket {
	return Bracket{Lo: *w(o, "lo"), Hi: *w(o, "hi"), PLo: *w(o, "pLo"), PHi: *w(o, "pHi"), FLo: *w(o, "fLo"), FHi: *w(o, "fHi"),
		Side: u64of(o, "side"), YLo: *w(o, "yLo"), YHi: *w(o, "yHi")}
}

func bracketOut(b Bracket) out {
	return out{"lo": b.Lo.Dec(), "hi": b.Hi.Dec(), "pLo": b.PLo.Dec(), "pHi": b.PHi.Dec(), "fLo": b.FLo.Dec(), "fHi": b.FHi.Dec(),
		"side": fmt.Sprint(b.Side), "yLo": b.YLo.Dec(), "yHi": b.YHi.Dec()}
}

func rampOf(o in) Ramp {
	return Ramp{InitialAnn: u64of(o, "initialAnn"), InitialGamma: u64of(o, "initialGamma"), InitialTime: u64of(o, "initialAGammaTime"),
		FutureAnn: u64of(o, "futureAnn"), FutureGamma: u64of(o, "futureGamma"), FutureTime: u64of(o, "futureAGammaTime")}
}

func signed(v uint256.Int) string {
	if v.Sign() < 0 {
		var a uint256.Int
		a.Neg(&v)
		return "-" + a.Dec()
	}
	return v.Dec()
}

func ds(v uint256.Int) string { return v.Dec() }

func vo(v uint256.Int, ok bool, vName string) out { return out{vName: v.Dec(), "ok": ok} }

var curveUnits = map[string]unitFn{
	// CryptoSwapMath: D
	"CryptoSwapMath/_getD": func(m in) out { return out{"d": ds(GetD(w(m, "ann"), w(m, "gamma"), w(m, "x0"), w(m, "x1")))} },
	"CryptoSwapMath/_tryGetD": func(m in) out {
		d, ok := TryGetD(w(m, "ann"), w(m, "gamma"), w(m, "x0"), w(m, "x1"))
		return vo(d, ok, "d")
	},
	"CryptoSwapMath/_tryGetDSeeded": func(m in) out {
		d, ok := TryGetDSeeded(w(m, "ann"), w(m, "gamma"), w(m, "x0"), w(m, "x1"), w(m, "dSeed"))
		return vo(d, ok, "d")
	},
	"CryptoSwapMath/_tryGetDVerified": func(m in) out {
		d, ok := TryGetDVerified(w(m, "ann"), w(m, "gamma"), w(m, "x0"), w(m, "x1"), w(m, "dCandidate"))
		return vo(d, ok, "d")
	},
	"CryptoSwapMath/_dWithin": func(m in) out {
		return out{"within": DWithin(w(m, "ann"), w(m, "gamma"), w(m, "x0"), w(m, "x1"), w(m, "d"), w(m, "below"), w(m, "above"))}
	},
	"CryptoSwapMath/_yWithin": func(m in) out {
		return out{"within": YWithin(w(m, "ann"), w(m, "gamma"), w(m, "x"), w(m, "d"), w(m, "y"), w(m, "below"), w(m, "above"))}
	},
	"CryptoSwapMath/_rootK": func(m in) out { return out{"k": fmt.Sprint(RootK(w(m, "bound")))} },
	"CryptoSwapMath/_rootResidual": func(m in) out {
		k := w(m, "k")
		return out{"r": signed(RootResidual(w(m, "ann"), w(m, "gamma"), w(m, "x0"), w(m, "x1"), w(m, "d"), flag(m, "up"), k.Uint64()))}
	},
	// CryptoSwapMath: y
	"CryptoSwapMath/_getY": func(m in) out { return out{"y": ds(GetY(w(m, "ann"), w(m, "gamma"), w(m, "x"), w(m, "d")))} },
	"CryptoSwapMath/_tryGetY": func(m in) out {
		y, ok := TryGetY(w(m, "ann"), w(m, "gamma"), w(m, "x"), w(m, "d"))
		return vo(y, ok, "y")
	},
	"CryptoSwapMath/_getYSeeded": func(m in) out {
		return out{"y": ds(GetYSeeded(w(m, "ann"), w(m, "gamma"), w(m, "x"), w(m, "d"), w(m, "ySeed")))}
	},
	"CryptoSwapMath/_tryGetYSeeded": func(m in) out {
		y, ok := TryGetYSeeded(w(m, "ann"), w(m, "gamma"), w(m, "x"), w(m, "d"), w(m, "ySeed"))
		return vo(y, ok, "y")
	},
	"CryptoSwapMath/getYAnalytic": func(m in) out {
		return out{"y": ds(GetYAnalytic(w(m, "ann"), w(m, "gamma"), w(m, "x"), w(m, "d")))}
	},
	"CryptoSwapMath/tryGetYAnalytic": func(m in) out {
		y, ok := TryGetYAnalytic(w(m, "ann"), w(m, "gamma"), w(m, "x"), w(m, "d"))
		return vo(y, ok, "y")
	},
	"CryptoSwapMath/_cardanoYSeed": func(m in) out {
		return out{"ySeed": ds(CardanoYSeed(w(m, "ann"), w(m, "gamma"), w(m, "x"), w(m, "d")))}
	},
	"CryptoSwapMath/_limMul": func(m in) out { return out{"limMul": ds(LimMul(w(m, "gamma")))} },
	// CryptoSwapMath: prices and fees
	"CryptoSwapMath/_getP": func(m in) out {
		return out{"p": ds(GetP(w(m, "ann"), w(m, "gamma"), w(m, "x0"), w(m, "x1"), w(m, "d")))}
	},
	"CryptoSwapMath/_getPUnit": func(m in) out {
		return out{"p": ds(GetPUnit(w(m, "gamma"), w(m, "nnag2"), w(m, "k0"), w(m, "u0"), w(m, "u1")))}
	},
	"CryptoSwapMath/_getXcp": func(m in) out { return out{"xcp": ds(GetXcp(w(m, "d"), w(m, "priceScale")))} },
	"CryptoSwapMath/_getFeeRate": func(m in) out {
		return out{"feePips": ds(GetFeeRate(w(m, "midFeePips"), w(m, "outFeePips"), w(m, "feeGamma"), w(m, "x0"), w(m, "x1")))}
	},
	"CryptoSwapMath/_getDynamicFeePips": func(m in) out {
		return out{"feePips": ds(GetDynamicFeePips(stateOf(obj(m, "st")), u8(m, "i"), w(m, "dx"), w(m, "midFeePips"), w(m, "outFeePips"), w(m, "feeGamma")))}
	},
	// CryptoSwapMath: legs
	"CryptoSwapMath/_trySolveReserveD": func(m in) out {
		d, ok := TrySolveReserveD(stateOf(obj(m, "st")))
		return vo(d, ok, "d")
	},
	"CryptoSwapMath/_getDy": func(m in) out {
		return out{"dy": ds(GetDy(stateOf(obj(m, "st")), u8(m, "i"), u8(m, "j"), w(m, "dx")))}
	},
	"CryptoSwapMath/tryGetDy": func(m in) out {
		dy, ok := TryGetDy(stateOf(obj(m, "st")), u8(m, "i"), u8(m, "j"), w(m, "dx"))
		return vo(dy, ok, "dy")
	},
	"CryptoSwapMath/tryGetDyOn": func(m in) out {
		dy, ok := TryGetDyOn(stateOf(obj(m, "st")), u8(m, "i"), u8(m, "j"), w(m, "dx"), w(m, "reserveD"))
		return vo(dy, ok, "dy")
	},
	"CryptoSwapMath/_tryDyAtY": func(m in) out {
		dy, ok := TryDyAtY(stateOf(obj(m, "st")), u8(m, "i"), u8(m, "j"), w(m, "dx"), w(m, "y"))
		return vo(dy, ok, "dy")
	},
	"CryptoSwapMath/tryGetDx": func(m in) out {
		dx, ok := TryGetDx(stateOf(obj(m, "st")), u8(m, "i"), u8(m, "j"), w(m, "dy"), w(m, "dxMin"))
		return vo(dx, ok, "dx")
	},
	"CryptoSwapMath/_getDx": func(m in) out {
		return out{"dx": ds(GetDx(stateOf(obj(m, "st")), u8(m, "i"), u8(m, "j"), w(m, "dy")))}
	},
	// UniPoolPairEffectiveState
	"UniPoolPairEffectiveState/bracket": func(m in) out {
		return out{"b": bracketOut(BracketOf(w(m, "ann"), w(m, "gamma"), w(m, "d")))}
	},
	"UniPoolPairEffectiveState/bracketLo": func(m in) out {
		lo, yLo, pLo := BracketLo(w(m, "ann"), w(m, "gamma"), w(m, "d"))
		return out{"lo": lo.Dec(), "yLo": yLo.Dec(), "pLo": pLo.Dec()}
	},
	"UniPoolPairEffectiveState/bracketHi": func(m in) out {
		hi, yHi, pHi := BracketHi(w(m, "ann"), w(m, "gamma"), w(m, "d"))
		return out{"hi": hi.Dec(), "yHi": yHi.Dec(), "pHi": pHi.Dec()}
	},
	"UniPoolPairEffectiveState/_canonicalBracket": func(m in) out {
		lo, hi, pLo, pHi := CanonicalBracket(w(m, "ann"), w(m, "gamma"), w(m, "d"))
		return out{"lo": lo.Dec(), "hi": hi.Dec(), "pLo": pLo.Dec(), "pHi": pHi.Dec()}
	},
	"UniPoolPairEffectiveState/_bracketFloor": func(m in) out {
		return out{"floor": ds(BracketFloor(w(m, "gamma"), w(m, "d")))}
	},
	"UniPoolPairEffectiveState/solvePositioning": func(m in) out {
		return out{"b": bracketOut(SolvePositioning(w(m, "ann"), w(m, "gamma"), w(m, "d"), w(m, "targetP"), bracketOf(obj(m, "b"))))}
	},
	"UniPoolPairEffectiveState/tryFastReconstruct": func(m in) out {
		ok, x0, x1, p := TryFastReconstruct(w(m, "ann"), w(m, "gamma"), w(m, "d"), w(m, "targetP"), flag(m, "favorCredit"), w(m, "uWarm"))
		return out{"ok": ok, "x0": x0.Dec(), "x1": x1.Dec(), "p": p.Dec()}
	},
	"UniPoolPairEffectiveState/canonicalPoint": func(m in) out {
		ok, x0, x1 := CanonicalPoint(w(m, "ann"), w(m, "gamma"), w(m, "d"), w(m, "targetP"), flag(m, "favorCredit"), w(m, "xGuess"))
		return out{"ok": ok, "x0": x0.Dec(), "x1": x1.Dec()}
	},
	"UniPoolPairEffectiveState/tryFastCanonical": func(m in) out {
		ok, x0, x1 := TryFastCanonical(w(m, "ann"), w(m, "gamma"), w(m, "d"), w(m, "targetP"), flag(m, "favorCredit"), w(m, "uWarm"))
		return out{"ok": ok, "x0": x0.Dec(), "x1": x1.Dec()}
	},
	"UniPoolPairEffectiveState/_tryReconstructForCredit": func(m in) out {
		ok, x0, x1 := TryReconstructForCredit(w(m, "ann"), w(m, "gamma"), w(m, "d"), w(m, "targetP"))
		return out{"ok": ok, "x0": x0.Dec(), "x1": x1.Dec()}
	},
	"UniPoolPairEffectiveState/_tryReconstructForDebt": func(m in) out {
		ok, x0, x1 := TryReconstructForDebt(w(m, "ann"), w(m, "gamma"), w(m, "d"), w(m, "targetP"))
		return out{"ok": ok, "x0": x0.Dec(), "x1": x1.Dec()}
	},
	"UniPoolPairEffectiveState/_latticePrice": func(m in) out {
		p, y, priced := LatticePrice(w(m, "ann"), w(m, "gamma"), w(m, "d"), w(m, "x0"))
		return out{"p": p.Dec(), "y": y.Dec(), "priced": priced}
	},
	// UniPoolPairPriceEma
	"UniPoolPairPriceEma/executionBasis": func(m in) out {
		return out{"curve": stateOut(ExecutionBasis(stateOf(obj(m, "curve")), flag(m, "isToken0Out"), w(m, "priceBuy"), w(m, "priceSell")))}
	},
	"UniPoolPairPriceEma/executionBasisAtSolvedD": func(m in) out {
		return out{"curve": stateOut(ExecutionBasisAtSolvedD(stateOf(obj(m, "curve")), flag(m, "isToken0Out"), w(m, "priceBuy"), w(m, "priceSell"), w(m, "solvedD")))}
	},
	"UniPoolPairPriceEma/_walkEndSpot": func(m in) out {
		return out{"spot": ds(WalkEndSpot(stateOf(obj(m, "curve")), flag(m, "isToken0Out")))}
	},
	"UniPoolPairPriceEma/_spotFromGetP": func(m in) out {
		return out{"spot": ds(SpotFromGetP(w(m, "getPWad"), w(m, "priceScale"), flag(m, "roundUp")))}
	},
	"UniPoolPairPriceEma/_executionPick": func(m in) out {
		return out{"pick": ds(ExecutionPick(w(m, "getP"), w(m, "priceScale"), flag(m, "isToken0Out"), w(m, "anchor")))}
	},
	"UniPoolPairPriceEma/_walkedAnchor": func(m in) out {
		return out{"anchor": ds(WalkedAnchor(w(m, "anchor"), w(m, "walkEnd"), w(m, "spot"), flag(m, "isToken0Out")))}
	},
	"UniPoolPairPriceEma/_solveDAndSpot": func(m in) out {
		var dCandidate uint256.Int
		status, d, spot := SolveDAndSpot(w(m, "ann"), w(m, "gamma"), w(m, "value0"), w(m, "value1"), &dCandidate)
		return out{"status": fmt.Sprint(uint8(status)), "d": d.Dec(), "liveSpotWad": spot.Dec()}
	},
	// spotWadAndD is the pair's storage reader; its unit file proves SolveDAndSpot's
	// checkpoint-candidate path. The glue below is the source's own lines over this package's functions.
	"UniPoolPairPriceEma/spotWadAndD": func(m in) out {
		c := obj(m, "c")
		ann, gamma := CurrentAGamma(rampOf(obj(m, "r")), u64of(m, "blockTimestamp"))
		curve := State{Ann: ann, Gamma: gamma, PriceScale: *w(c, "priceScale"), Precision0: *w(c, "precision0"), Precision1: *w(c, "precision1"),
			Reserve0: *w(c, "pricingReserve0"), Reserve1: *w(c, "pricingReserve1")}
		v0, v1 := ValueBalances(&curve)
		ck := Checkpoint{D: *w(c, "invariantD"), Ann: u64of(c, "invariantDAnn"), Gamma: u64of(c, "invariantDGamma")}
		candidate := SolvedCheckpoint(&ck, &ann, &gamma)
		status, d, live := SolveDAndSpot(&ann, &gamma, &v0, &v1, &candidate)
		// _spotOf: unpriced, or a zero get_p, is not Priced; spotWadAndD reverts CryptoSwapInvalidInput then
		if status != Priced || live.IsZero() {
			revert.Throw(revert.ErrCryptoSwapInvalidInput)
		}
		return out{"spot": ds(SpotFromGetP(&live, &curve.PriceScale, flag(m, "roundUp"))), "d": d.Dec()}
	},
	// UniPoolPairRamp
	"UniPoolPairRamp/_currentAGamma": func(m in) out {
		ann, gamma := CurrentAGamma(rampOf(obj(m, "r")), u64of(m, "blockTimestamp"))
		return out{"ann": ann.Dec(), "gamma": gamma.Dec()}
	},
	"UniPoolPairRamp/currentAGammaAndD": func(m in) out {
		c := obj(m, "c")
		ck := Checkpoint{D: *w(c, "invariantD"), Ann: u64of(c, "invariantDAnn"), Gamma: u64of(c, "invariantDGamma")}
		res := CommittedReserves{Reserve0: *w(c, "pricingReserve0"), Reserve1: *w(c, "pricingReserve1"),
			Precision0: u64of(c, "precision0"), Precision1: u64of(c, "precision1"), PriceScale: *w(c, "priceScale")}
		ann, gamma, d := CurrentAGammaAndD(rampOf(obj(m, "r")), u64of(m, "blockTimestamp"), &ck, &res)
		return out{"ann": ann.Dec(), "gamma": gamma.Dec(), "d": d.Dec()}
	},
	"UniPoolPairRamp/_solvedCheckpoint": func(m in) out {
		ck := Checkpoint{D: *w(m, "invariantD"), Ann: u64of(m, "invariantDAnn"), Gamma: u64of(m, "invariantDGamma")}
		return out{"d": ds(SolvedCheckpoint(&ck, w(m, "ann"), w(m, "gamma")))}
	},
}

// otherGroups are the unit files under this package's libraries that the storage-bound package ports:
// UniPoolPairPriceEma's band decay (`price_ema.go`) and its lending prices (`lending_ticks.go`).
var otherGroups = map[string]bool{
	"UniPoolPairPriceEma/_calcDecayedPrice":     true,
	"UniPoolPairPriceEma/_lendingPriceCore":     true,
	"UniPoolPairPriceEma/_bandOnlyLendingPrice": true,
}

// TestUnitVectors answers every vector of every unit file of the libraries this package ports, and requires
// each file to have an answerer (or to be another group's, otherGroups) and each answerer a file.
func TestUnitVectors(t *testing.T) {
	runUnits(t, []string{"CryptoSwapMath", "UniPoolPairEffectiveState", "UniPoolPairPriceEma", "UniPoolPairRamp"}, curveUnits)
}

func runUnits(t *testing.T, libs []string, fns map[string]unitFn) {
	t.Helper()
	root := filepath.Join(cases.Dir(), implementation, "unit")
	seen := map[string]bool{}
	for _, lib := range libs {
		files, err := filepath.Glob(filepath.Join(root, lib, "*.json"))
		if err != nil {
			t.Fatal(err)
		}
		if len(files) == 0 {
			t.Fatalf("no unit file under %s/%s", root, lib)
		}
		sort.Strings(files)
		for _, path := range files {
			stem := lib + "/" + strings.TrimSuffix(filepath.Base(path), ".json")
			seen[stem] = true
			fn, ok := fns[stem]
			if !ok && otherGroups[stem] {
				continue
			}
			if !ok {
				t.Errorf("%s: no answerer for this unit file", stem)
				continue
			}
			t.Run(stem, func(t *testing.T) {
				t.Parallel()
				f, err := cases.LoadUnit(path)
				if err != nil {
					t.Fatal(err)
				}
				fails := 0
				for i, v := range f.Vectors {
					if msg := answer(fn, v); msg != "" {
						fails++
						if fails <= 10 {
							t.Errorf("vector %d (%s): %s", i, v.Note, msg)
						}
					}
				}
				if fails > 0 {
					t.Errorf("%d of %d vectors differ", fails, len(f.Vectors))
				}
			})
		}
	}
	for stem := range fns {
		if !seen[stem] {
			t.Errorf("%s: answerer without a unit file", stem)
		}
	}
}

func answer(fn unitFn, v cases.UnitVector) string {
	var got out
	var err error
	func() {
		defer revert.Recover(&err)
		got = fn(v.In)
	}()
	if v.Revert != nil {
		var re *revert.Error
		if !errors.As(err, &re) {
			return fmt.Sprintf("want revert %s, got %v (err %v)", v.Revert.Name, got, err)
		}
		if re.DataHex() != v.Revert.Data || re.Name != v.Revert.Name {
			return fmt.Sprintf("want revert %s %s, got %s %s", v.Revert.Name, v.Revert.Data, re.Name, re.DataHex())
		}
		return ""
	}
	if err != nil {
		return fmt.Sprintf("want %v, got error %v", rawOut(v.Out), err)
	}
	want := rawOut(v.Out)
	if fmt.Sprint(normalize(got)) != fmt.Sprint(want) {
		return fmt.Sprintf("want %v, got %v", want, normalize(got))
	}
	return ""
}

// normalize turns nested out maps into map[string]any, the shape json.Unmarshal gives the expected values.
func normalize(o out) map[string]any {
	m := map[string]any{}
	for k, v := range o {
		if inner, ok := v.(out); ok {
			m[k] = normalize(inner)
		} else {
			m[k] = v
		}
	}
	return m
}

func rawOut(o map[string]json.RawMessage) map[string]any {
	m := map[string]any{}
	for k, raw := range o {
		var v any
		if err := json.Unmarshal(raw, &v); err != nil {
			panic(err)
		}
		m[k] = v
	}
	return m
}

// TestInputsAreReadOnly holds the convention every caller relies on (operands are *uint256.Int read only, results
// by value): the state and operands passed in come back unchanged, including from the functions that copy and
// rebase a state (ExecutionBasis) or move a balance in a scratch array (the legs).
func TestInputsAreReadOnly(t *testing.T) {
	st := prodCurve
	before := st
	buy, sell := n("1001074107729751938"), n("997077804906479564")
	buy0, sell0 := buy, sell
	dx := n("1000000000")
	dx0 := dx
	ExecutionBasis(&st, true, &buy, &sell)
	ExecutionBasis(&st, false, &buy, &sell)
	TryGetDy(&st, 1, 0, &dx)
	TryGetDx(&st, 0, 1, &dx, &zero)
	GetDynamicFeePips(&st, 0, &dx, &dx, &dx, &dx)
	WalkEndSpot(&st, true)
	if st != before || buy != buy0 || sell != sell0 || dx != dx0 {
		t.Fatalf("an input was written: state %v → %v", before, st)
	}
	// the package's read-only constants are unchanged by every call above
	if !zero.IsZero() || one.Uint64() != 1 || !wad.Eq(uint256.NewInt(1_000_000_000_000_000_000)) {
		t.Fatal("a package constant was written")
	}
}
