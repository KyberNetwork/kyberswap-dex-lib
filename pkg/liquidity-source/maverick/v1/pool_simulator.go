package maverickv1

import (
	"fmt"
	"maps"
	"slices"

	"github.com/KyberNetwork/logger"
	"github.com/goccy/go-json"
	"github.com/holiman/uint256"
	"github.com/samber/lo"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
)

type PoolSimulator struct {
	pool.Sim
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
	reserves := make([]uint256.Int, 2)
	for i := range balances {
		reserve := &reserves[i]
		err := reserve.SetFromDecimal(entityPool.Reserves[i])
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
		Sim: pool.Sim{Info: pool.SimInfo{
			Address:     entityPool.Address,
			Exchange:    entityPool.Exchange,
			Type:        entityPool.Type,
			Tokens:      []string{entityPool.Tokens[0].Address, entityPool.Tokens[1].Address},
			Reserves:    reserves,
			BlockNumber: entityPool.BlockNumber,
		}},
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

func (p *PoolSimulator) CalcAmtOut(param pool.CalcAmtOutParams) (*pool.CalcAmtOutResult, error) {
	tokenAmountIn, tokenOut := param.TokenAmountIn, param.TokenOut
	tokenInIndex, tokenOutIndex := p.GetTokenIndex(tokenAmountIn.Token), p.GetTokenIndex(tokenOut)
	if tokenInIndex < 0 || tokenOutIndex < 0 {
		return nil, fmt.Errorf("tokenInIndex %v or tokenOutIndex %v is not correct", tokenInIndex, tokenOutIndex)
	}

	amountIn := &tokenAmountIn.Amount

	scaledAmountIn, err := scaleFromAmount(amountIn, p.decimals[tokenInIndex])
	if err != nil {
		return nil, fmt.Errorf("can not scale amount maverick, err: %v", err)
	}

	newState := *p.state
	newState.changedBins = nil
	_, amountOut, binCrossed, err := swap(&newState, scaledAmountIn, tokenInIndex == 0, false, false)
	if err != nil {
		return nil, fmt.Errorf("can not get amount out, err: %v", err)
	}

	scaledAmountOut, err := ScaleToAmount(amountOut, p.decimals[tokenOutIndex])
	if err != nil {
		return nil, fmt.Errorf("can not scale amount maverick, err: %v", err)
	}

	if err = newState.transfer(tokenInIndex, amountIn, scaledAmountOut); err != nil {
		return nil, err
	}

	return &pool.CalcAmtOutResult{
		TokenAmountOut: &pool.TokenAmt{
			Token:  tokenOut,
			Amount: *scaledAmountOut,
		},
		// this is not really correct, because some ticks required `nextActive` while some doesn't
		// but should be good enough for now
		Gas: GasSwap + GasCrossBin*int64(binCrossed),
		SwapInfo: maverickSwapInfo{
			activeTick: newState.ActiveTick,
			bins:       newState.changedBins,
			balances:   newState.Balances,
		},
	}, nil
}

func (p *PoolSimulator) CalcAmtIn(param pool.CalcAmtInParams) (*pool.CalcAmtInResult, error) {
	tokenIn, tokenAmountOut := param.TokenIn, param.TokenAmountOut
	tokenInIndex, tokenOutIndex := p.GetTokenIndex(tokenIn), p.GetTokenIndex(tokenAmountOut.Token)
	if tokenInIndex < 0 || tokenOutIndex < 0 {
		return nil, fmt.Errorf("tokenInIndex %v or tokenOutIndex %v is not correct", tokenInIndex, tokenOutIndex)
	}

	amountOut := &tokenAmountOut.Amount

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

	return &pool.CalcAmtInResult{
		TokenAmountIn: &pool.TokenAmt{
			Token:  tokenIn,
			Amount: *scaledAmountIn,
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

func (p *PoolSimulator) CloneState() pool.IPoolSim {
	cloned := *p
	state := *p.state
	cloned.state = &state
	return &cloned
}

func (p *PoolSimulator) UpdateState(params pool.UpdateStateParams) {
	newState, ok := params.SwapInfo.(maverickSwapInfo)
	if !ok {
		logger.Warn("failed to UpdateState for Maverick pool, wrong swapInfo type")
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
