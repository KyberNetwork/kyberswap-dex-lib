package classical

import (
	"slices"
	"strings"

	"github.com/goccy/go-json"
	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/dodo/shared"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
)

type PoolSimulator struct {
	pool.Sim
	Storage
	Meta Meta
	gas  Gas
}

var _ = pool.RegisterFactory0(PoolType, NewPoolSimulator)

func NewPoolSimulator(entityPool entity.Pool) (*PoolSimulator, error) {
	if len(entityPool.StaticExtra) == 0 {
		return nil, shared.ErrStaticExtraEmpty
	}

	if len(entityPool.Extra) == 0 {
		return nil, shared.ErrExtraEmpty
	}

	var staticExtra shared.StaticExtra
	if err := json.Unmarshal([]byte(entityPool.StaticExtra), &staticExtra); err != nil {
		return nil, err
	}

	var extra shared.V1Extra
	if err := json.Unmarshal([]byte(entityPool.Extra), &extra); err != nil {
		return nil, err
	}

	sim, err := pool.SimFromEntity(entityPool)
	if err != nil {
		return nil, err
	}
	sim.Info.Address = strings.ToLower(entityPool.Address)
	sim.Info.Reserves = []uint256.Int{*extra.B, *extra.Q}

	poolState := Storage{
		B:              extra.B,
		Q:              extra.Q,
		B0:             extra.B0,
		Q0:             extra.Q0,
		RStatus:        extra.RStatus,
		OraclePrice:    extra.OraclePrice,
		K:              extra.K,
		MtFeeRate:      extra.MtFeeRate,
		LpFeeRate:      extra.LpFeeRate,
		TradeAllowed:   extra.TradeAllowed,
		SellingAllowed: extra.SellingAllowed,
		BuyingAllowed:  extra.BuyingAllowed,
	}

	meta := Meta{
		Type:             staticExtra.Type,
		DodoV1SellHelper: staticExtra.DodoV1SellHelper,
		BaseToken:        entityPool.Tokens[0].Address,
		QuoteToken:       entityPool.Tokens[1].Address,
		ApprovalAddress:  entityPool.Address,
	}

	return &PoolSimulator{
		Sim:     sim,
		Storage: poolState,
		Meta:    meta,
		gas:     DefaultGas,
	}, nil
}

func (p *PoolSimulator) CalcAmtOut(param pool.CalcAmtOutParams) (*pool.CalcAmtOutResult, error) {
	if !p.TradeAllowed {
		return nil, ErrTradeNotAllowed
	}

	if !p.SellingAllowed {
		return nil, ErrSellingNotAllowed
	}

	tokenAmountIn := param.TokenAmountIn
	tokenOut := param.TokenOut

	for i := range p.Info.Tokens {
		if p.Info.Reserves[i].IsZero() {
			return nil, ErrReserveDepleted
		}
	}

	amountIn := &tokenAmountIn.Amount

	switch tokenAmountIn.Token {
	case p.Info.Tokens[0]: // sell base
		receiveQuote, lpFeeQuote, mtFeeQuote, _, _, _, err := p._querySellBaseToken(amountIn)
		if err != nil {
			return nil, err
		}

		fee := new(uint256.Int).Add(lpFeeQuote, mtFeeQuote)

		return &pool.CalcAmtOutResult{
			TokenAmountOut:         &pool.TokenAmt{Token: tokenOut, Amount: *receiveQuote},
			RemainingTokenAmountIn: &pool.TokenAmt{Token: tokenAmountIn.Token},
			SwapInfo:               SwapInfo{fee: *fee},
			Gas:                    p.gas.SellBase,
		}, nil
	case p.Info.Tokens[1]: // sell quote
		// https://github.com/KyberNetwork/ks-dex-aggregator-sc/blob/dbf02abd4489dfb499b3f97118d4db1570932303/src/contracts/executor-helpers/ExecutorHelper2.sol#L346-L351
		canBuyBaseAmount, err := p.querySellQuoteToken(amountIn)
		if err != nil {
			return nil, err
		}

		spentQuoteAmount, lpFeeBase, mtFeeBase, _, _, _, err := p._queryBuyBaseToken(canBuyBaseAmount)
		if err != nil {
			return nil, err
		}

		if spentQuoteAmount.Cmp(amountIn) > 0 {
			return nil, ErrPaidAmountTooLarge
		}

		fee := new(uint256.Int).Add(lpFeeBase, mtFeeBase)

		return &pool.CalcAmtOutResult{
			TokenAmountOut:         &pool.TokenAmt{Token: tokenOut, Amount: *canBuyBaseAmount},
			RemainingTokenAmountIn: &pool.TokenAmt{Token: tokenAmountIn.Token},
			SwapInfo:               SwapInfo{fee: *fee},
			Gas:                    p.gas.SellQuote,
		}, nil
	default:
		return nil, shared.ErrInvalidToken
	}
}

