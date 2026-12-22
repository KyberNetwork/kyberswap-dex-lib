package troymintprop

import (
	v3Utils "github.com/KyberNetwork/uniswapv3-sdk-uint256/utils"
	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/big256"
)

// Market mirrors TroyMintHook.Market, without the vault and token addresses (see Hook).
type Market struct {
	Asset         uint32      `json:"a"`
	TokenIs0      bool        `json:"t0"`
	TokenDec      uint8       `json:"td"`
	QuoteDec      uint8       `json:"qd"`
	OpenBps       uint16      `json:"ob"`
	ClosedBps     uint16      `json:"cb"`
	Paused        bool        `json:"p"`
	Set           bool        `json:"s"`
	MaxSwapQuote  uint256.Int `json:"ms"`
	MaxBlockQuote uint256.Int `json:"mb"`
	MaxSupply     uint256.Int `json:"mx"`
}

// State is the mutable state a swap reads and UpdateBalance moves.
type State struct {
	Mark       uint64 `json:"m"`  // feed.markPx at the tracked block; 0 reverts StalePrice
	MarkExpiry uint64 `json:"me"` // last second markPx keeps answering (tick time + maxAge); 0 unknown
	TroyCutBps uint16 `json:"tc"`
	OpenMin    uint16 `json:"om"`
	CloseMin   uint16 `json:"cm"`
	// BlockUsed is blockUse.used when blockUse.blk is the block.number of the tracked block, else 0,
	// plus what this route has added since.
	BlockUsed   uint256.Int `json:"bu"`
	Outstanding uint256.Int `json:"o"` // token.totalSupply - pendingBurn
	Float       uint256.Int `json:"f"` // the vault's ERC-6909 quote claims in the PoolManager
}

// trade is TroyMintHook.Trade for an exact-in swap, plus the notional at mark.
type trade struct {
	buy      bool
	tokens   uint256.Int
	quoteAmt uint256.Int
	mid      uint256.Int
	cut      uint256.Int
}

// isOpen is TroyMintHook.isOpen: Monday to Friday, openMin <= minute of the UTC day < closeMin.
func isOpen(ts uint64, openMin, closeMin uint16) bool {
	day := (ts/86_400 + 4) % 7 // 0 = Sunday (1970-01-01 was a Thursday)
	if day == 0 || day == 6 {
		return false
	}
	minute := (ts % 86_400) / 60
	return minute >= uint64(openMin) && minute < uint64(closeMin)
}

// scale returns mark * factor * 10^dec (checked, as the contract's uint256 product) and
// 1e8 * 1e4 * 10^otherDec.
func scale(mark uint64, factor uint64, dec, otherDec uint8) (a, b uint256.Int, err error) {
	if dec > 77 || otherDec > 77 { // 10 ** dec overflows uint256
		return a, b, ErrOverflow
	}
	var overflow bool
	a.SetUint64(mark)
	a.Mul(&a, b.SetUint64(factor)) // < 2^64 * 2^14
	if _, overflow = a.MulOverflow(&a, big256.TenPow(dec)); overflow {
		return a, b, ErrOverflow
	}
	b.Mul(uPxScale, uBps)
	if _, overflow = b.MulOverflow(&b, big256.TenPow(otherDec)); overflow {
		return a, b, ErrOverflow
	}
	return a, b, nil
}

// mulDiv is FullMath.mulDiv / mulDivRoundingUp, which revert when the result overflows.
func mulDiv(res, x, y, d *uint256.Int, up bool) error {
	if up {
		if v3Utils.MulDivRoundingUpV2(x, y, d, res) != nil {
			return ErrOverflow
		}
		return nil
	}
	if _, overflow := res.MulDivOverflow(x, y, d); overflow || d.IsZero() {
		return ErrOverflow
	}
	return nil
}

// toQuote is TroyMintHook._toQuote: tokens * mark * factor / 1e4, from token decimals and a 1e8 price
// to quote decimals.
func toQuote(m *Market, res, tokens *uint256.Int, mark, factor uint64, up bool) error {
	num, den, err := scale(mark, factor, m.QuoteDec, m.TokenDec)
	if err != nil {
		return err
	}
	return mulDiv(res, tokens, &num, &den, up)
}

// toToken is TroyMintHook._toToken: quote / (mark * factor / 1e4), the same rescaling.
func toToken(m *Market, res, q *uint256.Int, mark, factor uint64, up bool) error {
	den, num, err := scale(mark, factor, m.QuoteDec, m.TokenDec)
	if err != nil {
		return err
	}
	return mulDiv(res, q, &num, &den, up)
}

