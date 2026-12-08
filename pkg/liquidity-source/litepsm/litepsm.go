package litepsm

import (
	"github.com/holiman/uint256"

	big256 "github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/big256"
)

// PSM implements DssPsm contract
// https://github.com/makerdao/dss-psm/blob/master/src/psm.sol

var ray = big256.TenPow(27)

func (p *PoolSimulator) sellGem(gemAmt *uint256.Int) (*uint256.Int, *uint256.Int, error) {
	if p.TIn != nil && p.TIn.Cmp(HALTED) == 0 {
		return nil, nil, ErrSellGemHalted
	}

	gemAmt18 := new(uint256.Int)
	if _, overflow := gemAmt18.MulOverflow(gemAmt, p.To18ConversionFactor); overflow {
		return nil, nil, ErrOverflow
	}
	fee := new(uint256.Int)
	daiOutWad := new(uint256.Int).Set(gemAmt18)

	if p.TIn != nil && p.TIn.Sign() > 0 {
		big256.MulWadDown(fee, gemAmt18, p.TIn)
		if fee.Cmp(daiOutWad) > 0 {
			return nil, nil, ErrOverflow
		}
		daiOutWad.Sub(daiOutWad, fee)
	}

	// On the contract, we have this transfer: `dai.transfer(usr, daiOutWad)`;
	// We need to make sure that this transfer will not fail -> the daiOutWad must be less than or equal to the balance of the contract
	if daiOutWad.Cmp(p.DaiBal) > 0 {
		return nil, nil, ErrInsufficientDAIBalance
	}

	if p.Vat != nil {
		if err := p.Vat.checkSellGem(gemAmt18); err != nil {
			return nil, nil, err
		}
	}

	return daiOutWad, fee, nil
}

func (p *PoolSimulator) buyGem(daiAmt *uint256.Int) (*uint256.Int, *uint256.Int, error) {
	if p.TOut != nil && p.TOut.Cmp(HALTED) == 0 {
		return nil, nil, ErrBuyGemHalted
	}

	daiInWad := new(uint256.Int).Set(daiAmt)
	fee := new(uint256.Int)

	if p.TOut != nil && p.TOut.Sign() > 0 {
		// Calculate and subtract fee from daiInWad
		big256.MulWadDown(fee, daiInWad, p.TOut)
		daiInWad.Sub(daiInWad, fee)
	}

	// Convert daiInWad to gemAmt
	gemAmt := daiInWad.Div(daiInWad, p.To18ConversionFactor)

	// On the contract, we have this transfer: `gem.transferFrom(pocket, usr, gemAmt)`;
	// We need to make sure that this transfer will not fail -> the gemAmt must be less than or equal to the balance of the pocket
	if gemAmt.Cmp(p.GemBal) > 0 {
		return nil, nil, ErrInsufficientGemBalance
	}

	if p.Vat != nil {
		if err := p.Vat.checkBuyGem(daiAmt, new(uint256.Int).Mul(gemAmt, p.To18ConversionFactor)); err != nil {
			return nil, nil, err
		}
	}

	return gemAmt, fee, nil
}

