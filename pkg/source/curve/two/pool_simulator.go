package two

import (
	"fmt"
	"strings"
	"time"

	"github.com/goccy/go-json"
	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/curve"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
)

// PoolInfo is the uint256 pool state of a curve-two pool.
type PoolInfo struct {
	Address     string
	Exchange    string
	Type        string
	Tokens      []string
	Reserves    []*uint256.Int
	BlockNumber uint64
}

func (i *PoolInfo) GetTokenIndex(address string) int {
	for idx, token := range i.Tokens {
		if token == address {
			return idx
		}
	}
	return -1
}

type PoolSimulator struct {
	Info              PoolInfo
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

	LastPricesTimestamp int64
	PriceScale          uint256.Int
	PriceOracle         uint256.Int
	LastPrices          uint256.Int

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

var _ = pool.RegisterFactory0(curve.PoolTypeTwo, NewPoolSimulator)

// nowUnix is the block timestamp used by quotes (A/gamma ramps) and swaps; tests replace it.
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
	var staticExtra curve.PoolTwoStaticExtra
	if err := json.Unmarshal([]byte(entityPool.StaticExtra), &staticExtra); err != nil {
		return nil, err
	}

	var extraStr curve.PoolTwoExtra
	if err := json.Unmarshal([]byte(entityPool.Extra), &extraStr); err != nil {
		return nil, err
	}

	if len(entityPool.Tokens) != nCoins {
		return nil, errNotTwoCoins
	}
	if len(entityPool.Reserves) < nCoins || len(staticExtra.PrecisionMultipliers) < nCoins {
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
	reserves := make([]*uint256.Int, nCoins)
	for i := range nCoins {
		tokens[i] = entityPool.Tokens[i].Address
		var r uint256.Int
		if err := r.SetFromDecimal(entityPool.Reserves[i]); err != nil {
			return nil, fmt.Errorf("invalid reserve %q: %w", entityPool.Reserves[i], err)
		}
		reserves[i] = &r
	}
	sim.Info = PoolInfo{
		Address:     strings.ToLower(entityPool.Address),
		Exchange:    entityPool.Exchange,
		Type:        entityPool.Type,
		Tokens:      tokens,
		Reserves:    reserves,
		BlockNumber: entityPool.BlockNumber,
	}

	fields := []struct {
		dst *uint256.Int
		src string
	}{
		{&sim.Precisions[0], staticExtra.PrecisionMultipliers[0]},
		{&sim.Precisions[1], staticExtra.PrecisionMultipliers[1]},
		{&sim.A, extraStr.A}, {&sim.D, extraStr.D}, {&sim.Gamma, extraStr.Gamma},
		{&sim.FeeGamma, extraStr.FeeGamma}, {&sim.MidFee, extraStr.MidFee}, {&sim.OutFee, extraStr.OutFee},
		{&sim.FutureAGamma, extraStr.FutureAGamma}, {&sim.InitialAGamma, extraStr.InitialAGamma},
		{&sim.PriceScale, extraStr.PriceScale}, {&sim.LastPrices, extraStr.LastPrices},
		{&sim.PriceOracle, extraStr.PriceOracle},
		{&sim.LpSupply, extraStr.LpSupply}, {&sim.XcpProfit, extraStr.XcpProfit},
		{&sim.VirtualPrice, extraStr.VirtualPrice}, {&sim.AllowedExtraProfit, extraStr.AllowedExtraProfit},
		{&sim.AdjustmentStep, extraStr.AdjustmentStep}, {&sim.MaHalfTime, extraStr.MaHalfTime},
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

var _ pool.IPoolSim = (*PoolSimulator)(nil)

func (t *PoolSimulator) GetTokens() []string {
	return t.Info.Tokens
}

func (t *PoolSimulator) GetAddress() string {
	return t.Info.Address
}

func (t *PoolSimulator) GetExchange() string {
	return t.Info.Exchange
}

func (t *PoolSimulator) GetType() string {
	return t.Info.Type
}

func (t *PoolSimulator) GetTokenIndex(address string) int {
	return t.Info.GetTokenIndex(address)
}

func (t *PoolSimulator) CanSwapTo(address string) []string {
	if t.GetTokenIndex(address) == -1 {
		return nil
	}
	result := make([]string, 0, len(t.Info.Tokens)-1)
	for _, token := range t.Info.Tokens {
		if token != address {
			result = append(result, token)
		}
	}
	return result
}

func (t *PoolSimulator) CanSwapFrom(address string) []string {
	return t.CanSwapTo(address)
}

// GetApprovalAddress returns the empty string: curve-two pools need no approval address.
func (t *PoolSimulator) GetApprovalAddress(tokenIn, tokenOut string) string {
	return ""
}

func (t *PoolSimulator) GetReserves() []uint256.Int {
	out := make([]uint256.Int, len(t.Info.Reserves))
	for i, r := range t.Info.Reserves {
		out[i].Set(r)
	}
	return out
}

// CalcLimit returns nil: curve-two pools have no shared inventory limit.
func (t *PoolSimulator) CalcLimit() map[string]*uint256.Int {
	return nil
}

func (t *PoolSimulator) CloneState() pool.IPoolSim {
	cloned := *t // all state is held by value, except the reserves, which are deep-copied
	cloned.Info.Reserves = cloneU256s(t.Info.Reserves)
	return &cloned
}

func (t *PoolSimulator) CalcAmtOut(param pool.CalcAmtOutParams) (*pool.CalcAmtOutResult, error) {
	tokenIndexFrom := t.Info.GetTokenIndex(param.TokenAmountIn.Token)
	tokenIndexTo := t.Info.GetTokenIndex(param.TokenOut)
	if tokenIndexFrom >= 0 && tokenIndexTo >= 0 {
		amountOut, _, err := t.getDy(tokenIndexFrom, tokenIndexTo, param.TokenAmountIn.Amount, nowUnix())
		if err != nil {
			return nil, err
		}
		if !amountOut.IsZero() {
			return &pool.CalcAmtOutResult{
				TokenAmountOut: &pool.TokenAmt{Token: param.TokenOut, Amount: amountOut},
				Gas:            t.gas.Exchange,
			}, nil
		}
	}
	return nil, fmt.Errorf(
		"tokenIndexFrom %v or tokenIndexTo %v is not correct", tokenIndexFrom, tokenIndexTo,
	)
}

func (t *PoolSimulator) UpdateState(params pool.UpdateStateParams) {
	_, _ = t.exchange(t.Info.GetTokenIndex(params.TokenAmountIn.Token),
		t.Info.GetTokenIndex(params.TokenAmountOut.Token), params.TokenAmountIn.Amount, nowUnix())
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
