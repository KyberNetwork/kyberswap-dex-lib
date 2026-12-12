package tokentax

import (
	"testing"
	"time"

	"github.com/KyberNetwork/blockchain-toolkit/time/durationjson"
	"github.com/goccy/go-json"
	"github.com/holiman/uint256"
	"github.com/samber/lo"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
)

func taxed(buy, sell uint64) *TaxInfo {
	return &TaxInfo{Token: "0xagent", BuyTaxBps: uint256.NewInt(buy), SellTaxBps: uint256.NewInt(sell)}
}

func scheduled(info *TaxInfo, at, interval int64) *TaxInfo {
	c := *info
	c.NextCheckAt, c.CheckInterval = at, interval
	return &c
}

func TestPlan(t *testing.T) {
	t.Parallel()
	const now = 1_000_000
	untaxed := &TaxInfo{}
	for name, tc := range map[string]struct {
		stored *TaxInfo
		probe  bool
	}{
		"never probed":                      {nil, true},
		"not due":                           {scheduled(untaxed, now+1, 3600), false},
		"a stale read's mark alone":         {&TaxInfo{Block: 110}, true},
		"due":                               {scheduled(untaxed, now, 3600), true},
		"taxed, stored before the schedule": {scheduled(taxed(1, 1), 0, 0), true},
	} {
		keep, probe := plan(tc.stored, now, "0xpool", Config{})
		assert.Equal(t, tc.probe, probe, name)
		assert.Same(t, tc.stored, keep, name)
	}

	for name, stored := range map[string]*TaxInfo{
		"untaxed":   scheduled(untaxed, 0, 0),
		"0/0 token": scheduled(taxed(0, 0), 0, 0),
	} {
		keep, probe := plan(stored, now, "0xpool", Config{})
		assert.False(t, probe, "%s, stored before the schedule, is not probed at once", name)
		assert.NotZero(t, keep.NextCheckAt, name)
	}

	t.Run("untaxed, stored before the schedule: first check spread over a day", func(t *testing.T) {
		stored := scheduled(untaxed, 0, 0)
		seen := map[int64]bool{}
		for _, pool := range []string{"0xa", "0xb", "0xc", "0xd"} {
			keep, probe := plan(stored, now, pool, Config{})
			assert.False(t, probe)
			assert.GreaterOrEqual(t, keep.NextCheckAt, int64(now))
			assert.Less(t, keep.NextCheckAt, now+MaxCheckInterval)
			assert.Equal(t, MaxCheckInterval, keep.CheckInterval)
			seen[keep.NextCheckAt] = true
			again, _ := plan(stored, now, pool, Config{})
			assert.Equal(t, keep, again, "the same pool gets the same time")
		}
		assert.Len(t, seen, 4)
		assert.Zero(t, stored.NextCheckAt)
	})
}

