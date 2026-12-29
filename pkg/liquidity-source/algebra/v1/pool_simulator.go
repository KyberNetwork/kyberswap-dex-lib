package algebrav1

import (
	"fmt"
	"slices"
	"strings"

	"github.com/KyberNetwork/logger"
	v3Entities "github.com/KyberNetwork/uniswapv3-sdk-uint256/entities"
	v3Utils "github.com/KyberNetwork/uniswapv3-sdk-uint256/utils"
	"github.com/goccy/go-json"
	"github.com/holiman/uint256"
	"github.com/pkg/errors"
	"github.com/samber/lo"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	tickspkg "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/uniswap/v3/ticks"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
)

type PoolSimulator struct {
	pool.Sim
	globalState GlobalStateUint256
	liquidity   *v3Utils.Uint128
	ticks       *v3Entities.TickListDataProvider
	tickMin     int
	tickMax     int
	tickSpacing int

	// stateBlock is Extra.StateBlock. It stays out of the msgpack encoding (a positional array, so a new
	// encoded field would break snapshots written by another version): a decoded simulator has no
	// StateBlock and its meta falls back to BlockNumber.
	stateBlock tickspkg.TicksBasedStateBlock `msgpack:"-"`
}

var _ = pool.RegisterFactory0(DexTypeAlgebraV1, NewPoolSimulator)

func NewPoolSimulator(entityPool entity.Pool) (*PoolSimulator, error) {
	var extra ExtraUint256
	if err := json.Unmarshal([]byte(entityPool.Extra), &extra); err != nil {
		return nil, err
	} else if extra.GlobalState.Tick < v3Utils.MinTick || extra.GlobalState.Tick > v3Utils.MaxTick {
		return nil, ErrTickInvalid
	} else if len(extra.Ticks) == 0 {
		return nil, ErrTicksEmpty
	} else if !extra.GlobalState.Unlocked {
		return nil, ErrPoolLocked
	} else if len(entityPool.Reserves) != 2 || len(entityPool.Tokens) != 2 {
		return nil, ErrInvalidToken
	}

	ticks, err := v3Entities.NewTickListDataProvider(extra.Ticks, int(extra.TickSpacing))
	if err != nil {
		return nil, err
	}

	base, err := pool.SimFromEntity(entityPool)
	if err != nil {
		return nil, err
	}
	base.Info.Address = strings.ToLower(entityPool.Address)
	base.Info.Tokens = []string{entityPool.Tokens[0].Address, entityPool.Tokens[1].Address} // as given
	tickMin := extra.Ticks[0].Index
	tickMax := extra.Ticks[len(extra.Ticks)-1].Index

	return &PoolSimulator{
		Sim:         base,
		globalState: extra.GlobalState,
		liquidity:   extra.Liquidity,
		ticks:       ticks,
		tickMin:     tickMin,
		tickMax:     tickMax,
		tickSpacing: int(extra.TickSpacing),
		stateBlock:  extra.TicksBasedStateBlock,
	}, nil
}

func (p *PoolSimulator) CalcAmtIn(param pool.CalcAmtInParams) (*pool.CalcAmtInResult, error) {
	tokenIn, tokenAmountOut := param.TokenIn, param.TokenAmountOut
	tokenInIndex, tokenOutIndex := p.GetTokenIndex(tokenIn), p.GetTokenIndex(tokenAmountOut.Token)
	if tokenInIndex < 0 || tokenOutIndex < 0 {
		return nil, ErrInvalidToken
	}

	zeroForOne := strings.EqualFold(tokenIn, p.Info.Tokens[0])
	var amountOut v3Utils.Int256
	if err := v3Utils.ToInt256(&tokenAmountOut.Amount, &amountOut); err != nil {
		return nil, ErrOverflow
	}
	var priceLimit v3Utils.Uint160
	if err := p.getSqrtPriceLimit(zeroForOne, &priceLimit); err != nil {
		return nil, errors.WithMessage(err, "CalcAmountOut")
	}

	swapResult, err := p._calculateSwapAndLock(zeroForOne, amountOut.Neg(&amountOut), &priceLimit)
	if err != nil {
		return nil, fmt.Errorf("_calculateSwapAndLock failed: %v", err)
	} else if swapResult.amountCalculated.Sign() <= 0 {
		return nil, ErrZeroAmountIn
	}

	res := &pool.CalcAmtInResult{
		TokenAmountIn: &pool.TokenAmt{Token: tokenIn, Amount: uint256.Int(*swapResult.amountCalculated)},
		Gas:           BaseGas + swapResult.crossInitTickLoops*CrossInitTickGas,
		SwapInfo:      swapResult.StateUpdate,
	}
	if swapResult.remainingAmountRequired != nil {
		// exact out counts down from a negative amount: the unfilled output is its negation
		remaining := &pool.TokenAmt{Token: tokenAmountOut.Token}
		remaining.Amount.Neg((*uint256.Int)(swapResult.remainingAmountRequired))
		res.RemainingTokenAmountOut = remaining
	}
	return res, nil
}

