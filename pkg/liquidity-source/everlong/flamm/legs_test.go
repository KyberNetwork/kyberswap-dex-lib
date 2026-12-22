package everlongflamm

import (
	"context"
	"math/big"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/holiman/uint256"
	"github.com/samber/lo"
	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/bignumber"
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

// A pool with no market band (FLAMMStore.bandOff: token 1's band zero) answers its request with a band of zero and
// valid legs. On both the sampler path (including on a node that refuses batches) and the plain path, the legs are
// retained so Freed, OwedOut, and borrowing gas are charged accurately, and the sampler's request read is not repeated.
func TestTheSamplersRequestReadOfABandlessPoolIsNotReadAgain(t *testing.T) {
	for name, disable := range map[string]bool{"the sampler": false, "the plain path": true} {
		t.Run(name, func(t *testing.T) {
			w, fp := tierWorld()
			cfg := testConfig()
			cfg.DisableSampler = disable
			curveOnly(w, fp, cfg)
			fp.tokens[1].SwapPriceBandWad = 0
			fp.legs[1][0] = big.NewInt(300_000_000_000) // 300,000 USDC held; top sale borrows past custody
			n, pools := listed(t, w, cfg)
			if !disable {
				n.refuseBatches = true
			}
			before := len(n.seen())
			p, err := track(t, n, cfg, pools[0])
			require.NoError(t, err)
			reads := lo.Filter(n.seen()[before:], func(c sent, _ int) bool {
				m, _, ok := decode(poolABI, c.data)
				return ok && m.Name == "pairRequest"
			})
			if !disable {
				require.Len(t, reads, 2, "the sampler's, one a walk, and none of the tracker's")
				require.True(t, lo.EveryBy(reads, func(c sent) bool { return c.inner }), "the sampler's")
			} else {
				outer := lo.Filter(reads, func(c sent, _ int) bool { return !c.inner })
				require.Len(t, outer, 1, "the plain path reads pairRequest once a pair")
			}

			require.Len(t, extraOf(t, p).Ladders, 2, "one ladder a direction, none twice")
			ladders := lo.SliceToMap(extraOf(t, p).Ladders, func(l Ladder) (uint8, Ladder) { return l.In, l })
			require.Len(t, ladders, 2)
			sale, buy := ladders[0], ladders[1]
			require.Equal(t, uint256.NewInt(300_000_000_000), sale.Freed, "the sale frees the USDC held")
			require.Equal(t, owedNone, sale.OwedOut)
			require.Equal(t, uint256.NewInt(3_000_000_000), buy.Freed, "the buy frees the cbBTC held: the legs swapped")
			require.Equal(t, owedNone, buy.OwedIn)

			top := sale.Points[len(sale.Points)-1]
			require.True(t, top[1].Gt(uint256.NewInt(300_030_000_000)), "the sale's top pays past the freed slack")
			s, err := NewPoolSimulator(pool.FactoryParams{EntityPool: p})
			require.NoError(t, err)
			res, err := calc(t, s, cbBTC, int64(top[0].Uint64()), usdc)
			require.NoError(t, err)
			require.Equal(t, testGas(testHookFamily, 0, 600_000), res.Gas, "borrowing sale charged first-borrow gas")
		})
	}
}

// A band-off pool whose output a held-repay venue (Lista Moolah on BSC) lends must keep the sampler's legs without
// sending an outer batch (succeeding on a no-batch node) and publish the guarded sale ladder with Freed, OwedOut, and
// borrowing gas populated (both sampler and plain paths).
func TestABandlessPoolWithHeldRepayVenuePublishesGuardedSale(t *testing.T) {
	for _, tc := range []struct {
		name          string
		disable       bool
		refuseBatches bool
		wantOuter     int
	}{
		{name: "sampler on no-batch node", disable: false, refuseBatches: true, wantOuter: 0},
		{name: "sampler on batch-capable node", disable: false, refuseBatches: false, wantOuter: 0},
		{name: "plain path", disable: true, refuseBatches: false, wantOuter: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w, fp, cfg := listaWorld()
			cfg.DisableSampler = tc.disable
			curveOnly(w, fp, cfg)
			// Widen the sale cap past the 16-seed plain path's 6.31e9 seed so both sampler and plain path land past E.
			saleQ, buyQ := oracle(1_000, 1, 100, 1_000_000_000), oracle(1, 1_000, 100, 100_000_000_000)
			fp.quote = func(from common.Address, i, j int, a *big.Int) (*big.Int, *big.Int, bool) {
				switch {
				case from != defaultTaker:
					return nil, nil, false
				case i == 0 && a.Cmp(big.NewInt(10_000_000_000)) <= 0:
					return saleQ(from, i, j, a)
				case i == 1:
					return buyQ(from, i, j, bignumber.Min(a, big.NewInt(1_000_000_000_000)))
				}
				return nil, nil, false
			}
			fp.tokens[1].SwapPriceBandWad = 0
			n, pools := listed(t, w, cfg)
			n.refuseBatches = tc.refuseBatches
			before := len(n.seen())
			p, err := track(t, n, cfg, pools[0])
			require.NoError(t, err)
			outerReads := lo.Filter(n.seen()[before:], func(c sent, _ int) bool {
				m, _, ok := decode(poolABI, c.data)
				return !c.inner && ok && m.Name == "pairRequest"
			})
			require.Len(t, outerReads, tc.wantOuter)

			ladders := lo.SliceToMap(extraOf(t, p).Ladders, func(l Ladder) (uint8, Ladder) { return l.In, l })
			sale, hasSale := ladders[0]
			_, hasBuy := ladders[1]
			require.True(t, hasSale, "sale direction must stay published on band-off held-repay pool")
			require.True(t, hasBuy, "buy direction published")
			require.Equal(t, uint256.NewInt(1_500_000_000_000), sale.Freed, "held 1M + posted 500k USDC")
			require.Equal(t, owedNone, sale.OwedOut)
			// Every point of the guarded high piece pays at least E = 1.5M + 1.01M = 2.51M USDC and borrows.
			require.False(t, sale.Points[0][1].Lt(uint256.NewInt(2_510_000_000_000)))
			top := sale.Points[len(sale.Points)-1]
			s, err := NewPoolSimulator(pool.FactoryParams{EntityPool: p})
			require.NoError(t, err)
			res, err := calc(t, s, cbBTC, int64(top[0].Uint64()), usdc)
			require.NoError(t, err)
			require.Equal(t, testGas(testHookFamily, 3, 600_000), res.Gas, "borrowing sale charged first-borrow gas")
		})
	}
}