func TestUpdate(t *testing.T) {
	t.Parallel()
	const now = 1_000_000
	untaxed := &TaxInfo{}
	for name, tc := range map[string]struct {
		stored, answer, want *TaxInfo
	}{
		"first answer":                           {nil, taxed(100, 200), scheduled(taxed(100, 200), now+3600, 3600)},
		"first answer untaxed":                   {nil, untaxed, scheduled(untaxed, now+3600, 3600)},
		"a 0/0 token is untaxed":                 {nil, taxed(0, 0), scheduled(untaxed, now+3600, 3600)},
		"same taxed answer doubles":              {scheduled(taxed(100, 200), now, 3600), taxed(100, 200), scheduled(taxed(100, 200), now+7200, 7200)},
		"same taxed answer stops at the cap":     {scheduled(taxed(100, 200), now, 57600), taxed(100, 200), scheduled(taxed(100, 200), now+86400, 86400)},
		"same rates of another token restarts":   {scheduled(&TaxInfo{Token: "0xother", BuyTaxBps: uint256.NewInt(100), SellTaxBps: uint256.NewInt(200)}, now, 86400), taxed(100, 200), scheduled(taxed(100, 200), now+3600, 3600)},
		"same untaxed answer doubles":            {scheduled(untaxed, now, 7200), taxed(0, 0), scheduled(untaxed, now+14400, 14400)},
		"doubling stops at the cap":              {scheduled(untaxed, now, 57600), untaxed, scheduled(untaxed, now+86400, 86400)},
		"at the cap stays":                       {scheduled(untaxed, now, 86400), untaxed, scheduled(untaxed, now+86400, 86400)},
		"rates changed restarts":                 {scheduled(taxed(100, 200), now, 86400), taxed(100, 300), scheduled(taxed(100, 300), now+3600, 3600)},
		"tax switched on restarts":               {scheduled(untaxed, now, 86400), taxed(0, 500), scheduled(taxed(0, 500), now+3600, 3600)},
		"tax switched off restarts":              {scheduled(taxed(1, 1), now, 86400), untaxed, scheduled(untaxed, now+3600, 3600)},
		"untaxed after a soon miss: the minimum": {scheduled(&TaxInfo{}, now, SoonCheckInterval), untaxed, scheduled(untaxed, now+3600, 3600)},
		"stored before schedule, untaxed":        {scheduled(untaxed, 0, 0), untaxed, scheduled(untaxed, now+3600, 3600)},
		"stored before schedule, taxed":          {scheduled(taxed(5, 5), 0, 0), taxed(5, 5), scheduled(taxed(5, 5), now+3600, 3600)},
	} {
		var before TaxInfo
		if tc.stored != nil {
			before = *tc.stored
		}
		assert.Equal(t, tc.want, update(tc.stored, tc.answer, now, Config{}), name)
		if tc.stored != nil {
			assert.Equal(t, before, *tc.stored, "%s: stored not modified", name)
		}
	}
}

func TestMissed(t *testing.T) {
	t.Parallel()
	const now = 1_000_000
	for name, tc := range map[string]struct {
		stored *TaxInfo
		miss   missReason
		want   *TaxInfo
	}{
		"transient, nothing known: an hour": {nil, missTransient, scheduled(&TaxInfo{}, now+3600, 3600)},
		"transient again backs off": {scheduled(&TaxInfo{}, now, 3600), missTransient,
			scheduled(&TaxInfo{}, now+7200, 7200)},
		"transient keeps known rates and backs off": {scheduled(taxed(100, 200), now, 3600),
			missTransient, scheduled(taxed(100, 200), now+7200, 7200)},
		"soon for a taxed pool backs off as any": {scheduled(taxed(100, 200), now, 2400), missSoon,
			scheduled(taxed(100, 200), now+4800, 4800)},
		"soon for a taxed pool never scheduled (the detector's): a minute": {
			taxed(100, 200), missSoon, scheduled(taxed(100, 200), now+60, 60)},
		"soon, nothing known: a minute": {nil, missSoon, scheduled(&TaxInfo{}, now+60, 60)},
		"soon again backs off":          {scheduled(&TaxInfo{}, now, 60), missSoon, scheduled(&TaxInfo{}, now+120, 120)},
		"a spread untaxed record missed keeps its day": {scheduled(&TaxInfo{}, now, 86400), missTransient,
			scheduled(&TaxInfo{}, now+86400, 86400)},
		"soon backs off to the cap": {scheduled(&TaxInfo{}, now, 57600), missSoon,
			scheduled(&TaxInfo{}, now+86400, 86400)},
	} {
		var before TaxInfo
		if tc.stored != nil {
			before = *tc.stored
		}
		assert.Equal(t, tc.want, missed(tc.stored, tc.miss, now, Config{}), name)
		if tc.stored != nil {
			assert.Equal(t, before, *tc.stored, "%s: stored not modified", name)
		}
	}
}

