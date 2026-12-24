package tricryptong

import (
	"fmt"
	"slices"
	"strings"

	"github.com/KyberNetwork/blockchain-toolkit/number"
	"github.com/KyberNetwork/logger"
	"github.com/goccy/go-json"
	"github.com/holiman/uint256"
	"github.com/pkg/errors"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/curve"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/valueobject"
)

type PoolSimulator struct {
	pool.Sim

	precisionMultipliers []uint256.Int

	Extra       Extra
	StaticExtra StaticExtra

	gas int64
}

var _ = pool.RegisterFactory0(DexType, NewPoolSimulator)

func NewPoolSimulator(entityPool entity.Pool) (*PoolSimulator, error) {
	sim := &PoolSimulator{}
	if err := json.Unmarshal([]byte(entityPool.StaticExtra), &sim.StaticExtra); err != nil {
		return nil, err
	}

	if err := json.Unmarshal([]byte(entityPool.Extra), &sim.Extra); err != nil {
		return nil, err
	}

	var numTokens = len(entityPool.Tokens)
	if numTokens != NumTokens {
		return nil, ErrInvalidNumToken
	}

	if entityPool.Reserves == nil || len(entityPool.Reserves) != numTokens {
		return nil, ErrInvalidReserve
	}

	var tokens = make([]string, numTokens)
	var reserves = make([]uint256.Int, numTokens)
	sim.precisionMultipliers = make([]uint256.Int, numTokens)

	for i := range numTokens {
		tokens[i] = entityPool.Tokens[i].Address

		if err := reserves[i].SetFromDecimal(entityPool.Reserves[i]); err != nil {
			return nil, err
		}

		sim.precisionMultipliers[i].Exp(
			number.Number_10,
			uint256.NewInt(uint64(18-entityPool.Tokens[i].Decimals)),
		)
	}

	sim.Sim = pool.Sim{Info: pool.SimInfo{
		Address:     strings.ToLower(entityPool.Address),
		Exchange:    entityPool.Exchange,
		Type:        entityPool.Type,
		Tokens:      tokens,
		Reserves:    reserves,
		BlockNumber: entityPool.BlockNumber,
	}}

	sim.gas = DefaultGas

	return sim, nil
}

// CalcAmtOut is CalcAmountOut with uint256 amounts. It runs the same GetDy and tweak_price steps.
func (t *PoolSimulator) CalcAmtOut(param pool.CalcAmtOutParams) (*pool.CalcAmtOutResult, error) {
	tokenIndexFrom := t.GetTokenIndex(param.TokenAmountIn.Token)
	tokenIndexTo := t.GetTokenIndex(param.TokenOut)
	if tokenIndexFrom < 0 || tokenIndexTo < 0 {
		return nil, fmt.Errorf("tokenIndexFrom %v or tokenIndexTo %v is not correct", tokenIndexFrom, tokenIndexTo)
	}

	var amountOut, fee uint256.Int
	var swapInfo SwapInfo
	err := t.GetDy(
		tokenIndexFrom,
		tokenIndexTo,
		&param.TokenAmountIn.Amount,
		&amountOut, &fee, &swapInfo.K0, swapInfo.Xp[:],
	)
	if err != nil {
		return nil, err
	} else if amountOut.IsZero() {
		return nil, ErrZero
	}
	A, gamma := t._A_gamma()
	if err = t.tweak_price(A, gamma, swapInfo.Xp, nil, &swapInfo.K0,
		swapInfo.LastPrices[:], swapInfo.PriceScale[:], swapInfo.PriceOracle[:], &swapInfo.PriceOracleTimestamp,
		&swapInfo.XcpProfit, &swapInfo.D, &swapInfo.VirtualPrice); err != nil {
		return nil, errors.WithMessage(err, "tweak price")
	}

	return &pool.CalcAmtOutResult{
		TokenAmountOut: &pool.TokenAmt{Token: param.TokenOut, Amount: amountOut},
		Gas:            t.gas,
		SwapInfo:       swapInfo,
	}, nil
}

