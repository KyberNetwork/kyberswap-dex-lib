package fixedpoint

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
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

// unitFn answers one vector: the inputs by Solidity name, the outputs by Solidity name as decimal strings (signed
// values with their sign) or booleans.
type unitFn func(in map[string]json.RawMessage) map[string]any

// word decodes a decimal JSON string into its EVM word (two's complement when negative).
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

// signed renders an int256 word as a signed decimal.
func signed(v uint256.Int) string {
	if v.Sign() < 0 {
		var a uint256.Int
		a.Neg(&v)
		return "-" + a.Dec()
	}
	return v.Dec()
}

func w(in map[string]json.RawMessage, k string) *uint256.Int {
	raw, ok := in[k]
	if !ok {
		panic("missing input " + k)
	}
	v := word(raw)
	return &v
}

func un(v uint256.Int) string { return v.Dec() }

var fixedPointUnits = map[string]unitFn{
	"FixedPointMathLib/fullMulDiv": func(in map[string]json.RawMessage) map[string]any {
		return map[string]any{"z": un(FullMulDiv(w(in, "x"), w(in, "y"), w(in, "d")))}
	},
	"FixedPointMathLib/fullMulDivUp": func(in map[string]json.RawMessage) map[string]any {
		return map[string]any{"z": un(FullMulDivUp(w(in, "x"), w(in, "y"), w(in, "d")))}
	},
	"FixedPointMathLib/mulDiv": func(in map[string]json.RawMessage) map[string]any {
		return map[string]any{"z": un(MulDiv(w(in, "x"), w(in, "y"), w(in, "d")))}
	},
	"FixedPointMathLib/mulDivUp": func(in map[string]json.RawMessage) map[string]any {
		return map[string]any{"z": un(MulDivUp(w(in, "x"), w(in, "y"), w(in, "d")))}
	},
	"FixedPointMathLib/divUp": func(in map[string]json.RawMessage) map[string]any {
		return map[string]any{"z": un(DivUp(w(in, "x"), w(in, "d")))}
	},
	"FixedPointMathLib/zeroFloorSub": func(in map[string]json.RawMessage) map[string]any {
		return map[string]any{"z": un(ZeroFloorSub(w(in, "x"), w(in, "y")))}
	},
	"FixedPointMathLib/saturatingSub": func(in map[string]json.RawMessage) map[string]any {
		return map[string]any{"z": un(SaturatingSub(w(in, "x"), w(in, "y")))}
	},
	"FixedPointMathLib/saturatingAdd": func(in map[string]json.RawMessage) map[string]any {
		return map[string]any{"z": un(SaturatingAdd(w(in, "x"), w(in, "y")))}
	},
	"FixedPointMathLib/saturatingMul": func(in map[string]json.RawMessage) map[string]any {
		return map[string]any{"z": un(SaturatingMul(w(in, "x"), w(in, "y")))}
	},
	"FixedPointMathLib/dist": func(in map[string]json.RawMessage) map[string]any {
		return map[string]any{"z": un(Dist(w(in, "x"), w(in, "y")))}
	},
	"FixedPointMathLib/min": func(in map[string]json.RawMessage) map[string]any {
		return map[string]any{"z": un(Min(w(in, "x"), w(in, "y")))}
	},
	"FixedPointMathLib/max": func(in map[string]json.RawMessage) map[string]any {
		return map[string]any{"z": un(Max(w(in, "x"), w(in, "y")))}
	},
	"FixedPointMathLib/distInt256": func(in map[string]json.RawMessage) map[string]any {
		return map[string]any{"z": un(SDist(w(in, "x"), w(in, "y")))}
	},
	"FixedPointMathLib/minInt256": func(in map[string]json.RawMessage) map[string]any {
		return map[string]any{"z": signed(SMin(w(in, "x"), w(in, "y")))}
	},
	"FixedPointMathLib/maxInt256": func(in map[string]json.RawMessage) map[string]any {
		return map[string]any{"z": signed(SMax(w(in, "x"), w(in, "y")))}
	},
	"FixedPointMathLib/sqrt": func(in map[string]json.RawMessage) map[string]any {
		return map[string]any{"z": un(Sqrt(w(in, "x")))}
	},
	"FixedPointMathLib/cbrt": func(in map[string]json.RawMessage) map[string]any {
		return map[string]any{"z": un(Cbrt(w(in, "x")))}
	},
	"FixedPointMathLib/sqrtWad": func(in map[string]json.RawMessage) map[string]any {
		return map[string]any{"z": un(SqrtWad(w(in, "x")))}
	},
	"FixedPointMathLib/cbrtWad": func(in map[string]json.RawMessage) map[string]any {
		return map[string]any{"z": un(CbrtWad(w(in, "x")))}
	},
	"FixedPointMathLib/log2": func(in map[string]json.RawMessage) map[string]any {
		return map[string]any{"r": fmt.Sprint(Log2(w(in, "x")))}
	},
	"FixedPointMathLib/expWad": func(in map[string]json.RawMessage) map[string]any {
		return map[string]any{"r": signed(ExpWad(w(in, "x")))}
	},
	"FixedPointMathLib/lnWad": func(in map[string]json.RawMessage) map[string]any {
		return map[string]any{"r": signed(LnWad(w(in, "x")))}
	},
	"SafeCastLib/toUint128": func(in map[string]json.RawMessage) map[string]any {
		return map[string]any{"result": un(ToUint128(w(in, "x")))}
	},
	"SafeCastLib/toUint64": func(in map[string]json.RawMessage) map[string]any {
		return map[string]any{"result": fmt.Sprint(ToUint64(w(in, "x")))}
	},
	"SafeCastLib/toUint40": func(in map[string]json.RawMessage) map[string]any {
		return map[string]any{"result": fmt.Sprint(ToUint40(w(in, "x")))}
	},
	"SafeCastLib/toUint24": func(in map[string]json.RawMessage) map[string]any {
		return map[string]any{"result": fmt.Sprint(ToUint24(w(in, "x")))}
	},
	"SafeCastLib/toUint16": func(in map[string]json.RawMessage) map[string]any {
		return map[string]any{"result": fmt.Sprint(ToUint16(w(in, "x")))}
	},
	"SafeCastLib/toInt256": func(in map[string]json.RawMessage) map[string]any {
		return map[string]any{"result": signed(ToInt256(w(in, "x")))}
	},
	"SafeCastLib/toInt128": func(in map[string]json.RawMessage) map[string]any {
		return map[string]any{"result": signed(ToInt128(w(in, "x")))}
	},
	"SafeCastLib/toUint256": func(in map[string]json.RawMessage) map[string]any {
		return map[string]any{"result": un(ToUint256(w(in, "x")))}
	},
	"MathUtils/fullMulDiv": func(in map[string]json.RawMessage) map[string]any {
		return map[string]any{"z": un(MathFullMulDiv(w(in, "x"), w(in, "y"), w(in, "d")))}
	},
	"MathUtils/mulDivChecked": func(in map[string]json.RawMessage) map[string]any {
		return map[string]any{"z": un(MulDivChecked(w(in, "x"), w(in, "y"), w(in, "d")))}
	},
	"MathUtils/mulDivUnchecked": func(in map[string]json.RawMessage) map[string]any {
		return map[string]any{"z": un(MulDivUnchecked(w(in, "x"), w(in, "y"), w(in, "d")))}
	},
	"MathUtils/rawSub": func(in map[string]json.RawMessage) map[string]any {
		return map[string]any{"z": un(RawSub128(w(in, "x"), w(in, "y")))}
	},
}

