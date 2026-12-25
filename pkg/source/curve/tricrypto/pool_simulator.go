package tricrypto

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/goccy/go-json"
	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/curve"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
)

type PoolSimulator struct {
	pool.Sim
	Precisions        [nCoins]uint256.Int
	A                 uint256.Int
	Gamma             uint256.Int
	D                 uint256.Int
	FeeGamma          uint256.Int
	MidFee            uint256.Int
	OutFee            uint256.Int
	FutureAGammaTime  int64
	FutureAGamma      uint256.Int
	InitialAGammaTime int64
	InitialAGamma     uint256.Int

	// Unpacked price_scale / price_oracle / last_prices (the contract packs them into one uint256 each).
	LastPricesTimestamp int64
	PriceScale          [nCoins - 1]uint256.Int
	PriceOracle         [nCoins - 1]uint256.Int
	LastPrices          [nCoins - 1]uint256.Int

	LpToken            string
	LpSupply           uint256.Int
	XcpProfit          uint256.Int
	VirtualPrice       uint256.Int
	AllowedExtraProfit uint256.Int
	AdjustmentStep     uint256.Int
	MaHalfTime         uint256.Int
	NotAdjusted        bool
	gas                Gas
}

type Gas struct {
	Exchange int64
}

var _ = pool.RegisterFactory0(curve.PoolTypeTricrypto, NewPoolSimulator)

// nowUnix is the block timestamp used by UpdateState; tests replace it.
var nowUnix = func() int64 { return time.Now().Unix() }

// parseU256 parses a decimal string; an empty string is treated as 0.
func parseU256(s string) (z uint256.Int, err error) {
	if s == "" {
		return z, nil
	}
	err = z.SetFromDecimal(s)
	return z, err
}

func NewPoolSimulator(entityPool entity.Pool) (*PoolSimulator, error) {
	var staticExtra curve.PoolTricryptoStaticExtra
	if err := json.Unmarshal([]byte(entityPool.StaticExtra), &staticExtra); err != nil {
		return nil, err
	}

	var extraStr curve.PoolTricryptoExtra
	if err := json.Unmarshal([]byte(entityPool.Extra), &extraStr); err != nil {
		return nil, err
	}

	if len(entityPool.Tokens) != nCoins {
		return nil, errNotThreeCoins
	}
	if len(entityPool.Reserves) < nCoins || len(staticExtra.PrecisionMultipliers) < nCoins ||
		len(extraStr.PriceScale) < nCoins-1 || len(extraStr.LastPrices) < nCoins-1 ||
		len(extraStr.PriceOracle) < nCoins-1 {
		return nil, errMissingPoolData
	}

	sim := &PoolSimulator{
		FutureAGammaTime:    extraStr.FutureAGammaTime,
		InitialAGammaTime:   extraStr.InitialAGammaTime,
		LastPricesTimestamp: extraStr.LastPricesTimestamp,
		LpToken:             staticExtra.LpToken,
		NotAdjusted:         false,
		gas:                 DefaultGas,
	}

	tokens := make([]string, nCoins)
	reserves := make([]uint256.Int, nCoins)
	for i := range nCoins {
		tokens[i] = entityPool.Tokens[i].Address
		if err := reserves[i].SetFromDecimal(entityPool.Reserves[i]); err != nil {
			return nil, fmt.Errorf("invalid reserve %q: %w", entityPool.Reserves[i], err)
		}
	}
	sim.Sim = pool.Sim{Info: pool.SimInfo{
		Address:     strings.ToLower(entityPool.Address),
		Exchange:    entityPool.Exchange,
		Type:        entityPool.Type,
		Tokens:      tokens,
		Reserves:    reserves,
		BlockNumber: entityPool.BlockNumber,
	}}

	type field struct {
		dst *uint256.Int
		src string
	}
	fields := []field{
		{&sim.A, extraStr.A}, {&sim.D, extraStr.D}, {&sim.Gamma, extraStr.Gamma},
		{&sim.FeeGamma, extraStr.FeeGamma}, {&sim.MidFee, extraStr.MidFee}, {&sim.OutFee, extraStr.OutFee},
		{&sim.FutureAGamma, extraStr.FutureAGamma}, {&sim.InitialAGamma, extraStr.InitialAGamma},
		{&sim.LpSupply, extraStr.LpSupply}, {&sim.XcpProfit, extraStr.XcpProfit},
		{&sim.VirtualPrice, extraStr.VirtualPrice}, {&sim.AllowedExtraProfit, extraStr.AllowedExtraProfit},
		{&sim.AdjustmentStep, extraStr.AdjustmentStep}, {&sim.MaHalfTime, extraStr.MaHalfTime},
	}
	for i := range nCoins {
		fields = append(fields, field{&sim.Precisions[i], staticExtra.PrecisionMultipliers[i]})
	}
	for k := range nCoins - 1 {
		fields = append(fields, field{&sim.PriceScale[k], extraStr.PriceScale[k]},
			field{&sim.LastPrices[k], extraStr.LastPrices[k]}, field{&sim.PriceOracle[k], extraStr.PriceOracle[k]})
	}
	for _, f := range fields {
		v, err := parseU256(f.src)
		if err != nil {
			return nil, fmt.Errorf("invalid value %q: %w", f.src, err)
		}
		*f.dst = v
	}
	return sim, nil
}

func (t *PoolSimulator) CloneState() pool.IPoolSim {
	cloned := *t // all state is held by value, except reserves which exchange replaces (never mutates)
	cloned.Info.Reserves = slices.Clone(t.Info.Reserves)
	return &cloned
}

func (t *PoolSimulator) CalcAmtOut(param pool.CalcAmtOutParams) (*pool.CalcAmtOutResult, error) {
	tokenOut := param.TokenOut
	// swap from token to token
	var tokenIndexFrom = t.GetTokenIndex(param.TokenAmountIn.Token)
	var tokenIndexTo = t.GetTokenIndex(tokenOut)
	if tokenIndexFrom >= 0 && tokenIndexTo >= 0 {
		amountOut, _, err := t.getDy(tokenIndexFrom, tokenIndexTo, param.TokenAmountIn.Amount)
		if err != nil {
			return nil, err
		}
		if !amountOut.IsZero() {
			return &pool.CalcAmtOutResult{
				TokenAmountOut: &pool.TokenAmt{Token: tokenOut, Amount: amountOut},
				Gas:            t.gas.Exchange,
			}, nil
		}
	}
	return nil, fmt.Errorf("tokenIndexFrom %v or tokenIndexTo %v is not correct", tokenIndexFrom, tokenIndexTo)
}

func (t *PoolSimulator) UpdateState(params pool.UpdateStateParams) {
	_, _ = t.exchange(t.GetTokenIndex(params.TokenAmountIn.Token), t.GetTokenIndex(params.TokenAmountOut.Token),
		params.TokenAmountIn.Amount, nowUnix())
}

func (t *PoolSimulator) GetMetaInfo(tokenIn string, tokenOut string) any {
	var fromId = t.GetTokenIndex(tokenIn)
	var toId = t.GetTokenIndex(tokenOut)
	return curve.Meta{
		TokenInIndex:  fromId,
		TokenOutIndex: toId,
		Underlying:    false,
		BlockNumber:   t.Info.BlockNumber,
	}
}
