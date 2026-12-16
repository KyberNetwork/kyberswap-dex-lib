package machima

import (
	"strings"
	"time"

	"github.com/KyberNetwork/logger"
	"github.com/goccy/go-json"
	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	uniswapv3 "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/uniswap/v3"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/big256"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/valueobject"
)

// PoolSimulator wraps the UniV3 simulator and layers Machima's tax, pair-classification and
// anti-sniper rules on top.
//
// The embedded simulator is what makes the tick math available, but every method that the tax
// layer changes the result of MUST be overridden here — a promoted method silently bypasses tax.
// That currently means CalcAmtOut, CalcAmountIn, UpdateState, CloneState and GetMetaInfo.
type PoolSimulator struct {
	*uniswapv3.PoolSimulator

	buyTaxBps          uint16
	sellTaxBps         uint16
	hasTax             bool
	poolDeploymentTime uint64
	routerAddress      string

	// Global counter-asset set, lowercased once at construction.
	weth string
	usdc string
	xma  string

	// xmaSellSqrtPriceLimit is the launch-tick floor applied when XMA is sold. Zero means no floor.
	xmaSellSqrtPriceLimit uint256.Int
}

var (
	_ pool.IPoolSim   = (*PoolSimulator)(nil)
	_ pool.ICalcAmtIn = (*PoolSimulator)(nil)

	_ = pool.RegisterFactory1(DexType, NewPoolSimulator)
)

func NewPoolSimulator(entityPool entity.Pool, _ valueobject.ChainID) (*PoolSimulator, error) {
	var extra Extra
	if err := json.Unmarshal([]byte(entityPool.Extra), &extra); err != nil {
		return nil, err
	}

	var staticExtra StaticExtra
	if err := json.Unmarshal([]byte(entityPool.StaticExtra), &staticExtra); err != nil {
		return nil, err
	}

	if extra.BuyTaxBps >= bpsDenominator || extra.SellTaxBps >= bpsDenominator {
		return nil, ErrTaxTooHigh
	}

	// Decode the same Extra a second time into the UniV3 tick-math shape. Both views share the
	// JSON field names; uint256/int256 accept the plain numbers big.Int writes.
	var v3Extra uniswapv3.ExtraTickU256
	if err := json.Unmarshal([]byte(entityPool.Extra), &v3Extra); err != nil {
		return nil, err
	}

	v3Sim, err := uniswapv3.NewPoolSimulatorWithExtra(entityPool, &v3Extra, uniswapv3.SimulatorConfig{})
	if err != nil {
		return nil, err
	}

	// A Machima swap goes through the aggregator router rather than straight to the pool, so it
	// costs more than the bare UniV3 swap the embedded simulator would otherwise assume.
	v3Sim.Gas = defaultGas

	sim := &PoolSimulator{
		PoolSimulator:      v3Sim,
		buyTaxBps:          extra.BuyTaxBps,
		sellTaxBps:         extra.SellTaxBps,
		hasTax:             extra.HasTax,
		poolDeploymentTime: extra.PoolDeploymentTime,
		routerAddress:      staticExtra.RouterAddress,
		weth:               strings.ToLower(staticExtra.WETH),
		usdc:               strings.ToLower(staticExtra.USDC),
		xma:                strings.ToLower(staticExtra.XMA),
	}
	if extra.XmaSellSqrtPriceLimit != nil {
		if overflow := sim.xmaSellSqrtPriceLimit.SetFromBig(extra.XmaSellSqrtPriceLimit); overflow {
			return nil, ErrOverflow
		}
	}
	return sim, nil
}

