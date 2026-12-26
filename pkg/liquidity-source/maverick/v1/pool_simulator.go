package maverickv1

import (
	"fmt"
	"maps"
	"math/big"
	"slices"

	"github.com/KyberNetwork/logger"
	"github.com/goccy/go-json"
	"github.com/holiman/uint256"
	"github.com/samber/lo"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/bignumber"
)

type PoolSimulator struct {
	pool.Pool
	decimals []uint8
	state    *MaverickPoolState
}

var _ = pool.RegisterFactory0(DexTypeMaverickV1, NewPoolSimulator)

func NewPoolSimulator(entityPool entity.Pool) (*PoolSimulator, error) {
	var extra Extra
	if err := json.Unmarshal([]byte(entityPool.Extra), &extra); err != nil {
		return nil, err
	}

	if len(extra.Bins) == 0 {
		return nil, ErrEmptyBins
	}

	var staticExtra StaticExtra
	if err := json.Unmarshal([]byte(entityPool.StaticExtra), &staticExtra); err != nil {
		return nil, err
	}

	// the reserves are binBalanceA and binBalanceB, in 18 decimals
	var balances [2]*uint256.Int
	for i := range balances {
		reserve, err := uint256.FromDecimal(entityPool.Reserves[i])
		if err != nil {
			return nil, err
		}
		if balances[i], err = ScaleToAmount(reserve, entityPool.Tokens[i].Decimals); err != nil {
			return nil, err
		}
	}

	binMap := extra.BinMap
	binMapIds := lo.Keys(binMap)

	return &PoolSimulator{
		Info: pool.PoolInfo{
			Address:     entityPool.Address,
			Exchange:    entityPool.Exchange,
			Type:        entityPool.Type,
			Tokens:      []string{entityPool.Tokens[0].Address, entityPool.Tokens[1].Address},
			Reserves:    []*big.Int{bignumber.NewBig10(entityPool.Reserves[0]), bignumber.NewBig10(entityPool.Reserves[1])},
			BlockNumber: entityPool.BlockNumber,
		},
		decimals: []uint8{entityPool.Tokens[0].Decimals, entityPool.Tokens[1].Decimals},
		state: &MaverickPoolState{
			Fee:              extra.Fee,
			ProtocolFeeRatio: extra.ProtocolFeeRatio,
			Bins:             extra.Bins,
			BinPositions:     extra.BinPositions,
			BinMap:           binMap,
			TickSpacing:      staticExtra.TickSpacing,
			ActiveTick:       extra.ActiveTick,
			Balances:         balances,
			minBinMapIndex:   slices.Min(binMapIds),
			maxBinMapIndex:   slices.Max(binMapIds),
		},
	}, nil
}

func (p *PoolSimulator) CalcAmountOut(param pool.CalcAmountOutParams) (*pool.CalcAmountOutResult, error) {
	tokenAmountIn, tokenOut := param.TokenAmountIn, param.TokenOut
	tokenInIndex, tokenOutIndex := p.GetTokenIndex(tokenAmountIn.Token), p.GetTokenIndex(tokenOut)
	if tokenInIndex < 0 || tokenOutIndex < 0 {
		return nil, fmt.Errorf("tokenInIndex %v or tokenOutIndex %v is not correct", tokenInIndex, tokenOutIndex)
	}

	amountIn, overflow := uint256.FromBig(tokenAmountIn.Amount)
	if overflow {
		return nil, ErrOverflow
	}
	amountOut, gas, swapInfo, err := p.calcAmountOut(amountIn, tokenInIndex, tokenOutIndex, swapOut)
	if err != nil {
		return nil, err
	}
	return &pool.CalcAmountOutResult{
		TokenAmountOut: &pool.TokenAmount{
			Token:  tokenOut,
			Amount: amountOut.ToBig(),
		},
		Fee: &pool.TokenAmount{
			Token: tokenAmountIn.Token,
		},
		Gas:      gas,
		SwapInfo: swapInfo,
	}, nil
}

// swapOut is swap of an exact input scaledIn on a copy of state, which it may change.
func swapOut(state *MaverickPoolState, scaledIn *uint256.Int, tokenAIn bool) (*uint256.Int, int, error) {
	_, amountOut, ticksSwapped, err := swap(state, scaledIn, tokenAIn, false, false)
	return amountOut, ticksSwapped, err
}