func (p *PoolSimulator) CalcAmtIn(param pool.CalcAmtInParams) (*pool.CalcAmtInResult, error) {
	if !p.TradeAllowed {
		return nil, ErrTradeNotAllowed
	}

	if !p.BuyingAllowed {
		return nil, ErrBuyingNotAllowed
	}

	tokenIn := param.TokenIn
	tokenAmountOut := param.TokenAmountOut

	for i := range p.Info.Tokens {
		if p.Info.Reserves[i].IsZero() {
			return nil, ErrReserveDepleted
		}
	}

	if tokenAmountOut.Token != p.Info.Tokens[0] {
		return nil, ErrOnlySupportBuyBase
	}

	amountOut := &tokenAmountOut.Amount

	payQuote, lpFeeBase, mtFeeBase, _, _, _, err := p._queryBuyBaseToken(amountOut)
	if err != nil {
		return nil, err
	}

	fee := new(uint256.Int).Add(lpFeeBase, mtFeeBase)

	return &pool.CalcAmtInResult{
		TokenAmountIn:           &pool.TokenAmt{Token: tokenIn, Amount: *payQuote},
		RemainingTokenAmountOut: &pool.TokenAmt{Token: tokenAmountOut.Token},
		SwapInfo:                SwapInfo{fee: *fee},
		Gas:                     p.gas.BuyBase,
	}, nil
}

func (p *PoolSimulator) CloneState() pool.IPoolSim {
	cloned := *p
	cloned.Info.Reserves = slices.Clone(p.Info.Reserves)
	return &cloned
}

func (p *PoolSimulator) UpdateState(params pool.UpdateStateParams) {
	input, output := params.TokenAmountIn, params.TokenAmountOut
	isSellBase := input.Token == p.Info.Tokens[0]
	inputAmount := &input.Amount
	// output.Amount was already fee-deducted in CalcAmtOut above, need to add back to update balances
	swapInfo, _ := params.SwapInfo.(SwapInfo)
	outputAmount := new(uint256.Int).Add(&output.Amount, &swapInfo.fee)

	in, out := 0, 1
	if !isSellBase {
		in, out = 1, 0
	}
	p.Info.Reserves[in].Add(&p.Info.Reserves[in], inputAmount)
	// an overdrawn reserve becomes zero, which quotes reject as depleted
	if outputAmount.Gt(&p.Info.Reserves[out]) {
		p.Info.Reserves[out].Clear()
	} else {
		p.Info.Reserves[out].Sub(&p.Info.Reserves[out], outputAmount)
	}

	if isSellBase {
		p.UpdateStateSellBase(inputAmount, outputAmount)
	} else {
		p.UpdateStateBuyBase(inputAmount, outputAmount)
	}
}

func (p *PoolSimulator) GetLpToken() string {
	return p.Info.Address
}

func (p *PoolSimulator) GetMetaInfo(_, _ string) any {
	meta := p.Meta
	meta.BlockNumber = p.Info.BlockNumber
	return meta
}
