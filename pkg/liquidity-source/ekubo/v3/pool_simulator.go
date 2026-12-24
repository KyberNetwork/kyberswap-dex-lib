package ekubov3

import (
	"fmt"
	"strings"

	"github.com/ethereum/go-ethereum/common"
	"github.com/goccy/go-json"
	"github.com/holiman/uint256"
	"github.com/samber/lo"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/ekubo/v3/pools"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/ekubo/v3/quoting"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/valueobject"
)

var _ = pool.RegisterFactory0(DexType, NewPoolSimulator)

type (
	EkuboPool = pools.Pool

	PoolSimulator struct {
		pool.Sim
		EkuboPool
		Core common.Address
	}
)

func (p *PoolSimulator) CalcAmtOut(params pool.CalcAmtOutParams) (*pool.CalcAmtOutResult, error) {
	tokenIn := params.TokenAmountIn.Token

	amount := params.TokenAmountIn.Amount
	quote, err := p.quoteWithZeroChecksAndBaseGasCost(&amount, strings.EqualFold(tokenIn, p.GetTokens()[1]))
	if err != nil {
		return nil, fmt.Errorf("ekubo quoting: %w", err)
	}

	remaining := &pool.TokenAmt{Token: tokenIn}
	if _, underflow := remaining.Amount.SubOverflow(&params.TokenAmountIn.Amount, quote.ConsumedAmount); underflow {
		return nil, pool.ErrInvalidLegacyAmount
	}
	return &pool.CalcAmtOutResult{
		TokenAmountOut:         &pool.TokenAmt{Token: params.TokenOut, Amount: *quote.CalculatedAmount},
		RemainingTokenAmountIn: remaining,
		Gas:                    quote.Gas,
		SwapInfo:               quote.SwapInfo,
	}, nil
}

func (p *PoolSimulator) CalcAmtIn(params pool.CalcAmtInParams) (*pool.CalcAmtInResult, error) {
	tokenOut := params.TokenAmountOut.Token

	// exact out quotes a negative amount
	quote, err := p.quoteWithZeroChecksAndBaseGasCost(new(uint256.Int).Neg(&params.TokenAmountOut.Amount),
		strings.EqualFold(tokenOut, p.GetTokens()[1]))
	if err != nil {
		return nil, fmt.Errorf("ekubo quoting: %w", err)
	}

	remaining := &pool.TokenAmt{Token: tokenOut}
	remaining.Amount.Add(&params.TokenAmountOut.Amount, quote.ConsumedAmount)
	if remaining.Amount.Sign() < 0 {
		return nil, pool.ErrInvalidLegacyAmount
	}
	return &pool.CalcAmtInResult{
		TokenAmountIn:           &pool.TokenAmt{Token: params.TokenIn, Amount: *quote.CalculatedAmount},
		RemainingTokenAmountOut: remaining,
		Gas:                     quote.Gas,
		SwapInfo:                quote.SwapInfo,
	}, nil
}

func (p *PoolSimulator) quoteWithZeroChecksAndBaseGasCost(amount *uint256.Int, isToken1 bool) (*quoting.Quote, error) {
	if amount.IsZero() {
		return nil, ErrZeroAmount
	}

	quote, err := p.Quote(amount, isToken1)
	if err != nil {
		return nil, err
	} else if quote.CalculatedAmount.IsZero() {
		return nil, ErrZeroAmount
	}

	quote.Gas += quoting.BaseGasCost
	return quote, nil
}

func (p *PoolSimulator) CloneState() pool.IPoolSim {
	cloned := *p
	cloned.EkuboPool = p.CloneSwapStateOnly()
	return &cloned
}

func (p *PoolSimulator) UpdateState(params pool.UpdateStateParams) {
	p.SetSwapState(params.SwapInfo.(quoting.SwapInfo).SwapStateAfter)
}

func (p *PoolSimulator) GetMetaInfo(_, _ string) any {
	return Meta{
		Core:        p.Core,
		PoolKey:     p.EkuboPool.GetKey().ToAbi(),
		BlockNumber: p.Info.BlockNumber,
	}
}

func (p *PoolSimulator) SwapReceiveNativeIn(tokenIn, tokenOut string, _ valueobject.ChainID) bool {
	forward := strings.EqualFold(tokenIn, p.GetTokens()[0])
	metaInfo := p.GetMetaInfo(tokenIn, tokenOut).(Meta)

	tokenInKey := lo.Ternary(forward, metaInfo.PoolKey.Token0, metaInfo.PoolKey.Token1)

	return valueobject.IsZeroAddress(tokenInKey)
}

func (p *PoolSimulator) SwapReturnNativeOut(tokenIn, tokenOut string, _ valueobject.ChainID) bool {
	forward := strings.EqualFold(tokenIn, p.GetTokens()[0])
	metaInfo := p.GetMetaInfo(tokenIn, tokenOut).(Meta)

	tokenOutKey := lo.Ternary(forward, metaInfo.PoolKey.Token1, metaInfo.PoolKey.Token0)

	return valueobject.IsZeroAddress(tokenOutKey)
}

func NewPoolSimulator(entityPool entity.Pool) (*PoolSimulator, error) {
	var staticExtra StaticExtra
	if err := json.Unmarshal([]byte(entityPool.StaticExtra), &staticExtra); err != nil {
		return nil, fmt.Errorf("unmarshalling static extra: %w", err)
	}

	ekuboPool, err := unmarshalPool([]byte(entityPool.Extra), &staticExtra)
	if err != nil {
		return nil, fmt.Errorf("unmarshalling extra: %w", err)
	}

	tokens := lo.Map(entityPool.Tokens, func(item *entity.PoolToken, _ int) string {
		return item.Address
	})

	sim, err := pool.SimFromEntity(entityPool)
	if err != nil {
		return nil, err
	}
	sim.Info.Tokens = tokens // token casing as stored

	return &PoolSimulator{
		Sim:       sim,
		EkuboPool: ekuboPool,
		Core:      staticExtra.Core,
	}, nil
}