// calcAmountOut is CalcAmountOut's amount out, gas and swap info for amountIn, with swapper as its swap.
func (p *PoolSimulator) calcAmountOut(amountIn *uint256.Int, tokenInIndex, tokenOutIndex int,
	swapper func(*MaverickPoolState, *uint256.Int, bool) (*uint256.Int, int, error),
) (*uint256.Int, int64, maverickSwapInfo, error) {
	scaledAmountIn, err := scaleFromAmount(amountIn, p.decimals[tokenInIndex])
	if err != nil {
		return nil, 0, maverickSwapInfo{}, fmt.Errorf("can not scale amount maverick, err: %v", err)
	}

	newState := *p.state
	newState.changedBins = nil
	amountOut, binCrossed, err := swapper(&newState, scaledAmountIn, tokenInIndex == 0)
	if err != nil {
		return nil, 0, maverickSwapInfo{}, fmt.Errorf("can not get amount out, err: %v", err)
	}

	scaledAmountOut, err := ScaleToAmount(amountOut, p.decimals[tokenOutIndex])
	if err != nil {
		return nil, 0, maverickSwapInfo{}, fmt.Errorf("can not scale amount maverick, err: %v", err)
	}

	if err = newState.transfer(tokenInIndex, amountIn, scaledAmountOut); err != nil {
		return nil, 0, maverickSwapInfo{}, err
	}

	// this is not really correct, because some ticks required `nextActive` while some doesn't
	// but should be good enough for now
	return scaledAmountOut, GasSwap + GasCrossBin*int64(binCrossed), maverickSwapInfo{
		activeTick: newState.ActiveTick,
		bins:       newState.changedBins,
		balances:   newState.Balances,
	}, nil
}

func (p *PoolSimulator) CalcAmountIn(param pool.CalcAmountInParams) (*pool.CalcAmountInResult, error) {
	tokenIn, tokenAmountOut := param.TokenIn, param.TokenAmountOut
	tokenInIndex, tokenOutIndex := p.GetTokenIndex(tokenIn), p.GetTokenIndex(tokenAmountOut.Token)
	if tokenInIndex < 0 || tokenOutIndex < 0 {
		return nil, fmt.Errorf("tokenInIndex %v or tokenOutIndex %v is not correct", tokenInIndex, tokenOutIndex)
	}

	amountOut, overflow := uint256.FromBig(tokenAmountOut.Amount)
	if overflow {
		return nil, ErrOverflow
	}

	scaledAmountOut, err := scaleFromAmount(amountOut, p.decimals[tokenOutIndex])
	if err != nil {
		return nil, fmt.Errorf("can not scale amount maverick, err: %v", err)
	}

	newState := *p.state
	newState.changedBins = nil
	amountIn, _, binCrossed, err := swap(&newState, scaledAmountOut, tokenInIndex == 0, true, false)
	if err != nil {
		return nil, fmt.Errorf("swap failed, err: %v", err)
	}

	scaledAmountIn, err := ScaleToAmount(amountIn, p.decimals[tokenInIndex])
	if err != nil {
		return nil, fmt.Errorf("can not scale amount maverick, err: %v", err)
	}

	if err = newState.transfer(tokenInIndex, scaledAmountIn, amountOut); err != nil {
		return nil, err
	}

	return &pool.CalcAmountInResult{
		TokenAmountIn: &pool.TokenAmount{
			Token:  tokenIn,
			Amount: scaledAmountIn.ToBig(),
		},
		Fee: &pool.TokenAmount{
			Token: tokenIn,
		},
		// this is not really correct, because some tick required `nextActive` while some doesn't
		// but should be good enough for now
		Gas: GasSwap + GasCrossBin*int64(binCrossed),
		SwapInfo: maverickSwapInfo{
			activeTick: newState.ActiveTick,
			bins:       newState.changedBins,
			balances:   newState.Balances,
		},
	}, nil
}

func (p *PoolSimulator) CloneState() pool.IPoolSimulator {
	cloned := *p
	state := *p.state
	cloned.state = &state
	return &cloned
}

func (p *PoolSimulator) UpdateBalance(params pool.UpdateBalanceParams) {
	newState, ok := params.SwapInfo.(maverickSwapInfo)
	if !ok {
		logger.Warn("failed to UpdateBalancer for Maverick pool, wrong swapInfo type")
		return
	}

	// Bins is shared with clones, so build a new map instead of writing into it.
	bins := maps.Clone(p.state.Bins)
	maps.Copy(bins, newState.bins)
	p.state.Bins = bins
	p.state.ActiveTick = newState.activeTick
	p.state.Balances = newState.balances
}

func (p *PoolSimulator) GetMetaInfo(_ string, _ string) any {
	return pool.MetaInfo{BlockNumber: p.Info.BlockNumber}
}

// transfer moves the tokens of a swap. The bins can claim more than the pool holds, and then the contract reverts when
// it sends the output, before it receives the input. The contract's limit is the pool's token balance. binBalanceA/B
// stand in for it: they leave out the protocol fees, and the bins of a sound pool never claim more than them.
func (state *MaverickPoolState) transfer(tokenInIndex int, amountIn, amountOut *uint256.Int) error {
	balanceIn, balanceOut := state.Balances[tokenInIndex], state.Balances[1-tokenInIndex]
	if amountOut.Gt(balanceOut) {
		return ErrInsufficientBalance
	}
	state.Balances[tokenInIndex] = new(uint256.Int).Add(balanceIn, amountIn)
	state.Balances[1-tokenInIndex] = new(uint256.Int).Sub(balanceOut, amountOut)
	return nil
}