// CalcAmtOut applies Machima's tax layer around the V3 swap:
//   - buy (counter asset -> token): tax is taken off the input, the remainder is swapped
//   - sell (token -> counter asset): the V3 output is swapped first, then tax is taken off it
func (p *PoolSimulator) CalcAmtOut(param pool.CalcAmtOutParams) (*pool.CalcAmtOutResult, error) {
	if p.isInAntiSniperWindow() {
		return nil, ErrAntiSniperActive
	}

	tokenIn, tokenOut := param.TokenAmountIn.Token, param.TokenOut
	isBuy, err := p.classifyPair(tokenIn, tokenOut)
	if err != nil {
		return nil, err
	}

	amountIn := param.TokenAmountIn.Amount
	var poolAmountIn uint256.Int
	poolAmountIn.Set(&amountIn)
	if isBuy {
		if err := deductBps(&poolAmountIn, p.taxBps(true)); err != nil {
			return nil, err
		}
	}
	if poolAmountIn.IsZero() {
		return nil, ErrZeroAmount
	}

	// The embedded receiver is spelled out on purpose: this must reach the wrapped V3 simulator.
	// A Machima override of CalcAmtOut would otherwise recurse.
	//nolint:staticcheck // QF1008: explicit embedded selector is intentional, see above
	res, err := p.PoolSimulator.CalcAmtOutWithPriceLimit(pool.CalcAmtOutParams{
		TokenAmountIn: pool.TokenAmt{Token: tokenIn, Amount: poolAmountIn},
		TokenOut:      tokenOut,
	}, p.sqrtPriceLimit(tokenIn, isBuy))
	if err != nil {
		return nil, err
	}

	v3SwapInfo, ok := res.SwapInfo.(uniswapv3.SwapInfo)
	if !ok {
		return nil, ErrUnexpectedSwapInfo
	}

	poolAmountOut := res.TokenAmountOut.Amount
	amountOut := poolAmountOut
	if !isBuy {
		if err := deductBps(&amountOut, p.taxBps(false)); err != nil {
			return nil, err
		}
	}
	if amountOut.IsZero() {
		return nil, ErrZeroAmount
	}

	// Buy tax is charged on the full amountIn, not just the portion the pool consumes, so a
	// partial fill refunds the leftover post-tax input as-is with no tax rebate. Verified against
	// MachimaAggregatorQuoter.quote(): taxAmount stays exactly buyTaxBps of amountIn even at sizes
	// far past the pool's liquidity, where the swap only partially fills.
	remaining := res.RemainingTokenAmountIn.Amount

	var poolAmountInUsed uint256.Int
	poolAmountInUsed.Sub(&poolAmountIn, &remaining)

	return &pool.CalcAmtOutResult{
		TokenAmountOut:         &pool.TokenAmt{Token: tokenOut, Amount: amountOut},
		RemainingTokenAmountIn: &pool.TokenAmt{Token: tokenIn, Amount: remaining},
		Gas:                    res.Gas,
		SwapInfo: SwapInfo{
			V3:            v3SwapInfo,
			PoolAmountIn:  poolAmountInUsed,
			PoolAmountOut: poolAmountOut,
		},
	}, nil
}

// CalcAmtIn inverts CalcAmtOut. It matters even though the pathfinder does not use exact-out:
// onchain-price-service's ApproxAmountIn prefers a simulator's own CalcAmtIn over its
// regula-falsi fallback, then re-checks the answer with CalcAmtOut and drops the pool when the
// two disagree. An untaxed CalcAmtIn would therefore delete Machima pools from the price graph.
func (p *PoolSimulator) CalcAmtIn(param pool.CalcAmtInParams) (*pool.CalcAmtInResult, error) {
	if p.isInAntiSniperWindow() {
		return nil, ErrAntiSniperActive
	}

	tokenIn, tokenOut := param.TokenIn, param.TokenAmountOut.Token
	isBuy, err := p.classifyPair(tokenIn, tokenOut)
	if err != nil {
		return nil, err
	}

	// Gross the requested output back up to what the pool has to produce before sell tax.
	poolAmountOut := param.TokenAmountOut.Amount
	if !isBuy {
		if err := grossUpBps(&poolAmountOut, p.taxBps(false)); err != nil {
			// More than 2^256 out: no pool holds it, so the V3 reserve check rejects it (as for the
			// legacy big.Int path) once the amount is saturated.
			poolAmountOut.SetAllOne()
		}
	}
	if poolAmountOut.IsZero() {
		return nil, ErrZeroAmount
	}

	//nolint:staticcheck // QF1008: explicit embedded selector is intentional, see CalcAmtOut
	res, err := p.PoolSimulator.CalcAmtInWithPriceLimit(pool.CalcAmtInParams{
		TokenIn:        tokenIn,
		TokenAmountOut: pool.TokenAmt{Token: tokenOut, Amount: poolAmountOut},
	}, p.sqrtPriceLimit(tokenIn, isBuy))
	if err != nil {
		return nil, err
	}

	v3SwapInfo, ok := res.SwapInfo.(uniswapv3.SwapInfo)
	if !ok {
		return nil, ErrUnexpectedSwapInfo
	}

	// Gross the pool-side input up to what the user has to send before buy tax.
	poolAmountIn := res.TokenAmountIn.Amount
	amountIn := poolAmountIn
	if isBuy {
		if err := grossUpBps(&amountIn, p.taxBps(true)); err != nil {
			return nil, err
		}
	}

	return &pool.CalcAmtInResult{
		TokenAmountIn: &pool.TokenAmt{Token: tokenIn, Amount: amountIn},
		Gas:           res.Gas,
		SwapInfo: SwapInfo{
			V3:            v3SwapInfo,
			PoolAmountIn:  poolAmountIn,
			PoolAmountOut: poolAmountOut,
		},
	}, nil
}

