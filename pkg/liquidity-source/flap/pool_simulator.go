package flap

import (
	"github.com/goccy/go-json"
	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/valueobject"
)

var (
	_                             = pool.RegisterFactory0(DexType, NewPoolSimulator)
	_ pool.ICalcAmtIn             = (*PoolSimulator)(nil)
	_ pool.IPoolSupportNativeSwap = (*PoolSimulator)(nil)
)

// PoolSimulator simulates a single flap.sh bonding-curve token against Portal's LibCurve math.
// Tokens[0] is always the quote token, Tokens[1] the launched (base) token, matching the list updater.
//
// Two deductions apply, both cross-checked live on-chain and against PortalTradeV2's decompiled
// bytecode (source unverified; confirmed via dedaub decompilation of
// 0x153470d98e538d9e2761b3add795f908517aae48, the address resolved from the Portal implementation's
// own deployment calldata, not guessed):
//   - Portal's own protocol fee (getFeeRate: buyFeeBps/sellFeeBps, observed 100/100 = 1%/1%).
//   - The launched token's own transfer tax (getTokenV8: buyTaxRate/sellTaxRate), but only when
//     Portal.enableTaxOnBondingCurve() is true (observed true on-chain) - a global switch.
//
// Per the decompiled quote function, the two are combined into a single bps figure
// (10000 - (taxBps + feeBps)) and applied as one mulDiv - not as two sequential deductions - taken off
// the input for buys and off the output for sells (buySideDeductionBps/sellSideDeductionBps).
type PoolSimulator struct {
	pool.Sim

	status   TokenStatus
	nftGated bool
	curve    Curve

	circulatingSupply *uint256.Int
	dexSupplyThresh   *uint256.Int

	buyFeeBps  uint64
	sellFeeBps uint64

	buyTaxBps                uint64
	sellTaxBps               uint64
	taxOnBondingCurveEnabled bool

	quoteDecimals uint8
	baseDecimals  uint8

	portalAddress string
	hasNative     bool
}

func NewPoolSimulator(entityPool entity.Pool) (*PoolSimulator, error) {
	var extra Extra
	if err := json.Unmarshal([]byte(entityPool.Extra), &extra); err != nil {
		return nil, err
	}
	var staticExtra StaticExtra
	if err := json.Unmarshal([]byte(entityPool.StaticExtra), &staticExtra); err != nil {
		return nil, err
	}
	if extra.BuyFeeBps >= bpsDenominator || extra.SellFeeBps >= bpsDenominator ||
		extra.BuyTaxBps >= bpsDenominator || extra.SellTaxBps >= bpsDenominator ||
		extra.BuyFeeBps+extra.BuyTaxBps >= bpsDenominator || extra.SellFeeBps+extra.SellTaxBps >= bpsDenominator {
		return nil, ErrInvalidFeeBps
	}

	quoteDecimals, baseDecimals := uint8(0), uint8(0)
	if len(entityPool.Tokens) > 0 {
		quoteDecimals = entityPool.Tokens[0].Decimals
	}
	if len(entityPool.Tokens) > 1 {
		baseDecimals = entityPool.Tokens[1].Decimals
	}

	sim, err := pool.SimFromEntity(entityPool)
	if err != nil {
		return nil, err
	}
	// one reserve per token; a missing one is zero
	reserves := make([]uint256.Int, len(sim.Info.Tokens))
	copy(reserves, sim.Info.Reserves)
	sim.Info.Reserves = reserves

	return &PoolSimulator{
		Sim:                      sim,
		status:                   extra.Status,
		nftGated:                 extra.NFTGated,
		curve:                    extra.Curve,
		circulatingSupply:        extra.CirculatingSupply,
		dexSupplyThresh:          extra.DexSupplyThresh,
		buyFeeBps:                extra.BuyFeeBps,
		sellFeeBps:               extra.SellFeeBps,
		buyTaxBps:                extra.BuyTaxBps,
		sellTaxBps:               extra.SellTaxBps,
		taxOnBondingCurveEnabled: extra.TaxOnBondingCurveEnabled,
		quoteDecimals:            quoteDecimals,
		baseDecimals:             baseDecimals,
		portalAddress:            staticExtra.PortalAddress,
		hasNative:                staticExtra.HasNative,
	}, nil
}

