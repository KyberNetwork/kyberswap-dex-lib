package wcm

import (
	"slices"
	"strings"

	"github.com/holiman/uint256"

	big256 "github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/big256"

	"github.com/goccy/go-json"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
)

type PoolSimulator struct {
	pool.Sim
	StaticExtra StaticExtra
	Extra       Extra
	Gas         Gas

	buyTokenDecs, payTokenDecs uint8
}

var _ = pool.RegisterFactory0(DexType, NewPoolSimulator)

func NewPoolSimulator(entityPool entity.Pool) (*PoolSimulator, error) {
	var staticExtra StaticExtra
	if err := json.Unmarshal([]byte(entityPool.StaticExtra), &staticExtra); err != nil {
		return nil, err
	}
	var extra Extra
	if err := json.Unmarshal([]byte(entityPool.Extra), &extra); err != nil {
		return nil, err
	}
	sim, err := pool.SimFromEntity(entityPool)
	if err != nil {
		return nil, err
	}

	return &PoolSimulator{
		Sim:          sim,
		StaticExtra:  staticExtra,
		Extra:        extra,
		Gas:          DefaultGas,
		buyTokenDecs: entityPool.Tokens[0].Decimals,
		payTokenDecs: entityPool.Tokens[1].Decimals,
	}, nil
}

func (s *PoolSimulator) CalcAmtOut(param pool.CalcAmtOutParams) (*pool.CalcAmtOutResult, error) {
	if !s.isValidTokenPair(param.TokenAmountIn.Token, param.TokenOut) {
		return nil, ErrInvalidTokenPair
	}
	if s.Extra.IsHalted {
		return nil, ErrPoolHalted
	}
	isBuy := s.isBuyOrder(param.TokenAmountIn.Token, param.TokenOut)

	amountIn := param.TokenAmountIn.Amount

	var amountOut, grossBase, grossQuote *uint256.Int
	var totalGrossBasePD *uint256.Int
	var executedLevels int
	var err error

	if isBuy {
		walkInput := scaleAmountDecimals(&amountIn, s.payTokenDecs, s.StaticExtra.BuyTokenPositionDecimals)

		totalGrossBasePD, executedLevels, err = s.executeAskOrders(walkInput)
		if err != nil {
			return nil, err
		}

		if s.Extra.MinOrderQuantity != nil && totalGrossBasePD.Lt(s.Extra.MinOrderQuantity) {
			return nil, ErrQuantityTooLow
		}

		feeBasePD := calcSpotFee(totalGrossBasePD, s.Extra.TakerFeeMultiplier, s.Extra.FromMaxFee)
		totalNetBasePD := new(uint256.Int).Sub(totalGrossBasePD, feeBasePD)

		amountOut = scaleAmountDecimals(totalNetBasePD, s.StaticExtra.BuyTokenPositionDecimals, s.buyTokenDecs)

		grossBase = scaleAmountDecimals(totalGrossBasePD, s.StaticExtra.BuyTokenPositionDecimals, s.buyTokenDecs)
		grossQuote = &amountIn
	} else {
		grossBase = scaleAmountDecimals(&amountIn, s.buyTokenDecs, s.StaticExtra.BuyTokenPositionDecimals)

		if s.Extra.MinOrderQuantity != nil && grossBase.Lt(s.Extra.MinOrderQuantity) {
			return nil, ErrQuantityTooLow
		}

		var totalGrossQuotePD *uint256.Int
		totalGrossQuotePD, executedLevels, err = s.executeBidOrders(grossBase)
		if err != nil {
			return nil, err
		}

		toMaxFeeBuyPD := scaleAmountDecimals(s.Extra.ToMaxFee, s.StaticExtra.PayTokenPositionDecimals, s.StaticExtra.BuyTokenPositionDecimals)
		feeQuotePD := calcSpotFee(totalGrossQuotePD, s.Extra.TakerFeeMultiplier, toMaxFeeBuyPD)
		totalNetQuotePD := new(uint256.Int).Sub(totalGrossQuotePD, feeQuotePD)

		amountOut = scaleAmountDecimals(totalNetQuotePD, s.StaticExtra.BuyTokenPositionDecimals, s.payTokenDecs)

		grossBase = &amountIn
		grossQuote = scaleAmountDecimals(totalGrossQuotePD, s.StaticExtra.BuyTokenPositionDecimals, s.payTokenDecs)
	}

	if amountOut.IsZero() {
		return nil, ErrAmountOutTooSmall
	}

	gas := s.Gas.Base + int64(executedLevels)*s.Gas.Level

	return &pool.CalcAmtOutResult{
		TokenAmountOut: &pool.TokenAmt{
			Token:  param.TokenOut,
			Amount: *amountOut,
		},
		Gas: gas,
		SwapInfo: SwapInfo{
			IsBuy:          isBuy,
			ExecutedLevels: executedLevels,
			GrossBase:      grossBase,
			GrossQuote:     grossQuote,
		},
	}, nil
}

