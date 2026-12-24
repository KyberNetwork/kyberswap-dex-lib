package dpp

import (
	"slices"
	"strings"

	"github.com/KyberNetwork/blockchain-toolkit/number"
	"github.com/KyberNetwork/logger"
	"github.com/goccy/go-json"
	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/dodo/libv2"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/dodo/shared"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
)

type PoolSimulator struct {
	pool.Sim
	libv2.PMMState
	Meta               shared.V2Meta
	MinBaseSwapAmount  *uint256.Int
	MinQuoteSwapAmount *uint256.Int
	gas                shared.V2Gas
	// adjusted is PMMState with its target adjusted, cached per state by refreshAdjusted (nil: not cached).
	adjusted *libv2.PMMState
	// unsynced is the pool's balanceOf - reserve per token, which the contract swaps and syncs.
	unsynced shared.V2Unsynced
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

	sim0, err := pool.SimFromEntity(entityPool)
	if err != nil {
		return nil, err
	}
	sim0.Info.Address = strings.ToLower(entityPool.Address)
	sim0.Info.Reserves = []uint256.Int{*extra.B, *extra.Q}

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
		Sim:                sim0,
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

func (p *PoolSimulator) CalcAmtOut(param pool.CalcAmtOutParams) (*pool.CalcAmtOutResult, error) {
	tokenAmountIn := param.TokenAmountIn
	tokenOut := param.TokenOut

	amountIn := &tokenAmountIn.Amount

	var (
		receiveAmount, mtFee  *uint256.Int
		swapInfo              = shared.V2SwapInfo{NewR: p.R}
		gas                   int64
		out                   int
		reserveIn, reserveOut *uint256.Int
		err                   error
	)
	// the contract swaps balanceOf - reserve: the user's amount plus the unsynced surplus (or less the deficit)
	switch tokenAmountIn.Token {
	case p.Info.Tokens[0]: // tokenIn is base token
		if swapInfo.PayAmount, err = p.unsynced.PayAmount(0, amountIn); err != nil {
			return nil, err
		}
		out, reserveIn, reserveOut = 1, p.B, p.Q
		if swapInfo.PayAmount.Cmp(p.MinBaseSwapAmount) < 0 {
			return nil, shared.ErrBaseSwapAmountTooSmall
		}
		receiveAmount, _, mtFee, swapInfo.NewR, swapInfo.NewTarget, err = p.querySellBase(swapInfo.PayAmount)
		gas = p.gas.SellBase
	case p.Info.Tokens[1]: // tokenIn is quote token
		if swapInfo.PayAmount, err = p.unsynced.PayAmount(1, amountIn); err != nil {
			return nil, err
		}
		out, reserveIn, reserveOut = 0, p.Q, p.B
		if swapInfo.PayAmount.Cmp(p.MinQuoteSwapAmount) < 0 {
			return nil, shared.ErrQuoteSwapAmountTooSmall
		}
		receiveAmount, _, mtFee, swapInfo.NewR, swapInfo.NewTarget, err = p.querySellQuote(swapInfo.PayAmount)
		gas = p.gas.SellQuote
	default:
		return nil, shared.ErrInvalidToken
	}
	if err != nil {
		return nil, err
	}
	if err = p.unsynced.CheckSwap(out, reserveIn, reserveOut, swapInfo.PayAmount, receiveAmount, mtFee,
		swapInfo.NewTarget); err != nil {
		return nil, err
	}
	swapInfo.MtFee = mtFee

	return &pool.CalcAmtOutResult{
		TokenAmountOut:         &pool.TokenAmt{Token: tokenOut, Amount: *receiveAmount},
		RemainingTokenAmountIn: &pool.TokenAmt{Token: tokenAmountIn.Token},
		Gas:                    gas,
		SwapInfo:               swapInfo,
	}, nil
}

func (p *PoolSimulator) CloneState() pool.IPoolSim {
	cloned := *p
	cloned.Info.Reserves = slices.Clone(p.Info.Reserves)
	return &cloned
}

func (p *PoolSimulator) UpdateState(params pool.UpdateStateParams) {
	swapInfo, ok := params.SwapInfo.(shared.V2SwapInfo)
	if !ok {
		logger.Warnf("failed to UpdateState for %v pool %v: wrong swapInfo type", p.Info.Exchange, p.Info.Address)
		return
	}

	receiveAmount := &params.TokenAmountOut.Amount
	if params.TokenAmountIn.Token == p.Info.Tokens[0] {
		p.updateStateSellBase(swapInfo, receiveAmount)
	} else {
		p.updateStateSellQuote(swapInfo, receiveAmount)
	}
	p.Info.Reserves = []uint256.Int{*p.B, *p.Q}
}

func (p *PoolSimulator) GetLpToken() string {
	return p.Info.Address
}

func (p *PoolSimulator) GetMetaInfo(_, _ string) any {
	meta := p.Meta
	meta.BlockNumber = p.Info.BlockNumber
	return meta
}