// buySideDeductionBps/sellSideDeductionBps return the single *combined* protocol-fee + token-tax bps
// for each direction, confirmed against PortalTradeV2's decompiled bytecode: the facet fetches both
// rates via one helper (taxRate, protocolFeeRate) and combines them as `10000 - (taxBps + feeBps)`
// before a single mulDiv - not two sequential deductions. Token tax is 0 unless
// taxOnBondingCurveEnabled.
func (s *PoolSimulator) buySideDeductionBps() uint64 {
	if s.taxOnBondingCurveEnabled {
		return s.buyFeeBps + s.buyTaxBps
	}
	return s.buyFeeBps
}

func (s *PoolSimulator) sellSideDeductionBps() uint64 {
	if s.taxOnBondingCurveEnabled {
		return s.sellFeeBps + s.sellTaxBps
	}
	return s.sellFeeBps
}

func (s *PoolSimulator) CalcAmtOut(params pool.CalcAmtOutParams) (*pool.CalcAmtOutResult, error) {
	if s.status != TokenStatusTradable {
		return nil, ErrPoolNotTradable
	}
	if s.nftGated {
		return nil, ErrNFTGated
	}

	amountIn := &params.TokenAmountIn.Amount

	isBuy := params.TokenAmountIn.Token == s.Info.Tokens[0]

	if isBuy {
		return s.calcBuy(amountIn)
	}
	return s.calcSell(amountIn)
}

// calcBuy: tokenIn is the quote token, tokenOut is the base token.
func (s *PoolSimulator) calcBuy(amountIn *uint256.Int) (*pool.CalcAmtOutResult, error) {
	deductionBps := s.buySideDeductionBps()
	amountInAfterFee := applyFeeDown(amountIn, deductionBps)

	currentReserve, err := estimateReserveV2(s.curve, s.circulatingSupply, s.quoteDecimals)
	if err != nil {
		return nil, err
	}

	newReserve := new(uint256.Int).Add(currentReserve, amountInAfterFee)
	newSupply, err := estimateSupplyV2(s.curve, newReserve, s.quoteDecimals)
	if err != nil {
		return nil, err
	}

	var remainingAmountIn *uint256.Int
	if newSupply.Gt(s.dexSupplyThresh) {
		newSupply = s.dexSupplyThresh

		cappedReserve, err := estimateReserveV2(s.curve, s.dexSupplyThresh, s.quoteDecimals)
		if err != nil {
			return nil, err
		}
		if cappedReserve.Lt(currentReserve) {
			return nil, ErrCurveUnderflow
		}
		usedAfterFee := new(uint256.Int).Sub(cappedReserve, currentReserve) // cappedReserve >= currentReserve, checked above

		// Back out the pre-fee amount that was actually consumed, rounding up so the fee/tax-adjusted
		// portion still clears usedAfterFee after the contract re-applies the same flooring.
		usedAmountIn := growForFeeUp(usedAfterFee, deductionBps)
		if usedAmountIn.Gt(amountIn) {
			usedAmountIn = amountIn
		}
		remainingAmountIn = new(uint256.Int).Sub(amountIn, usedAmountIn) // usedAmountIn is capped at amountIn
	}

	if newSupply.Lt(s.circulatingSupply) {
		return nil, ErrCurveUnderflow
	}
	tokensOut := new(uint256.Int).Sub(newSupply, s.circulatingSupply) // newSupply >= circulatingSupply, checked above
	if tokensOut.IsZero() {
		return nil, ErrZeroAmountOut
	}

	result := &pool.CalcAmtOutResult{
		TokenAmountOut: &pool.TokenAmt{Token: s.Info.Tokens[1], Amount: *tokensOut},
		Gas:            buyGas,
		SwapInfo:       SwapInfo{NewCirculatingSupply: newSupply, NewStatus: s.newStatusAfterBuy(newSupply)},
	}
	if remainingAmountIn != nil && !remainingAmountIn.IsZero() {
		result.RemainingTokenAmountIn = &pool.TokenAmt{Token: s.Info.Tokens[0], Amount: *remainingAmountIn}
	}

	return result, nil
}

