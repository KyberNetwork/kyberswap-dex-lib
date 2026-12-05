package dpp

import (
	"math/big"
	"slices"
	"strings"

	"github.com/KyberNetwork/blockchain-toolkit/integer"
	"github.com/KyberNetwork/blockchain-toolkit/number"
	"github.com/goccy/go-json"
	"github.com/holiman/uint256"
	"github.com/samber/lo"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/dodo/libv2"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/dodo/shared"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
)

type PoolSimulator struct {
	pool.Pool
	libv2.PMMState
	Meta               shared.V2Meta
	MinBaseSwapAmount  *uint256.Int
	MinQuoteSwapAmount *uint256.Int
	baseSurplus        *uint256.Int
	quoteSurplus       *uint256.Int
	gas                shared.V2Gas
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

	var extra shared.V2Extra
	if err := json.Unmarshal([]byte(entityPool.Extra), &extra); err != nil {
		return nil, err
	}
	if extra.MinBaseSwapAmount == nil {
		extra.MinBaseSwapAmount = number.Zero
	}
	if extra.MinQuoteSwapAmount == nil {
		extra.MinQuoteSwapAmount = number.Zero
	}

	// swapFee isn't used to calculate the amountOut, poolState.mtFeeRate and poolState.lpFeeRate are used instead
	swapFee := number.Add(extra.LpFeeRate, extra.MtFeeRate).ToBig()

	info := pool.PoolInfo{
		Address:     strings.ToLower(entityPool.Address),
		SwapFee:     swapFee,
		Exchange:    entityPool.Exchange,
		Type:        entityPool.Type,
		Tokens:      lo.Map(entityPool.Tokens, func(e *entity.PoolToken, index int) string { return e.Address }),
		Reserves:    []*big.Int{extra.B.ToBig(), extra.Q.ToBig()},
		BlockNumber: entityPool.BlockNumber,
	}

	poolState := libv2.PMMState{
		I:         extra.I,
		K:         extra.K,
		B:         extra.B,
		Q:         extra.Q,
		B0:        extra.B0,
		Q0:        extra.Q0,
		R:         libv2.RState(extra.R.Uint64()),
		MtFeeRate: extra.MtFeeRate,
		LpFeeRate: extra.LpFeeRate,
	}

	meta := shared.V2Meta{
		Type:       staticExtra.Type,
		BaseToken:  entityPool.Tokens[0].Address,
		QuoteToken: entityPool.Tokens[1].Address,
	}

	return &PoolSimulator{
		Info:               info,
		PMMState:           poolState,
		Meta:               meta,
		MinBaseSwapAmount:  extra.MinBaseSwapAmount,
		MinQuoteSwapAmount: extra.MinQuoteSwapAmount,
		baseSurplus:        extra.BaseSurplus(),
		quoteSurplus:       extra.QuoteSurplus(),
		gas:                shared.V2DefaultGas,
	}, nil
}

func (p *PoolSimulator) CalcAmountOut(param pool.CalcAmountOutParams) (*pool.CalcAmountOutResult, error) {
	tokenAmountIn := param.TokenAmountIn
	tokenOut := param.TokenOut

	amountIn := number.SetFromBig(tokenAmountIn.Amount)

	switch tokenAmountIn.Token {
	case p.Info.Tokens[0]: // tokenIn is base token
		if amountIn.Cmp(p.MinBaseSwapAmount) < 0 {
			return nil, shared.ErrBaseSwapAmountTooSmall
		}

		// the contract swaps balance - reserve, i.e. the unsynced surplus too
		receiveQuoteAmount, lpFee, mtFee, err := p.querySellBase(number.Add(amountIn, p.baseSurplus))
		if err != nil {
			return nil, err
		}

		fee := new(uint256.Int).Add(lpFee, mtFee)

		return &pool.CalcAmountOutResult{
			TokenAmountOut: &pool.TokenAmount{
				Token:  tokenOut,
				Amount: receiveQuoteAmount.ToBig(),
			},
			RemainingTokenAmountIn: &pool.TokenAmount{
				Token:  tokenAmountIn.Token,
				Amount: integer.Zero(),
			},
			Fee: &pool.TokenAmount{
				Token:  tokenOut,
				Amount: fee.ToBig(),
			},
			Gas: p.gas.SellBase,
		}, nil
	case p.Info.Tokens[1]: // tokenIn is quote token
		if amountIn.Cmp(p.MinQuoteSwapAmount) < 0 {
			return nil, shared.ErrQuoteSwapAmountTooSmall
		}

		receiveBaseAmount, lpFee, mtFee, err := p.querySellQuote(number.Add(amountIn, p.quoteSurplus))
		if err != nil {
			return nil, err
		}

		fee := new(uint256.Int).Add(lpFee, mtFee)

		return &pool.CalcAmountOutResult{
			TokenAmountOut: &pool.TokenAmount{
				Token:  tokenOut,
				Amount: receiveBaseAmount.ToBig(),
			},
			RemainingTokenAmountIn: &pool.TokenAmount{
				Token:  tokenAmountIn.Token,
				Amount: integer.Zero(),
			},
			Fee: &pool.TokenAmount{
				Token:  tokenOut,
				Amount: fee.ToBig(),
			},
			Gas: p.gas.SellQuote,
		}, nil
	}

	return &pool.CalcAmountOutResult{}, shared.ErrInvalidToken
}

func (p *PoolSimulator) CloneState() pool.IPoolSimulator {
	cloned := *p
	cloned.Info.Reserves = slices.Clone(p.Info.Reserves)
	return &cloned
}

func (p *PoolSimulator) UpdateBalance(params pool.UpdateBalanceParams) {
	input, output := params.TokenAmountIn, params.TokenAmountOut
	var isSellBase bool
	if input.Token == p.Info.Tokens[0] {
		isSellBase = true
	} else {
		isSellBase = false
	}
	inputAmount := number.SetFromBig(input.Amount)
	// output.Amount was already fee-deducted in CalcAmountOut above, need to add back to update balances
	outputAmount := new(big.Int).Add(output.Amount, params.Fee.Amount)

	if isSellBase {
		// the swap consumes the unsynced surplus and syncs reserves to balances
		inputAmount = number.Add(inputAmount, p.baseSurplus)
		p.baseSurplus = number.Zero

		// p.Info.Reserves[0] = p.Info.Reserves[0] + inputAmount
		// p.Info.Reserves[1] = p.Info.Reserves[1] - outputAmount - mtFee
		p.Info.Reserves[0] = new(big.Int).Add(p.Info.Reserves[0], inputAmount.ToBig())
		p.Info.Reserves[1] = new(big.Int).Sub(p.Info.Reserves[1], outputAmount)

		// Update p.Storage
		p.UpdateStateSellBase(inputAmount, number.SetFromBig(outputAmount))
	} else {
		// the swap consumes the unsynced surplus and syncs reserves to balances
		inputAmount = number.Add(inputAmount, p.quoteSurplus)
		p.quoteSurplus = number.Zero

		// p.Info.Reserves[0] = p.Info.Reserves[0] - outputAmount - mtFee
		// p.Info.Reserves[1] = p.Info.Reserves[1] + inputAmount
		p.Info.Reserves[0] = new(big.Int).Sub(p.Info.Reserves[0], outputAmount)
		p.Info.Reserves[1] = new(big.Int).Add(p.Info.Reserves[1], inputAmount.ToBig())

		// Update p.Storage
		p.UpdateStateSellQuote(inputAmount, number.SetFromBig(outputAmount))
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
