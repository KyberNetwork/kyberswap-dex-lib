package wcm

import (
	"github.com/holiman/uint256"

	big256 "github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/big256"

	"github.com/ethereum/go-ethereum/common"
)

const (
	priceScaleBits = 5
	priceScaleMask = (1 << priceScaleBits) - 1
)

func decodePrice(packed *uint256.Int) *uint256.Int {
	if packed == nil {
		return Zero
	}
	u := packed.Uint64()
	scale := u & priceScaleMask
	mantissa := u >> priceScaleBits
	out := uint256.NewInt(mantissa)
	exp := 18 - int(scale)
	if exp > 0 {
		out.Mul(out, big256.TenPow(exp))
	} else if exp < 0 {
		out.Div(out, big256.TenPow(-exp))
	}
	return out
}

func decodeDepthChartBucket(packed *uint256.Int) (
	price1, qty1, price2, qty2 *uint256.Int,
) {
	if packed == nil {
		return Zero, Zero, Zero, Zero
	}

	qty1 = new(uint256.Int).Rsh(packed, uint(DepthQty1Shift))
	qty1.And(qty1, Mask64)
	price1Packed := new(uint256.Int).Rsh(packed, uint(DepthPrice1Shift))
	price1Packed.And(price1Packed, Mask64)
	price1 = decodePrice(price1Packed)

	qty2 = new(uint256.Int).Rsh(packed, uint(DepthQty2Shift))
	qty2.And(qty2, Mask64)
	price2 = decodePrice(new(uint256.Int).And(packed, Mask64))

	return price1, qty1, price2, qty2
}

func decodeBestBidOffer(packed *uint256.Int) (sellPrice, sellQty, buyPrice, buyQty *uint256.Int) {
	if packed == nil {
		return Zero, Zero, Zero, Zero
	}
	sellPrice = decodePrice(new(uint256.Int).And(packed, Mask64))
	sellQty = new(uint256.Int).Rsh(packed, uint(DepthQty2Shift))
	sellQty.And(sellQty, Mask64)
	buyPricePacked := new(uint256.Int).Rsh(packed, uint(DepthPrice1Shift))
	buyPricePacked.And(buyPricePacked, Mask64)
	buyPrice = decodePrice(buyPricePacked)
	buyQty = new(uint256.Int).Rsh(packed, uint(DepthQty1Shift))
	buyQty.And(buyQty, Mask64)
	return sellPrice, sellQty, buyPrice, buyQty
}

func UnpackVaultTokenConfig(packed *uint256.Int) (
	tokenId uint32,
	positionDecimals uint8,
	erc20Decimals uint8,
	tokenAddress string,
) {
	if packed == nil {
		return 0, 0, 0, ""
	}
	tokenIdBig := new(uint256.Int).Rsh(packed, uint(VaultTokenIdShift))
	tokenIdBig.And(tokenIdBig, Mask32)
	tokenId = uint32(tokenIdBig.Uint64())

	posDecBig := new(uint256.Int).Rsh(packed, uint(VaultPositionDecimalsShift))
	posDecBig.And(posDecBig, Mask8)
	positionDecimals = uint8(posDecBig.Uint64())

	erc20DecBig := new(uint256.Int).Rsh(packed, uint(VaultErc20DecimalsShift))
	erc20DecBig.And(erc20DecBig, Mask8)
	erc20Decimals = uint8(erc20DecBig.Uint64())

	tokenAddress = common.Address(packed.Bytes20()).Hex()
	return tokenId, positionDecimals, erc20Decimals, tokenAddress
}

func UnpackOrderBookConfig(packed *uint256.Int) (takerFeeRaw, fromMaxFee, toMaxFee *uint256.Int) {
	if packed == nil {
		return nil, nil, nil
	}

	takerFeeRaw = new(uint256.Int).Rsh(packed, uint(ConfigTakerFeeShift))
	takerFeeRaw.And(takerFeeRaw, Mask16)

	fromMaxFee = new(uint256.Int).Rsh(packed, uint(ConfigFromMaxFeeShift))
	fromMaxFee.And(fromMaxFee, Mask64)

	toMaxFee = new(uint256.Int).Rsh(packed, uint(ConfigToMaxFeeShift))
	toMaxFee.And(toMaxFee, Mask64)

	return takerFeeRaw, fromMaxFee, toMaxFee
}

func scaleAmountDecimals(amount *uint256.Int, fromDecimals, toDecimals uint8) *uint256.Int {
	return scaleAmountDecimalsRounding(amount, fromDecimals, toDecimals, false)
}

func scaleAmountDecimalsRounding(amount *uint256.Int, fromDecimals, toDecimals uint8, roundUp bool) *uint256.Int {
	if amount == nil {
		return Zero
	}
	// saturate on overflow: a saturated amount fails later as insufficient liquidity
	out := new(uint256.Int).Set(amount)
	if toDecimals == fromDecimals {
		return out
	}
	if toDecimals > fromDecimals {
		if _, over := out.MulOverflow(out, big256.TenPow(int(toDecimals-fromDecimals))); over {
			out.SetAllOne()
		}
		return out
	}

	var rem uint256.Int
	out.DivMod(out, big256.TenPow(int(fromDecimals-toDecimals)), &rem)
	if roundUp && !rem.IsZero() {
		out.AddUint64(out, 1)
	}
	return out
}