// calcSell: tokenIn is the base token, tokenOut is the quote token.
func (s *PoolSimulator) calcSell(amountIn *uint256.Int) (*pool.CalcAmtOutResult, error) {
	if amountIn.Gt(s.circulatingSupply) {
		return nil, ErrInsufficientSupply
	}
	newSupply := new(uint256.Int).Sub(s.circulatingSupply, amountIn) // amountIn <= circulatingSupply

	currentReserve, err := estimateReserveV2(s.curve, s.circulatingSupply, s.quoteDecimals)
	if err != nil {
		return nil, err
	}
	newReserveRequired, err := estimateReserveV2(s.curve, newSupply, s.quoteDecimals)
	if err != nil {
		return nil, err
	}
	if newReserveRequired.Gt(currentReserve) {
		return nil, ErrCurveUnderflow
	}
	grossOut := new(uint256.Int).Sub(currentReserve, newReserveRequired) // newReserveRequired <= currentReserve

	// Sell deducts the protocol fee and token tax as two independently-floored amounts (verified
	// bit-for-bit against Portal.quoteExactInput), unlike buy's single combined-bps deduction.
	protocolFeeAmount := floorFeeAmount(grossOut, s.sellFeeBps)
	taxAmount := new(uint256.Int)
	if s.taxOnBondingCurveEnabled {
		taxAmount = floorFeeAmount(grossOut, s.sellTaxBps)
	}
	amountOut := new(uint256.Int).Sub(grossOut, protocolFeeAmount) // protocolFee is a fraction of grossOut
	amountOut.Sub(amountOut, taxAmount)                            // sellFeeBps+sellTaxBps < 100%, checked at construction
	if amountOut.IsZero() {
		return nil, ErrZeroAmountOut
	}

	return &pool.CalcAmtOutResult{
		TokenAmountOut: &pool.TokenAmt{Token: s.Info.Tokens[0], Amount: *amountOut},
		Gas:            sellGas,
		SwapInfo:       SwapInfo{NewCirculatingSupply: newSupply, NewStatus: s.status},
	}, nil
}

// CalcAmtIn is the exact inverse of CalcAmtOut, gross-up rounded so it clears the requested
// TokenAmountOut after the same flooring CalcAmtOut applies. Backed by a small corrective loop
// (bounded, integer rounding rarely needs more than one correction) so
// CalcAmtOut(CalcAmtIn(x).TokenAmountIn) >= x always holds.
func (s *PoolSimulator) CalcAmtIn(params pool.CalcAmtInParams) (*pool.CalcAmtInResult, error) {
	if s.status != TokenStatusTradable {
		return nil, ErrPoolNotTradable
	}
	if s.nftGated {
		return nil, ErrNFTGated
	}

	amountOut := &params.TokenAmountOut.Amount
	if amountOut.IsZero() {
		return nil, ErrZeroAmountOut
	}

	isBuy := params.TokenIn == s.Info.Tokens[0]

	var (
		amountIn *uint256.Int
		err      error
	)
	if isBuy {
		amountIn, err = s.calcAmountInForBuy(amountOut)
	} else {
		amountIn, err = s.calcAmountInForSell(amountOut)
	}
	if err != nil {
		return nil, err
	}

	// Corrective loop: CalcAmtOut floors at several points (fee/tax, LibCurve's own rounding), so
	// the direct inversion can occasionally undershoot by a wei-scale amount. Re-run the forward
	// direction and nudge amountIn up until it clears the target, bounded to avoid any pathological loop.
	const maxCorrections = 5
	for range maxCorrections {
		out, err := s.CalcAmtOut(pool.CalcAmtOutParams{
			TokenAmountIn: pool.TokenAmt{Token: params.TokenIn, Amount: *amountIn},
			TokenOut:      params.TokenAmountOut.Token,
		})
		if err == nil && !out.TokenAmountOut.Amount.Lt(amountOut) {
			return &pool.CalcAmtInResult{
				TokenAmountIn: &pool.TokenAmt{Token: params.TokenIn, Amount: *amountIn},
				Gas:           out.Gas,
				SwapInfo:      out.SwapInfo,
			}, nil
		}
		amountIn = new(uint256.Int).AddUint64(amountIn, 1)
	}

	return nil, ErrZeroAmountOut
}

