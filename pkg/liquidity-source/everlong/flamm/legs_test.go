package everlongflamm

import (
	"math/big"
	"testing"

	"github.com/holiman/uint256"
	"github.com/samber/lo"
	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
)

// A pair the curve alone prices (curveOnly): no walk carries a tier label, so the sampler reads each walk's request
// alone, and on the plain path the tracker reads it once for the pair, the buy taking the sale's legs swapped. The
// pool holds and frees 300,000 USDC, under what either path's ladder tops at (the plain path's 16 sizes end at 10
// cbBTC, 989,900 USDC), so the sale's top pays past it, its output owing nothing: it borrows, and is charged a first
// borrow (600,000 test gas). Before, the legs stayed unread on any pair whose output no venue holding a minimum
// position lends, and the same fill was charged the least venue path, a withdrawal (400,000).
func TestACurveOnlySaleIsChargedTheBorrowItMakes(t *testing.T) {
	for name, disable := range map[string]bool{"the sampler": false, "the plain path": true} {
		t.Run(name, func(t *testing.T) {
			w, fp := tierWorld()
			cfg := testConfig()
			cfg.DisableSampler = disable
			curveOnly(w, fp, cfg)
			fp.legs[1][0] = big.NewInt(300_000_000_000) // 300,000 USDC held
			n, pools := listed(t, w, cfg)
			before := len(n.seen())
			p, err := track(t, n, cfg, pools[0])
			require.NoError(t, err)
			reads := lo.Filter(n.seen()[before:], func(c sent, _ int) bool {
				m, _, ok := decode(poolABI, c.data)
				return !c.inner && ok && m.Name == "pairRequest"
			})
			require.Len(t, reads, lo.Ternary(disable, 1, 0), "the sampler reads it, else the tracker once a pair")

			ladders := lo.SliceToMap(extraOf(t, p).Ladders, func(l Ladder) (uint8, Ladder) { return l.In, l })
			require.Len(t, ladders, 2)
			sale, buy := ladders[0], ladders[1]
			require.Equal(t, uint256.NewInt(300_000_000_000), sale.Freed, "the sale frees the USDC held")
			require.Equal(t, owedNone, sale.OwedOut)
			require.Equal(t, uint256.NewInt(3_000_000_000), buy.Freed, "the buy frees the cbBTC held: the legs swapped")
			require.Equal(t, owedNone, buy.OwedIn)

			top := sale.Points[len(sale.Points)-1]
			// past the freed USDC and its slack, 1/freedSlack of it
			require.True(t, top[1].Gt(uint256.NewInt(300_030_000_000)), "the sale's top pays past the freed slack")
			s, err := NewPoolSimulator(pool.FactoryParams{EntityPool: p})
			require.NoError(t, err)
			res, err := calc(t, s, cbBTC, int64(top[0].Uint64()), usdc)
			require.NoError(t, err)
			require.Equal(t, testGas(testHookFamily, 0, 600_000), res.Gas, "a first borrow")
		})
	}
}

// A pool with no market band (FLAMMStore.bandOff: token 1's band zero) answers its request with a band of zero, which
// reads as unread (legsRead). On the sampler's path the sampler read it already, so the tracker sends no read of its
// own, and a node that refuses batches still serves the refresh. Before, the tracker read it again in a batch, which
// such a node refuses, and the refresh failed.
func TestTheSamplersRequestReadOfABandlessPoolIsNotReadAgain(t *testing.T) {
	w, fp := tierWorld()
	cfg := testConfig()
	curveOnly(w, fp, cfg)
	fp.tokens[1].SwapPriceBandWad = 0
	n, pools := listed(t, w, cfg)
	n.refuseBatches = true
	before := len(n.seen())
	p, err := track(t, n, cfg, pools[0])
	require.NoError(t, err, "no batch")
	reads := lo.Filter(n.seen()[before:], func(c sent, _ int) bool {
		m, _, ok := decode(poolABI, c.data)
		return ok && m.Name == "pairRequest"
	})
	require.Len(t, reads, 2, "the sampler's, one a walk, and none of the tracker's")
	require.True(t, lo.EveryBy(reads, func(c sent) bool { return c.inner }), "the sampler's")
	require.Len(t, extraOf(t, p).Ladders, 2)
}