func (p *PoolSimulator) CalcAmtOut(param pool.CalcAmtOutParams) (*pool.CalcAmtOutResult, error) {
	tokenAmountIn, tokenOut := param.TokenAmountIn, param.TokenOut
	tokenInIndex, tokenOutIndex := p.GetTokenIndex(tokenAmountIn.Token), p.GetTokenIndex(tokenOut)
	if tokenInIndex < 0 || tokenOutIndex < 0 {
		return nil, ErrInvalidToken
	}

	zeroForOne := strings.EqualFold(tokenOut, p.Info.Tokens[1])
	var amountIn v3Utils.Int256
	if err := v3Utils.ToInt256(&tokenAmountIn.Amount, &amountIn); err != nil {
		return nil, ErrOverflow
	}
	var priceLimit v3Utils.Uint160
	if err := p.getSqrtPriceLimit(zeroForOne, &priceLimit); err != nil {
		return nil, errors.WithMessage(err, "CalcAmountOut")
	}

	swapResult, err := p._calculateSwapAndLock(zeroForOne, &amountIn, &priceLimit)
	if err != nil {
		return nil, fmt.Errorf("_calculateSwapAndLock failed: %v", err)
	} else if swapResult.amountCalculated.Sign() >= 0 {
		return nil, ErrZeroAmountOut
	}

	amountOut := swapResult.amountCalculated.Neg(swapResult.amountCalculated)
	res := &pool.CalcAmtOutResult{
		TokenAmountOut: &pool.TokenAmt{Token: tokenOut, Amount: uint256.Int(*amountOut)},
		Gas:            BaseGas + swapResult.crossInitTickLoops*CrossInitTickGas,
		SwapInfo:       swapResult.StateUpdate,
	}
	if swapResult.remainingAmountRequired != nil {
		res.RemainingTokenAmountIn = &pool.TokenAmt{Token: tokenAmountIn.Token,
			Amount: uint256.Int(*swapResult.remainingAmountRequired)}
	}
	return res, nil
}

func (p *PoolSimulator) CloneState() pool.IPoolSim {
	cloned := *p
	cloned.liquidity = p.liquidity.Clone()
	cloned.globalState.Price = p.globalState.Price.Clone()
	return &cloned
}

func (p *PoolSimulator) UpdateState(params pool.UpdateStateParams) {
	si, ok := params.SwapInfo.(*StateUpdate)
	if !ok {
		logger.Warnf("failed to UpdateState for Algebra %v %v pool, wrong swapInfo type",
			p.Info.Address, p.Info.Exchange)
		return
	}
	p.liquidity.Set(si.Liquidity)
	p.globalState = si.GlobalState

	inIdx, outIdx := p.GetTokenIndex(params.TokenAmountIn.Token), p.GetTokenIndex(params.TokenAmountOut.Token)
	if inIdx < 0 || outIdx < 0 || max(inIdx, outIdx) >= len(p.Info.Reserves) {
		return
	}
	// Copy on write: CloneState shares the reserves.
	p.Info.Reserves = slices.Clone(p.Info.Reserves)
	in, out := &p.Info.Reserves[inIdx], &p.Info.Reserves[outIdx]
	in.Add(in, &params.TokenAmountIn.Amount)
	if _, underflow := out.SubOverflow(out, &params.TokenAmountOut.Amount); underflow {
		out.Clear()
	}
}

func (p *PoolSimulator) GetMetaInfo(tokenIn string, _ string) any {
	zeroForOne := strings.EqualFold(tokenIn, p.Info.Tokens[0])
	var priceLimit v3Utils.Uint160
	_ = p.getSqrtPriceLimit(zeroForOne, &priceLimit)
	return PoolMeta{
		PriceLimit:  &priceLimit,
		BlockNumber: p.Info.BlockNumber,

		TicksBasedStateBlock: p.stateBlock.ForMeta(p.Info.BlockNumber),
	}
}

/**
 * getSqrtPriceLimit get the price limit of pool based on the initialized ticks that this pool has
 */
func (p *PoolSimulator) getSqrtPriceLimit(zeroForOne bool, result *v3Utils.Uint160) error {
	tickLimit := lo.Ternary(zeroForOne, p.tickMin, p.tickMax)
	if err := v3Utils.GetSqrtRatioAtTickV2(tickLimit, result); err != nil {
		return err
	}

	if zeroForOne {
		result.AddUint64(result, 1) // = (sqrtPrice at minTick) + 1
	} else {
		result.SubUint64(result, 1) // = (sqrtPrice at maxTick) - 1
	}

	return nil
}
