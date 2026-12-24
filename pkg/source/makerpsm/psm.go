package makerpsm

import (
	"github.com/KyberNetwork/blockchain-toolkit/number"
	"github.com/holiman/uint256"
)

// PSM implements DssPsm contract
// https://github.com/makerdao/dss-psm/blob/master/src/psm.sol

func (psm *PSM) sellGem(
	gemAmt *uint256.Int,
) (*uint256.Int, error) {
	// gemAmt18 = amount * to18ConversionFactor
	var gemAmt18, fee uint256.Int
	if _, overflow := gemAmt18.MulOverflow(gemAmt, psm.To18ConversionFactor); overflow {
		return nil, number.ErrOverflow
	}
	// fee = gemAmt18 * tin / WAD
	if _, overflow := fee.MulDivOverflow(&gemAmt18, psm.TIn, WAD); overflow {
		return nil, number.ErrOverflow
	}
	// daiAmt = gemAmt18 - fee
	daiAmt, underflow := new(uint256.Int).SubOverflow(&gemAmt18, &fee)
	if underflow {
		return nil, number.ErrUnderflow
	}

	if err := psm.Vat.validateSellingGem(&gemAmt18); err != nil {
		return nil, err
	}

	return daiAmt, nil
}

func (psm *PSM) buyGem(
	daiAmt *uint256.Int,
) (*uint256.Int, error) {
	gemAmt18, err := psm.gemAmt18Out(daiAmt)
	if err != nil {
		return nil, err
	}

	if err := psm.Vat.validateBuyingGem(&gemAmt18); err != nil {
		return nil, err
	}

	return new(uint256.Int).Div(&gemAmt18, psm.To18ConversionFactor), nil
}

// gemAmt18Out = daiAmt * WAD / (WAD + tout)
func (psm *PSM) gemAmt18Out(daiAmt *uint256.Int) (gemAmt18 uint256.Int, err error) {
	var denominator uint256.Int
	if _, overflow := denominator.AddOverflow(psm.TOut, WAD); overflow {
		return gemAmt18, number.ErrOverflow
	}
	if _, overflow := gemAmt18.MulDivOverflow(daiAmt, WAD, &denominator); overflow {
		return gemAmt18, number.ErrOverflow
	}
	return gemAmt18, nil
}

func (psm *PSM) updateBalanceSellingGem(gemAmt *uint256.Int) {
	gemAmt18 := new(uint256.Int).Mul(gemAmt, psm.To18ConversionFactor)

	psm.Vat.updateBalanceSellingGem(gemAmt18)
}

func (psm *PSM) updateBalanceBuyingGem(daiAmt *uint256.Int) {
	gemAmt18, err := psm.gemAmt18Out(daiAmt)
	if err != nil {
		return
	}

	psm.Vat.updateBalanceBuyingGem(&gemAmt18)
}