func TestConfig(t *testing.T) {
	t.Parallel()
	const now = 1_000_000
	cfg := Config{MinInterval: durationjson.Duration{Duration: 10 * time.Minute},
		MaxInterval: durationjson.Duration{Duration: 2 * time.Hour}}
	assert.Equal(t, scheduled(&TaxInfo{}, now+600, 600), update(nil, &TaxInfo{}, now, cfg))
	assert.Equal(t, scheduled(&TaxInfo{}, now+600, 600), missed(nil, missTransient, now, cfg))
	assert.Equal(t, scheduled(&TaxInfo{}, now+7200, 7200),
		update(scheduled(&TaxInfo{}, now, 4800), &TaxInfo{}, now, cfg), "capped")

	d := func(v time.Duration) durationjson.Duration { return durationjson.Duration{Duration: v} }
	for name, c := range map[string]Config{
		"zero":          {},
		"negative":      {MinInterval: d(-time.Hour), MaxInterval: d(-time.Hour)},
		"max below min": {MinInterval: d(2 * time.Hour), MaxInterval: d(time.Hour)},
		"only a min":    {MinInterval: d(30 * time.Minute)},
	} {
		lo, hi := c.bounds()
		assert.Positive(t, lo, name)
		assert.GreaterOrEqual(t, hi, lo, name)
	}
	lo, hi := Config{}.bounds()
	assert.Equal(t, [2]int64{MinCheckInterval, MaxCheckInterval}, [2]int64{lo, hi})
}

func TestMoreSevere(t *testing.T) {
	t.Parallel()
	assert.True(t, moreSevere(taxed(0, 10000), taxed(500, 500)), "a sell that reverts beats any rate")
	assert.True(t, moreSevere(taxed(600, 0), taxed(500, 500)), "the higher rate wins")
	assert.True(t, moreSevere(taxed(100, 500), taxed(500, 100)), "a tie on the higher rate goes to the sell")
	assert.False(t, moreSevere(taxed(100, 100), taxed(100, 100)))
	assert.True(t, moreSevere(taxed(1, 0), &TaxInfo{}))
}

// The intervals come from a dex's properties, decoded through JSON: durations as strings.
func TestConfigFromProperties(t *testing.T) {
	t.Parallel()
	var cfg struct {
		TokenTax Config `json:"tokenTax"`
	}
	raw := []byte(`{"tokenTax":{"enabled":true,"minInterval":"30m","maxInterval":"12h",` +
		`"quoteSource":"0x000000000004444c5dc75cB358380D2e3dE08A90","probeOrigin":"0x00000000000000000000000000000000000000f1",` +
		`"probeGas":50000000}}`)
	require.NoError(t, json.Unmarshal(raw, &cfg))
	lo, hi := cfg.TokenTax.bounds()
	assert.Equal(t, [2]int64{1800, 43200}, [2]int64{lo, hi})
	assert.True(t, cfg.TokenTax.On(false))
	assert.Equal(t, "0x000000000004444c5dc75cB358380D2e3dE08A90", cfg.TokenTax.QuoteSource)
	assert.Equal(t, "0x00000000000000000000000000000000000000f1", cfg.TokenTax.ProbeOrigin)
	assert.EqualValues(t, 50_000_000, cfg.TokenTax.ProbeGas)
	assert.NoError(t, cfg.TokenTax.Validate())
}

// A dex's properties (pool.PropertiesToStruct, keys lower-cased): unset is the dex's default, and
// setting only the intervals leaves it; an explicit false turns tracking off.
func TestConfigFromPoolProperties(t *testing.T) {
	t.Parallel()
	type dexConfig struct {
		TokenTax Config `json:"tokenTax" mapstructure:"tokenTax"`
	}
	var cfg dexConfig
	require.NoError(t, pool.PropertiesToStruct(map[string]any{"dexid": "x"}, &cfg))
	assert.True(t, cfg.TokenTax.On(true), "unset: the dex's default")
	assert.False(t, cfg.TokenTax.On(false), "unset: the dex's default")

	cfg = dexConfig{}
	require.NoError(t, pool.PropertiesToStruct(map[string]any{
		"tokentax": map[string]any{"mininterval": "30m", "maxinterval": "12h"}}, &cfg))
	assert.True(t, cfg.TokenTax.On(true), "only the intervals set: still on")

	cfg = dexConfig{}
	require.NoError(t, pool.PropertiesToStruct(map[string]any{
		"tokentax": map[string]any{"enabled": false, "mininterval": "30m", "maxinterval": "12h"}}, &cfg))
	assert.False(t, cfg.TokenTax.On(true))
	assert.Equal(t, 30*time.Minute, cfg.TokenTax.MinInterval.Duration)
	assert.Equal(t, 12*time.Hour, cfg.TokenTax.MaxInterval.Duration)

	cfg = dexConfig{}
	require.NoError(t, pool.PropertiesToStruct(map[string]any{"tokentax": map[string]any{
		"quotesource": "0x000000000004444c5dc75cB358380D2e3dE08A90", "probeorigin": "0x00000000000000000000000000000000000000f1",
		"probegas": 50000000}}, &cfg))
	assert.Equal(t, "0x000000000004444c5dc75cB358380D2e3dE08A90", cfg.TokenTax.QuoteSource)
	assert.Equal(t, "0x00000000000000000000000000000000000000f1", cfg.TokenTax.ProbeOrigin)
	assert.EqualValues(t, 50_000_000, cfg.TokenTax.ProbeGas)
}

