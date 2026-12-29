package cpmm

import (
	"errors"
	"slices"
	"strings"

	"github.com/KyberNetwork/blockchain-toolkit/number"
	"github.com/goccy/go-json"
	"github.com/holiman/uint256"
	"github.com/samber/lo"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/velocore-v2/math"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/velocore-v2/math/sd59x18"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/big256"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/valueobject"
)

var (
	ErrInvalidToken         = errors.New("invalid token")
	ErrInvalidTokenGrowth   = errors.New("invalid token growth")
	ErrInvalidR             = errors.New("invalid r")
	ErrNonPositiveAmountOut = errors.New("non positive amount out")
	ErrAmountInTooLarge     = errors.New("amount in too large")
	ErrInsufficientReserve  = errors.New("insufficient reserve")
)

// PoolSimulator keeps signed quantities as two's complement: compare with Slt/Sgt/Sign, divide with SDiv.
type PoolSimulator struct {
	pool.Sim

	chainID         valueobject.ChainID
	poolTokenNumber uint
	weights         []*uint256.Int
	sumWeight       *uint256.Int

	fee1e9        uint32
	feeMultiplier *uint256.Int

	isLastWithdrawInTheSameBlock bool

	vault            string
	nativeTokenIndex int
}

var _ = pool.RegisterFactory0(DexType, NewPoolSimulator)

func NewPoolSimulator(entityPool entity.Pool) (*PoolSimulator, error) {
	var (
		extra       Extra
		staticExtra StaticExtra
	)

	if err := json.Unmarshal([]byte(entityPool.Extra), &extra); err != nil {
		return nil, err
	}

	if err := json.Unmarshal([]byte(entityPool.StaticExtra), &staticExtra); err != nil {
		return nil, err
	}

	sim, err := pool.SimFromEntity(entityPool)
	if err != nil {
		return nil, err
	}
	sim.Info.Address = strings.ToLower(sim.Info.Address)

	return &PoolSimulator{
		Sim:                          sim,
		chainID:                      extra.ChainID,
		poolTokenNumber:              staticExtra.PoolTokenNumber,
		weights:                      staticExtra.Weights,
		sumWeight:                    staticExtra.Weights[0],
		fee1e9:                       extra.Fee1e9,
		feeMultiplier:                extra.FeeMultiplier,
		isLastWithdrawInTheSameBlock: false,
		vault:                        staticExtra.Vault,
		nativeTokenIndex:             staticExtra.NativeTokenIndex,
	}, nil
}

func (p *PoolSimulator) CalcAmtOut(params pool.CalcAmtOutParams) (*pool.CalcAmtOutResult, error) {
	tokenAmountIn, tokenOut := params.TokenAmountIn, params.TokenOut

	// keeps amount*1e18 inside int256
	if tokenAmountIn.Amount.BitLen() > maxAmountBits {
		return nil, ErrAmountInTooLarge
	}

	tokens := []string{tokenAmountIn.Token, tokenOut}
	result, err := p.velocoreExecute(tokens, []uint256.Int{tokenAmountIn.Amount, *unknownR})
	if err != nil {
		return nil, err
	}

	var amountOut uint256.Int
	for i, token := range tokens {
		if token == tokenOut {
			amountOut.Neg(&result.R[i])
			break
		}
	}

	if amountOut.Sign() <= 0 {
		return nil, ErrNonPositiveAmountOut
	}
	// the curve works on balance+1, so it can ask for one more than the pool has, where the vault reverts
	if idx := p.GetTokenIndex(tokenOut); idx < 0 || amountOut.Sgt(&p.Info.Reserves[idx]) {
		return nil, ErrInsufficientReserve
	}

	swapInfo := SwapInfo{
		IsFeeMultiplierUpdated: result.IsFeeMultiplierUpdated,
		FeeMultiplier:          result.FeeMultiplier.Dec(),
	}

	return &pool.CalcAmtOutResult{
		TokenAmountOut: &pool.TokenAmt{Token: tokenOut, Amount: amountOut},
		Gas:            defaultGas.Swap,
		SwapInfo:       swapInfo,
	}, nil
}

