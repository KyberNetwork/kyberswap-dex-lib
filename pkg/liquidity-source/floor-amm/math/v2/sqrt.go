package floorv2

// Uniswap-v3 range math on Q56.72 square roots (Rust: v2::sqrt). Every function names its rounding.

// Frac is the fraction bits of a Sqrt (Q56.72).
const Frac = 72

var (
	// One is 1.0 as a Sqrt.
	One = pow2(Frac)
	// SqrtTailEnd is the highest square root (the Tail's upper edge).
	SqrtTailEnd = pow2(127)
	two144      = pow2(2 * Frac)
)

// MoneyBetween is l·(b−a) ÷ 2^72.
func MoneyBetween(l, a, b U, r Round) (U, error) {
	if lt(b, a) {
		return zero, ErrOverflow
	}
	return MulShr(l, sub(b, a), Frac, r)
}

// TokensBetween is l·(b−a)·2^72 ÷ b ÷ a.
func TokensBetween(l, a, b U, r Round) (U, error) {
	if isZ(a) || lt(b, a) {
		return zero, ErrOverflow
	}
	t, err := ShlDiv(mul(l, sub(b, a)), Frac, b, r)
	if err != nil {
		return zero, err
	}
	return to128(DivU256(t, a, r))
}

// SqrtAfterMoney is p + ⌊money·2^72 ÷ l⌋.
func SqrtAfterMoney(l, p, money U) (U, error) {
	dp, err := to128(ShlDiv(money, Frac, l, Down))
	if err != nil {
		return zero, err
	}
	return to128(add(p, dp), nil)
}

// SqrtAfterTokens is ⌈l·p·2^72 ÷ (l·2^72 + tokens·p)⌉ (a sell), one rounding, never below the exact value.
func SqrtAfterTokens(l, p, tokens U) (U, error) {
	lp, lsh, err := sqrtAfterParts(l, p)
	if err != nil {
		return zero, err
	}
	tp := mul(tokens, p)
	den := add(lsh, tp)
	if lt(den, lsh) {
		return zero, ErrOverflow
	}
	return to128(mulDiv(lp, One, den, Up))
}

// SqrtAfterBuyingTokens is ⌈l·p·2^72 ÷ (l·2^72 − tokens·p)⌉ (a buy of exactly tokens), one rounding; ErrOverflow when
// the range cannot hold them.
func SqrtAfterBuyingTokens(l, p, tokens U) (U, error) {
	lp, lsh, err := sqrtAfterParts(l, p)
	if err != nil {
		return zero, err
	}
	tp := mul(tokens, p)
	if le(lsh, tp) {
		return zero, ErrOverflow
	}
	return to128(mulDiv(lp, One, sub(lsh, tp), Up))
}

// sqrtAfterParts: l·p and l·2^72, both under 2^256 for l, p, tokens under 2^128 (the Rust's 384-bit numerator is l·p·2^72,
// divided here by mulDiv's 512-bit product).
func sqrtAfterParts(l, p U) (U, U, error) {
	if !fits128(l) || !fits128(p) {
		return zero, zero, ErrOverflow
	}
	var lsh U
	lsh.Lsh(&l, Frac)
	return mul(l, p), lsh, nil
}

// LiquidityForTokens is ⌊⌊tokens·a·b ÷ 2^72⌋ ÷ (b−a)⌋.
func LiquidityForTokens(a, b, tokens U) (U, error) {
	if le(b, a) {
		return zero, ErrOverflow
	}
	// ⌊⌊n ÷ 2^72⌋ ÷ d⌋ = ⌊n ÷ (2^72·d)⌋, and 2^72·d < 2^200
	return to128(mulDiv(mul(tokens, a), b, mul(One, sub(b, a)), Down))
}

// LiquidityForMoney is ⌊money·2^72 ÷ (b−a)⌋.
func LiquidityForMoney(a, b, money U) (U, error) {
	if le(b, a) {
		return zero, ErrOverflow
	}
	return to128(ShlDiv(money, Frac, sub(b, a), Down))
}

// FlatTokensForMoney is money·2^144 ÷ s ÷ s, each division rounded as asked.
func FlatTokensForMoney(s, money U, r Round) (U, error) {
	if isZ(s) {
		return zero, ErrOverflow
	}
	t, err := ShlDiv(money, 2*Frac, s, r)
	if err != nil {
		return zero, err
	}
	return to128(DivU256(t, s, r))
}

// FlatMoneyForTokens is tokens·s·s ÷ 2^144.
func FlatMoneyForTokens(s, tokens U, r Round) (U, error) {
	return to128(mulDiv(mul(tokens, s), s, two144, r))
}

// SqrtOfRatio is ⌊√(⌊money·2^144 ÷ tokens⌋)⌋: √f from F ÷ s_below.
func SqrtOfRatio(money, tokens U) (U, error) {
	if isZ(tokens) {
		return zero, ErrOverflow
	}
	q, err := ShlDiv(money, 2*Frac, tokens, Down)
	if err != nil {
		return zero, err
	}
	return Isqrt(q), nil
}

// SqrtScaleDownBps is ⌊s·⌊√(⌊(10⁴−bps)·2^144 ÷ 10⁴⌋)⌋ ÷ 2^72⌋.
func SqrtScaleDownBps(s U, bps uint16) (U, error) {
	if bps > 10_000 {
		return zero, ErrOverflow
	}
	q, err := ShlDiv(n(uint64(10_000-bps)), 2*Frac, n(10_000), Down)
	if err != nil {
		return zero, err
	}
	return MulShr(s, Isqrt(q), Frac, Down)
}

// PriceX64 is ⌊s² ÷ 2^80⌋ (Q64.64), saturating at 2^128 − 1; display only.
func PriceX64(s U) U {
	var v U
	sq := mul(s, s)
	v.Rsh(&sq, 2*Frac-64)
	if !fits128(v) {
		return sub(pow2(128), n(1))
	}
	return v
}