func TestConfigValidate(t *testing.T) {
	t.Parallel()
	assert.NoError(t, Config{}.Validate(), "no quote source")
	assert.NoError(t, Config{QuoteSource: "0x498581fF718922c3f8e6A244956aF099B2652b2b"}.Validate())
	assert.Error(t, Config{QuoteSource: "0x498581fF718922c3f8e6A244956aF099B2652b2"}.Validate(), "a digit short")
	assert.Error(t, Config{QuoteSource: "poolmanager"}.Validate())
	assert.NoError(t, Config{ProbeOrigin: "0x00000000000000000000000000000000000000f1"}.Validate())
	assert.Error(t, Config{ProbeOrigin: "wallet"}.Validate())
}

// moreSevere is an order: the higher of the two rates, then the sell rate, then the buy rate, so the
// tokens' order never decides which is kept.
func TestMoreSevere_TokensOrderNeverDecides(t *testing.T) {
	t.Parallel()
	sellBan, bothBanned := taxed(0, 10000), taxed(10000, 10000)
	assert.True(t, moreSevere(bothBanned, sellBan))
	assert.False(t, moreSevere(sellBan, bothBanned))
	assert.True(t, moreSevere(taxed(100, 900), taxed(900, 100)), "the same highest rate: the higher sell")
	assert.False(t, moreSevere(taxed(300, 300), taxed(300, 300)), "the same: neither")
}

// An app sets a property from an environment variable as a string: the flag and the gas read from one
// as from a bool and a number, and an empty one is unset.
func TestConfigFromStrings(t *testing.T) {
	t.Parallel()
	var cfg struct {
		TokenTax Config `json:"tokenTax"`
	}
	require.NoError(t, pool.PropertiesToStruct(map[string]any{"tokentax": map[string]any{"enabled": "false",
		"probegas": "50000000", "mininterval": "30m", "maxinterval": "12h", "quotesource": "", "probeorigin": ""}}, &cfg))
	assert.Equal(t, Config{Enabled: lo.ToPtr(false), ProbeGas: 50_000_000,
		MinInterval: durationjson.Duration{Duration: 30 * time.Minute},
		MaxInterval: durationjson.Duration{Duration: 12 * time.Hour}}, cfg.TokenTax)
	assert.NoError(t, cfg.TokenTax.Validate())

	for raw, want := range map[string]Config{
		`{"enabled":true,"probeGas":5000000}`: {Enabled: lo.ToPtr(true), ProbeGas: 5_000_000},
		`{"enabled":"true"}`:                  {Enabled: lo.ToPtr(true)},
		`{"enabled":"","probeGas":""}`:        {},
		`{"enabled":null,"probeGas":null}`:    {},
		`{}`:                                  {},
	} {
		var got Config
		require.NoError(t, json.Unmarshal([]byte(raw), &got), raw)
		assert.Equal(t, want, got, raw)
	}
	for _, raw := range []string{`{"enabled":"yes"}`, `{"probeGas":"5M"}`, `{"probeGas":-1}`, `{"enabled":[]}`} {
		var got Config
		assert.Error(t, json.Unmarshal([]byte(raw), &got), raw)
	}
}
