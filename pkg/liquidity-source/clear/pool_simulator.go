package clear

import (
	"slices"
	"strings"

	"github.com/goccy/go-json"
	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
)

type PoolSimulator struct {
	pool.Sim
	extra Extra
}

var _ = pool.RegisterFactory0(DexType, NewPoolSimulator)

func NewPoolSimulator(entityPool entity.Pool) (*PoolSimulator, error) {
	var extra Extra
	if len(entityPool.Extra) > 0 {
		if err := json.Unmarshal([]byte(entityPool.Extra), &extra); err != nil {
			return nil, err
		}
	}

	sim, err := pool.SimFromEntity(entityPool)
	if err != nil {
		return nil, err
	}
	sim.Info.Address = strings.ToLower(entityPool.Address)

	return &PoolSimulator{
		Sim:   sim,
		extra: extra,
	}, nil
}

func (p *PoolSimulator) CalcAmtOut(param pool.CalcAmtOutParams) (*pool.CalcAmtOutResult, error) {
	tokenAmountIn, tokenOut := param.TokenAmountIn, param.TokenOut
	// Validate tokens
	tokenInIndex, tokenOutIndex := p.GetTokenIndex(tokenAmountIn.Token), p.GetTokenIndex(tokenOut)
	if tokenInIndex < 0 || tokenOutIndex < 0 {
		return nil, ErrInvalidToken
	} else if len(p.Info.Tokens) != len(p.extra.IOUs) {
		return nil, ErrInvalidIOUToken
	} else if tokenAmountIn.Amount.IsZero() {
		return nil, ErrInvalidAmountIn
	}

	// For Clear, we need to call previewSwap on-chain to get the exact output
	// Since we can't make RPC calls during simulation, we use the cached rate
	// The actual rate will be verified during execution

	// Estimate output based on cached reserves ratio
	// This is an approximation - actual output comes from previewSwap
	amountOut := p.estimateAmountOut(tokenInIndex, tokenOutIndex, &tokenAmountIn.Amount)
	if amountOut == nil || amountOut.Gt(&p.Info.Reserves[tokenOutIndex]) {
		return nil, ErrInvalidAmountOut
	}

	return &pool.CalcAmtOutResult{
		TokenAmountOut: &pool.TokenAmt{Token: tokenOut, Amount: *amountOut},
		SwapInfo: SwapInfo{
			SwapAddress: p.extra.SwapAddress,
			IOU:         p.extra.IOUs[tokenOutIndex],
		},
		Gas: defaultGas,
	}, nil
}

// estimateAmountOut estimates the output amount based on cached data
// For Clear protocol, this is an approximation since actual pricing requires RPC
func (p *PoolSimulator) estimateAmountOut(tokenInIndex, tokenOutIndex int, amountIn *uint256.Int) *uint256.Int {
	if p.extra.Rates == nil {
		return nil
	}
	rate := p.extra.Rates[tokenInIndex][tokenOutIndex]
	if rate[0] == nil || rate[0].IsZero() || rate[1] == nil || rate[1].IsZero() {
		return nil
	}

	// Simple ratio calculation: amountOut = amountIn * reserveOut / reserveIn
	amtOut, _ := new(uint256.Int).MulDivOverflow(amountIn, rate[1], rate[0])
	return amtOut
}

func (p *PoolSimulator) CloneState() pool.IPoolSim {
	cloned := *p
	cloned.Info.Reserves = slices.Clone(p.Info.Reserves)
	return &cloned
}

func (p *PoolSimulator) UpdateState(params pool.UpdateStateParams) {
	tokenAmtIn, tokenAmtOut := params.TokenAmountIn, params.TokenAmountOut
	inIndex, outIndex := p.GetTokenIndex(tokenAmtIn.Token), p.GetTokenIndex(tokenAmtOut.Token)
	p.Info.Reserves[inIndex].Add(&p.Info.Reserves[inIndex], &tokenAmtIn.Amount)
	// CalcAmtOut rejects an output above the reserve; a larger one leaves the reserve empty.
	reserveOut := &p.Info.Reserves[outIndex]
	if _, underflow := reserveOut.SubOverflow(reserveOut, &tokenAmtOut.Amount); underflow {
		reserveOut.Clear()
	}
}

func (p *PoolSimulator) GetMetaInfo(_, _ string) any {
	return PoolMeta{
		Oracle:      p.extra.OracleAddress,
		BlockNumber: p.Info.BlockNumber,
	}
}