// TestUnitVectors answers every vector of every unit file of the libraries this package ports, and requires
// each file to have an answerer and each answerer a file.
func TestUnitVectors(t *testing.T) {
	runUnits(t, []string{"FixedPointMathLib", "SafeCastLib", "MathUtils"}, fixedPointUnits)
}

// runUnits is the shared reader loop (a copy lives in curve's tests: the cases package knows no simulator).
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

// answer runs one vector and returns "" when the port answers exactly as the deployed code did.
func answer(fn unitFn, v cases.UnitVector) (msg string) {
	var got map[string]any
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
	if len(want) != len(got) {
		return fmt.Sprintf("want %v, got %v", want, got)
	}
	for k, wv := range want {
		if fmt.Sprint(got[k]) != fmt.Sprint(wv) {
			return fmt.Sprintf("%s: want %v, got %v (all: want %v, got %v)", k, wv, got[k], want, got)
		}
	}
	return ""
}

// rawOut decodes the expected outputs: strings stay strings, booleans booleans, structs nested maps.
func rawOut(out map[string]json.RawMessage) map[string]any {
	m := map[string]any{}
	for k, raw := range out {
		var v any
		if err := json.Unmarshal(raw, &v); err != nil {
			panic(err)
		}
		m[k] = v
	}
	return m
}

// TestUnitFilesAreReadable keeps the reader honest: a unit directory exists for the pinned implementation.
func TestUnitFilesAreReadable(t *testing.T) {
	if _, err := os.Stat(filepath.Join(cases.Dir(), implementation, "unit")); err != nil {
		t.Fatal(err)
	}
}