// spreadAt is the spread beforeSwap applies at time now.
func spreadAt(m *Market, s *State, now uint64) uint64 {
	if isOpen(now, s.OpenMin, s.CloseMin) {
		return uint64(m.OpenBps)
	}
	return uint64(m.ClosedBps)
}

// swapExactIn mirrors TroyMintHook._swap for an exact-in swap of amountIn at time now, every revert
// included. The quoter clock decides the spread; the mark is the tracked one.
func swapExactIn(m *Market, s *State, zeroForOne bool, amountIn *uint256.Int, now uint64) (*trade, error) {
	if !m.Set {
		return nil, ErrNotRegistered
	} else if m.Paused {
		return nil, ErrMarketPaused
	} else if amountIn.IsZero() {
		return nil, ErrZeroAmount
	} else if amountIn.BitLen() > 255 { // amountSpecified is an int256
		return nil, ErrOverflow
	} else if s.Mark == 0 {
		return nil, ErrStalePrice
	}
	spread := spreadAt(m, s, now)
	t := &trade{buy: zeroForOne != m.TokenIs0} // the trader buys when the input is the quote

	// _size: buys pay mark * (1 + s), sells receive mark * (1 - s); every rounding favours the vault
	if t.buy {
		t.quoteAmt.Set(amountIn)
		if err := toToken(m, &t.tokens, amountIn, s.Mark, bps+spread, false); err != nil {
			return nil, err
		}
	} else {
		t.tokens.Set(amountIn)
		if err := toQuote(m, &t.quoteAmt, amountIn, s.Mark, bps-spread, false); err != nil {
			return nil, err
		}
	}
	if t.tokens.IsZero() || t.quoteAmt.IsZero() {
		return nil, ErrZeroAmount
	}

	if err := toQuote(m, &t.mid, &t.tokens, s.Mark, bps, false); err != nil { // notional at mark
		return nil, err
	}

	// _checkCaps
	if !m.MaxSwapQuote.IsZero() && t.mid.Gt(&m.MaxSwapQuote) {
		return nil, ErrSwapTooLarge
	}
	var tmp uint256.Int
	if !m.MaxBlockQuote.IsZero() {
		if _, overflow := tmp.AddOverflow(&s.BlockUsed, &t.mid); overflow || tmp.Gt(&m.MaxBlockQuote) {
			return nil, ErrBlockCapHit
		}
	}
	if t.buy && !m.MaxSupply.IsZero() {
		if _, overflow := tmp.AddOverflow(&s.Outstanding, &t.tokens); overflow || tmp.Gt(&m.MaxSupply) {
			return nil, ErrSupplyCapHit
		}
	}

	// the spread the vault earns, and Troy's share of it
	var spreadAmt uint256.Int
	if t.buy {
		spreadAmt.Sub(&t.quoteAmt, big256.Min(&t.mid, &t.quoteAmt))
	} else {
		spreadAmt.Sub(&t.mid, big256.Min(&t.mid, &t.quoteAmt))
	}
	if _, overflow := t.cut.MulOverflow(&spreadAmt, tmp.SetUint64(uint64(s.TroyCutBps))); overflow {
		return nil, ErrOverflow
	}
	t.cut.Div(&t.cut, uBps)

	// _settleSell: the vault's claims pay quoteAmt (burn), then the cut (transferFrom to the treasury)
	if !t.buy {
		if _, overflow := tmp.AddOverflow(&t.quoteAmt, &t.cut); overflow || tmp.Gt(&s.Float) {
			return nil, ErrNoLiquidity
		}
	}
	return t, nil
}

// apply moves the state like a settled trade: supply, the vault's float and this block's usage.
func (s *State) apply(t *trade) {
	s.BlockUsed.Add(&s.BlockUsed, &t.mid)
	if t.buy {
		s.Outstanding.Add(&s.Outstanding, &t.tokens)
		var in uint256.Int
		s.Float.Add(&s.Float, in.Sub(&t.quoteAmt, &t.cut))
	} else {
		s.Outstanding.Sub(&s.Outstanding, big256.Min(&t.tokens, &s.Outstanding))
		s.Float.Sub(&s.Float, &t.quoteAmt)
		s.Float.Sub(&s.Float, &t.cut)
	}
}