func (p *PoolSimulator) UpdateState(params pool.UpdateStateParams) {
	for idx, token := range p.Info.Tokens {
		if token == params.TokenAmountIn.Token {
			p.Info.Reserves[idx].Add(&p.Info.Reserves[idx], &params.TokenAmountIn.Amount)
		}

		if token == params.TokenAmountOut.Token {
			// reserves are read as signed, so a negative one wraps the same way the math expects
			p.Info.Reserves[idx].Sub(&p.Info.Reserves[idx], &params.TokenAmountOut.Amount)
		}
	}

	swapInfo, ok := params.SwapInfo.(SwapInfo)
	if ok && swapInfo.IsFeeMultiplierUpdated {
		feeMultiplier, err := big256.NewUint256(swapInfo.FeeMultiplier)
		if err != nil {
			return
		}
		p.feeMultiplier = feeMultiplier
		p.isLastWithdrawInTheSameBlock = true
	}
}

// GetReserves reports a reserve that UpdateState took below zero as zero.
func (p *PoolSimulator) GetReserves() []uint256.Int {
	negative := func(r uint256.Int) bool { return r.Sign() < 0 }
	if !slices.ContainsFunc(p.Info.Reserves, negative) {
		return p.Info.Reserves
	}
	reserves := slices.Clone(p.Info.Reserves)
	for i := range reserves {
		if negative(reserves[i]) {
			reserves[i].Clear()
		}
	}
	return reserves
}

// CloneState returns nil: cloning is not supported.
func (p *PoolSimulator) CloneState() pool.IPoolSim { return nil }

func (p *PoolSimulator) GetMetaInfo(tokenIn string, tokenOut string) any {
	return Meta{
		Vault:            p.vault,
		NativeTokenIndex: p.nativeTokenIndex,
		BlockNumber:      p.Info.BlockNumber,
		ApprovalAddress:  p.GetApprovalAddress(tokenIn, tokenOut),
	}
}

func (p *PoolSimulator) GetApprovalAddress(tokenIn, _ string) string {
	return lo.Ternary(valueobject.IsWrappedNative(tokenIn, p.chainID), "", p.vault)
}