func (s *PoolSimulator) calcAmountInForBuy(tokensOut *uint256.Int) (*uint256.Int, error) {
	newSupply := new(uint256.Int).Add(s.circulatingSupply, tokensOut)
	if newSupply.Gt(s.dexSupplyThresh) {
		return nil, ErrSupplyExceedsTotalSupply
	}

	currentReserve, err := estimateReserveV2(s.curve, s.circulatingSupply, s.quoteDecimals)
	if err != nil {
		return nil, err
	}
	requiredReserve, err := estimateReserveV2(s.curve, newSupply, s.quoteDecimals)
	if err != nil {
		return nil, err
	}
	if requiredReserve.Lt(currentReserve) {
		return nil, ErrCurveUnderflow
	}
	netAmountIn := new(uint256.Int).Sub(requiredReserve, currentReserve) // requiredReserve >= currentReserve, checked above

	return growForFeeUp(netAmountIn, s.buySideDeductionBps()), nil
}

func (s *PoolSimulator) calcAmountInForSell(quoteAmountOut *uint256.Int) (*uint256.Int, error) {
	grossOut := growForFeeUp(quoteAmountOut, s.sellSideDeductionBps())

	currentReserve, err := estimateReserveV2(s.curve, s.circulatingSupply, s.quoteDecimals)
	if err != nil {
		return nil, err
	}
	if grossOut.Gt(currentReserve) {
		return nil, ErrCurveUnderflow
	}
	requiredReserve := new(uint256.Int).Sub(currentReserve, grossOut) // grossOut <= currentReserve, checked above

	newSupply, err := estimateSupplyV2(s.curve, requiredReserve, s.quoteDecimals)
	if err != nil {
		return nil, err
	}
	if newSupply.Gt(s.circulatingSupply) {
		return nil, ErrCurveUnderflow
	}
	return new(uint256.Int).Sub(s.circulatingSupply, newSupply), nil // newSupply <= circulatingSupply, checked above
}

// newStatusAfterBuy reports TokenStatusDEX once a buy fills the curve up to dexSupplyThresh. This
// mirrors the graduation trigger described in the docs (circulatingSupply reaching dexSupplyThresh);
// the exact on-chain post-graduation bookkeeping (pair creation, etc.) isn't modeled since routing
// only needs to know the pool stops being tradable through the curve from that point on.
func (s *PoolSimulator) newStatusAfterBuy(newSupply *uint256.Int) TokenStatus {
	if newSupply.Eq(s.dexSupplyThresh) {
		return TokenStatusDEX
	}
	return s.status
}

func (s *PoolSimulator) UpdateState(params pool.UpdateStateParams) {
	swapInfo, ok := params.SwapInfo.(SwapInfo)
	if !ok {
		return
	}
	s.circulatingSupply = swapInfo.NewCirculatingSupply
	s.status = swapInfo.NewStatus
}

func (s *PoolSimulator) CloneState() pool.IPoolSim {
	cloned := *s
	if s.circulatingSupply != nil { // unset off the curve
		cloned.circulatingSupply = new(uint256.Int).Set(s.circulatingSupply)
	}
	return &cloned
}

func (s *PoolSimulator) GetMetaInfo(_, _ string) any {
	return PoolMeta{
		ApprovalAddress: s.portalAddress,
		HasNative:       s.hasNative,
		BlockNumber:     s.Info.BlockNumber,
	}
}

func (s *PoolSimulator) GetApprovalAddress(_, _ string) string {
	return s.portalAddress
}

// Portal's swapExactInput/swapExactOutput accept native BNB directly (inputToken/outputToken =
// address(0), value = amountIn) - it wraps/unwraps internally, so the executor must pass native
// straight through rather than a router-inserted wrap/unwrap edge. But this only holds for tokens
// actually launched against native (board API's QuoteToken == zero address, see
// pool_list_updater.go) - tokens explicitly launched against wrapped-native as an ERC20 quote don't
// get the same address(0) fast path on Portal, so gate on the per-pool hasNative flag, not just on
// tokens[0] being the wrapped-native address.
func (s *PoolSimulator) SwapReceiveNativeIn(tokenIn, _ string, chainId valueobject.ChainID) bool {
	return s.hasNative && valueobject.IsWrappedNative(tokenIn, chainId)
}

func (s *PoolSimulator) SwapReturnNativeOut(_, tokenOut string, chainId valueobject.ChainID) bool {
	return s.hasNative && valueobject.IsWrappedNative(tokenOut, chainId)
}
