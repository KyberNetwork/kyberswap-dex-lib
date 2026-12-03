package supplyindex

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

var supplyUnits = map[string]func(in) out{
	"UniPoolPairSupplyIndex/_toUnderlying": func(m in) out {
		v := ToUnderlying(w(m, "shares"), w(m, "L"))
		return out{"underlying": v.Dec()}
	},
	"UniPoolPairSupplyIndex/_realizedFeeReserve": func(m in) out {
		v := RealizedFeeReserve(w(m, "protocolFeesAccumulated"), w(m, "unrealizedInterestCut"))
		return out{"reserved": v.Dec()}
	},
	"UniPoolPairSupplyIndex/_supplierUnpaidInterest": func(m in) out {
		v := SupplierUnpaidInterest(w(m, "scaledBorrow"), w(m, "M"), w(m, "totalBorrowed"), w(m, "unrealizedInterestCut"),
			w(m, "cutFraction"))
		return out{"supplierUnpaid": v.Dec()}
	},
}

// preambleSupplyUnits answer the eleven functions the swap preamble reaches, inputs by Solidity parameter
// name, outputs by return name without the trailing underscore.
var preambleSupplyUnits = map[string]func(in) out{
	"UniPoolPairSupplyIndex/_reserveValue": func(m in) out {
		basis, fraction := ReserveValue(w(m, "reserveShares"), w(m, "L"), w(m, "dust"), w(m, "fraction"))
		return out{"basis": basis.Dec(), "fraction": fraction.Dec()}
	},
	"UniPoolPairSupplyIndex/_foldReserveInflow": func(m in) out {
		shares, dust, fraction := FoldReserveInflow(w(m, "amount"), w(m, "addedFraction"), w(m, "dust"), w(m, "fraction"),
			w(m, "L"))
		return out{"shares": shares.Dec(), "newDust": dust.Dec(), "newFraction": fraction.Dec()}
	},
	"UniPoolPairSupplyIndex/_foldReserveOutflow": func(m in) out {
		shares, dust, fraction := FoldReserveOutflow(w(m, "amount"), w(m, "reserveShares"), w(m, "dust"), w(m, "fraction"),
			w(m, "L"))
		return out{"shares": shares.Dec(), "newDust": dust.Dec(), "newFraction": fraction.Dec()}
	},
	"UniPoolPairSupplyIndex/_unrepresented": func(m in) out {
		whole, fraction := Unrepresented(w(m, "lentPrincipal"), w(m, "shares"), w(m, "L"))
		return out{"whole": whole.Dec(), "fraction": fraction.Dec()}
	},
	"UniPoolPairSupplyIndex/_accrueSupplyIndex": func(m in) out {
		newL, cut, fraction := AccrueSupplyIndex(w(m, "L"), w(m, "mOld"), w(m, "mNew"), w(m, "scaledBorrow"),
			w(m, "totalSupplyShares"), w(m, "protocolInterestFeePips"), w(m, "cutFraction"))
		return out{"newL": newL.Dec(), "protocolCut": cut.Dec(), "cutFraction": fraction.Dec()}
	},
	"UniPoolPairSupplyIndex/_capLentAccrual": func(m in) out {
		step, credit, fraction := CapLentAccrual(w(m, "step"), w(m, "reserveShares"), w(m, "totalSupplyShares"),
			w(m, "lendBudget"), w(m, "lentTotal"))
		return out{"lentStep": step.Dec(), "reserveCredit": credit.Dec(), "reserveCreditFraction": fraction.Dec()}
	},
	"UniPoolPairSupplyIndex/_aggregateDebt": func(m in) out {
		v := AggregateDebt(w(m, "scaledBorrow"), w(m, "M"))
		return out{"debt": v.Dec()}
	},
	"UniPoolPairSupplyIndex/_bookInterestCut": func(m in) out {
		pot, cut := BookInterestCut(w(m, "protocolFeesAccumulated"), w(m, "unrealizedInterestCut"), w(m, "protocolCut"))
		return out{"pot": pot.Dec(), "cut": cut.Dec()}
	},
	"UniPoolPairSupplyIndex/_survivingInterestCut": func(m in) out {
		v := SurvivingInterestCut(w(m, "unrealizedInterestCut"), w(m, "unpaidBefore"), w(m, "unpaidAfter"))
		return out{"surviving": v.Dec()}
	},
	"UniPoolPairSupplyIndex/_splitInterestCut": func(m in) out {
		surviving, dead := SplitInterestCut(w(m, "unrealizedInterestCut"), w(m, "unpaidBefore"), w(m, "unpaidAfter"))
		return out{"surviving": surviving.Dec(), "dead": dead.Dec()}
	},
	"UniPoolPairSupplyIndex/_lpPricingBasis": func(m in) out {
		v := LpPricingBasis(w(m, "reserveShares"), w(m, "L"), w(m, "reserveDust"), w(m, "dustFraction"))
		return out{"basis": v.Dec()}
	},
}

// TestUnitVectors answers every vector of the unit files of UniPoolPairSupplyIndex: outputs, or the revert's name and data. A
// file needs its answerer; an answerer waits for its file until the library has one, then needs it. The preamble's
// answerers wait as a set: until the first of their unit files lands, then each needs
// its file.
func TestUnitVectors(t *testing.T) {
	root := filepath.Join(cases.Dir(), implementation, "unit", "UniPoolPairSupplyIndex")
	fns := map[string]func(in) out{}
	for stem, fn := range supplyUnits {
		fns[stem] = fn
	}
	var preambleLanded bool
	var preambleStems []string
	for stem := range preambleSupplyUnits {
		preambleStems = append(preambleStems, stem)
		if _, err := os.Stat(filepath.Join(root, strings.TrimPrefix(stem, "UniPoolPairSupplyIndex/")+".json")); err == nil {
			preambleLanded = true
		}
	}
	if preambleLanded {
		for stem, fn := range preambleSupplyUnits {
			fns[stem] = fn
		}
	} else {
		sort.Strings(preambleStems)
		t.Logf("%d preamble answerers wait for their first unit file: %s", len(preambleStems), strings.Join(preambleStems, ", "))
	}
	runUnitFiles(t, []string{"UniPoolPairSupplyIndex"}, fns)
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