// https://github.com/velocore/velocore-contracts/blob/c29678e5acbe5e60fc018e08289b49e53e1492f3/src/pools/constant-product/ConstantProductPool.sol#L164
func (p *PoolSimulator) velocoreExecute(tokens []string, r []uint256.Int) (*velocoreExecuteResult, error) {
	effectiveFee1e9 := p.getEffectiveFee1e9()
	iLp := unknownInt

	// balances of "tokens"
	a, err := p.getPoolBalances(tokens)
	if err != nil {
		return nil, err
	}

	// weights of "tokens"
	weights := make([]uint256.Int, len(tokens))
	for i, token := range tokens {
		if p.isLpToken(token) {
			weights[i] = *p.sumWeight // p.weights[0]
			iLp = i
			continue
		}

		w, err := p.getTokenWeight(token)
		if err != nil {
			return nil, err
		}
		weights[i] = *w
		a[i].AddUint64(&a[i], 1)
	}

	var (
		invariantMin, invariantMax uint256.Int
		k                          = *big256.BONE
		lpInvolved                 = iLp != unknownInt
		lpUnknown                  = lpInvolved && r[iLp].Eq(unknownR)
		tmp, tmp2                  uint256.Int
	)

	// calculate "k"
	// "k" is used to split "r" into taxable and non-taxable components
	if lpInvolved {
		_, invariantMin, invariantMax, err = p.getInvariant()
		if err != nil {
			return nil, err
		}
		if lpUnknown {
			var kw uint256.Int
			for i := range tokens {
				if r[i].Eq(unknownR) {
					if i != iLp {
						kw.Add(&kw, &weights[i])
					}
					continue
				}
				balanceRatio := tmp.SDiv(tmp.Mul(tmp.Add(&a[i], &r[i]), big256.BONE), &a[i])
				k.Add(&k, tmp2.Mul(&weights[i], balanceRatio))
			}
			k.SDiv(&k, tmp.Sub(p.sumWeight, &kw))
		} else {
			if invariantMax.IsZero() {
				return nil, ErrInvalidTokenGrowth
			}
			k.SDiv(tmp.Mul(big256.BONE, tmp.Sub(&invariantMax, &r[iLp])), &invariantMax)
		}
	}

	// calculate "requestedGrowth1e18"
	// which equals to:
	// Pi[ ((b - fee(b - a)) / a) ^ w ]
	var (
		requestedGrowth1e18 = *big256.BONE
		sumUnknownWeight    uint256.Int
		sumKnownWeight      uint256.Int
	)
	for i := range tokens {
		if r[i].Eq(unknownR) {
			if i != iLp {
				sumUnknownWeight.Add(&sumUnknownWeight, &weights[i])
			}
			continue
		}

		var tokenGrowth1e18 uint256.Int
		if i == iLp {
			newInvariant := tmp.Sub(&invariantMax, &r[iLp])
			if newInvariant.IsZero() {
				return nil, ErrInvalidTokenGrowth
			}
			tokenGrowth1e18.SDiv(tmp2.Mul(big256.BONE, &invariantMin), newInvariant)
		} else {
			sumKnownWeight.Add(&sumKnownWeight, &weights[i])
			var b, aPrime, bPrime, fee uint256.Int
			b.Add(&a[i], &r[i])

			if k.Sgt(big256.BONE) {
				aPrime = a[i]
				bPrime.SDiv(tmp.Mul(&b, big256.BONE), &k)
			} else {
				aPrime.SDiv(tmp.Mul(&a[i], &k), big256.BONE)
				bPrime = b
			}

			if bPrime.Sgt(&aPrime) {
				fee = *math.Common.CeilDivUnsafe(tmp.Mul(tmp.Sub(&bPrime, &aPrime), &effectiveFee1e9), u1e9)
			}

			if a[i].IsZero() {
				return nil, ErrInvalidTokenGrowth
			}
			tokenGrowth1e18.SDiv(tmp.Mul(big256.BONE, tmp.Sub(&b, &fee)), &a[i])
		}

		// outside (0.01e18, 100e18)
		if !tokenGrowth1e18.Sgt(minGrowth) || !tokenGrowth1e18.Slt(maxGrowth) {
			return p.velocoreExecuteFallback(tokens, r)
		}

		rpow, err := math.Common.RPow(&tokenGrowth1e18, &weights[i], number.Number_1e18)
		if err != nil {
			return nil, err
		}
		requestedGrowth1e18.SDiv(tmp.Mul(&requestedGrowth1e18, rpow), big256.BONE)

		if requestedGrowth1e18.Sign() <= 0 {
			return nil, ErrInvalidTokenGrowth
		}
	}

	// requestedGrowth1e18
	{
		unaccountedFeeAsGrowth1e18 := *big256.BONE
		if k.Slt(big256.BONE) {
			var x, n uint256.Int
			x.Sub(big256.BONE, tmp2.SDiv(tmp.Mul(tmp.Sub(big256.BONE, &k), &effectiveFee1e9), u1e9))
			n.Sub(n.Sub(p.sumWeight, &sumUnknownWeight), &sumKnownWeight)
			u, err := math.Common.RPow(&x, &n, number.Number_1e18)
			if err != nil {
				return nil, err
			}
			unaccountedFeeAsGrowth1e18 = *u
		}

		requestedGrowth1e18.SDiv(tmp.Mul(&requestedGrowth1e18, &unaccountedFeeAsGrowth1e18), big256.BONE)
	}

	var g_, g uint256.Int

	{
		w := sumUnknownWeight
		if lpUnknown {
			w.Sub(&w, p.sumWeight)
		}
		if w.IsZero() {
			return nil, ErrInvalidR
		}

		g_, g, err = powReciprocal(&requestedGrowth1e18, w.Neg(&w))
		if err != nil {
			return nil, err
		}
	}

	// calculate unknown "r_i"
	for i := range tokens {
		if !r[i].Eq(unknownR) {
			continue
		}

		if i != iLp {
			b, err := math.Common.CeilDiv(tmp.Mul(&g, &a[i]), number.Number_1e18)
			if err != nil {
				return nil, err
			}

			var fee, aPrime, bPrime uint256.Int
			if k.Sgt(big256.BONE) {
				aPrime = a[i]
				_bPrime, err := math.Common.CeilDiv(tmp.Mul(b, big256.BONE), &k)
				if err != nil {
					return nil, err
				}
				bPrime = *_bPrime
			} else {
				aPrime.SDiv(tmp.Mul(&a[i], &k), big256.BONE)
				bPrime = *b
			}

			if bPrime.Sgt(&aPrime) {
				var bPrimeMinusAPrime uint256.Int
				bPrimeMinusAPrime.Sub(&bPrime, &aPrime)

				v, err := math.Common.CeilDiv(tmp.Mul(&bPrimeMinusAPrime, u1e9), tmp2.Sub(u1e9, &effectiveFee1e9))
				if err != nil {
					return nil, err
				}
				fee.Sub(v, &bPrimeMinusAPrime)
			}

			r[i].Sub(tmp.Add(b, &fee), &a[i])

			continue
		}

		// case unknown lp token "r"

		b := tmp.SDiv(tmp.Mul(&g_, &invariantMin), big256.BONE)
		r[i].Neg(tmp.Sub(b, &invariantMax))
	}

	var (
		isFeeMultiplierUpdated bool
		newFeeMultiplier       uint256.Int
	)
	if lpInvolved && r[iLp].Sign() > 0 {
		multiplier := u1e9
		if p.isLastWithdrawInTheSameBlock {
			multiplier = p.feeMultiplier
		}
		divisor := tmp.Sub(&invariantMax, &r[iLp])
		if divisor.IsZero() {
			return nil, ErrInvalidTokenGrowth
		}
		newFeeMultiplier.SDiv(tmp2.Mul(multiplier, &invariantMax), divisor)
		isFeeMultiplierUpdated = true
	}

	return &velocoreExecuteResult{
		Tokens:                 tokens,
		R:                      r,
		FeeMultiplier:          newFeeMultiplier,
		IsFeeMultiplierUpdated: isFeeMultiplierUpdated,
	}, nil
}