func (t *PoolSimulator) CalcAmtIn(param pool.CalcAmtInParams) (*pool.CalcAmtInResult, error) {
	tokenIn := param.TokenIn
	tokenAmountOut := param.TokenAmountOut

	var tokenIndexFrom = t.GetTokenIndex(tokenIn)
	var tokenIndexTo = t.GetTokenIndex(tokenAmountOut.Token)
	if tokenIndexFrom < 0 || tokenIndexTo < 0 {
		return nil, fmt.Errorf("tokenIndexFrom %v or tokenIndexTo %v is not correct",
			tokenIndexFrom, tokenIndexTo)
	}

	var amountIn, feeDy uint256.Int
	amountOut := tokenAmountOut.Amount

	var swapInfo SwapInfo
	err := t.GetDx(
		tokenIndexFrom,
		tokenIndexTo,
		&amountOut,
		&amountIn,
		&feeDy,
		&swapInfo.K0,
		swapInfo.Xp[:],
	)
	if err != nil {
		return nil, err
	} else if amountIn.IsZero() {
		return nil, ErrZero
	}
	// tweak_price only prevents small swaps. commented out as needed updates were not implemented in GetDx
	// A, gamma := t._A_gamma()
	// if err = t.tweak_price(A, gamma, swapInfo.Xp, nil, &swapInfo.K0,
	// 	swapInfo.LastPrices[:], swapInfo.PriceScale[:], &swapInfo.XcpProfit, &swapInfo.D,
	// 	&swapInfo.VirtualPrice); err != nil {
	// 	return nil, errors.WithMessage(err, "tweak price")
	// }

	return &pool.CalcAmtInResult{
		TokenAmountIn: &pool.TokenAmt{Token: tokenIn, Amount: amountIn},
		Gas:           t.gas,
		SwapInfo:      swapInfo,
	}, nil
}

func (t *PoolSimulator) CloneState() pool.IPoolSim {
	cloned := *t
	cloned.Info.Reserves = slices.Clone(t.Info.Reserves)
	cloned.Extra.XcpProfit = t.Extra.XcpProfit
	cloned.Extra.D = t.Extra.D
	cloned.Extra.VirtualPrice = t.Extra.VirtualPrice
	return &cloned
}

func (t *PoolSimulator) UpdateState(params pool.UpdateStateParams) {
	swapInfo, ok := params.SwapInfo.(SwapInfo)
	if !ok {
		logger.Warnf("failed to UpdateState for curve-tricrypto-ng %v %v pool, wrong swapInfo type",
			t.Info.Address, t.Info.Exchange)
		return
	}

	input, output := &params.TokenAmountIn, &params.TokenAmountOut
	inputIndex, outputIndex := t.GetTokenIndex(input.Token), t.GetTokenIndex(output.Token)

	t.Info.Reserves[inputIndex].Add(&t.Info.Reserves[inputIndex], &input.Amount)
	t.Info.Reserves[outputIndex].Sub(&t.Info.Reserves[outputIndex], &output.Amount)

	t.Extra.LastPrices = swapInfo.LastPrices[:]
	t.Extra.PriceScale = swapInfo.PriceScale[:]
	t.Extra.PriceOracle = swapInfo.PriceOracle[:]
	t.Extra.PriceOracleTimestamp = swapInfo.PriceOracleTimestamp
	t.Extra.XcpProfit = &swapInfo.XcpProfit
	t.Extra.D = &swapInfo.D
	t.Extra.VirtualPrice = &swapInfo.VirtualPrice
}

func (t *PoolSimulator) GetMetaInfo(tokenIn string, tokenOut string) any {
	var fromId = t.GetTokenIndex(tokenIn)
	var toId = t.GetTokenIndex(tokenOut)
	meta := curve.Meta{
		TokenInIndex:  fromId,
		TokenOutIndex: toId,
		Underlying:    false,
		BlockNumber:   t.Info.BlockNumber,
	}
	if len(t.StaticExtra.IsNativeCoins) == len(t.Info.Tokens) {
		meta.TokenInIsNative = &t.StaticExtra.IsNativeCoins[fromId]
		meta.TokenOutIsNative = &t.StaticExtra.IsNativeCoins[toId]
	}
	return meta
}

func (s *PoolSimulator) SwapReceiveNativeIn(tokenIn, tokenOut string, _ valueobject.ChainID) bool {
	meta := s.GetMetaInfo(tokenIn, tokenOut).(curve.Meta)
	return meta.TokenInIsNative != nil && *meta.TokenInIsNative
}

func (s *PoolSimulator) SwapReturnNativeOut(tokenIn, tokenOut string, _ valueobject.ChainID) bool {
	meta := s.GetMetaInfo(tokenIn, tokenOut).(curve.Meta)
	return meta.TokenOutIsNative != nil && *meta.TokenOutIsNative
}
