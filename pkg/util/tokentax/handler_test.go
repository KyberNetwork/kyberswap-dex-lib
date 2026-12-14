package tokentax

import (
	"testing"

	"github.com/goccy/go-json"
	"github.com/holiman/uint256"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/big256"
)

func TestNewHandler(t *testing.T) {
	t.Parallel()

	// A pool tracked by an older/removed detection mechanism must keep applying its last known
	// tax until the tracker refreshes it.
	handler := NewHandler(&TaxInfo{ProbeVersion: CurrentProbeVersion, Token: "0xagent", BuyTaxBps: uint256.NewInt(100)})
	assert.Equal(t, "0xagent", handler.TokenAddress)
	assert.Equal(t, uint256.NewInt(100), handler.BuyTaxBps)

	// nil (never tracked, or an ordinary non-taxed pool) yields a no-op handler.
	assert.Equal(t, Handler{}, NewHandler(nil))
}

// deducted and grossedUp are deductTax and grossUpTax into a new integer.
func deducted(amount, tax *uint256.Int) *uint256.Int { return deductTax(new(uint256.Int), amount, tax) }

func grossedUp(net, tax *uint256.Int) (*uint256.Int, bool) {
	var z uint256.Int
	ok := grossUpTax(&z, net, tax)
	return &z, ok
}

// TestGrossUpIsLeast: the gross-up is the least amount that delivers the net after the tax.
func TestGrossUpIsLeast(t *testing.T) {
	t.Parallel()
	for _, bps := range []uint64{1, 100, 300, 3333, 9999} {
		tax := uint256.NewInt(bps)
		for net := uint64(0); net < 3000; net++ {
			gross, ok := grossedUp(uint256.NewInt(net), tax)
			require.True(t, ok)
			assert.GreaterOrEqual(t, deducted(gross, tax).Uint64(), net, "tax %d net %d", bps, net)
			if net > 0 {
				assert.Less(t, deducted(new(uint256.Int).SubUint64(gross, 1), tax).Uint64(), net, "tax %d net %d", bps, net)
			}
		}
	}
}

// TestTaxMathDoesNotWrap: amounts near 2^256 are taxed in full precision, and a gross-up past
// 2^256, or under a 100% tax, fails; the destination may be the input.
func TestTaxMathDoesNotWrap(t *testing.T) {
	t.Parallel()
	huge := new(uint256.Int).Lsh(uint256.NewInt(1), 250)
	tax := uint256.NewInt(100)
	want := new(uint256.Int).Sub(huge, new(uint256.Int).Div(huge, uint256.NewInt(100)))
	assert.Equal(t, want, deducted(huge, tax))
	assert.True(t, deducted(huge, uint256.NewInt(10000)).IsZero())
	inPlace := new(uint256.Int).Set(huge)
	assert.Equal(t, want, deductTax(inPlace, inPlace, tax))

	_, ok := grossedUp(new(uint256.Int).Sub(big256.UMax, uint256.NewInt(7)), tax)
	assert.False(t, ok)
	fits := new(uint256.Int).Lsh(uint256.NewInt(1), 255) // (2^255-1)*10000/9900+1 is below 2^256
	gross, ok := grossedUp(fits, tax)
	require.True(t, ok)
	assert.True(t, deducted(gross, tax).Cmp(fits) >= 0)
	assert.True(t, deducted(new(uint256.Int).SubUint64(gross, 1), tax).Lt(fits))
	inPlace.Set(fits)
	require.True(t, grossUpTax(inPlace, inPlace, tax))
	assert.Equal(t, gross, inPlace)
	_, ok = grossedUp(uint256.NewInt(5), uint256.NewInt(10000))
	assert.False(t, ok)
}

// A rate of 10000 bps or more, as an older record holds for a sell that reverted in the probe, is no
// tax: the side is untaxed, so that it never fails a quote.
func TestFullRateIsUntaxed(t *testing.T) {
	t.Parallel()
	for _, full := range []uint64{10000, 10001} {
		h := NewHandler(&TaxInfo{ProbeVersion: CurrentProbeVersion, Token: "0xa", BuyTaxBps: uint256.NewInt(full), SellTaxBps: uint256.NewInt(9999)})
		assert.True(t, h.HasSellTax("0xa"), "99.99% is a rate")
		assert.False(t, h.HasBuyTax("0xa"), "%d is not", full)
		assert.False(t, h.Taxes("0xb", "0xa"))
	}
}

