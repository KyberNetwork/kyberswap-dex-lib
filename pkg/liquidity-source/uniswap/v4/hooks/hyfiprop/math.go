package hyfiprop

import (
	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/big256"
)

// PairConfig mirrors HyFi's PairConfigWord.
type PairConfig struct {
	TickWidth    uint256.Int `json:"tw"` // quote-wei per base-wei, scaled by 1e24
	BaseLiqUnit  uint256.Int `json:"lu"` // base-wei per tick liquidity unit (uint88)
	FeePerSecond uint64      `json:"fs"` // pips, uint24
	BaseIsC0     bool        `json:"b0"`
	ExpireAfter  uint64      `json:"e"` // seconds a book stays tradable, 0 = never
}

// book sides. The bid side is walked when selling base.
const (
	sideBid = iota
	sideAsk
)

// Word layouts (types/BookWords.sol). Tip: configId u16 | bookId u40 | ts u32 | bid u80 | ask u80,
// a side being tipTick u40 | endTick u8 | headTicks u32. Progress: bookId u40 | bid u104 | ask
// u104, a side being curTick u8 | amountLeft u96.
const (
	tsShift        = 56
	tipSideShift   = 88
	tipSideBits    = 80
	progSideShift  = 40
	progSideBits   = 104
	endShift       = 40
	headTicksShift = 48
)

var (
	uMask96   = new(uint256.Int).Rsh(new(uint256.Int).SetAllOne(), 160)
	uMaskSide = new(uint256.Int).Rsh(new(uint256.Int).SetAllOne(), 256-progSideBits)
)

// tradeResult is the outcome of HyFi._priceTrade for an exact-input trade without staleness fee.
type tradeResult struct {
	amountOut     uint256.Int
	isSellingBase bool
	cur           uint64      // cursor after the trade
	left          uint256.Int // amountLeft after the trade
}

// priceExactIn mirrors HyFi._priceTrade and _walk for exact input, no price limit and a zero
// staleness fee.
func (h *Hook) priceExactIn(zeroForOne bool, amountIn *uint256.Int) (res tradeResult, err error) {
	if h.Cfg.TickWidth.IsZero() {
		return res, ErrPairNotConfigured
	} else if amountIn.BitLen() > 255 { // toInt256 reverts
		return res, ErrOverflow
	}
	res.isSellingBase = zeroForOne == h.Cfg.BaseIsC0
	side := sideAsk
	if res.isSellingBase {
		side = sideBid
	}

	var t, sideTip, remaining, avail, price, availInQuote, q uint256.Int
	sideTip.Rsh(&h.Tip, uint(tipSideShift+side*tipSideBits))
	tipTick := sideTip[0] & (1<<40 - 1)
	end := t.Rsh(&sideTip, endShift)[0] & 0xFF
	head := t.Rsh(&sideTip, headTicksShift)[0] & 0xFFFFFFFF

	t.Rsh(&h.Progress, uint(progSideShift+side*progSideBits))
	i := t[0] & 0xFF
	avail.And(t.Rsh(&t, 8), uMask96) // nonzero: tick i was partly consumed by a previous trade

	// selling base consumes `remaining` base (bids), else `remaining` quote (asks)
	remaining.Set(amountIn)
	for !remaining.IsZero() {
		if i > end || i >= numTicks {
			return res, ErrInsufficientLiquidity
		}
		if avail.IsZero() {
			var unit uint64
			switch {
			case i < headTicks:
				unit = head >> (8 * i)
			case i < headTicks+wordTicks:
				unit = t.Rsh(&h.Ticks[side][0], uint(8*(i-headTicks)))[0]
			default:
				unit = t.Rsh(&h.Ticks[side][1], uint(8*(i-headTicks-wordTicks)))[0]
			}
			// unit < 2^8 and BaseLiqUnit < 2^88, so the product fits
			if avail.Mul(avail.SetUint64(unit&0xFF), &h.Cfg.BaseLiqUnit).IsZero() {
				i++
				continue
			}
		}
		p := tipTick + i
		if res.isSellingBase {
			if i > tipTick {
				return res, ErrOverflow // checked subtraction reverts on-chain
			}
			p = tipTick - i
		}
		// p < 2^41 and TickWidth < 2^128, so the product fits
		price.Mul(price.SetUint64(p), &h.Cfg.TickWidth)

		if res.isSellingBase {
			if !remaining.Lt(&avail) {
				big256.MulDivDown(&q, &avail, &price, uScale)
				remaining.Sub(&remaining, &avail)
				avail.Clear()
				i++
			} else {
				big256.MulDivDown(&q, &remaining, &price, uScale)
				avail.Sub(&avail, &remaining)
				remaining.Clear()
			}
		} else {
			big256.MulDivUp(&availInQuote, &avail, &price, uScale)
			if !remaining.Lt(&availInQuote) {
				q.Set(&avail)
				remaining.Sub(&remaining, &availInQuote)
				avail.Clear()
				i++
			} else {
				big256.MulDivDown(&q, &remaining, uScale, &price)
				remaining.Clear()
				if q.IsZero() {
					if !res.amountOut.IsZero() {
						avail.Clear() // tick i is untouched
					}
				} else if avail.Sub(&avail, &q).IsZero() {
					i++
				}
			}
		}
		if _, overflow := res.amountOut.AddOverflow(&res.amountOut, &q); overflow {
			return res, ErrOverflow
		}
	}
	res.cur, res.left = i, avail
	return res, nil
}

// persistCursor writes a side's cursor into the progress word like HyFi._priceTrade.
func (h *Hook) persistCursor(side int, cur uint64, left *uint256.Int) {
	shift := uint(progSideShift + side*progSideBits)
	var mask, t uint256.Int
	h.Progress.And(&h.Progress, mask.Not(mask.Lsh(uMaskSide, shift)))
	t.Lsh(left, 8)
	t[0] |= cur
	h.Progress.Or(&h.Progress, t.Lsh(&t, shift))
}