func (s *PoolSimulator) CalcAmtIn(param pool.CalcAmtInParams) (*pool.CalcAmtInResult, error) {
	if !s.isValidTokenPair(param.TokenIn, param.TokenAmountOut.Token) {
		return nil, ErrInvalidTokenPair
	}
	if s.Extra.IsHalted {
		return nil, ErrPoolHalted
	}

	if param.TokenAmountOut.Amount.IsZero() {
		return nil, ErrInvalidAmountOut
	}

	isBuy := s.isBuyOrder(param.TokenIn, param.TokenAmountOut.Token)

	var amountIn *uint256.Int
	var err error
	var executedLevels int
	var amountInVal, grossBaseVal, grossQuoteVal *uint256.Int

	if isBuy {
		netBase := scaleAmountDecimalsRounding(&param.TokenAmountOut.Amount, s.buyTokenDecs, s.StaticExtra.BuyTokenPositionDecimals, true)

		grossBase := s.getGrossAmount(netBase, s.Extra.TakerFeeMultiplier, s.Extra.FromMaxFee)

		amountInVal, executedLevels, err = s.calculateQuoteTokenNeeded(grossBase)
		if err != nil {
			return nil, err
		}

		if s.Extra.MinOrderQuantity != nil && grossBase.Lt(s.Extra.MinOrderQuantity) {
			return nil, ErrQuantityTooLow
		}
		amountIn = scaleAmountDecimalsRounding(amountInVal, s.StaticExtra.BuyTokenPositionDecimals, s.payTokenDecs, true)

		grossBaseVal = scaleAmountDecimals(grossBase, s.StaticExtra.BuyTokenPositionDecimals, s.buyTokenDecs)
		grossQuoteVal = amountIn
	} else {
		netQuote := scaleAmountDecimalsRounding(&param.TokenAmountOut.Amount, s.payTokenDecs, s.StaticExtra.PayTokenPositionDecimals, true)

		grossQuote := s.getGrossAmount(netQuote, s.Extra.TakerFeeMultiplier, s.Extra.ToMaxFee)

		grossQuoteBasePD := scaleAmountDecimals(grossQuote, s.StaticExtra.PayTokenPositionDecimals, s.StaticExtra.BuyTokenPositionDecimals)

		amountInVal, executedLevels, err = s.calculateBaseTokenNeeded(grossQuoteBasePD)
		if err != nil {
			return nil, err
		}

		if s.Extra.MinOrderQuantity != nil && amountInVal.Lt(s.Extra.MinOrderQuantity) {
			return nil, ErrQuantityTooLow
		}

		amountIn = scaleAmountDecimalsRounding(amountInVal, s.StaticExtra.BuyTokenPositionDecimals, s.buyTokenDecs, true)

		grossBaseVal = amountIn
		grossQuoteVal = scaleAmountDecimals(grossQuote, s.StaticExtra.PayTokenPositionDecimals, s.payTokenDecs)
	}

	return &pool.CalcAmtInResult{
		TokenAmountIn: &pool.TokenAmt{
			Token:  param.TokenIn,
			Amount: *amountIn,
		},
		Gas: s.Gas.Base + int64(executedLevels)*s.Gas.Level,
		SwapInfo: SwapInfo{
			IsBuy:          isBuy,
			ExecutedLevels: executedLevels,
			GrossBase:      grossBaseVal,
			GrossQuote:     grossQuoteVal,
		},
	}, nil
}