// https://github.com/velocore/velocore-contracts/blob/c29678e5acbe5e60fc018e08289b49e53e1492f3/src/pools/constant-product/ConstantProductLibrary.sol#L25
func (p *PoolSimulator) velocoreExecuteFallback(tokens []string, r_ []uint256.Int) (*velocoreExecuteResult, error) {
	var (
		t   = p.Info.Tokens
		a   = slices.Clone(p.Info.Reserves)
		idx = make([]int, len(tokens))
		w   = p.weights

		err error
	)

	var fee1e18, tmp, tmp2 uint256.Int
	fee1e18.Mul(fee1e18.SetUint64(uint64(p.fee1e9)), u1e9)
	if p.isLastWithdrawInTheSameBlock {
		fee1e18.SDiv(tmp.Mul(&fee1e18, p.feeMultiplier), u1e9)
	}
	additionalMultiplier := *u1e9

	r := make([]uint256.Int, len(t))
	for i, token := range tokens {
		if tokens[i] == t[0] {
			idx[i] = 0
			r[0] = r_[i]
		} else {
			var j int
			for idx, tToken := range t {
				if token == tToken {
					j = idx
					break
				}
			}

			idx[i] = j
			r[j] = r_[i]
		}
	}

	for i := 1; i < len(w); i++ {
		a[i].AddUint64(&a[i], 1)
	}

	// pre convert
	var (
		r_SD59x18 = make([]*sd59x18.SD59x18, len(r))
		a_SD59x18 = make([]*sd59x18.SD59x18, len(a))
		w_SD59x18 = make([]*sd59x18.SD59x18, len(w))
	)
	for i := 0; i < int(p.poolTokenNumber); i++ {
		var err error
		if !r[i].Eq(unknownR) {
			if r_SD59x18[i], err = sd59x18.ConvertSD59x18(&r[i]); err != nil {
				return nil, err
			}
		}
		if a_SD59x18[i], err = sd59x18.ConvertSD59x18(&a[i]); err != nil {
			return nil, err
		}
		if w_SD59x18[i], err = sd59x18.ConvertSD59x18(w[i]); err != nil {
			return nil, err
		}
	}

	logA := make([]*sd59x18.SD59x18, len(w))

	logInvariantMin := sd59x18.Zero
	for i := 1; i < len(w); i++ {
		logA[i], err = new(sd59x18.SD59x18).Log2(a_SD59x18[i])
		if err != nil {
			return nil, err
		}

		logInvariantMin, err = sd59x18.NewExpr(logA[i]).Mul(w_SD59x18[i]).Add(logInvariantMin).Result()
		if err != nil {
			return nil, err
		}
	}

	logInvariantMin, err = new(sd59x18.SD59x18).Div(logInvariantMin, w_SD59x18[0])
	if err != nil {
		return nil, err
	}

	var (
		logK             = sd59x18.Zero
		logGrowth        = sd59x18.Zero
		sumUnknownWeight = sd59x18.Zero
	)
	if r[0].Eq(unknownR) {
		var kw uint256.Int
		for i := 1; i < len(w); i++ {
			if r[i].Eq(unknownR) {
				kw.Add(&kw, w[i])
				continue
			}

			ai_add_ri_sd59x18, err := sd59x18.ConvertSD59x18(tmp.Add(&a[i], &r[i]))
			if err != nil {
				return nil, err
			}

			logK, err = sd59x18.NewExpr(ai_add_ri_sd59x18).
				Log2().
				Mul(w_SD59x18[i]).
				Sub(logA[i]).
				Add(logK).Result()
			if err != nil {
				return nil, err
			}
		}

		w0_sub_kw_sd59x18, err := sd59x18.ConvertSD59x18(tmp.Sub(w[0], &kw))
		if err != nil {
			return nil, err
		}
		logK, err = new(sd59x18.SD59x18).Div(logK, w0_sub_kw_sd59x18)
		if err != nil {
			return nil, err
		}
		sumUnknownWeight = new(sd59x18.SD59x18).Sub(sumUnknownWeight, w_SD59x18[0])

	} else if !r[0].IsZero() {
		x, err := sd59x18.NewExpr(logInvariantMin).Exp2().Sub(r_SD59x18[0]).Result()
		if err != nil {
			return nil, err
		}

		one_sd59x18, err := sd59x18.ConvertSD59x18(big256.U1)
		if err != nil {
			return nil, err
		}

		v := new(sd59x18.SD59x18).Ternary(
			new(sd59x18.SD59x18).Lt(x, one_sd59x18),
			one_sd59x18,
			x,
		)

		logK, err = sd59x18.NewExpr(v).Log2().Sub(logInvariantMin).Result()
		if err != nil {
			return nil, err
		}

		if new(sd59x18.SD59x18).Lt(logK, sd59x18.Zero) {
			t, err := sd59x18.NewExpr(logK).Neg().Exp2().Result()
			if err != nil {
				return nil, err
			}

			additionalMultiplier.SDiv(sd59x18.IntoInt256(t), u1e9)
		}

		logGrowth, err = sd59x18.NewExpr(logK).Neg().Mul(w_SD59x18[0]).Result()
		if err != nil {
			return nil, err
		}
	}

	k, err := new(sd59x18.SD59x18).Exp2(logK)
	if err != nil {
		return nil, err
	}

	for i := 1; i < len(w); i++ {
		if r[i].Eq(unknownR) {
			sumUnknownWeight = new(sd59x18.SD59x18).Add(sumUnknownWeight, w_SD59x18[i])
			continue
		}

		b, err := sd59x18.ConvertSD59x18(tmp.Add(&a[i], &r[i]))
		if err != nil {
			return nil, err
		}

		fee := sd59x18.Zero

		aPrime, err := new(sd59x18.SD59x18).Mul(
			a_SD59x18[i],
			new(sd59x18.SD59x18).Ternary(
				new(sd59x18.SD59x18).Gt(logK, sd59x18.Zero),
				sd59x18.SD(big256.BONE),
				k,
			),
		)
		if err != nil {
			return nil, err
		}

		bPrime, err := new(sd59x18.SD59x18).Div(
			b,
			new(sd59x18.SD59x18).Ternary(
				new(sd59x18.SD59x18).Gt(logK, sd59x18.Zero),
				k,
				sd59x18.SD(big256.BONE),
			),
		)
		if err != nil {
			return nil, err
		}

		if new(sd59x18.SD59x18).Gt(bPrime, aPrime) {
			fee, err = sd59x18.NewExpr(bPrime).Sub(aPrime).Mul(sd59x18.SD(&fee1e18)).Result()
			if err != nil {
				return nil, err
			}
		}

		logGrowth, err = sd59x18.NewExpr(b).Sub(fee).Log2().Sub(logA[i]).Mul(w_SD59x18[i]).Add(logGrowth).Result()
		if err != nil {
			return nil, err
		}
	}

	logG, err := sd59x18.NewExpr(logGrowth).Neg().Div(sumUnknownWeight).Result()
	if err != nil {
		return nil, err
	}

	for i := range w {
		if !r[i].Eq(unknownR) {
			continue
		}

		if i != 0 {
			logB, err := sd59x18.NewExpr(logG).Add(logA[i]).Add(sd59x18.SD(big256.U100000)).Result()
			if err != nil {
				return nil, err
			}

			b, err := new(sd59x18.SD59x18).Exp2(logB)
			if err != nil {
				return nil, err
			}

			aPrime, err := new(sd59x18.SD59x18).Mul(
				a_SD59x18[i],
				new(sd59x18.SD59x18).Ternary(
					new(sd59x18.SD59x18).Gt(logK, sd59x18.Zero),
					sd59x18.SD(big256.BONE),
					k,
				),
			)
			if err != nil {
				return nil, err
			}

			bPrime, err := new(sd59x18.SD59x18).Div(
				b,
				new(sd59x18.SD59x18).Ternary(
					new(sd59x18.SD59x18).Gt(logK, sd59x18.Zero),
					k,
					sd59x18.SD(big256.BONE),
				),
			)
			if err != nil {
				return nil, err
			}

			if new(sd59x18.SD59x18).Gt(bPrime, aPrime) {
				b, err = sd59x18.NewExpr(bPrime).Sub(aPrime).Div(
					new(sd59x18.SD59x18).Sub(sd59x18.SD(big256.BONE), sd59x18.SD(&fee1e18)),
				).Add(b).Sub(new(sd59x18.SD59x18).Sub(bPrime, aPrime)).Result()
				if err != nil {
					return nil, err
				}
			}

			r[i] = *sd59x18.ConvertBI(new(sd59x18.SD59x18).Sub(b, a_SD59x18[i]))

			continue
		}

		logB := new(sd59x18.SD59x18).Add(logG, logInvariantMin)
		t, err := sd59x18.NewExpr(logB).Exp2().SubExpr(
			sd59x18.NewExpr(logInvariantMin).Exp2(),
		).Result()
		if err != nil {
			return nil, err
		}
		r[i].Neg(sd59x18.ConvertBI(t))

		if new(sd59x18.SD59x18).Lt(logG, sd59x18.Zero) {
			u, err := sd59x18.NewExpr(logG).Neg().Exp2().Result()
			if err != nil {
				return nil, err
			}
			additionalMultiplier.SDiv(sd59x18.IntoInt256(u), u1e9)
		}
	}

	var (
		isFeeMultiplierUpdated bool
		newFeeMultiplier       uint256.Int
	)
	if additionalMultiplier.Sgt(u1e9) {
		newFeeMultiplier = additionalMultiplier
		if p.isLastWithdrawInTheSameBlock {
			newFeeMultiplier.SDiv(tmp2.Mul(&additionalMultiplier, p.feeMultiplier), u1e9)
		}
		isFeeMultiplierUpdated = true
	}
	for i := range tokens {
		r_[i] = r[idx[i]]
	}

	return &velocoreExecuteResult{
		Tokens:                 tokens,
		R:                      r_,
		FeeMultiplier:          newFeeMultiplier,
		IsFeeMultiplierUpdated: isFeeMultiplierUpdated,
	}, nil
}

