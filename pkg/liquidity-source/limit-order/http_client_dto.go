package limitorder

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/big256"
)

const (
	listOrdersEndpoint      = "/read-partner/api/v1/orders"
	listAllPairsEndpoint    = "/read-partner/api/v1/orders/pairs"
	getOpSignaturesEndpoint = "/read-partner/api/v1/orders/operator-signature"
)

type (
	listOrdersResult struct {
		Code    int             `json:"code"`
		Message string          `json:"message"`
		Data    *listOrdersData `json:"data"`
	}

	getOpSignaturesResult struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
		Data    *struct {
			OperatorSignatures []*operatorSignatures `json:"orders"`
		} `json:"data"`
	}

	listAllPairsResult struct {
		Code    int               `json:"code"`
		Message string            `json:"message"`
		Data    *listAllPairsData `json:"data"`
	}

	listAllPairsData struct {
		Pairs []*limitOrderPair `json:"pairs"`
	}

	limitOrderPair struct {
		MakerAsset      string `json:"makerAsset"`
		TakeAsset       string `json:"takerAsset"`
		ContractAddress string `json:"contractAddress"`
	}

	listOrdersData struct {
		Orders []*orderData `json:"orders"`
	}

	orderData struct {
		ID                   int64  `json:"id"`
		ChainID              string `json:"chainId"`
		OrderHash            string `json:"orderHash"`
		Salt                 string `json:"salt"`
		Signature            string `json:"signature"`
		MakerAsset           string `json:"makerAsset"`
		TakerAsset           string `json:"takerAsset"`
		Maker                string `json:"maker"`
		Receiver             string `json:"receiver"`
		AllowedSenders       string `json:"allowedSenders"`
		MakingAmount         string `json:"makingAmount"`
		TakingAmount         string `json:"takingAmount"`
		FilledMakingAmount   string `json:"filledMakingAmount"`
		FilledTakingAmount   string `json:"filledTakingAmount"`
		FeeConfig            string `json:"feeConfig"`
		FeeRecipient         string `json:"feeRecipient"`
		MakerTokenFeePercent string `json:"makerTokenFeePercent"`
		MakerAssetData       string `json:"makerAssetData"`
		TakerAssetData       string `json:"takerAssetData"`
		GetMakerAmount       string `json:"getMakerAmount"`
		GetTakerAmount       string `json:"getTakerAmount"`
		Predicate            string `json:"predicate"`
		Permit               string `json:"permit"`
		Interaction          string `json:"interaction"`
		ExpiredAt            int64  `json:"expiredAt"`
		IsTakerAssetFee      bool   `json:"isTakerAssetFee"`

		AvailableMakingAmount string `json:"availableMakingAmount"`
		MakerBalanceAllowance string `json:"makerBalanceAllowance"`
	}

	listOrdersFilter struct {
		ChainID             ChainID
		MakerAsset          string
		TakerAsset          string
		ContractAddress     string
		ExcludeExpiredOrder bool

		IncludeInsufficientBalanceOrder bool
	}

	order struct {
		ID                   int64        `json:"id"`
		ChainID              string       `json:"chainId"`
		OrderHash            string       `json:"orderHash"`
		Salt                 string       `json:"salt"`
		Signature            string       `json:"signature"`
		MakerAsset           string       `json:"makerAsset"`
		TakerAsset           string       `json:"takerAsset"`
		Maker                string       `json:"maker"`
		Receiver             string       `json:"receiver"`
		AllowedSenders       string       `json:"allowedSenders"`
		MakingAmount         *uint256.Int `json:"makingAmount"`
		TakingAmount         *uint256.Int `json:"takingAmount"`
		FeeConfig            *uint256.Int `json:"feeConfig"`
		FeeRecipient         string       `json:"feeRecipient"`
		FilledMakingAmount   *uint256.Int `json:"filledMakingAmount"`
		FilledTakingAmount   *uint256.Int `json:"filledTakingAmount"`
		MakerTokenFeePercent uint32       `json:"makerTokenFeePercent"`
		MakerAssetData       string       `json:"makerAssetData"`
		TakerAssetData       string       `json:"takerAssetData"`
		GetMakerAmount       string       `json:"getMakerAmount"`
		GetTakerAmount       string       `json:"getTakerAmount"`
		Predicate            string       `json:"predicate"`
		Permit               string       `json:"permit"`
		Interaction          string       `json:"interaction"`
		ExpiredAt            int64        `json:"expiredAt"`
		IsTakerAssetFee      bool         `json:"isTakerAssetFee"`

		AvailableMakingAmount *uint256.Int `json:"availableMakingAmount"`

		// min(balance, allowance) of `maker` for `makerAsset`
		// (this is a global property for a pair of maker:makerAsset, but LO backend will return it for each order)
		MakerBalanceAllowance *uint256.Int `json:"makerBalanceAllowance"`
	}

	operatorSignatures struct {
		ID                         int64  `json:"id"`
		ChainID                    string `json:"chainId"`
		OperatorSignature          string `json:"operatorSignature"`
		OperatorSignatureExpiredAt int64  `json:"operatorSignatureExpiredAt"`
	}
)

