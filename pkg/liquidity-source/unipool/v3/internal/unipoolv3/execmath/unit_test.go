package execmath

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

var execUnits = map[string]func(in) out{
	"UniPoolPairExecMath/_normalize": func(m in) out {
		v := Normalize(w(m, "shares"), w(m, "entryFactor"))
		return out{"normShares": v.Dec()}
	},
	"UniPoolPairExecMath/_bucketResting": func(m in) out {
		v := BucketResting(w(m, "normShares"), w(m, "remainingFactor"))
		return out{"resting": v.Dec()}
	},
	"UniPoolPairExecMath/_applyFill": func(m in) out {
		f, full := ApplyFill(w(m, "remainingFactor"), w(m, "resting"), w(m, "consume"))
		return out{"newRemainingFactor": f.Dec(), "fullyConsumed": full}
	},
	"UniPoolPairExecMath/_residualKeep": func(m in) out {
		v := ResidualKeep(w(m, "floorFactor"), w(m, "remainingFactor"), w(m, "resting"))
		return out{"keep": v.Dec()}
	},
}

// TestUnitVectors answers every vector of the unit files of UniPoolPairExecMath: outputs, or the revert's name and data. A
// file needs its answerer; an answerer waits for its file until the library has one, then needs it.
func TestUnitVectors(t *testing.T) {
	runUnitFiles(t, []string{"UniPoolPairExecMath"}, execUnits)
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
