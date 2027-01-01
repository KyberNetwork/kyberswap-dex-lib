package btrprop

import (
	"math"
	"math/big"

	"github.com/ethereum/go-ethereum/common"
	"github.com/holiman/uint256"
)

// legFloor decodes Pool.impactOf(token) and the leg's mark/asset into the v15 floor inputs.
// Zero value: unarmed, unreadable or no base.
func legFloor(imp *rpcImpact, ok bool, flags uint16, codes *big.Int, codesOK bool, leg *markLeg, asset *rpcAssetResult, now uint64) FloorLeg {
	if !ok || imp == nil || imp.C3 == nil || !imp.Armed || leg == nil {
		return FloorLeg{}
	}
	var r uint256.Int
	if r.SetFromBig(imp.C3) || r.IsZero() {
		return FloorLeg{}
	}
	// impactOf returns C3 >> 88 in bits 0..167 (params u80 at bit 88), CA u8 at 168, CM u11 at 176.
	var p, mask80 uint256.Int
	mask80.Sub(new(uint256.Int).Lsh(one, 80), one)
	p.Rsh(&r, 88)
	p.And(&p, &mask80)
	if field(&p, 0, 13) == 0 {
		return FloorLeg{}
	}
	// decayed |D| at the sample block time (ImpactFloorLib.decayed).
	d := field(&r, 0, 20)
	tD := field(&r, 21, 32)
	h := field(&p, pH, 4)
	dt := ifSubU64(now, tD)
	m := d
	if h == 0 || dt/h >= 20 {
		m = 0
	} else {
		m >>= dt / h
		m -= m * (dt % h) / (2 * h)
	}
	flag := flags&StaleGraceBit != 0
	grace := uint64(3)
	if flag {
		grace = 10
	}
	if codesOK && codes != nil && codes.Sign() > 0 {
		c := codes.Uint64() & 0xfffff
		if g := c & 1023; g > 0 {
			gg := g - 1
			if flag {
				if fg := (c >> 10) & 1023; fg > 0 {
					grace = fg - 1
				}
			} else {
				grace = gg
			}
		}
	}
	free := grace
	if half := leg.ttl / 2; half < free {
		free = half
	}
	var book *uint256.Int
	if asset != nil && asset.Asset.Reserves != nil && asset.Asset.Liabilities != nil {
		var rb, lb, mb uint256.Int
		if !rb.SetFromBig(asset.Asset.Reserves) && !lb.SetFromBig(asset.Asset.Liabilities) {
			if rb.Cmp(&lb) > 0 {
				mb.Set(&rb)
			} else {
				mb.Set(&lb)
			}
			book = &mb
		}
	}
	return FloorLeg{
		A:       uint16(field(&p, 0, 13)),
		Lam:     uint8(field(&p, pLam, 7)),
		Cap:     uint8(field(&p, pCap, 4)),
		Dz:      uint32(field(&p, pDz, 17)),
		Kb:      uint8(field(&p, pKb, 8)),
		Ud:      uint8(field(&p, pUd, 8)),
		M0:      uint32(m),
		Book:    book,
		FloorAt: leg.obs + free,
	}
}

// floorStats fills the v15 floor inputs of each grid pair from its sampled quotes:
//   - Floors[i].MidSell / MidBuy: from the token's direct base pairs. MidSell is the upward
//     leg's quote MidPrice (WAD base per token); MidBuy is a lower bound on the downward leg's
//     internal mid, WAD^2 / (quote MidPrice + 1). The base sells at 1e18.
//   - Px: the smallest sampled sell-leg exec price (post floor) over its mark, in ppm, over all
//     samples of the pair. It lower-bounds the pre-floor price over mark (a sell exec price is
//     at most the pre-floor price, and a sell leg never pays above its mark).
func floorStats(
	n int,
	addrs []common.Address,
	base common.Address,
	legs []*markLeg,
	floors []FloorLeg,
	probes, grids []*pairProbe,
	bisects []*pairProbe,
) ([][]uint32, [][]uint32) {
	if len(floors) != n {
		return nil, nil
	}
	baseIdx := -1
	for i, a := range addrs {
		if a == base {
			baseIdx = i
		}
	}
	if baseIdx < 0 {
		return nil, nil
	}
	pairQuotes := make(map[int][]*pairProbe, n*n)
	add := func(pp *pairProbe) { pairQuotes[pp.from*n+pp.to] = append(pairQuotes[pp.from*n+pp.to], pp) }
	for _, pp := range probes {
		add(pp)
	}
	for k, g := range grids {
		add(g)
		if bisects[k] != nil {
			add(bisects[k])
		}
	}
	directMid := func(from, to int) *uint256.Int {
		for _, qpp := range pairQuotes[from*n+to] {
			for k := range qpp.ins {
				if !qpp.ok[k] {
					continue
				}
				q := &qpp.res[k].Quote
				if len(q.RouteHops) == 2 && len(q.HopPrices) == 1 && q.MidPrice != nil && q.MidPrice.Sign() > 0 {
					var mp uint256.Int
					if !mp.SetFromBig(q.MidPrice) {
						return new(uint256.Int).Set(&mp)
					}
				}
			}
		}
		return nil
	}
	wad := uint256.NewInt(1_000_000_000_000_000_000)
	wad2 := uint256.MustFromDecimal("1000000000000000000000000000000000000")
	floors[baseIdx].MidSell = new(uint256.Int).Set(wad)
	for i := range n {
		if i == baseIdx {
			continue
		}
		if ms := directMid(i, baseIdx); ms != nil {
			floors[i].MidSell = ms
		}
		if mp := directMid(baseIdx, i); mp != nil {
			// MidPrice = floor(WAD^2 / mid) => mid >= WAD^2 / (MidPrice + 1).
			var den uint256.Int
			den.Add(mp, one)
			var mid uint256.Int
			mid.Div(wad2, &den)
			if !mid.IsZero() {
				floors[i].MidBuy = &mid
			}
		}
	}
	px := make([][]uint32, n)
	for i := range px {
		px[i] = make([]uint32, n)
	}
	for _, g := range grids {
		from, to := g.from, g.to
		if from == baseIdx || floors[from].A == 0 || legs[from] == nil || legs[from].mark.IsZero() {
			continue
		}
		var minR uint32
		for _, qpp := range pairQuotes[from*n+to] {
			for k := range qpp.ins {
				if !qpp.ok[k] {
					continue
				}
				q := &qpp.res[k].Quote
				if len(q.RouteHops) < 2 || len(q.HopPrices) < 1 || q.RouteHops[0] != addrs[from] {
					continue
				}
				hp := q.HopPrices[0]
				if hp == nil || hp.Sign() <= 0 {
					continue
				}
				var hpu, num uint256.Int
				if hpu.SetFromBig(hp) {
					continue
				}
				num.Mul(&hpu, uint256.NewInt(1_000_000))
				num.Div(&num, &legs[from].mark)
				r := num.Uint64()
				if r > math.MaxUint32 {
					r = math.MaxUint32
				}
				if r > 0 && (minR == 0 || uint32(r) < minR) {
					minR = uint32(r)
				}
			}
		}
		px[from][to] = minR
	}
	return px, nil
}
