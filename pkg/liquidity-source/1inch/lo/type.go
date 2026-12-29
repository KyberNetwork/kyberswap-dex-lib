package lo1inch

import (
	"github.com/ethereum/go-ethereum/common"
	"github.com/holiman/uint256"
	"github.com/samber/lo"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/1inch/lo/helper"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/1inch/lo/helper/utils"
)

type ChainID uint

type SwapSide int

const (
	SwapSideTakeToken0 SwapSide = iota
	SwapSideTakeToken1
	SwapSideUnknown
)

type Order struct {
	Signature            string       `json:"signature"`
	OrderHash            string       `json:"orderHash"`
	RemainingMakerAmount *uint256.Int `json:"remainingMakerAmount"`
	MakerBalance         *uint256.Int `json:"makerBalance"`
	MakerAllowance       *uint256.Int `json:"makerAllowance"`
	MakerAsset           string       `json:"makerAsset"`
	TakerAsset           string       `json:"takerAsset"`
	Salt                 string       `json:"salt"`
	Receiver             string       `json:"receiver"`
	MakingAmount         *uint256.Int `json:"makingAmount"`
	TakingAmount         *uint256.Int `json:"takingAmount"`
	Maker                string       `json:"maker"`
	Extension            string       `json:"extension"`
	MakerTraits          string       `json:"makerTraits"`
	IsMakerContract      bool         `json:"isMakerContract"`
	TakerRate            float64      `json:"-"` // We will not save this field in the datastore, but we need it for filtering the orders

	RemainingTakerAmount *uint256.Int `json:"-"`
	RateWithGasFee       float64      `json:"-"`
	Rate                 float64      `json:"-"`

	// for calc taking & making amount after fee
	ExtensionInstance *helper.Extension         `json:"-"`
	FeeTakerExtension *helper.FeeTakerExtension `json:"-"`

	MakerTraitsInstance *helper.MakerTraits `json:"-"`
}

type StaticExtra struct {
	Token0        string `json:"token0"`
	Token1        string `json:"token1"`
	RouterAddress string `json:"routerAddress"`
	// TakerAddress should be whitelisted by 1inch team
	// for example: the 1inch team mine a NFT to the executor contract, so takerAddress = Executor Address
	TakerAddress string `json:"takerAddress"`
	// TakerTargetInteraction
	// Call back target interaction, use in case that we don't use KS Aggregator to check min amount out.
	// It's should be the reserve fund contract address.
	TakerTargetInteraction string `json:"takerTargetInteraction"`
}

type Extra struct {
	TakeToken0Orders []*Order `json:"takeToken0Orders"`
	TakeToken1Orders []*Order `json:"takeToken1Orders"`
}

type SwapInfo struct {
	AmountIn     string             `json:"amountIn"`
	SwapSide     SwapSide           `json:"swapSide"`
	FilledOrders []*FilledOrderInfo `json:"filledOrders"`
}

type FilledOrderInfo struct {
	Signature            string       `json:"signature"`
	OrderHash            string       `json:"orderHash"`
	RemainingMakerAmount *uint256.Int `json:"remainingMakerAmount"`
	MakerBalance         *uint256.Int `json:"makerBalance"`
	MakerAllowance       *uint256.Int `json:"makerAllowance"`
	MakerAsset           string       `json:"makerAsset"`
	TakerAsset           string       `json:"takerAsset"`
	Salt                 string       `json:"salt"`
	Receiver             string       `json:"receiver"`
	MakingAmount         *uint256.Int `json:"makingAmount"`
	TakingAmount         *uint256.Int `json:"takingAmount"`
	Maker                string       `json:"maker"`
	Extension            string       `json:"extension"`
	MakerTraits          string       `json:"makerTraits"`
	IsMakerContract      bool         `json:"isMakerContract"`

	// Some extra fields compared to Order

	// FilledMakingAmount is the amount of maker asset that has been filled
	// But keep in mind that this is just the amount that has been filled after ONE CalcAmtOut call, not the total amount that has been filled in this order
	FilledMakingAmount *uint256.Int `json:"filledMakingAmount"`

	// FilledTakingAmount is the amount of taker asset that has been filled
	// But keep in mind that this is just the amount that has been filled after ONE CalcAmtOut call, not the total amount that has been filled in this order
	FilledTakingAmount *uint256.Int `json:"filledTakingAmount"`

	IsBackup bool `json:"isBackup"`
}