// SameRates: the same token at the same rates, or both untaxed; the rest of the record aside.
func TestSameRates(t *testing.T) {
	t.Parallel()
	rates := func(token string, buy, sell uint64) *TaxInfo {
		return &TaxInfo{Token: token, BuyTaxBps: uint256.NewInt(buy), SellTaxBps: uint256.NewInt(sell)}
	}
	for name, tc := range map[string]struct {
		a, b *TaxInfo
		same bool
	}{
		"nil and untaxed":            {nil, &TaxInfo{Block: 9}, true},
		"zero rates and nil rates":   {rates("0xa", 0, 0), &TaxInfo{Token: "0xb"}, true},
		"the same, the record aside": {rates("0xa", 1, 2), &TaxInfo{Token: "0xa", BuyTaxBps: uint256.NewInt(1), SellTaxBps: uint256.NewInt(2), NextCheckAt: 5, Block: 7}, true},
		"a nil rate and a zero one":  {&TaxInfo{Token: "0xa", SellTaxBps: uint256.NewInt(2)}, rates("0xa", 0, 2), true},
		"another token":              {rates("0xa", 1, 2), rates("0xb", 1, 2), false},
		"another buy rate":           {rates("0xa", 1, 2), rates("0xa", 3, 2), false},
		"another sell rate":          {rates("0xa", 1, 2), rates("0xa", 1, 3), false},
		"taxed and untaxed":          {rates("0xa", 1, 2), nil, false},
	} {
		assert.Equal(t, tc.same, SameRates(tc.a, tc.b), name)
		assert.Equal(t, tc.same, SameRates(tc.b, tc.a), name)
	}
}

// TaxInfo's stored keys: the detector's for the verdict, short ones for the rest. A record the old
// detector stored (main: checked, taxCheckVersion) reads as its verdict, with no schedule.
func TestTaxInfoJSON(t *testing.T) {
	t.Parallel()
	info := TaxInfo{Token: "0xa", BuyTaxBps: uint256.NewInt(100), SellTaxBps: uint256.NewInt(300), NextCheckAt: 5,
		CheckInterval: 3600, Block: 7, ProbeVersion: CurrentProbeVersion}
	raw, err := json.Marshal(info)
	require.NoError(t, err)
	assert.JSONEq(t, `{"token":"0xa","buyTax":"100","sellTax":"300","nC":5,"cI":3600,"b":7,"pv":2}`, string(raw))
	var back TaxInfo
	require.NoError(t, json.Unmarshal(raw, &back))
	assert.Equal(t, info, back)

	var detector TaxInfo
	require.NoError(t, json.Unmarshal(
		[]byte(`{"token":"0xa","buyTax":"100","sellTax":"300","checked":true,"taxCheckVersion":1}`), &detector))
	assert.Equal(t, TaxInfo{Token: "0xa", BuyTaxBps: uint256.NewInt(100), SellTaxBps: uint256.NewInt(300)}, detector)
}

// An older probe's record (no pv) is priced and kept without its sell rate, which that probe could
// read wrong; its buy rate stands. A Flap fee-sale rate (baseSellTax set) is the token's own.
func TestOlderProbeRecord(t *testing.T) {
	t.Parallel()
	var old TaxInfo
	require.NoError(t, json.Unmarshal([]byte(`{"token":"0xa","buyTax":"100","sellTax":"864","nC":5,"cI":3600,"b":7}`), &old))
	h := NewHandler(&old)
	assert.True(t, h.HasBuyTax("0xa"))
	assert.False(t, h.HasSellTax("0xa"), "an older probe's sell")
	assert.EqualValues(t, 864, old.SellTaxBps.Uint64(), "the record not modified")

	flap := old
	flap.BaseSellTaxBps = uint256.NewInt(0)
	assert.True(t, NewHandler(&flap).HasSellTax("0xa"), "a Flap fee-sale rate stands")

	got := old.current()
	assert.Equal(t, &TaxInfo{Token: "0xa", BuyTaxBps: uint256.NewInt(100), SellTaxBps: uint256.NewInt(0), NextCheckAt: 5,
		CheckInterval: 3600, Block: 7, ProbeVersion: CurrentProbeVersion}, got, "the schedule and block kept")
	assert.EqualValues(t, 864, old.SellTaxBps.Uint64(), "the record not modified")
	assert.Same(t, got, got.current(), "a current record as it is")
	assert.Nil(t, (*TaxInfo)(nil).current())

	now := old
	now.ProbeVersion = CurrentProbeVersion
	assert.True(t, NewHandler(&now).HasSellTax("0xa"), "the current probe's sell")
}