func (s *PoolSimulator) getGrossAmount(net, takerFeeMultiplier, maxFee *uint256.Int) *uint256.Int {
	if takerFeeMultiplier.IsZero() {
		return new(uint256.Int).Set(net)
	}

	if maxFee != nil {
		grossWithMax, over := new(uint256.Int).AddOverflow(net, maxFee)
		if over {
			return grossWithMax.SetAllOne()
		}
		var fee uint256.Int
		if !big256.MulDivDown(&fee, grossWithMax, takerFeeMultiplier, FeeDivisor).Lt(maxFee) {
			return grossWithMax
		}
	}

	var denom uint256.Int
	denom.Sub(FeeDivisor, takerFeeMultiplier)

	gross, over := new(uint256.Int).MulOverflow(net, FeeDivisor)
	if over {
		return gross.SetAllOne()
	}
	return big256.DivUp(gross, &denom)
}

func (s *PoolSimulator) UpdateState(params pool.UpdateStateParams) {
	if params.TokenAmountIn.Amount.IsZero() {
		return
	}
	si, ok := params.SwapInfo.(SwapInfo)
	if !ok {
		return
	}

	baseAmountPD := scaleAmountDecimals(si.GrossBase, s.buyTokenDecs, s.StaticExtra.BuyTokenPositionDecimals)

	if si.IsBuy {
		s.Extra.OrderBook.Asks = s.reduceOrders(s.Extra.OrderBook.Asks, baseAmountPD)
	} else {
		s.Extra.OrderBook.Bids = s.reduceOrders(s.Extra.OrderBook.Bids, baseAmountPD)
	}

	baseRes, quoteRes := s.calculateLiquidity()
	s.Info.Reserves = []uint256.Int{*baseRes, *quoteRes}
}

func (s *PoolSimulator) reduceOrders(levels []OrderBookLevel, baseAmountPD *uint256.Int) []OrderBookLevel {
	if baseAmountPD == nil || baseAmountPD.IsZero() {
		return levels
	}
	remaining := new(uint256.Int).Set(baseAmountPD)
	for i := range levels {
		if remaining.IsZero() {
			break
		}
		level := &levels[i]
		if !remaining.Lt(level.Quantity) {
			remaining.Sub(remaining, level.Quantity)
			level.Quantity.Clear()
		} else {
			level.Quantity.Sub(level.Quantity, remaining)
			remaining.Clear()
		}
	}
	return compactLevels(levels)
}

func (s *PoolSimulator) calculateLiquidity() (*uint256.Int, *uint256.Int) {
	baseReservePD := new(uint256.Int)
	for _, ask := range s.Extra.OrderBook.Asks {
		baseReservePD.Add(baseReservePD, ask.Quantity)
	}
	baseReserve := scaleAmountDecimals(baseReservePD, s.StaticExtra.BuyTokenPositionDecimals, s.buyTokenDecs)

	quoteReservePD := new(uint256.Int)
	for _, bid := range s.Extra.OrderBook.Bids {
		quoteAmountPD := new(uint256.Int).Mul(bid.Quantity, bid.Price)
		quoteAmountPD.Div(quoteAmountPD, PricePrecisionMultiplier)
		quoteReservePD.Add(quoteReservePD, quoteAmountPD)
	}
	quoteReserve := scaleAmountDecimals(quoteReservePD, s.StaticExtra.BuyTokenPositionDecimals, s.payTokenDecs)

	return baseReserve, quoteReserve
}

func compactLevels(levels []OrderBookLevel) []OrderBookLevel {
	n := 0
	for i := range levels {
		if levels[i].Quantity != nil && !levels[i].Quantity.IsZero() {
			if n != i {
				levels[n] = levels[i]
			}
			n++
		}
	}
	return levels[:n]
}

func (s *PoolSimulator) GetMetaInfo(tokenIn, tokenOut string) any {
	return pool.MetaInfo{
		ApprovalAddress: s.StaticExtra.Router,
		BlockNumber:     s.Info.BlockNumber,
	}
}

