package gmxglp

import (
	"github.com/holiman/uint256"
)

func (p *PoolSimulator) UnstakeAndRedeemGlp(swapInfo *gmxGlpSwapInfo, tokenOut string, glpAmount *uint256.Int) (*uint256.Int, error) {
	if glpAmount.IsZero() {
		return nil, ErrRewardRouterInvalidGlpAmount
	}

	amountOut, err := p.removeLiquidityForAccount(swapInfo, tokenOut, glpAmount)
	if err != nil {
		return nil, err
	}

	return amountOut, nil
}

func (p *PoolSimulator) removeLiquidityForAccount(swapInfo *gmxGlpSwapInfo, tokenOut string, glpAmount *uint256.Int) (*uint256.Int, error) {
	if glpAmount.IsZero() {
		return nil, ErrGlpManagerInvalidAmount
	}

	aumInUsdg := new(uint256.Int).Set(p.glpManager.NotMaximiseAumInUsdg)
	glpSupply := new(uint256.Int).Set(p.glpManager.GlpTotalSupply)

	usdgAmount, err := mul(glpAmount, aumInUsdg)
	if err != nil {
		return nil, err
	}
	usdgAmount, err = div(usdgAmount, glpSupply)
	if err != nil {
		return nil, err
	}

	//uint256 usdgBalance = IERC20(usdg).balanceOf(address(this));
	//if (usdgAmount > usdgBalance) {
	//	IUSDG(usdg).mint(address(this), usdgAmount.sub(usdgBalance));
	//}
	//IMintable(glp).burn(_account, _glpAmount);
	//IERC20(usdg).transfer(address(vault), usdgAmount);

	amountOut, err := p.SellUSDG(swapInfo, tokenOut, usdgAmount)
	if err != nil {
		return nil, err
	}

	return amountOut, nil
}

func (p *PoolSimulator) SellUSDG(swapInfo *gmxGlpSwapInfo, token string, usdgAmount *uint256.Int) (*uint256.Int, error) {
	//_validate(whitelistedTokens[_token], 19);  // handled at canSwapTo
	useSwapPricing := true

	if usdgAmount.IsZero() {
		return nil, ErrVaultNegativeUsdgAmount
	}

	redemptionAmount, err := p.getRedemptionAmount(token, usdgAmount, useSwapPricing)
	if err != nil {
		return nil, err
	}
	if redemptionAmount.IsZero() {
		return nil, ErrVaultNegativeRedemptionAmount
	}

	swapInfo.usdgAmount = new(uint256.Int).Set(usdgAmount)
	swapInfo.redemptionAmount = new(uint256.Int).Set(redemptionAmount)
	//p.vault.DecreaseUSDGAmount(token, usdgAmount)
	//p.vault.DecreasePoolAmount(token, redemptionAmount)
	if err = p.validateMinPoolAmount(token, redemptionAmount); err != nil {
		return nil, err
	}
	// updateTokenBalance(usdg)

	feeBasisPoints := p.vaultUtils.GetSellUsdgFeeBasisPoints(token, usdgAmount)
	amountOut, err := p.vault.CollectSwapFees(token, redemptionAmount, feeBasisPoints)
	if err != nil {
		return nil, err
	}
	if amountOut.IsZero() {
		return nil, ErrVaultNegativeAmountOut
	}

	return amountOut, nil
}

func (p *PoolSimulator) getRedemptionAmount(token string, usdgAmount *uint256.Int, useSwapPricing bool) (*uint256.Int, error) {
	price, err := p.vault.GetMaxPrice(token, useSwapPricing)
	if err != nil {
		return nil, err
	}
	redemptionAmount, err := mul(usdgAmount, PricePrecision)
	if err != nil {
		return nil, err
	}
	redemptionAmount, err = div(redemptionAmount, price)
	if err != nil {
		return nil, err
	}

	return p.vault.AdjustForDecimals(redemptionAmount, p.vault.USDG.Address, token), nil
}
