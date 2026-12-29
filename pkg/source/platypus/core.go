package platypus

import "github.com/holiman/uint256"

// _slippageFunc calculates g(xr,i) or g(xr,j). This function always returns >= 0
// @param [k] K slippage parameter in WAD
// @param [n] N slippage parameter
// @param [c1] C1 slippage parameter in WAD
// @param [xThreshold] xThreshold slippage parameter in WAD
// @param [x] coverage ratio of asset in WAD
// @return The result of price slippage curve
// https://github.com/platypus-finance/core/blob/ce7a98d5a12aa54d3f9b31777b6dde8f1f771318/contracts/pool/Core.sol#L33
func _slippageFunc(
	k *uint256.Int,
	n *uint256.Int,
	c1 *uint256.Int,
	xThreshold *uint256.Int,
	x *uint256.Int,
) (*uint256.Int, error) {
	if x.Lt(xThreshold) {
		return sub(c1, x), nil
	}

	pow := mul(rpow(new(uint256.Int).Div(mul(x, RAY), WAD), n), WAD)
	return wdiv(k, pow.Div(pow, RAY))
}

// _slippage returns slippage
// @param [k] K slippage parameter in WAD
// @param [n] N slippage parameter
// @param [c1] C1 slippage parameter in WAD
// @param [xThreshold] xThreshold slippage parameter in WAD
// @param [cash] cash position of asset in WAD
// @param [cashChange] cashChange of asset in WAD
// @param [addCash] true if we are adding cash, false otherwise
// @return The result of one-sided asset slippage
// https://github.com/platypus-finance/core/blob/ce7a98d5a12aa54d3f9b31777b6dde8f1f771318/contracts/pool/Core.sol#L59
func _slippage(
	k *uint256.Int,
	n *uint256.Int,
	c1 *uint256.Int,
	xThreshold *uint256.Int,
	cash *uint256.Int,
	liability *uint256.Int,
	cashChange *uint256.Int,
	addCash bool,
) (*uint256.Int, error) {
	covBefore, err := wdiv(cash, liability)
	if err != nil {
		return nil, err
	}

	var covAfter *uint256.Int

	if addCash {
		covAfter, err = wdiv(add(cash, cashChange), liability)
		if err != nil {
			return nil, err
		}
	} else {
		covAfter, err = wdiv(sub(cash, cashChange), liability)
		if err != nil {
			return nil, err
		}
	}

	if covBefore.Eq(covAfter) {
		return new(uint256.Int), nil
	}

	slippageBefore, err := _slippageFunc(k, n, c1, xThreshold, covBefore)
	if err != nil {
		return nil, err
	}

	slippageAfter, err := _slippageFunc(k, n, c1, xThreshold, covAfter)
	if err != nil {
		return nil, err
	}

	if covBefore.Gt(covAfter) {
		return wdiv(
			sub(slippageAfter, slippageBefore),
			sub(covBefore, covAfter),
		)
	}

	return wdiv(
		sub(slippageBefore, slippageAfter),
		sub(covAfter, covBefore),
	)
}

// _swappingSlippage
// https://github.com/platypus-finance/core/blob/ce7a98d5a12aa54d3f9b31777b6dde8f1f771318/contracts/pool/Core.sol#L100
func _swappingSlippage(
	si *uint256.Int,
	sj *uint256.Int,
) *uint256.Int {
	return sub(add(WAD, si), sj)
}

// _haircut
// https://github.com/platypus-finance/core/blob/ce7a98d5a12aa54d3f9b31777b6dde8f1f771318/contracts/pool/Core.sol#L111
func _haircut(
	amount *uint256.Int,
	rate *uint256.Int,
) *uint256.Int {
	return wmul(amount, rate)
}

// _dividend
// https://github.com/platypus-finance/core/blob/ce7a98d5a12aa54d3f9b31777b6dde8f1f771318/contracts/pool/Core.sol#L121
func _dividend(amount *uint256.Int, ratio *uint256.Int) *uint256.Int {
	return wmul(amount, sub(WAD, ratio))
}