func toOrder(ordersData []*orderData) ([]*order, error) {
	result := make([]*order, len(ordersData))
	for i, o := range ordersData {
		result[i] = &order{
			ID:              o.ID,
			Salt:            o.Salt,
			ChainID:         o.ChainID,
			Signature:       o.Signature,
			MakerAsset:      o.MakerAsset,
			TakerAsset:      o.TakerAsset,
			Maker:           o.Maker,
			Receiver:        o.Receiver,
			AllowedSenders:  o.AllowedSenders,
			FeeRecipient:    o.FeeRecipient,
			MakerAssetData:  o.MakerAssetData,
			TakerAssetData:  o.TakerAssetData,
			GetMakerAmount:  o.GetMakerAmount,
			GetTakerAmount:  o.GetTakerAmount,
			Predicate:       o.Predicate,
			Permit:          o.Permit,
			Interaction:     o.Interaction,
			ExpiredAt:       o.ExpiredAt,
			IsTakerAssetFee: o.IsTakerAssetFee,
		}
		makerTokenFeePercent, err := strconv.ParseInt(o.MakerTokenFeePercent, 10, 32)
		if err != nil {
			return nil, fmt.Errorf("parsing makerTokenFeePercent error by %s", err.Error())
		}
		result[i].MakerTokenFeePercent = uint32(makerTokenFeePercent)
		takingAmount, err := uint256.FromDecimal(o.TakingAmount)
		if err != nil {
			return nil, fmt.Errorf("invalid takingAmount")
		}
		makingAmount, err := uint256.FromDecimal(o.MakingAmount)
		if err != nil {
			return nil, fmt.Errorf("invalid makingAmount")
		}
		if len(o.FeeConfig) > 0 {
			feeConfig, err := uint256.FromDecimal(o.FeeConfig)
			if err != nil {
				return nil, fmt.Errorf("invalid feeConfig %v", o.FeeConfig)
			}
			result[i].FeeConfig = feeConfig
		}
		if len(o.FilledTakingAmount) > 0 {
			filledTakingAmount, err := uint256.FromDecimal(o.FilledTakingAmount)
			if err != nil {
				return nil, fmt.Errorf("parsing filledTakingAmount error")
			}
			result[i].FilledTakingAmount = filledTakingAmount
		}
		if len(o.FilledMakingAmount) > 0 {
			filledMakingAmount, err := uint256.FromDecimal(o.FilledMakingAmount)
			if err != nil {
				return nil, fmt.Errorf("invalid filledMakingAmount")
			}
			result[i].FilledMakingAmount = filledMakingAmount
		}
		if len(o.AvailableMakingAmount) > 0 {
			availableMakingAmount, err := parseBalance(o.AvailableMakingAmount)
			if err != nil {
				return nil, fmt.Errorf("invalid availableMakingAmount")
			}
			result[i].AvailableMakingAmount = availableMakingAmount
		}
		if len(o.MakerBalanceAllowance) > 0 {
			makerBalanceAllowance, err := parseBalance(o.MakerBalanceAllowance)
			if err != nil {
				return nil, fmt.Errorf("invalid makerBalanceAllowance")
			}
			result[i].MakerBalanceAllowance = makerBalanceAllowance
		}
		result[i].TakingAmount = takingAmount
		result[i].MakingAmount = makingAmount
	}
	return result, nil
}

// remainingAmount loads o's terms into t, sets own to the making o itself can still fill and
// making/taking to what it can fill within its maker's balance, and reports whether both are
// positive.
func (o *order) remainingAmount(t *orderTerms, own, making, taking *uint256.Int, limit pool.SwapLimit,
	usedByMaker map[string]uint256.Int) bool {
	setAmount(&t.making, o.MakingAmount)
	setAmount(&t.taking, o.TakingAmount)
	t.feePct.SetUint64(uint64(o.MakerTokenFeePercent))
	t.takerAssetFee = o.IsTakerAssetFee

	if o.AvailableMakingAmount == nil {
		var filled uint256.Int
		if !setAmount(&filled, o.FilledMakingAmount) {
			return false
		} else if _, underflow := own.SubOverflow(&t.making, &filled); underflow {
			return false
		}
		making.Set(own)
	} else if !setAmount(own, o.AvailableMakingAmount) {
		return false
	} else if making.Set(own); limit != nil && !o.capByMakerBalance(making, limit, usedByMaker) {
		return false
	}
	// the executor sends floor(remaining making * order.TakingAmount / order.MakingAmount)
	big256.MulDivDown(taking, making, &t.taking, &t.making)

	return !making.IsZero() && !taking.IsZero()
}

// capByMakerBalance caps making at what o's maker has left: its balance in limit less what this
// quote already used of it (another order of the maker, same makerAsset, other takerAsset,
// may have used it). A maker missing from the limit has no balance left. Callers skip this
// without a limit, as for a pool stored before maker balances were tracked.
func (o *order) capByMakerBalance(making *uint256.Int, limit pool.SwapLimit,
	usedByMaker map[string]uint256.Int) bool {
	limitBalance := limit.GetLimit(NewMakerAndAsset(o.Maker, o.MakerAsset))
	if limitBalance == nil {
		return false
	}
	// Copy the limit value: the subtraction must not write into the shared limit.
	var balance uint256.Int
	balance.Set(limitBalance)
	used := usedByMaker[o.Maker]
	if _, underflow := balance.SubOverflow(&balance, &used); underflow {
		return false
	}
	if making.Gt(&balance) {
		making.Set(&balance)
	}
	return true
}

// parseBalance reads a balance from the API. A negative one holds nothing, so it reads as zero.
func parseBalance(s string) (*uint256.Int, error) {
	if digits, negative := strings.CutPrefix(s, "-"); negative {
		if _, err := uint256.FromDecimal(digits); err != nil {
			return nil, err
		}
		return new(uint256.Int), nil
	}
	return uint256.FromDecimal(s)
}