// UpdateState forwards the pool-side amounts, not the user-facing ones: tax never reaches the
// pool, so applying the taxed amounts to reserves would drift them on every update.
func (p *PoolSimulator) UpdateState(params pool.UpdateStateParams) {
	si, ok := params.SwapInfo.(SwapInfo)
	if !ok {
		logger.Warnf("failed to UpdateState for machima pool %s, wrong swapInfo type", p.GetAddress())
		return
	}

	p.PoolSimulator.UpdateState(pool.UpdateStateParams{
		TokenAmountIn:  pool.TokenAmt{Token: params.TokenAmountIn.Token, Amount: si.PoolAmountIn},
		TokenAmountOut: pool.TokenAmt{Token: params.TokenAmountOut.Token, Amount: si.PoolAmountOut},
		SwapInfo:       si.V3,
	})
}

func (p *PoolSimulator) CloneState() pool.IPoolSim {
	cloned := *p
	cloned.PoolSimulator = p.PoolSimulator.CloneState().(*uniswapv3.PoolSimulator)
	return &cloned
}

func (p *PoolSimulator) GetMetaInfo(_ string, _ string) any {
	return PoolMeta{
		MetaInfo:             pool.MetaInfo{ApprovalAddress: p.routerAddress, BlockNumber: p.Info.BlockNumber},
		TicksBasedStateBlock: p.StateBlockMeta(),
	}
}

// GetApprovalAddress returns the aggregator router, which is what the executor approves before
// calling IMachima(router).swap.
func (p *PoolSimulator) GetApprovalAddress(_ string, _ string) string {
	return p.routerAddress
}

// sqrtPriceLimit returns the launch-tick floor the swap adapter pins for XMA sells. Every other
// direction swaps without a limit.
//
// The adapter exposes one global floor while sqrtPriceX96 is pool-specific, so this is only sound
// because the floor can only ever reach one pool: it applies to sells of XMA, and a sell means XMA
// is the traded token, which it only is in the XMA/WETH pool. Everywhere else XMA is a counter
// asset, so sending XMA in classifies as a buy and takes the unlimited branch.
func (p *PoolSimulator) sqrtPriceLimit(tokenIn string, isBuy bool) uint256.Int {
	if isBuy || tokenIn != p.xma {
		return uint256.Int{}
	}
	return p.xmaSellSqrtPriceLimit
}

func (p *PoolSimulator) taxBps(isBuy bool) uint16 {
	if !p.hasTax {
		return 0
	}
	if isBuy {
		return p.buyTaxBps
	}
	return p.sellTaxBps
}

func (p *PoolSimulator) isInAntiSniperWindow() bool {
	if p.poolDeploymentTime == 0 {
		return false
	}
	return uint64(time.Now().Unix()) < p.poolDeploymentTime+AntiSniperWindowSeconds
}

// classifyPair mirrors the router's _classifyPair. Exactly one side must be the traded token; XMA
// is special because it is both a counter asset for other tokens and the traded token of its own
// XMA/WETH pool.
func (p *PoolSimulator) classifyPair(tokenIn, tokenOut string) (isBuy bool, err error) {
	inIsCounter, outIsCounter := p.isCounterAsset(tokenIn), p.isCounterAsset(tokenOut)

	switch {
	case inIsCounter && !outIsCounter:
		return true, nil
	case !inIsCounter && outIsCounter:
		return false, nil
	case inIsCounter && outIsCounter:
		// Both sides are counter assets: only valid when exactly one of them is XMA, which is
		// then the traded token.
		if tokenIn == p.xma && tokenOut != p.xma {
			return false, nil // selling XMA
		}
		if tokenOut == p.xma && tokenIn != p.xma {
			return true, nil // buying XMA
		}
	}
	return false, ErrInvalidPair
}

func (p *PoolSimulator) isCounterAsset(token string) bool {
	return token == p.weth || token == p.usdc || token == p.xma
}

// deductBps sets amount to amount - floor(amount*bps/10000). A product past 256 bits reverts on chain,
// so it is an overflow error here.
func deductBps(amount *uint256.Int, bps uint16) error {
	if bps == 0 {
		return nil
	}
	var tax uint256.Int
	var bpsU uint256.Int
	bpsU.SetUint64(uint64(bps))
	if _, overflow := tax.MulOverflow(amount, &bpsU); overflow {
		return ErrOverflow
	}
	tax.Div(&tax, big256.UBasisPoint)
	amount.Sub(amount, &tax)
	return nil
}

// grossUpBps sets amount to ceil(amount*10000/(10000-bps)), the inverse of deductBps, rounded up so the grossed-up
// amount always clears the target after the contract's flooring tax. A result past 256 bits is an overflow error.
func grossUpBps(amount *uint256.Int, bps uint16) error {
	if bps == 0 {
		return nil
	}
	var den, rem uint256.Int
	den.SetUint64(bpsDenominator - uint64(bps))
	rem.MulMod(amount, big256.UBasisPoint, &den)
	if _, overflow := amount.MulDivOverflow(amount, big256.UBasisPoint, &den); overflow {
		return ErrOverflow
	}
	if !rem.IsZero() {
		if _, overflow := amount.AddOverflow(amount, big256.U1); overflow {
			return ErrOverflow
		}
	}
	return nil
}