func (s *PoolSimulator) CloneState() pool.IPoolSim {
	cloned := *s

	cloned.Info.Reserves = slices.Clone(s.Info.Reserves)

	cloned.Extra.OrderBook.Bids = make([]OrderBookLevel, len(s.Extra.OrderBook.Bids))
	for i, bid := range s.Extra.OrderBook.Bids {
		cloned.Extra.OrderBook.Bids[i] = bid
		cloned.Extra.OrderBook.Bids[i].Quantity = bid.Quantity.Clone()
	}

	cloned.Extra.OrderBook.Asks = make([]OrderBookLevel, len(s.Extra.OrderBook.Asks))
	for i, ask := range s.Extra.OrderBook.Asks {
		cloned.Extra.OrderBook.Asks[i] = ask
		cloned.Extra.OrderBook.Asks[i].Quantity = ask.Quantity.Clone()
	}

	return &cloned
}

func calcSpotFee(quantity, takerFeeMultiplier, maxFee *uint256.Int) *uint256.Int {
	if takerFeeMultiplier.IsZero() {
		return new(uint256.Int)
	}

	fee := new(uint256.Int).Mul(quantity, takerFeeMultiplier)
	fee.Div(fee, FeeDivisor)

	if maxFee != nil && fee.Gt(maxFee) {
		fee = new(uint256.Int).Set(maxFee)
	}
	return fee
}

func (s *PoolSimulator) isValidTokenPair(tokenIn, tokenOut string) bool {
	base, quote := s.baseToken(), s.quoteToken()
	if base == "" || quote == "" {
		return false
	}
	return (strings.EqualFold(tokenIn, quote) && strings.EqualFold(tokenOut, base)) ||
		(strings.EqualFold(tokenIn, base) && strings.EqualFold(tokenOut, quote))
}

func (s *PoolSimulator) isBuyOrder(tokenIn, tokenOut string) bool {
	return strings.EqualFold(tokenIn, s.quoteToken()) &&
		strings.EqualFold(tokenOut, s.baseToken())
}

func (s *PoolSimulator) baseToken() string {
	return s.Info.Tokens[0]
}

func (s *PoolSimulator) quoteToken() string {
	return s.Info.Tokens[1]
}

func (s *PoolSimulator) executeAskOrders(quoteAmount *uint256.Int) (*uint256.Int, int, error) {
	if len(s.Extra.OrderBook.Asks) == 0 {
		return nil, 0, ErrEmptyOrderBook
	}

	remainingQuote := new(uint256.Int).Set(quoteAmount)
	totalBaseReceivedPD := new(uint256.Int)
	executedLevels := 0

	for _, ask := range s.Extra.OrderBook.Asks {
		if remainingQuote.IsZero() {
			break
		}

		quoteNeeded := new(uint256.Int).Mul(ask.Quantity, ask.Price)
		quoteNeeded.Div(quoteNeeded, PricePrecisionMultiplier)

		if !remainingQuote.Lt(quoteNeeded) {
			totalBaseReceivedPD.Add(totalBaseReceivedPD, ask.Quantity)
			remainingQuote.Sub(remainingQuote, quoteNeeded)
			executedLevels++
		} else {
			partialBasePD := new(uint256.Int).Mul(remainingQuote, PricePrecisionMultiplier)
			partialBasePD.Div(partialBasePD, ask.Price)
			totalBaseReceivedPD.Add(totalBaseReceivedPD, partialBasePD)
			remainingQuote.Clear()
			executedLevels++
		}
	}

	if !remainingQuote.IsZero() {
		return nil, 0, ErrInsufficientLiquidity
	}

	return totalBaseReceivedPD, executedLevels, nil
}

