package efficientprop

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

// fillsMeasured are the fills this source's gas is set from, each the first of its pool and its lender in its block,
// through KyberSwap's adapter with the executor keeping one unit of the input: by pool, least the least any of them
// cost, and dearest the most any had to be given, before refunds. A pool's own tokens fill it, or its credit route,
// which draws on its lender.
var fillsMeasured = []struct {
	pool           string
	routed         bool
	least, dearest int64
}{
	{"Ethereum, a stored price", false, 117_323, 137_676},
	{"Ethereum, a stored price, all the pool holds of the output", false, 112_523, 120_123},
	{"Ethereum, a price print", false, 127_976, 162_635},
	{"Ethereum, credit mode 2", false, 140_958, 190_498},
	{"BNB Chain, credit mode 2", false, 131_418, 190_254},
	{"Ethereum, one safety hook", false, 295_458, 401_807},
	{"Ethereum, three safety hooks", false, 341_716, 532_931},
	{"Ethereum, Morpho Blue", true, 498_340, 675_820},
	{"Ethereum, Morpho Blue, no debt, all the collateral taken back", true, 444_972, 462_172},
	{"Ethereum, Morpho Blue, the same, the lender paying the taker", true, 443_192, 455_592},
	{"Ethereum, Morpho Blue, three safety hooks", true, 608_418, 845_730},
	{"BNB Chain, Venus", true, 1_355_579, 2_315_263},
}

// A fill is charged under the least any of its class cost, by 2 % at most, so no charge stands above what a route pays
// for its first fill of a pool in a block, and the limit a listing that may route carries is over what the dearest fill
// had to be given: a later change of either, or a fill measured outside them, fails here.
func TestTheChargesAndTheLimitHoldEveryFillMeasured(t *testing.T) {
	least := map[bool]int64{}
	for _, m := range fillsMeasured {
		charge := gasCustody
		if m.routed {
			charge = gasRoute
		}
		assert.LessOrEqual(t, charge, m.least, "%s: the charge is above its least fill", m.pool)
		assert.GreaterOrEqual(t, gasLimitRoute, m.dearest, "%s: the limit is under its dearest fill", m.pool)
		if v, ok := least[m.routed]; !ok || m.least < v {
			least[m.routed] = m.least
		}
	}
	assert.GreaterOrEqual(t, gasCustody, least[false]*98/100, "far under the least fill from a pool's own tokens")
	assert.GreaterOrEqual(t, gasRoute, least[true]*98/100, "far under the least fill through a lender")
}
