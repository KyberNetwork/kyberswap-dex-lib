package kokonutcrypto

import (
	"fmt"
	"strings"

	"github.com/goccy/go-json"
	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
)

type PoolSimulator struct {
	pool.Sim
	Precisions                     []*uint256.Int
	A                              *uint256.Int
	Gamma                          *uint256.Int
	D                              *uint256.Int
	FeeGamma                       *uint256.Int
	MidFee                         *uint256.Int
	OutFee                         *uint256.Int
	FutureAGammaTime               int64
	FutureA                        *uint256.Int
	FutureGamma                    *uint256.Int
	InitialAGammaTime              int64
	InitialA                       *uint256.Int
	InitialGamma                   *uint256.Int
	MinRemainingPostRebalanceRatio *uint256.Int

	LastPricesTimestamp int64
	PriceScale          *uint256.Int
	PriceOracle         *uint256.Int
	LastPrices          *uint256.Int

	LpToken            string
	LpSupply           *uint256.Int
	XcpProfit          *uint256.Int
	VirtualPrice       *uint256.Int
	AllowedExtraProfit *uint256.Int
	AdjustmentStep     *uint256.Int
	MaHalfTime         *uint256.Int
	NotAdjusted        bool
	gas                Gas
}

type Gas struct {
	Exchange int64
}

var _ = pool.RegisterFactory0(DexTypeKokonutCrypto, NewPoolSimulator)

func NewPoolSimulator(entityPool entity.Pool) (*PoolSimulator, error) {
	var staticExtra StaticExtra
	if err := json.Unmarshal([]byte(entityPool.StaticExtra), &staticExtra); err != nil {
		return nil, err
	}

	var extraStr Extra
	if err := json.Unmarshal([]byte(entityPool.Extra), &extraStr); err != nil {
		return nil, err
	}

	numTokens := len(entityPool.Tokens)
	tokens := make([]string, numTokens)
	reserves := make([]uint256.Int, numTokens)
	precisions := make([]*uint256.Int, numTokens)
	var parseErr error
	parse := func(value string) *uint256.Int {
		v, err := uint256.FromDecimal(value)
		if err != nil {
			parseErr = err
		}
		return v
	}
	for i := range numTokens {
		tokens[i] = entityPool.Tokens[i].Address
		if err := reserves[i].SetFromDecimal(entityPool.Reserves[i]); err != nil {
			return nil, err
		}
		precisions[i] = parse(staticExtra.PrecisionMultipliers[i])
	}

	sim := &PoolSimulator{
		Sim: pool.Sim{Info: pool.SimInfo{
			Address:     strings.ToLower(entityPool.Address),
			Exchange:    entityPool.Exchange,
			Type:        entityPool.Type,
			Tokens:      tokens,
			Reserves:    reserves,
			BlockNumber: entityPool.BlockNumber,
		}},
		Precisions: precisions,
		A:          parse(extraStr.A),
		D:          parse(extraStr.D),
		Gamma:      parse(extraStr.Gamma),
		FeeGamma:   parse(extraStr.FeeGamma),
		MidFee:     parse(extraStr.MidFee),
		OutFee:     parse(extraStr.OutFee),

		PriceScale:  parse(extraStr.PriceScale),
		LastPrices:  parse(extraStr.LastPrices),
		PriceOracle: parse(extraStr.PriceOracle),

		FutureAGammaTime:               extraStr.FutureAGammaTime,
		FutureA:                        parse(extraStr.FutureA),
		FutureGamma:                    parse(extraStr.FutureGamma),
		InitialAGammaTime:              extraStr.InitialAGammaTime,
		InitialA:                       parse(extraStr.InitialA),
		InitialGamma:                   parse(extraStr.InitialGamma),
		MinRemainingPostRebalanceRatio: parse(extraStr.MinRemainingPostRebalanceRatio),

		LastPricesTimestamp: extraStr.LastPricesTimestamp,
		LpToken:             staticExtra.LpToken,
		LpSupply:            parse(extraStr.LpSupply),
		XcpProfit:           parse(extraStr.XcpProfit),
		VirtualPrice:        parse(extraStr.VirtualPrice),
		AllowedExtraProfit:  parse(extraStr.AllowedExtraProfit),
		AdjustmentStep:      parse(extraStr.AdjustmentStep),
		MaHalfTime:          parse(extraStr.MaHalfTime),
		NotAdjusted:         false,
		gas:                 DefaultGas,
	}
	if parseErr != nil {
		return nil, parseErr
	}
	return sim, nil
}

func (t *PoolSimulator) CalcAmtOut(param pool.CalcAmtOutParams) (*pool.CalcAmtOutResult, error) {
	// swap from token to token
	var tokenIndexFrom = t.GetTokenIndex(param.TokenAmountIn.Token)
	var tokenIndexTo = t.GetTokenIndex(param.TokenOut)
	if tokenIndexFrom >= 0 && tokenIndexTo >= 0 {
		amountOut, _, err := t.GetDy(tokenIndexFrom, tokenIndexTo, &param.TokenAmountIn.Amount)
		if err != nil {
			return nil, err
		}
		if !amountOut.IsZero() {
			return &pool.CalcAmtOutResult{
				TokenAmountOut: &pool.TokenAmt{Token: param.TokenOut, Amount: *amountOut},
				Gas:            t.gas.Exchange,
			}, nil
		}
	}
	return &pool.CalcAmtOutResult{}, fmt.Errorf(
		"tokenIndexFrom %v or tokenIndexTo %v is not correct", tokenIndexFrom, tokenIndexTo,
	)
}

func (t *PoolSimulator) UpdateState(params pool.UpdateStateParams) {
	inputIndex := t.GetTokenIndex(params.TokenAmountIn.Token)
	outputIndex := t.GetTokenIndex(params.TokenAmountOut.Token)
	_, _ = t.Exchange(inputIndex, outputIndex, &params.TokenAmountIn.Amount)
}

// CloneState returns nil: this simulator does not support cloning.
func (t *PoolSimulator) CloneState() pool.IPoolSim {
	return nil
}

func (t *PoolSimulator) GetMetaInfo(tokenIn string, tokenOut string) any {
	var fromId = t.GetTokenIndex(tokenIn)
	var toId = t.GetTokenIndex(tokenOut)
	return Meta{
		TokenInIndex:  fromId,
		TokenOutIndex: toId,
		Underlying:    false,
		BlockNumber:   t.Info.BlockNumber,
	}
}