func (s *PoolSimulator) executeBidOrders(baseAmount *uint256.Int) (*uint256.Int, int, error) {
	if len(s.Extra.OrderBook.Bids) == 0 {
		return nil, 0, ErrEmptyOrderBook
	}

	remainingBasePD := new(uint256.Int).Set(baseAmount)
	totalQuoteReceivedPD := new(uint256.Int)
	executedLevels := 0

	for _, bid := range s.Extra.OrderBook.Bids {
		if remainingBasePD.IsZero() {
			break
		}

		if !remainingBasePD.Lt(bid.Quantity) {
			quoteReceivedPD := new(uint256.Int).Mul(bid.Quantity, bid.Price)
			quoteReceivedPD.Div(quoteReceivedPD, PricePrecisionMultiplier)
			totalQuoteReceivedPD.Add(totalQuoteReceivedPD, quoteReceivedPD)
			remainingBasePD.Sub(remainingBasePD, bid.Quantity)
			executedLevels++
		} else {
			partialQuotePD := new(uint256.Int).Mul(remainingBasePD, bid.Price)
			partialQuotePD.Div(partialQuotePD, PricePrecisionMultiplier)
			totalQuoteReceivedPD.Add(totalQuoteReceivedPD, partialQuotePD)
			remainingBasePD.Clear()
			executedLevels++
		}
	}

	if !remainingBasePD.IsZero() {
		return nil, 0, ErrInsufficientLiquidity
	}

	return totalQuoteReceivedPD, executedLevels, nil
}

func (s *PoolSimulator) calculateQuoteTokenNeeded(baseAmountWanted *uint256.Int) (*uint256.Int, int, error) {
	if len(s.Extra.OrderBook.Asks) == 0 {
		return nil, 0, ErrEmptyOrderBook
	}

	remainingBase := new(uint256.Int).Set(baseAmountWanted)
	totalQuoteNeeded := new(uint256.Int)
	executedLevels := 0

	for _, ask := range s.Extra.OrderBook.Asks {
		if remainingBase.IsZero() {
			break
		}
		executedLevels++

		if !remainingBase.Lt(ask.Quantity) {
			quoteNeeded := new(uint256.Int).Mul(ask.Quantity, ask.Price)
			quoteNeeded.Div(quoteNeeded, PricePrecisionMultiplier)
			totalQuoteNeeded.Add(totalQuoteNeeded, quoteNeeded)
			remainingBase.Sub(remainingBase, ask.Quantity)
		} else {
			partialQuote := new(uint256.Int).Mul(remainingBase, ask.Price)
			partialQuote.Add(partialQuote, new(uint256.Int).Sub(PricePrecisionMultiplier, One))
			partialQuote.Div(partialQuote, PricePrecisionMultiplier)
			totalQuoteNeeded.Add(totalQuoteNeeded, partialQuote)
			remainingBase.Clear()
		}
	}

	if !remainingBase.IsZero() {
		return nil, 0, ErrInsufficientLiquidity
	}

	return totalQuoteNeeded, executedLevels, nil
}

func (s *PoolSimulator) calculateBaseTokenNeeded(quoteAmountWanted *uint256.Int) (*uint256.Int, int, error) {
	if len(s.Extra.OrderBook.Bids) == 0 {
		return nil, 0, ErrEmptyOrderBook
	}

	remainingQuote := new(uint256.Int).Set(quoteAmountWanted)
	totalBaseNeeded := new(uint256.Int)
	executedLevels := 0

	for _, bid := range s.Extra.OrderBook.Bids {
		if remainingQuote.IsZero() {
			break
		}
		executedLevels++

		maxQuoteFromLevel := new(uint256.Int).Mul(bid.Quantity, bid.Price)
		maxQuoteFromLevel.Div(maxQuoteFromLevel, PricePrecisionMultiplier)

		if !remainingQuote.Lt(maxQuoteFromLevel) {
			totalBaseNeeded.Add(totalBaseNeeded, bid.Quantity)
			remainingQuote.Sub(remainingQuote, maxQuoteFromLevel)
		} else {
			partialBase := new(uint256.Int).Mul(remainingQuote, PricePrecisionMultiplier)
			partialBase.Add(partialBase, new(uint256.Int).Sub(bid.Price, One))
			partialBase.Div(partialBase, bid.Price)
			totalBaseNeeded.Add(totalBaseNeeded, partialBase)
			remainingQuote.Clear()
		}
	}

	if !remainingQuote.IsZero() {
		return nil, 0, ErrInsufficientLiquidity
	}

	return totalBaseNeeded, executedLevels, nil
}
