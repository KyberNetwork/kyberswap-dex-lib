package twocryptong

import (
	"fmt"
	"slices"
	"strings"

	"github.com/KyberNetwork/blockchain-toolkit/number"
	"github.com/KyberNetwork/logger"
	"github.com/ethereum/go-ethereum/common"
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

	// stateAfterTrade marks a v3.0.0 pool's state after a trade whose result is not known (see exchangeV3),
	// which is not quoted.
	stateAfterTrade bool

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

// isNativeFeePolicy reports a v3.0.0 POLICY contract whose get_fee is pure and returns 0, so the pool charges its
// own dynamic fee (nativeFeePolicies, YBTwocryptoPolicy). Its get_price_scale steers rebalancing only, which a
// first quote does not reach.
func isNativeFeePolicy(policy string) bool {
	if !common.IsHexAddress(policy) {
		return false
	}
	_, ok := nativeFeePolicies[common.HexToAddress(policy)]
	return ok
}

// isV3 reports state of a v3.0.0 pool: it has no allowed_extra_profit view, so the trackers store none. v3.0.0
// rebalances on lp_xcp_profit and donation shares within a step range, books admin fees during the swap, and may
// defer its fee and price target to a policy. A pool with a native-fee policy is quoted (v3PreTradeQuotable);
// with the full tracked state its trades also run v3.0.0's tweak_price (exchangeV3), so later quotes see the
// state after them, and without it the state after a trade is refused.
func (t *PoolSimulator) isV3() bool {
	return t.Extra.AllowedExtraProfit == nil
}

// v3Native reports a v3.0.0 pool quoted by this file's v3.0.0 model, which refuses what it does not know: a pool
// whose policy is a native-fee YBTwocryptoPolicy (nativeFeePolicies), or whose policy address does not parse. The
// others take GetDy and tweak_price, with the rebalance after the trade left out:
//   - a YBOraclizedPolicy's fee (Policy), the fallback fee FetchPolicy stores for a policy it cannot decode
//     (also Policy), or a stored flat fee (PolicyFee);
//   - a killed YBOraclizedPolicy, whose get_fee is 0, so the pool charges its own fee;
//   - state stored before the trackers recorded PolicyAddress, until the next refresh.
func (t *PoolSimulator) v3Native() bool {
	if !t.isV3() || t.Extra.Policy != nil || t.Extra.PolicyFee != nil || t.Extra.PolicyAddress == "" {
		return false
	}
	return !common.IsHexAddress(t.Extra.PolicyAddress) || isNativeFeePolicy(t.Extra.PolicyAddress)
}

// v3PreTradeQuotable reports whether a v3.0.0 pool's first quote is known: the stableswap math, a native-fee
// policy, and no A/gamma ramp. v3.0.0 re-solves D on a trade while _is_ramping, future_A_gamma_time >
// last_timestamp; a pool whose last trade is unknown counts as ramping once a ramp was ever scheduled.
func (t *PoolSimulator) v3PreTradeQuotable() bool {
	return t.Extra.UseCustomMath && isNativeFeePolicy(t.Extra.PolicyAddress) &&
		t.Extra.FutureAGammaTime <= t.Extra.LastTimestamp
}

// v3Refusal returns why a v3.0.0 pool's state is not quoted, or nil.
func (t *PoolSimulator) v3Refusal() error {
	if t.stateAfterTrade {
		return ErrStateAfterTrade
	}
	if !t.v3PreTradeQuotable() {
		return ErrPoolVersionNotSupported
	}
	return nil
}

func (t *PoolSimulator) CalcAmtOut(param pool.CalcAmtOutParams) (*pool.CalcAmtOutResult, error) {
	amountOut, _, swapInfo, err := t.quoteExactIn(param.TokenAmountIn.Token, param.TokenOut, &param.TokenAmountIn.Amount)
	if err != nil {
		return nil, err
	}
	return &pool.CalcAmtOutResult{
		TokenAmountOut: &pool.TokenAmt{Token: param.TokenOut, Amount: amountOut},
		Gas:            t.gas,
		SwapInfo:       swapInfo,
	}, nil
}

// quoteExactIn returns the amount out, its fee (in tokenOut) and the state after the swap.
func (t *PoolSimulator) quoteExactIn(tokenIn, tokenOut string, amount *uint256.Int) (amountOut, fee uint256.Int,
	swapInfo SwapInfo, err error) {
	v3 := t.v3Native()
	if v3 {
		if err := t.v3Refusal(); err != nil {
			return amountOut, fee, swapInfo, err
		}
	}

	var tokenIndexFrom = t.GetTokenIndex(tokenIn)
	var tokenIndexTo = t.GetTokenIndex(tokenOut)
	if tokenIndexFrom < 0 || tokenIndexTo < 0 {
		return amountOut, fee, swapInfo, fmt.Errorf("tokenIndexFrom %v or tokenIndexTo %v is not correct",
			tokenIndexFrom, tokenIndexTo)
	}

	err = t.GetDy(
		tokenIndexFrom,
		tokenIndexTo,
		amount,
		&amountOut, &fee, &swapInfo.K0, swapInfo.Xp[:],
	)
	if err != nil {
		return amountOut, fee, swapInfo, err
	} else if amountOut.IsZero() {
		return amountOut, fee, swapInfo, ErrZero
	}
	if v3 {
		if t.v3PostTradeTracked() {
			A, gamma := t._A_gamma()
			err = t.exchangeV3(A, gamma, tokenIndexTo, &amountOut, &fee, &swapInfo)
		} else {
			// Without the full v3.0.0 state only the amount out is known: UpdateState marks the state after
			// it as not quotable. _assert_balance runs on the balances GetDy leaves; the pool checks after moving
			// its admin fee out and, on a rebalance, at the new price_scale, so a trade within that margin of
			// 1000:1 may pass here and revert on chain.
			if !balanceOK(swapInfo.Xp[:]) {
				err = ErrUnbalanced
			}
		}
		if err != nil {
			return amountOut, fee, swapInfo, err
		}
		return amountOut, fee, swapInfo, nil
	}
	A, gamma := t._A_gamma()
	if t.isV21d() {
		err = t.tweakPriceV21d(A, gamma, swapInfo.Xp, &swapInfo.K0, &swapInfo)
	} else {
		err = t.tweak_price(A, gamma, swapInfo.Xp, nil, &swapInfo.K0,
			swapInfo.LastPrices[:], swapInfo.PriceScale[:], swapInfo.PriceOracle[:], &swapInfo.PriceOracleTimestamp,
			&swapInfo.XcpProfit, &swapInfo.D, &swapInfo.VirtualPrice)
	}
	if err != nil {
		return amountOut, fee, swapInfo, errors.WithMessage(err, "tweak price")
	}

	if t.isV3() && !balanceOK(swapInfo.Xp[:]) {
		return amountOut, fee, swapInfo, ErrUnsafeXi
	}

	return amountOut, fee, swapInfo, nil
}

func (t *PoolSimulator) CalcAmtIn(param pool.CalcAmtInParams) (*pool.CalcAmtInResult, error) {
	amountIn, _, swapInfo, err := t.quoteExactOut(param.TokenIn, param.TokenAmountOut.Token, &param.TokenAmountOut.Amount)
	if err != nil {
		return nil, err
	}
	return &pool.CalcAmtInResult{
		TokenAmountIn: &pool.TokenAmt{Token: param.TokenIn, Amount: amountIn},
		Gas:           t.gas,
		SwapInfo:      swapInfo,
	}, nil
}

// quoteExactOut returns the amount in, the fee (in tokenOut) and GetDx's swap state.
func (t *PoolSimulator) quoteExactOut(tokenIn, tokenOut string, amountOut *uint256.Int) (amountIn, feeDy uint256.Int,
	swapInfo SwapInfo, err error) {
	if t.v3Native() {
		// v3.0.0's get_dx is not checked against the chain.
		if t.stateAfterTrade {
			return amountIn, feeDy, swapInfo, ErrStateAfterTrade
		}
		return amountIn, feeDy, swapInfo, ErrPoolVersionNotSupported
	}

	var tokenIndexFrom = t.GetTokenIndex(tokenIn)
	var tokenIndexTo = t.GetTokenIndex(tokenOut)
	if tokenIndexFrom < 0 || tokenIndexTo < 0 {
		return amountIn, feeDy, swapInfo, fmt.Errorf("tokenIndexFrom %v or tokenIndexTo %v is not correct",
			tokenIndexFrom, tokenIndexTo)
	}

	err = t.GetDx(
		tokenIndexFrom,
		tokenIndexTo,
		amountOut,
		&amountIn,
		&feeDy,
		&swapInfo.K0,
		swapInfo.Xp[:],
	)
	if err != nil {
		return amountIn, feeDy, swapInfo, err
	} else if amountIn.IsZero() {
		return amountIn, feeDy, swapInfo, ErrZero
	}
	// tweak_price only prevents small swaps. commented out as needed updates were not implemented in GetDx
	// A, gamma := t._A_gamma()
	// if err = t.tweak_price(A, gamma, swapInfo.Xp, nil, &swapInfo.K0,
	// 	swapInfo.LastPrices[:], swapInfo.PriceScale[:], &swapInfo.XcpProfit, &swapInfo.D,
	// 	&swapInfo.VirtualPrice); err != nil {
	// 	return nil, errors.WithMessage(err, "tweak price")
	// }

	return amountIn, feeDy, swapInfo, nil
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
		logger.Warnf("failed to UpdateState for curve-twocrypto-ng %v %v pool, wrong swapInfo type", t.Info.Address,
			t.Info.Exchange)
		return
	}

	input, output := &params.TokenAmountIn, &params.TokenAmountOut
	inputIndex, outputIndex := t.GetTokenIndex(input.Token), t.GetTokenIndex(output.Token)

	t.Info.Reserves[inputIndex].Add(&t.Info.Reserves[inputIndex], &input.Amount)
	t.Info.Reserves[outputIndex].Sub(&t.Info.Reserves[outputIndex], &output.Amount)

	if t.v3Native() {
		// The admin share of the fee leaves the balances.
		if !swapInfo.AdminFee.IsZero() {
			t.Info.Reserves[outputIndex].Sub(&t.Info.Reserves[outputIndex], &swapInfo.AdminFee)
		}
		if !swapInfo.V3Exact {
			// The state after the trade is not known: keep the balances, refuse quotes on this state.
			t.stateAfterTrade = true
			return
		}
		t.Extra.LpXcpProfit = &swapInfo.LpXcpProfit
		t.Extra.TwocryptoPolicy = swapInfo.TwocryptoPolicy
	}

	t.Extra.LastPrices = swapInfo.LastPrices[:]
	t.Extra.PriceScale = swapInfo.PriceScale[:]
	t.Extra.PriceOracle = swapInfo.PriceOracle[:]
	t.Extra.PriceOracleTimestamp = swapInfo.PriceOracleTimestamp
	t.Extra.XcpProfit = &swapInfo.XcpProfit
	t.Extra.D = &swapInfo.D
	t.Extra.VirtualPrice = &swapInfo.VirtualPrice
	if t.isV21d() || t.v3Native() {
		t.Extra.LpSupply = &swapInfo.LpSupply
		t.Extra.DonationShares = &swapInfo.DonationShares
		t.Extra.LastDonationReleaseTs = swapInfo.LastDonationReleaseTs
		t.Extra.LastTimestamp = swapInfo.LastTimestamp
	}
	if p := t.Extra.Policy; p != nil { // the pool calls policy.update_pool_state after the swap
		np := *p
		np.SnapXp = swapInfo.Xp
		np.SnapD, np.SnapPriceScl = &swapInfo.D, &swapInfo.PriceScale[0]
		t.Extra.Policy = &np
	}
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

// balanceOK mirrors v3 _assert_balance: both xp > 0 and max/min < 1000 after the swap.
func balanceOK(xp []uint256.Int) bool {
	if xp[0].IsZero() || xp[1].IsZero() {
		return false
	}
	hi, lo := &xp[0], &xp[1]
	if hi.Lt(lo) {
		hi, lo = lo, hi
	}
	var r uint256.Int
	return r.Div(hi, lo).CmpUint64(1000) < 0
}
