package pandafun

import "github.com/holiman/uint256"

type Extra struct {
	Graduated                  bool         `json:"graduated"`
	MinTradeSize               *uint256.Int `json:"minTradeSize"`
	AmountInBuyRemainingTokens *uint256.Int `json:"amountInBuyRemainingTokens"`
	Liquidity                  *uint256.Int `json:"liquidity"`
	BuyFee                     *uint256.Int `json:"buyFee"`
	SellFee                    *uint256.Int `json:"sellFee"`
	SqrtPa                     *uint256.Int `json:"sqrtPa"`
	SqrtPb                     *uint256.Int `json:"sqrtPb"`
}

type PoolFees struct {
	BuyFee           uint16
	SellFee          uint16
	GraduationFee    uint16
	DeployerFeeShare uint16
}

type Metadata struct {
	Offset int `json:"offset"`
}