func (p *PoolSimulator) getEffectiveFee1e9() uint256.Int {
	var fee uint256.Int
	fee.SetUint64(uint64(p.fee1e9))
	if p.isLastWithdrawInTheSameBlock {
		fee.SDiv(fee.Mul(&fee, p.feeMultiplier), u1e9)
	}
	return fee
}

// getPoolBalances returns copies of the reserves of tokens.
func (p *PoolSimulator) getPoolBalances(tokens []string) ([]uint256.Int, error) {
	balances := make([]uint256.Int, len(tokens))
	for i, token := range tokens {
		idx := p.GetTokenIndex(token)
		if idx < 0 {
			return nil, ErrInvalidToken
		}
		balances[i] = p.Info.Reserves[idx]
	}
	return balances, nil
}

func (p *PoolSimulator) isLpToken(token string) bool {
	return token == p.Info.Address
}

func (p *PoolSimulator) getTokenWeight(token string) (*uint256.Int, error) {
	for i, tok := range p.Info.Tokens {
		if tok == token {
			return p.weights[i], nil
		}
	}
	return nil, ErrInvalidToken
}

func (p *PoolSimulator) getInvariant() (ret0, invariantMin, invariantMax uint256.Int, err error) {
	/*
		https://docs.velocore.xyz/technical-docs/pool-specifics/generalized-cpmm#calculating-unknown-dimensions-in-a-zero-fee-scenario

		So we have the following equation:
		D = [Pi(xi^wi)]^(1/sum(wi)) (i=1..n)
	*/

	balances := p.Info.Reserves
	var tmp, tmp2 uint256.Int
	if p.poolTokenNumber-lpTokenNumber == 2 && p.weights[1].Eq(p.weights[2]) {
		var prod uint256.Int
		prod.Mul(tmp.AddUint64(&balances[1], 1), tmp2.AddUint64(&balances[2], 1))
		invariantMin.Sqrt(&prod)
		invariantMax = invariantMin
		if tmp.Mul(&invariantMin, &invariantMin).Slt(&prod) {
			invariantMax.AddUint64(&invariantMin, 1)
		}
		return balances[0], invariantMin, invariantMax, nil
	}

	logInvariant := sd59x18.Zero
	for i := 1; i < len(p.weights); i++ {
		b, err := sd59x18.ConvertSD59x18(tmp.AddUint64(&balances[i], 1))
		if err != nil {
			return ret0, invariantMin, invariantMax, err
		}
		g, err := new(sd59x18.SD59x18).Log2(b)
		if err != nil {
			return ret0, invariantMin, invariantMax, err
		}

		w, err := sd59x18.ConvertSD59x18(p.weights[i])
		if err != nil {
			return ret0, invariantMin, invariantMax, err
		}

		logInvariant, err = sd59x18.NewExpr(g).Mul(w).Add(logInvariant).Result()
		if err != nil {
			return ret0, invariantMin, invariantMax, err
		}
	}

	sumW, err := sd59x18.ConvertSD59x18(p.sumWeight)
	if err != nil {
		return ret0, invariantMin, invariantMax, err
	}

	logInvariant, err = new(sd59x18.SD59x18).Div(logInvariant, sumW)
	if err != nil {
		return ret0, invariantMin, invariantMax, err
	}

	inv, err := new(sd59x18.SD59x18).Exp2(logInvariant)
	if err != nil {
		return ret0, invariantMin, invariantMax, err
	}

	invariantMin = *sd59x18.ConvertBI(inv)

	x, err := math.Common.CeilDiv(tmp.Mul(&invariantMin, tmp2.SetUint64(1e18+1e5)), number.Number_1e18)
	if err != nil {
		return ret0, invariantMin, invariantMax, err
	}
	invariantMax.AddUint64(x, 1)

	return ret0, invariantMin, invariantMax, nil
}

