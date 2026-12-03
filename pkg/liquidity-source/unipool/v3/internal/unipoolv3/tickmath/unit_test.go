package tickmath

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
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

func str(m in, k string) string {
	raw, ok := m[k]
	if !ok {
		panic("missing input " + k)
	}
	var s string
	if err := json.Unmarshal(raw, &s); err != nil {
		panic(fmt.Sprintf("input %s: not a decimal string: %s", k, raw))
	}
	return s
}

func w(m in, k string) *uint256.Int {
	v, err := uint256.FromDecimal(str(m, k))
	if err != nil {
		panic(fmt.Sprintf("input %s: not a uint256: %v", k, err))
	}
	return v
}

// i24 is an int24 input, signed decimal.
func i24(m in, k string) int32 {
	v, err := strconv.ParseInt(str(m, k), 10, 64)
	if err != nil || v < int24Min || v > int24Max {
		panic(fmt.Sprintf("input %s: not an int24: %s", k, m[k]))
	}
	return int32(v)
}

func flag(m in, k string) bool {
	var b bool
	if err := json.Unmarshal(m[k], &b); err != nil {
		panic(fmt.Sprintf("input %s: not a bool: %s", k, m[k]))
	}
	return b
}

// gridIn is a TickGrid input: the packed uint128 in decimal (a user-defined value type is its underlying value), or
// an object of the four fields.
func gridIn(m in, k string) Grid {
	raw, ok := m[k]
	if !ok {
		panic("missing input " + k)
	}
	if len(raw) > 0 && raw[0] == '{' {
		var o in
		if err := json.Unmarshal(raw, &o); err != nil {
			panic(err)
		}
		ln := w(o, "lnBase")
		rs := w(o, "rangeSize")
		if !ln.IsUint64() || !rs.IsUint64() || rs.Uint64() > 0xffff {
			panic("input grid: field out of range")
		}
		return Grid{LnBase: ln.Uint64(), MinTick: i24(o, "minTick"), MaxTick: i24(o, "maxTick"), RangeSize: uint16(rs.Uint64())}
	}
	v := w(m, k)
	if v.BitLen() > 128 {
		panic("input grid: not a uint128: " + v.Dec())
	}
	return Unpack(v)
}

// rounding is a TickMath.Rounding input: its ordinal, Up = 0, Down = 1.
func rounding(m in, k string) bool {
	switch str(m, k) {
	case "0":
		return true
	case "1":
		return false
	}
	panic(fmt.Sprintf("input %s: not a Rounding: %s", k, m[k]))
}

func i(v int32) string { return strconv.FormatInt(int64(v), 10) }

var tickUnits = map[string]func(in) out{
	"TickMath/_minTick":  func(m in) out { return out{"minTick": i(MinTick(gridIn(m, "grid")))} },
	"TickMath/_maxTick":  func(m in) out { return out{"maxTick": i(MaxTick(gridIn(m, "grid")))} },
	"TickMath/_minPrice": func(m in) out { p := MinPrice(gridIn(m, "grid")); return out{"minPrice": p.Dec()} },
	"TickMath/_calcPriceAtTick": func(m in) out {
		p := PriceAtTick(i24(m, "tick"), gridIn(m, "grid"))
		return out{"price": p.Dec()}
	},
	"TickMath/_calcTickAtPrice": func(m in) out {
		return out{"tick": i(TickAtPrice(w(m, "price"), rounding(m, "dir"), gridIn(m, "grid")))}
	},
	"UniPoolPairTicks/_calcTickAtPrice": func(m in) out {
		return out{"tick": i(TickAtPriceAdjusted(w(m, "price"), w(m, "interestMultiplier"), w(m, "yieldAccumulator"),
			flag(m, "roundUp"), gridIn(m, "grid")))}
	},
	"UniPoolPairTicks/_calcTickId": func(m in) out {
		v := w(m, "tickVersion")
		if v.BitLen() > 232 {
			panic("input tickVersion: not a uint232: " + v.Dec())
		}
		id := TickID(i24(m, "tickNumber"), v)
		return out{"tickId": id.Dec()}
	},
	"UniPoolPairUtils/_calcBitmapIndex": func(m in) out {
		return out{"index": strconv.FormatUint(BitmapIndex(i24(m, "tick")), 10)}
	},
	"UniPoolPairUtils/_calcTickFromIndex": func(m in) out {
		// only the index's low 24 bits reach the result (TickFromIndex): its low 64 bits carry them
		return out{"tick": i(TickFromIndex(w(m, "bitmapIndex")[0]))}
	},
}

// tickLibraries are the libraries this package answers; UniPoolPairUtils's other unit files (none yet) belong to
// later groups.
var tickLibraries = []string{"TickMath", "UniPoolPairTicks", "UniPoolPairUtils"}

// TestUnitVectors answers every vector of the unit files of TickMath, UniPoolPairTicks and UniPoolPairUtils:
// outputs, or the revert's name and data. A file needs its answerer; an answerer waits for its file until its library
// has one, then needs it.
func TestUnitVectors(t *testing.T) {
	runUnitFiles(t, tickLibraries, tickUnits)
}

func runUnitFiles(t *testing.T, libs []string, fns map[string]func(in) out) {
	root := filepath.Join(cases.Dir(), implementation, "unit")
	seen := map[string]bool{}
	libHas := map[string]bool{}
	for _, lib := range libs {
		files, err := filepath.Glob(filepath.Join(root, lib, "*.json"))
		if err != nil {
			t.Fatal(err)
		}
		sort.Strings(files)
		for _, path := range files {
			libHas[lib] = true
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
				for k, v := range f.Vectors {
					if msg := answer(fn, v); msg != "" {
						fails++
						if fails <= 10 {
							t.Errorf("vector %d (%s): %s", k, v.Note, msg)
						}
					}
				}
				if fails > 0 {
					t.Errorf("%d of %d vectors differ", fails, len(f.Vectors))
				}
				t.Logf("%d vectors", len(f.Vectors))
			})
		}
	}
	var waiting []string
	for stem := range fns {
		if seen[stem] {
			continue
		}
		if libHas[strings.SplitN(stem, "/", 2)[0]] {
			t.Errorf("%s: answerer without a unit file", stem)
		} else {
			waiting = append(waiting, stem)
		}
	}
	if len(waiting) > 0 {
		sort.Strings(waiting)
		t.Logf("%d answerers wait for their library's first unit file: %s", len(waiting), strings.Join(waiting, ", "))
	}
	if _, err := os.Stat(root); err != nil {
		t.Fatalf("no unit directory: %v", err)
	}
}

func answer(fn func(in) out, v cases.UnitVector) string {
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
	if g, want := canonical(got), canonical(rawOut(v.Out)); g != want {
		return fmt.Sprintf("want %s, got %s", want, g)
	}
	return ""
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

func canonical(v any) string {
	raw, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	return string(raw)
}