// A truncated sampler walk did not run FlammSampler._legs, so walksOf must not mark it bySampler and readHeldLegs
// must issue the pairRequest call (both band-on and band-off).
func TestATruncatedSamplerWalkReadsPairRequest(t *testing.T) {
	for name, band := range map[string]uint64{"band-on": 80_000_000_000_000_000, "band-off": 0} {
		t.Run(name, func(t *testing.T) {
			w, fp := tierWorld()
			cfg := testConfig()
			curveOnly(w, fp, cfg)
			fp.tokens[1].SwapPriceBandWad = band
			fp.legs[1][0] = big.NewInt(300_000_000_000)
			n, pools := listed(t, w, cfg)
			tr := NewPoolTracker(cfg, n.client())
			poolAddr := pools[0].Address

			ans := &sampleAnswer{
				Walks: []sampleWalk{
					{
						Truncated: true,
						BandWad:   0,
						Probes: []sampleProbe{
							{
								Ask:     big.NewInt(100_000_000),
								Used:    big.NewInt(100_000_000),
								Out:     big.NewInt(9_899_000_000),
								FeeWad:  big.NewInt(1e15),
								GasUsed: big.NewInt(100_000),
								Status:  big.NewInt(1), // statusPriced
							},
						},
					},
				},
			}
			walks, err := tr.walksOf(poolAddr, 1_000_000, 1_000_000, ans)
			require.NoError(t, err)
			require.Len(t, walks, 1)
			require.False(t, walks[0].bySampler, "truncated walk did not run _legs")
			require.False(t, legsRead(walks[0].words))

			st := &poolState{
				block: big.NewInt(1),
				tokens: []tokenConfigResult{
					{Config: tokenConfig{Token: common.HexToAddress(cbBTC), Decimals: 8}},
					{Config: tokenConfig{Token: common.HexToAddress(usdc), Decimals: 6}},
				},
			}
			dirs := []direction{{in: 0, out: 1}}
			before := len(n.seen())
			held, err := tr.readHeldLegs(context.Background(), poolAddr, st, dirs, walks, nil)
			require.NoError(t, err)
			reads := len(n.seen()) - before
			require.Equal(t, 1, reads, "readHeldLegs must read pairRequest for a truncated walk")
			require.True(t, legsRead(held[0]), "legs read must succeed even when band==0")
			require.Zero(t, held[0].legs[4].Cmp(big.NewInt(300_000_000_000)))
		})
	}
}

// A truncated sampler walk on a node that refuses batches: the outer pairRequest read fails, and the refresh keeps
// serving with the legs unread, as it did before truncated walks were read here.
func TestATruncatedSamplerWalkOnANodeThatRefusesBatchesLeavesTheLegsUnread(t *testing.T) {
	w, fp := tierWorld()
	cfg := testConfig()
	curveOnly(w, fp, cfg)
	fp.legs[1][0] = big.NewInt(300_000_000_000)
	n, pools := listed(t, w, cfg)
	n.refuseBatches = true
	tr := NewPoolTracker(cfg, n.client())
	poolAddr := pools[0].Address

	ans := &sampleAnswer{Walks: []sampleWalk{{
		Truncated: true,
		Probes: []sampleProbe{{
			Ask: big.NewInt(100_000_000), Used: big.NewInt(100_000_000), Out: big.NewInt(9_899_000_000),
			FeeWad: big.NewInt(1e15), GasUsed: big.NewInt(100_000), Status: big.NewInt(1),
		}},
	}}}
	walks, err := tr.walksOf(poolAddr, 1_000_000, 1_000_000, ans)
	require.NoError(t, err)
	st := &poolState{
		block: big.NewInt(1),
		tokens: []tokenConfigResult{
			{Config: tokenConfig{Token: common.HexToAddress(cbBTC), Decimals: 8}},
			{Config: tokenConfig{Token: common.HexToAddress(usdc), Decimals: 6}},
		},
	}
	held, err := tr.readHeldLegs(context.Background(), poolAddr, st, []direction{{in: 0, out: 1}}, walks, nil)
	require.NoError(t, err, "a node that refuses batches still serves the refresh")
	require.Len(t, held, 1)
	require.False(t, legsRead(held[0]), "the legs stay unread")
}