func powReciprocal(x1e18, n *uint256.Int) (lower, upper uint256.Int, err error) {
	if n.IsZero() || x1e18.Eq(big256.BONE) {
		return *big256.BONE, *big256.BONE, nil
	}

	if n.Eq(big256.U1) {
		return *x1e18, *x1e18, nil
	}

	var minusTwo, tmp uint256.Int
	minusTwo.SubUint64(big256.UMax, 1)

	if x1e18.IsZero() && (n.Eq(big256.UMax) || n.Eq(&minusTwo)) {
		return lower, upper, math.ErrDivideByZero
	}

	if n.Eq(big256.UMax) { // -1
		square1e18 := big256.TenPow(36)
		upper = *math.Common.CeilDivUnsafe(square1e18, x1e18)
		lower.SDiv(square1e18, x1e18)
		return lower, upper, nil
	}

	if n.Eq(big256.U2) {
		var x1e18Mul1e18 uint256.Int
		x1e18Mul1e18.Mul(x1e18, big256.BONE)
		lower.Sqrt(&x1e18Mul1e18)
		upper = lower
		if tmp.Mul(&lower, &lower).Slt(&x1e18Mul1e18) {
			upper.AddUint64(&lower, 1)
		}
		return lower, upper, nil
	}

	if n.Eq(&minusTwo) {
		var x1e18Mul1e18, s, ss uint256.Int
		x1e18Mul1e18.Mul(x1e18, big256.BONE)
		s.Sqrt(&x1e18Mul1e18)
		ss = s
		if tmp.Mul(&s, &s).Slt(&x1e18Mul1e18) {
			ss.AddUint64(&s, 1)
		}
		square1e18 := big256.TenPow(36)

		v, err := math.Common.CeilDiv(square1e18, &s)
		if err != nil {
			return lower, upper, err
		}
		lower.SDiv(square1e18, &ss)
		return lower, *v, nil
	}

	nSD59x18, err := sd59x18.ConvertSD59x18(n)
	if err != nil {
		return lower, upper, err
	}
	y, err := new(sd59x18.SD59x18).Div(sd59x18.SD(big256.BONE), nSD59x18)
	if err != nil {
		return lower, upper, err
	}
	z, err := new(sd59x18.SD59x18).Pow(sd59x18.SD(x1e18), y)
	if err != nil {
		return lower, upper, err
	}
	raw := sd59x18.IntoInt256(z)

	v, err := math.Common.CeilDiv(tmp.Mul(raw, uint256.NewInt(1e4)), number.Number_1e18)
	if err != nil {
		return lower, upper, err
	}
	var maxError uint256.Int
	maxError.AddUint64(v, 1)

	if !raw.Slt(&maxError) {
		lower.Sub(raw, &maxError)
	}
	upper.Add(raw, &maxError)
	return lower, upper, nil
}
