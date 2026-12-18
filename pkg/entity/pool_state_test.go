package entity

import (
	"reflect"
	"slices"
	"testing"
)

// Every Pool field is either state (compared by StateEqual) or metadata (ignored by it).
var (
	poolStateFields = []string{"Exchange", "Type", "SwapFee", "Extra", "StaticExtra", "TotalSupply", "Reserves", "Tokens"}
	poolMetaFields  = []string{"Address", "ReserveUsd", "AmplifiedTvl", "Timestamp", "BlockNumber"}
)

func samplePoolForState() Pool {
	return Pool{
		Address:      "0x0000000000000000000000000000000000000001",
		ReserveUsd:   1000,
		AmplifiedTvl: 2000,
		SwapFee:      0.003,
		Exchange:     "uniswap-v3",
		Type:         "uniswap-v3",
		Timestamp:    1_700_000_000,
		Reserves:     PoolReserves{"100", "200"},
		Tokens: []*PoolToken{
			{Address: "0x00000000000000000000000000000000000000a0", Symbol: "A", Decimals: 18, Swappable: true},
			{Address: "0x00000000000000000000000000000000000000b0", Symbol: "B", Decimals: 6, Swappable: true},
		},
		Extra:       `{"liquidity":"1"}`,
		StaticExtra: `{"poolId":"1"}`,
		TotalSupply: "300",
		BlockNumber: 123,
	}
}

func clonePoolForState(p Pool) Pool {
	p.Reserves = slices.Clone(p.Reserves)
	p.Tokens = ClonePoolTokens(p.Tokens)
	return p
}

// mutateField changes v to a different value of its kind.
func mutateField(t *testing.T, v reflect.Value) {
	t.Helper()
	switch v.Kind() {
	case reflect.String:
		v.SetString(v.String() + "x")
	case reflect.Float32, reflect.Float64:
		v.SetFloat(v.Float() + 1)
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		v.SetInt(v.Int() + 1)
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		v.SetUint(v.Uint() + 1)
	case reflect.Slice:
		v.Set(reflect.Append(v, reflect.New(v.Type().Elem()).Elem()))
	default:
		t.Fatalf("mutateField: unsupported kind %s, extend this test", v.Kind())
	}
}

func TestPoolFieldsClassified(t *testing.T) {
	t.Parallel()
	typ := reflect.TypeOf(Pool{})
	classified := append(slices.Clone(poolStateFields), poolMetaFields...)
	for i := range typ.NumField() {
		if name := typ.Field(i).Name; !slices.Contains(classified, name) {
			t.Errorf("Pool.%s is not classified: add it to StateEqual and poolStateFields, or to poolMetaFields", name)
		}
	}
	if len(classified) != typ.NumField() {
		t.Errorf("classified %d fields, Pool has %d: remove fields that no longer exist", len(classified),
			typ.NumField())
	}
}

func TestPool_StateEqual_FollowsClassification(t *testing.T) {
	t.Parallel()
	base := samplePoolForState()
	for _, name := range append(slices.Clone(poolStateFields), poolMetaFields...) {
		p := clonePoolForState(base)
		mutateField(t, reflect.ValueOf(&p).Elem().FieldByName(name))
		wantEqual := slices.Contains(poolMetaFields, name)
		if got := base.StateEqual(&p); got != wantEqual {
			t.Errorf("changing %s: StateEqual = %v, want %v", name, got, wantEqual)
		}
		if got := p.StateEqual(&base); got != wantEqual {
			t.Errorf("changing %s: StateEqual is not symmetric", name)
		}
	}
}

func TestPool_StateEqual(t *testing.T) {
	t.Parallel()
	base := samplePoolForState()

	t.Run("deep copy", func(t *testing.T) {
		p := clonePoolForState(base)
		if !base.StateEqual(&p) {
			t.Error("a deep copy must be state-equal")
		}
	})
	t.Run("shared tokens", func(t *testing.T) {
		p := base
		if !base.StateEqual(&p) {
			t.Error("a copy sharing token pointers must be state-equal")
		}
	})
	t.Run("token field", func(t *testing.T) {
		for _, mutate := range []func(*PoolToken){
			func(tk *PoolToken) { tk.Address += "x" },
			func(tk *PoolToken) { tk.Decimals++ },
			func(tk *PoolToken) { tk.Swappable = !tk.Swappable },
			func(tk *PoolToken) { tk.Symbol += "x" },
		} {
			p := clonePoolForState(base)
			mutate(p.Tokens[1])
			if base.StateEqual(&p) {
				t.Error("a changed token must not be state-equal")
			}
		}
	})
	t.Run("token order", func(t *testing.T) {
		p := clonePoolForState(base)
		p.Tokens[0], p.Tokens[1] = p.Tokens[1], p.Tokens[0]
		if base.StateEqual(&p) {
			t.Error("reordered tokens must not be state-equal")
		}
	})
	t.Run("nil token", func(t *testing.T) {
		p, q := clonePoolForState(base), clonePoolForState(base)
		p.Tokens[0] = nil
		if p.StateEqual(&q) || q.StateEqual(&p) {
			t.Error("a nil token must not equal a non-nil one")
		}
		q.Tokens[0] = nil
		if !p.StateEqual(&q) {
			t.Error("nil tokens at the same index must be equal")
		}
	})
	t.Run("nil pools", func(t *testing.T) {
		var nilPool *Pool
		if !nilPool.StateEqual(nil) {
			t.Error("nil, nil must be equal")
		}
		if nilPool.StateEqual(&base) || base.StateEqual(nil) {
			t.Error("nil and a pool must not be equal")
		}
		if !base.StateEqual(&base) {
			t.Error("a pool must equal itself")
		}
	})
}
