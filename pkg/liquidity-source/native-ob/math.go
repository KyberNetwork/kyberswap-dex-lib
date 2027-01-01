package nativeob

import (
	"encoding/binary"

	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/big256"
)

var sumLimit = new(uint256.Int).Lsh(uint256.NewInt(1), sumBits)

// takeResult mirrors OloBook._finishTake: in is what the taker pays, out what it receives.
type takeResult struct {
	in, out uint256.Int
	fills   []fill
	// exhausted: every order the walk could take is taken whole, so input left over finds no liquidity
	exhausted bool
}

// take mirrors OloBookTakes' walk over orders (best first): a sell in base mode, a buy in quote mode.
// The fills' quote is summed exactly, aligned to the lowest decade met, and rounded once at the end.
func take(orders []Order, buy bool, amount *uint256.Int, feePpm uint64) (*takeResult, error) {
	if amount.BitLen() > amountBits {
		return nil, ErrAmountTooBig
	}

	// quote mode's budget on the exact quote: q <= n / y (OloBookTakes._quoteBudget)
	var n, y, whole, rem, remaining uint256.Int
	if buy {
		n.Set(amount)
		y.SetOne()
		if feePpm != 0 {
			var n1, n2, tmp uint256.Int
			n1.Div(n1.Mul(amount, tmp.SetUint64(feeDenom)), y.SetUint64(feeDenom+feePpm))
			n2.Sub(amount, &n1)
			n2.Mul(n2.SubUint64(&n2, 1), tmp.SetUint64(feeDenom))
			y.SetOne()
			n.Set(&n1)
			if tmp.Mul(&n1, uint256.NewInt(feePpm)).Lt(&n2) {
				n.Set(&n2)
				y.SetUint64(feePpm)
			}
		}
		whole.DivMod(&n, &y, &rem)
	} else {
		remaining.Set(amount)
	}

	res := &takeResult{exhausted: true}
	var sum, base, cap, scaled, perUnit, room, tmp uint256.Int
	var low uint64
	for i := range orders {
		if len(res.fills) == maxFills { // the cap counts as the end of the book
			break
		}
		if !buy && remaining.IsZero() {
			res.exhausted = false
			break
		}
		o := &orders[i]
		if o.Units == 0 {
			continue
		}
		unit := big256.TenPow(o.Q)
		decade, mantissa := uint64(o.Tick/perDecade), uint64(mantissaBase+o.Tick%perDecade)

		x := uint64(o.Units)
		var newCap bool
		if buy {
			perUnit.Mul(unit, tmp.SetUint64(mantissa))
			if !sum.IsZero() && decade >= low {
				room.Div(room.Div(room.Sub(&cap, &sum), &perUnit), big256.TenPow(decade-low))
			} else {
				scaled.Clear()
				if !sum.IsZero() {
					if _, overflow := scaled.MulOverflow(&sum, big256.TenPow(low-decade)); overflow ||
						scaled.Gt(sumLimit) {
						return nil, ErrAmountTooBig
					}
				}
				capAt(&tmp, &whole, &rem, &y, decade)
				newCap = true
				room.Div(room.Sub(&tmp, &scaled), &perUnit)
			}
			if room.LtUint64(x) {
				x = room.Uint64()
			}
			res.exhausted = res.exhausted && x == uint64(o.Units)
			if x == 0 {
				continue
			}
			if newCap {
				cap.Set(&tmp)
			}
		} else {
			if room.Div(&remaining, unit); room.LtUint64(x) {
				x = room.Uint64()
			}
			res.exhausted = res.exhausted && x == uint64(o.Units)
			if x == 0 {
				continue
			}
		}

		var filled, v uint256.Int
		filled.Mul(tmp.SetUint64(x), unit)
		if !buy {
			remaining.Sub(&remaining, &filled)
		}
		base.Add(&base, &filled)
		v.Mul(&filled, tmp.SetUint64(mantissa))
		switch {
		case sum.IsZero():
			sum.Set(&v)
			low = decade
		case decade >= low:
			sum.Add(&sum, v.Mul(&v, big256.TenPow(decade-low)))
		default:
			sum.Add(sum.Mul(&sum, big256.TenPow(low-decade)), &v)
			low = decade
		}
		if !sum.Lt(sumLimit) {
			return nil, ErrAmountTooBig
		}
		res.fills = append(res.fills, fill{idx: i, units: uint32(x)})
	}
	if len(res.fills) == 0 {
		return nil, ErrNoLiquidity
	}

	var quote, fee uint256.Int
	ppm := uint256.NewInt(feePpm)
	if low >= expOffset {
		quote.Mul(&sum, big256.TenPow(low-expOffset))
		divUp(&fee, tmp.Mul(&quote, ppm), uint256.NewInt(feeDenom))
	} else {
		div := big256.TenPow(expOffset - low)
		if buy {
			divUp(&quote, &sum, div)
		} else {
			quote.Div(&sum, div)
		}
		var den uint256.Int
		divUp(&fee, tmp.Mul(&sum, ppm), den.Mul(div, uint256.NewInt(feeDenom)))
	}
	if buy {
		res.in.Add(&quote, &fee)
		res.out.Set(&base)
	} else {
		if !fee.Lt(&quote) {
			return nil, ErrNoLiquidity
		}
		res.in.Set(&base)
		res.out.Sub(&quote, &fee)
	}
	return res, nil
}