// checkSellGem mirrors what UsddPsm.sellGem needs from the Vat: the joins must be live, vat.frob must pass the
// ceiling, safety and dust checks, and the dai the psm minted through frob must cover what usddJoin.exit moves out.
func (s *VatState) checkSellGem(gemAmt18 *uint256.Int) error {
	switch {
	case !s.SellEnabled:
		return ErrSellGemHalted
	case !s.GemLive || !s.UsddLive || !s.VatLive:
		return ErrVatNotLive
	case s.Rate.IsZero():
		return ErrVatIlkNotInit
	}

	var ink, art, tab, sum, product uint256.Int
	if _, overflow := ink.AddOverflow(s.UrnInk, gemAmt18); overflow {
		return ErrOverflow
	}
	if _, overflow := art.AddOverflow(s.UrnArt, gemAmt18); overflow {
		return ErrOverflow
	}
	if _, overflow := tab.MulOverflow(&art, s.Rate); overflow {
		return ErrOverflow
	}

	// either debt has decreased, or debt ceilings are not exceeded
	if _, overflow := sum.AddOverflow(s.IlkArt, gemAmt18); overflow {
		return ErrOverflow
	}
	if _, overflow := product.MulOverflow(&sum, s.Rate); overflow {
		return ErrOverflow
	}
	if product.Cmp(s.IlkLine) > 0 {
		return ErrVatCeilingExceeded
	}
	if _, overflow := product.MulOverflow(gemAmt18, s.Rate); overflow {
		return ErrOverflow
	}
	if _, overflow := sum.AddOverflow(s.Debt, &product); overflow {
		return ErrOverflow
	}
	if sum.Cmp(s.VatLine) > 0 {
		return ErrVatCeilingExceeded
	}

	// the urn is either less risky than before, or it is safe: tab <= ink * spot
	if _, overflow := product.MulOverflow(&ink, s.Spot); overflow {
		return ErrOverflow
	}
	if tab.Cmp(&product) > 0 {
		return ErrVatNotSafe
	}

	// the urn has no debt, or a non-dusty amount; a sell always leaves debt
	if tab.Cmp(s.Dust) < 0 {
		return ErrVatDust
	}

	// vat.usdd(psm) gets gemAmt18 * rate from frob and pays gemAmt18 * RAY out: the fee to the vow, the rest to usddJoin
	if _, overflow := product.MulOverflow(gemAmt18, s.Rate); overflow {
		return ErrOverflow
	}
	if _, overflow := sum.AddOverflow(s.PsmBal, &product); overflow {
		return ErrOverflow
	}
	if _, overflow := product.MulOverflow(gemAmt18, ray); overflow {
		return ErrOverflow
	}
	if sum.Cmp(&product) < 0 {
		return ErrInsufficientDAIBalance
	}
	return nil
}

// checkBuyGem mirrors what UsddPsm.buyGem needs from the Vat: usddJoin.join moves daiAmt * RAY out of the join's
// vat balance into the psm's, vat.frob releases gemAmt18 from the psm urn, and the fee goes to the vow.
func (s *VatState) checkBuyGem(daiAmt, gemAmt18 *uint256.Int) error {
	switch {
	case !s.BuyEnabled:
		return ErrBuyGemHalted
	case !s.VatLive:
		return ErrVatNotLive
	case s.Rate.IsZero():
		return ErrVatIlkNotInit
	}

	// vat.move(usddJoin, psm, daiAmt * RAY)
	if new(uint256.Int).Div(s.JoinBal, ray).Cmp(daiAmt) < 0 {
		return ErrInsufficientDAIBalance
	}

	// vat.frob(ilk, psm, psm, psm, -gemAmt18, -gemAmt18)
	if gemAmt18.Cmp(s.UrnInk) > 0 || gemAmt18.Cmp(s.UrnArt) > 0 {
		return ErrInsufficientGemBalance
	}

	var ink, art, tab, product uint256.Int
	ink.Sub(s.UrnInk, gemAmt18)
	art.Sub(s.UrnArt, gemAmt18)
	if _, overflow := tab.MulOverflow(&art, s.Rate); overflow {
		return ErrOverflow
	}

	// the urn is either less risky than before, or it is safe: tab <= ink * spot. buyGem frobs dink = dart < 0,
	// so the "less risky" branch (dart <= 0 and dink >= 0) does not apply and the post-update urn must be safe.
	if _, overflow := product.MulOverflow(&ink, s.Spot); overflow {
		return ErrOverflow
	}
	if tab.Cmp(&product) > 0 {
		return ErrVatNotSafe
	}

	// the urn has no debt, or a non-dusty amount
	if !art.IsZero() && tab.Cmp(s.Dust) < 0 {
		return ErrVatDust
	}

	// the psm's vat balance: (gemAmt18 + fee) * RAY in, gemAmt18 * rate and fee * RAY out
	credit, overflow := new(uint256.Int).MulOverflow(gemAmt18, ray)
	if overflow {
		return ErrOverflow
	}
	debit, overflow := new(uint256.Int).MulOverflow(gemAmt18, s.Rate)
	if overflow {
		return ErrOverflow
	}
	credit.Add(credit, s.PsmBal)
	if credit.Cmp(debit) < 0 {
		return ErrInsufficientDAIBalance
	}
	return nil
}