type MetaInfo struct {
	ApprovalAddress        string `json:"approvalAddress"`
	TakerTargetInteraction string `json:"takerTargetInteraction"`
	BlockNumber            uint64 `json:"blockNumber"`
}

func (o *Order) GetMakerAsset() string {
	return o.MakerAsset
}

func (o *Order) GetTakerAsset() string {
	return o.TakerAsset
}

// The amount accessors serve order sorting and filtering in services outside this library. The getters return the
// order's own integers: do not change them.
func (o *Order) GetMakingAmount() *uint256.Int {
	return o.MakingAmount
}

func (o *Order) GetTakingAmount() *uint256.Int {
	return o.TakingAmount
}

func (o *Order) GetAvailableMakingAmount() *uint256.Int {
	return o.RemainingMakerAmount
}

func (o *Order) SetAvailableMakingAmount(amount *uint256.Int) {
	o.RemainingMakerAmount = amount
}

func (o *Order) GetRemainingTakingAmount() *uint256.Int {
	return o.RemainingTakerAmount
}

func (o *Order) SetRemainingTakingAmount(amount *uint256.Int) {
	o.RemainingTakerAmount = amount
}

func (o *Order) GetFilledMakingAmount() *uint256.Int {
	return new(uint256.Int)
}

func (o *Order) GetRateWithGasFee() float64 {
	return o.RateWithGasFee
}

func (o *Order) SetRateWithGasFee(r float64) {
	o.RateWithGasFee = r
}

func (o *Order) GetRate() float64 {
	return o.Rate
}

func (o *Order) SetRate(r float64) {
	o.Rate = r
}

func (o *Order) CalcTakingAmount(
	taker common.Address,
	makingAmount *uint256.Int,
) (*uint256.Int, error) {
	// if the order only allow full fill, we need to return error
	if o.MakerTraitsInstance != nil && !o.MakerTraitsInstance.IsPartialFillAllowed() {
		if makingAmount.Cmp(o.MakingAmount) != 0 {
			return nil, ErrOnlyAllowFullFill
		}

		return o.TakingAmount, nil
	}

	takingAmount := utils.CalcTakingAmount(
		makingAmount,
		o.MakingAmount,
		o.TakingAmount,
	)

	if o.ExtensionInstance == nil || o.ExtensionInstance.IsEmpty() || o.FeeTakerExtension == nil {
		return takingAmount, nil
	}

	return o.FeeTakerExtension.GetTakingAmount(taker, takingAmount), nil
}

func (o *Order) CalcMakingAmount(
	taker common.Address,
	takingAmount *uint256.Int,
) (*uint256.Int, error) {
	// if the order only allow full fill, we need to return error
	if o.MakerTraitsInstance != nil && !o.MakerTraitsInstance.IsPartialFillAllowed() {
		if takingAmount.Cmp(o.TakingAmount) != 0 {
			return nil, ErrOnlyAllowFullFill
		}

		return o.MakingAmount, nil
	}

	makingAmount := utils.CalcMakingAmount(
		takingAmount,
		o.MakingAmount,
		o.TakingAmount,
	)

	// if there is no extension, we can return the making amount trivially
	if o.ExtensionInstance == nil || o.ExtensionInstance.IsEmpty() || o.FeeTakerExtension == nil {
		return makingAmount, nil
	}

	return o.FeeTakerExtension.GetMakingAmount(taker, makingAmount), nil
}

func (o *Order) GetOrderHash() string {
	return o.OrderHash
}

func (o *Order) GetMaker() string {
	return o.Maker
}

func (o *Order) SetRemainingMakerAmount(rpcValue *uint256.Int) {
	o.RemainingMakerAmount = lo.CoalesceOrEmpty(rpcValue, o.MakingAmount)
}

func (o *Order) SetMakerBalance(rpcValue *uint256.Int) {
	o.MakerBalance = lo.CoalesceOrEmpty(rpcValue, new(uint256.Int)) // unknown counts as empty, see IsValid
}

func (o *Order) IsValid() bool {
	return o.RemainingMakerAmount.Sign() > 0 && o.MakerBalance.Sign() > 0
}

func (o *Order) GetRouterContract() string {
	return ""
}
