package dpp

import (
	"math/big"
	"slices"
	"strings"

	"github.com/KyberNetwork/blockchain-toolkit/integer"
	"github.com/KyberNetwork/blockchain-toolkit/number"
	"github.com/KyberNetwork/logger"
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
	gas                shared.V2Gas
	// adjusted is PMMState with its target adjusted, cached per state by refreshAdjusted (nil: not cached). It is
	// not encoded, so the msgpack layout stays as before; AfterMsgpackUnmarshal fills it again.
	adjusted *libv2.PMMState `msgpack:"-"`
	// unsynced is the pool's balanceOf - reserve per token, which the contract swaps and syncs. It is not encoded
	// either, to keep the msgpack layout: a decoded simulator has none and quotes the user's amount alone.
	unsynced shared.V2Unsynced `msgpack:"-"`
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

	sim := &PoolSimulator{
		Info:               info,
		PMMState:           poolState,
		Meta:               meta,
		MinBaseSwapAmount:  extra.MinBaseSwapAmount,
		MinQuoteSwapAmount: extra.MinQuoteSwapAmount,
		gas:                shared.V2DefaultGas,
		unsynced:           extra.Unsynced(),
	}
	sim.refreshAdjusted()

	return sim, nil
}

func (p *PoolSimulator) CalcAmountOut(param pool.CalcAmountOutParams) (*pool.CalcAmountOutResult, error) {
	tokenAmountIn := param.TokenAmountIn
	tokenOut := param.TokenOut

	amountIn := number.SetFromBig(tokenAmountIn.Amount)

	var (
		receiveAmount, lpFee, mtFee *uint256.Int
		swapInfo                    = shared.V2SwapInfo{NewR: p.R}
		gas                         int64
		out                         int
		reserveOut                  *uint256.Int
		err                         error
	)
	// the contract swaps balanceOf - reserve: the user's amount plus the unsynced surplus (or less the deficit)
	switch tokenAmountIn.Token {
	case p.Info.Tokens[0]: // tokenIn is base token
		if swapInfo.PayAmount, err = p.unsynced.PayAmount(0, amountIn); err != nil {
			return nil, err
		}
		out, reserveOut = 1, p.Q
		if swapInfo.PayAmount.Cmp(p.MinBaseSwapAmount) < 0 {
			return nil, shared.ErrBaseSwapAmountTooSmall
		}
		receiveAmount, lpFee, mtFee, swapInfo.NewR, swapInfo.NewTarget, err = p.querySellBase(swapInfo.PayAmount)
		gas = p.gas.SellBase
	case p.Info.Tokens[1]: // tokenIn is quote token
		if swapInfo.PayAmount, err = p.unsynced.PayAmount(1, amountIn); err != nil {
			return nil, err
		}
		out, reserveOut = 0, p.B
		if swapInfo.PayAmount.Cmp(p.MinQuoteSwapAmount) < 0 {
			return nil, shared.ErrQuoteSwapAmountTooSmall
		}
		receiveAmount, lpFee, mtFee, swapInfo.NewR, swapInfo.NewTarget, err = p.querySellQuote(swapInfo.PayAmount)
		gas = p.gas.SellQuote
	default:
		return &pool.CalcAmountOutResult{}, shared.ErrInvalidToken
	}
	if err != nil {
		return nil, err
	}
	if err = p.unsynced.CheckOut(out, reserveOut, receiveAmount, mtFee); err != nil {
		return nil, err
	}
	swapInfo.MtFee = mtFee

	return &pool.CalcAmountOutResult{
		TokenAmountOut: &pool.TokenAmount{
			Token:  tokenOut,
			Amount: receiveAmount.ToBig(),
		},
		RemainingTokenAmountIn: &pool.TokenAmount{
			Token:  tokenAmountIn.Token,
			Amount: integer.Zero(),
		},
		Fee: &pool.TokenAmount{
			Token:  tokenOut,
			Amount: new(uint256.Int).Add(lpFee, mtFee).ToBig(),
		},
		Gas:      gas,
		SwapInfo: swapInfo,
	}, nil
}

func (p *PoolSimulator) CloneState() pool.IPoolSimulator {
	cloned := *p
	cloned.Info.Reserves = slices.Clone(p.Info.Reserves)
	return &cloned
}

func (p *PoolSimulator) UpdateBalance(params pool.UpdateBalanceParams) {
	swapInfo, ok := params.SwapInfo.(shared.V2SwapInfo)
	if !ok {
		logger.Warnf("failed to UpdateBalance for %v pool %v: wrong swapInfo type", p.Info.Exchange, p.Info.Address)
		return
	}

	receiveAmount := number.SetFromBig(params.TokenAmountOut.Amount)
	if params.TokenAmountIn.Token == p.Info.Tokens[0] {
		p.updateStateSellBase(swapInfo, receiveAmount)
	} else {
		p.updateStateSellQuote(swapInfo, receiveAmount)
	}
	p.Info.Reserves = []*big.Int{p.B.ToBig(), p.Q.ToBig()}
}

func (p *PoolSimulator) GetLpToken() string {
	return p.Info.Address
}

func (p *PoolSimulator) GetMetaInfo(_, _ string) any {
	meta := p.Meta
	meta.BlockNumber = p.Info.BlockNumber
	return meta
}