func (p *PoolSimulator) updateBalanceSellingGem(gemAmt, daiAmt *uint256.Int) {
	gemAmt18 := new(uint256.Int).Mul(gemAmt, p.To18ConversionFactor)
	if p.Vat != nil {
		p.Vat.sell(gemAmt18, daiAmt)
	}
	p.DaiBal = daiAmt.Sub(p.DaiBal, daiAmt)
	p.GemBal = gemAmt.Add(p.GemBal, gemAmt)
}

// daiAmt and gemAmt are the balances afterwards: the Add/Sub below reuse them as the result.
func (p *PoolSimulator) updateBalanceBuyingGem(daiAmt, gemAmt *uint256.Int) {
	daiAmt18 := new(uint256.Int).Set(daiAmt)
	gemAmt18 := new(uint256.Int).Mul(gemAmt, p.To18ConversionFactor)
	p.DaiBal = daiAmt.Add(p.DaiBal, daiAmt)
	p.GemBal = gemAmt.Sub(p.GemBal, gemAmt)
	if p.Vat != nil {
		p.Vat.buy(daiAmt18, gemAmt18)
	}
}

// sell applies what UsddPsm.sellGem leaves in the Vat: frob locks gemAmt18 as ink and art and mints gemAmt18 * rate
// into the psm's vat balance, of which gemAmt18 * RAY leaves again: fee * RAY to the vow and daiAmt * RAY through
// usddJoin.exit, which moves the psm's balance into the join and mints the dai to the user.
func (s *VatState) sell(gemAmt18, daiAmt *uint256.Int) {
	s.UrnInk.Add(s.UrnInk, gemAmt18)
	s.UrnArt.Add(s.UrnArt, gemAmt18)
	s.IlkArt.Add(s.IlkArt, gemAmt18)

	minted := new(uint256.Int).Mul(gemAmt18, s.Rate)
	s.Debt.Add(s.Debt, minted)
	// credit frob's mint first, then debit what exit moves out, so no intermediate value wraps mod 2^256
	s.PsmBal.Add(s.PsmBal, minted)
	s.PsmBal.Sub(s.PsmBal, new(uint256.Int).Mul(gemAmt18, ray))
	s.JoinBal.Add(s.JoinBal, new(uint256.Int).Mul(daiAmt, ray))
}

// buy applies what UsddPsm.buyGem leaves in the Vat: the join pays daiAmt * RAY (the quoted input, an upper bound of
// what the contract spends for gemAmt) to the psm, frob releases gemAmt18 from the urn and takes gemAmt18 * rate back
// out of the psm's balance, and the fee leaves for the vow: the balance changes by gemAmt18 * (RAY - rate).
func (s *VatState) buy(daiAmt, gemAmt18 *uint256.Int) {
	s.JoinBal.Sub(s.JoinBal, new(uint256.Int).Mul(daiAmt, ray))
	s.UrnInk.Sub(s.UrnInk, gemAmt18)
	s.UrnArt.Sub(s.UrnArt, gemAmt18)
	s.IlkArt.Sub(s.IlkArt, gemAmt18)

	taken := new(uint256.Int).Mul(gemAmt18, s.Rate)
	s.Debt.Sub(s.Debt, taken)
	// credit gemAmt18 * RAY first, then debit frob's gemAmt18 * rate, so no intermediate value wraps mod 2^256
	s.PsmBal.Add(s.PsmBal, new(uint256.Int).Mul(gemAmt18, ray))
	s.PsmBal.Sub(s.PsmBal, taken)
}

// Clone deep-copies the balances UpdateBalance moves; rate, spot, lines and flags are only read.
func (s *VatState) Clone() *VatState {
	c := *s
	c.JoinBal = new(uint256.Int).Set(s.JoinBal)
	c.PsmBal = new(uint256.Int).Set(s.PsmBal)
	c.UrnInk = new(uint256.Int).Set(s.UrnInk)
	c.UrnArt = new(uint256.Int).Set(s.UrnArt)
	c.IlkArt = new(uint256.Int).Set(s.IlkArt)
	c.Debt = new(uint256.Int).Set(s.Debt)
	return &c
}