// capAt is the most the sum, aligned at decade, may reach within the budget whole + rem / y (_quoteCap).
func capAt(res, whole, rem, y *uint256.Int, decade uint64) {
	if decade >= expOffset {
		res.Div(whole, big256.TenPow(decade-expOffset))
		return
	}
	k := big256.TenPow(expOffset - decade)
	var t uint256.Int
	t.Div(t.Mul(rem, k), y)
	res.Add(res.Mul(whole, k), &t)
}

func divUp(res, x, d *uint256.Int) {
	var rem uint256.Int
	res.DivMod(x, d, &rem)
	if !rem.IsZero() {
		res.AddUint64(res, 1)
	}
}

// takeList encodes the take list: segments of kind u8 | length u16 | bytes, position entries (pos u32 | tick u32)
// and batch groups (maker | slot u16 | mask u8 | tick u32). The filled orders come first, then backups.
func takeList(orders []Order, fills []fill) ([]byte, []FlipStep) {
	list := make([]byte, 0, 3+(len(fills)+backups)*30)
	seg, last := -1, -1
	add := func(o *Order) {
		kind := 0
		if o.Maker != nil {
			kind = 1
		}
		if kind != last {
			seg, last = len(list), kind
			list = append(list, byte(kind), 0, 0)
		}
		if o.Maker == nil {
			list = binary.BigEndian.AppendUint32(list, o.Pos)
		} else {
			list = append(list, o.Maker[:]...)
			list = binary.BigEndian.AppendUint16(list, o.Slot)
			list = append(list, 1<<o.Sub)
		}
		list = binary.BigEndian.AppendUint32(list, o.Tick)
		binary.BigEndian.PutUint16(list[seg+1:], uint16(len(list)-seg-3))
	}
	var flips []FlipStep
	for _, f := range fills {
		o := &orders[f.idx]
		add(o)
		if o.Flip != nil { // its entry, a flipped order being a pool one, is the last position | tick written
			flips = append(flips, FlipStep{Strategy: o.Flip.Strategy, Pair: o.Flip.Pair, Probes: flipProbes,
				Entry: uint16(len(list) - 8)})
		}
	}
	for i, n := fills[len(fills)-1].idx+1, 0; i < len(orders) && n < backups; i++ {
		if orders[i].Units != 0 {
			add(&orders[i])
			n++
		}
	}
	return list, flips
}
