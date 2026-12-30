package floorv2

// Book-level buy and sell (Rust: v2::trade): the walk, then the five fee legs on top. A refused trade moves nothing (the
// Rust rolls back from an undo log; here the walk runs on a copy). The program then splits a buy's first-time money and
// lays C + K again under the price; neither moves anything the walk reads, so these are the trader's numbers (tokens,
// fees, refund, out, unfilled) and the book after is the walk's, not the program's.

// BookBuy is the buy receipt without the split. FirstMoney is the net money paid for first-time tokens (the split's).
// Money is u128.
type BookBuy struct {
	Gross, Net, Refund      U
	FirstMoney              U
	Tokens                  uint64
	Fees                    [FeeLegs]U
	FromResale, FromFirst   uint64
	Steps                   uint8
	BudgetHit, GraduatedNow bool
	SqrtBefore, SqrtAfter   U
}

// BookSell is the sell receipt without the re-lay.
type BookSell struct {
	TokensIn, Unfilled             uint64
	Gross                          U
	Fees                           [FeeLegs]U
	Out                            U
	Steps                          uint8
	SqrtBefore, SqrtAfter          U
	FromF, FromK, FromC, FromPlace U
}

// Buy spends at most gross (fees on top of the book's amount); the unspent part is refunded. The fee curve's charge: every
// walk step at the cheaper of the trade's start rates and the rates where the step ends; when a leg is cheaper where the
// first walk ends, what the gross has left walks on ONCE at those rates (Rust buy_inner).
func Buy(bk *Book, gross U, minTokens uint64) (BookBuy, error) {
	return BuySteps(bk, gross, minTokens, MaxWalkSteps)
}

// BuySteps is Buy entering at most walkSteps pieces (Rust buy_steps_with; A-32: a Solana buy walks SolBuyWalkSteps);
// past them the rest is refunded. MaxWalkSteps is Buy exactly.
func BuySteps(bk *Book, gross U, minTokens uint64, walkSteps uint8) (BookBuy, error) {
	ppmNow := bk.FeesNow()
	budget := NetFromGross(gross, &ppmNow)
	if isZ(budget) {
		return BookBuy{}, ErrNothingToDo
	}
	w := *bk
	acc := NewFeeAcc(ppmNow)
	walked, err := w.WalkUpFrom(budget, WalkUp{}, &acc, walkSteps)
	if err != nil {
		return BookBuy{}, err
	}
	at := w.FeesAt(w.SqrtP)
	c := Cheaper(&ppmNow, &at)
	if c != ppmNow && walked.Tokens > 0 {
		legs := acc.Legs()
		spent, err := addM(walked.Money, FeeTotal(&legs))
		if err != nil || gt(spent, gross) {
			return BookBuy{}, ErrOverflow
		}
		if budget2 := NetFromGross(sub(gross, spent), &c); !isZ(budget2) {
			if walked, err = w.WalkUpFrom(budget2, walked, &acc, walkSteps); err != nil {
				return BookBuy{}, err
			}
		}
	}
	if walked.Tokens == 0 {
		if isZ(w.TokensHeld()) {
			return BookBuy{}, ErrBookEmpty
		}
		return BookBuy{}, ErrNothingToDo
	}
	if walked.Tokens < minTokens {
		return BookBuy{}, ErrSlippageExceeded
	}
	fees := acc.Legs()
	paid, err := addM(walked.Money, FeeTotal(&fees))
	if err != nil || gt(paid, gross) {
		return BookBuy{}, ErrOverflow
	}
	if w.Floor, err = addM(w.Floor, fees[LegBacking]); err != nil {
		return BookBuy{}, err
	}
	r := BookBuy{Gross: gross, Net: walked.Money, FirstMoney: walked.FirstMoney, Refund: sub(gross, paid), Tokens: walked.Tokens, Fees: fees,
		FromResale: walked.FromResale, FromFirst: walked.FromFirst, Steps: walked.Steps, BudgetHit: walked.BudgetHit,
		GraduatedNow: walked.GraduatedNow, SqrtBefore: bk.SqrtP, SqrtAfter: w.SqrtP}
	*bk = w
	return r, nil
}

// Sell sells tokens; what the bid cannot take (or the step bound leaves) is Unfilled.
func Sell(bk *Book, tokens uint64, minOut U) (BookSell, error) {
	if tokens == 0 {
		return BookSell{}, ErrNothingToDo
	}
	w := *bk
	acc := NewFeeAcc(w.FeesNow())
	walked, err := w.WalkDownAcc(tokens, &acc)
	if err != nil {
		return BookSell{}, err
	}
	fees := acc.Legs()
	total := FeeTotal(&fees)
	if walked.Tokens == 0 || le(walked.Money, total) {
		if isZ(walked.Money) && isZ(w.MoneyHeld()) {
			return BookSell{}, ErrBookEmpty
		}
		return BookSell{}, ErrNothingToDo
	}
	out := sub(walked.Money, total)
	if lt(out, minOut) {
		return BookSell{}, ErrSlippageExceeded
	}
	if w.Floor, err = addM(w.Floor, fees[LegBacking]); err != nil {
		return BookSell{}, err
	}
	r := BookSell{TokensIn: tokens, Unfilled: tokens - walked.Tokens, Gross: walked.Money, Fees: fees, Out: out,
		Steps: walked.Steps, SqrtBefore: bk.SqrtP, SqrtAfter: w.SqrtP, FromF: walked.FromF, FromK: walked.FromK,
		FromC: walked.FromC, FromPlace: walked.FromPlace}
	*bk = w
	return r, nil
}

// QuoteBuy is Buy on a copy, bit for bit.
func QuoteBuy(bk *Book, gross U) (BookBuy, error) { c := *bk; return Buy(&c, gross, 0) }

// QuoteSell is Sell on a copy.
func QuoteSell(bk *Book, tokens uint64) (BookSell, error) { c := *bk; return Sell(&c, tokens, zero) }
