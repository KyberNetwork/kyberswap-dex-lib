package efficientprop

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

// fillsMeasured are the fills this source's gas is set from, each the first of its pool and its lender in its block,
// through KyberSwap's adapter with the executor keeping one unit of the input: by pool, the figure its class is charged
// (from its own tokens, straight or by way of its own swap, or by its credit route, through a lender with no figure of
// its own or through Venus), least the least any of them cost, and dearest the most any had to be given, before
// refunds.
var fillsMeasured = []struct {
	pool                   string
	charge, least, dearest int64
}{
	{"Ethereum, a stored price", gasCustody, 117_323, 137_676},
	{"Ethereum, a stored price, all the pool holds of the output", gasCustody, 112_523, 120_123},
	{"Ethereum, a price print", gasCustody, 127_976, 162_635},
	{"Ethereum, credit mode 2", gasCustody, 140_958, 190_498},
	{"BNB Chain, credit mode 2", gasCustody, 131_418, 190_254},
	{"Ethereum, one safety hook", gasCustody, 295_458, 401_807},
	{"Ethereum, three safety hooks", gasCustody, 341_716, 532_931},
	{"Ethereum, a fork's pool and the live one, its own tokens by its own swap", gasOwnRoute, 276_367, 314_335},
	{"Ethereum, the same two, all the pool holds of the output", gasOwnRoute, 286_885, 380_041},
	{"BNB Chain, its own tokens by its own swap", gasOwnRoute, 239_280, 248_647},
	{"BNB Chain, the same, no cap a swap and no proxy token", gasOwnRoute, 232_581, 236_219},
	{"BNB Chain, the same, all the pool holds of the output, Venus read", gasOwnRoute, 1_220_404, 1_228_021},
	{"Ethereum, Morpho Blue", gasRoute, 498_340, 675_820},
	{"Ethereum, Morpho Blue, no debt, all the collateral taken back", gasRoute, 444_972, 462_172},
	{"Ethereum, Morpho Blue, the same, the lender paying the taker", gasRoute, 443_192, 455_592},
	{"Ethereum, Morpho Blue, three safety hooks", gasRoute, 608_418, 845_730},
	{"BNB Chain, Venus", gasVenus, 1_355_579, 2_315_263},
}

// A fill is charged under the least any of its class cost, by 2 % at most but through Venus, so no charge stands above
// what a route pays for its first fill of a pool in a block, and the limit a listing that may route carries is over
// what the dearest fill had to be given: a later change of either, or a fill measured outside them, fails here.
func TestTheChargesAndTheLimitHoldEveryFillMeasured(t *testing.T) {
	least := map[int64]int64{}
	for _, m := range fillsMeasured {
		assert.LessOrEqual(t, m.charge, m.least, "%s: the charge is above its least fill", m.pool)
		assert.GreaterOrEqual(t, gasLimitRoute, m.dearest, "%s: the limit is under its dearest fill", m.pool)
		if v, ok := least[m.charge]; !ok || m.least < v {
			least[m.charge] = m.least
		}
	}
	assert.GreaterOrEqual(t, gasCustody, least[gasCustody]*98/100, "far under the least fill from a pool's own tokens")
	assert.GreaterOrEqual(t, gasOwnRoute, least[gasOwnRoute]*98/100, "far under the least fill of them by the pool's swap")
	assert.GreaterOrEqual(t, gasRoute, least[gasRoute]*98/100, "far under the least fill through any other lender")
}
