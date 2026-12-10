package tokentax

import (
	"testing"

	"github.com/holiman/uint256"
	"github.com/stretchr/testify/assert"
)

func TestNewHandler(t *testing.T) {
	t.Parallel()

	// A pool tracked by an older/removed detection mechanism must keep applying its last known
	// tax until the tracker refreshes it.
	handler := NewHandler(&TaxInfo{Token: "0xagent", BuyTaxBps: uint256.NewInt(100), Checked: true})
	assert.Equal(t, "0xagent", handler.TokenAddress)
	assert.Equal(t, uint256.NewInt(100), handler.BuyTaxBps)

	// nil (never tracked, or an ordinary non-taxed pool) yields a no-op handler.
	assert.Equal(t, Handler{}, NewHandler(nil))
}

// TestGrossUpIsLeast: the gross-up is the least amount that delivers the net after the tax.
func TestGrossUpIsLeast(t *testing.T) {
	t.Parallel()
	for _, bps := range []uint64{1, 100, 300, 3333, 9999} {
		tax := uint256.NewInt(bps)
		for net := uint64(0); net < 3000; net++ {
			gross := grossUpTax(uint256.NewInt(net), tax)
			assert.GreaterOrEqual(t, deductTax(gross, tax).Uint64(), net, "tax %d net %d", bps, net)
			if net > 0 {
				assert.Less(t, deductTax(new(uint256.Int).SubUint64(gross, 1), tax).Uint64(), net, "tax %d net %d", bps, net)
			}
		}
	}
}

// TestTaxMathDoesNotWrap: amounts near 2^256 are taxed in full precision, and a gross-up past
// 2^256, or under a 100% tax, is MaxUint256.
func TestTaxMathDoesNotWrap(t *testing.T) {
	t.Parallel()
	huge := new(uint256.Int).Lsh(uint256.NewInt(1), 250)
	tax := uint256.NewInt(100)
	want := new(uint256.Int).Sub(huge, new(uint256.Int).Div(huge, uint256.NewInt(100)))
	assert.Equal(t, want, deductTax(huge, tax))
	assert.True(t, deductTax(huge, uint256.NewInt(10000)).IsZero())

	max := new(uint256.Int).SetAllOne()
	assert.Equal(t, max, grossUpTax(new(uint256.Int).Sub(max, uint256.NewInt(7)), tax))
	fits := new(uint256.Int).Lsh(uint256.NewInt(1), 255) // (2^255-1)*10000/9900+1 is below 2^256
	gross := grossUpTax(fits, tax)
	assert.False(t, gross.Eq(max))
	assert.True(t, deductTax(gross, tax).Cmp(fits) >= 0)
	assert.True(t, deductTax(new(uint256.Int).SubUint64(gross, 1), tax).Lt(fits))
	assert.Equal(t, max, grossUpTax(uint256.NewInt(5), uint256.NewInt(10000)))
}

func TestBlocked(t *testing.T) {
	t.Parallel()
	h := Handler{TokenAddress: "0xa", BuyTaxBps: uint256.NewInt(10000), SellTaxBps: uint256.NewInt(9999)}
	assert.False(t, h.Blocked("0xa", "0xb"), "selling at 99.99% is possible")
	assert.True(t, h.Blocked("0xb", "0xa"), "buying at 100% is not")
	assert.False(t, h.Blocked("0xb", "0xc"))
	assert.False(t, Handler{}.Blocked("0xa", "0xb"))
}
