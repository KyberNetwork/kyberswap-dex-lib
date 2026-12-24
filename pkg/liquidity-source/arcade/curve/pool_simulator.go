package curve

import (
	"time"

	"github.com/goccy/go-json"
	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/big256"
)

// NowFn is a var so tests can pin the anti-sniper decay clock.
var NowFn = func() int64 { return time.Now().Unix() }

// PoolSimulator ports ArcadeHook.buy / sell on a PUMP launch still on its bonding
// curve (ArcadeV4Curve math, the 1% curve fee, the decaying anti-sniper token
// haircut on buys, and the graduation cap with its partial fill).
//
// Token order: Tokens[0] is USDC, Tokens[1] is the launch token. indexIn == 0 is a
// buy, indexIn == 1 a sell.
type PoolSimulator struct {
	pool.Sim

	hook  string
	extra Extra
}

var _ = pool.RegisterFactory0(DexType, NewPoolSimulator)

func NewPoolSimulator(ep entity.Pool) (*PoolSimulator, error) {
	var extra Extra
	if err := json.Unmarshal([]byte(ep.Extra), &extra); err != nil {
		return nil, err
	}
	var staticExtra StaticExtra
	if err := json.Unmarshal([]byte(ep.StaticExtra), &staticExtra); err != nil {
		return nil, err
	}
	if extra.TokensSold == nil {
		extra.TokensSold = new(uint256.Int)
	}
	if extra.RealUsdcReserve == nil {
		extra.RealUsdcReserve = new(uint256.Int)
	}

	sim, err := pool.SimFromEntity(ep)
	if err != nil {
		return nil, err
	}

	return &PoolSimulator{
		Sim:   sim,
		hook:  staticExtra.Hook,
		extra: extra,
	}, nil
}

func (s *PoolSimulator) tradable() error {
	switch {
	case !s.extra.Tracked:
		return ErrNotTracked
	case s.extra.Paused:
		return ErrPaused
	case s.extra.Mode != modePump || s.extra.Status != statusCurving:
		// Direct launches and graduated / graduating curves trade on the V4 pool.
		return ErrNotCurving
	}
	return nil
}

func (s *PoolSimulator) CalcAmtOut(params pool.CalcAmtOutParams) (*pool.CalcAmtOutResult, error) {
	indexIn, indexOut := s.GetTokenIndex(params.TokenAmountIn.Token), s.GetTokenIndex(params.TokenOut)
	if indexIn < 0 || indexOut < 0 || indexIn == indexOut {
		return nil, ErrInvalidToken
	}
	amountIn := &params.TokenAmountIn.Amount
	if amountIn.IsZero() {
		return nil, ErrZeroAmount
	}
	if err := s.tradable(); err != nil {
		return nil, err
	}
	if indexIn == 0 {
		return s.buy(amountIn, params.TokenOut)
	}
	return s.sell(amountIn, params.TokenOut)
}

// buy mirrors ArcadeHook._doCurveBuy with applyTax = true (the public entrypoint).
func (s *PoolSimulator) buy(amountIn *uint256.Int, tokenOut string) (*pool.CalcAmtOutResult, error) {
	r := SimulateBuy(s.extra.TokensSold, s.extra.RealUsdcReserve, amountIn)
	if r.TokensOut.IsZero() {
		return nil, ErrZeroOutput
	}

	netTokensOut := r.TokensOut
	if bps := s.extra.CurrentSnipeBps(NowFn()); bps > 0 {
		tax := big256.MulDivDown(new(uint256.Int), r.TokensOut, uint256.NewInt(bps), uint256.NewInt(basisPoints))
		netTokensOut = new(uint256.Int).Sub(r.TokensOut, tax) // tax is bps/10000 of TokensOut, bps <= 10000
	}

	newTokensSold := new(uint256.Int).Add(s.extra.TokensSold, r.TokensOut)
	newReal := new(uint256.Int).Add(s.extra.RealUsdcReserve, r.ActualGross)
	newReal.Sub(newReal, r.Fee) // Fee <= ActualGross, just added
	graduates := newTokensSold.Cmp(curveSupply) >= 0

	gas := int64(buyGas)
	if graduates {
		gas = graduatingBuyGas
	}

	result := &pool.CalcAmtOutResult{
		TokenAmountOut: &pool.TokenAmt{Token: tokenOut, Amount: *netTokensOut},
		Gas:            gas,
		SwapInfo: &SwapInfo{
			IsBuy:              true,
			Hook:               s.hook,
			Token:              s.Info.Tokens[1],
			AmountIn:           r.ActualGross,
			NewTokensSold:      newTokensSold,
			NewRealUsdcReserve: newReal,
			Graduates:          graduates,
		},
	}
	if !r.Refund.IsZero() {
		result.RemainingTokenAmountIn = &pool.TokenAmt{Token: s.Info.Tokens[0], Amount: *r.Refund}
	}
	return result, nil
}

// sell mirrors ArcadeHook.sell.
func (s *PoolSimulator) sell(tokensIn *uint256.Int, tokenOut string) (*pool.CalcAmtOutResult, error) {
	// The hook subtracts tokensIn from tokensSold with checked arithmetic, so a sell
	// larger than the curve's issuance reverts even though simulateSell clips it.
	if tokensIn.Cmp(s.extra.TokensSold) > 0 {
		return nil, ErrSellExceedsSold
	}
	r := SimulateSell(s.extra.TokensSold, s.extra.RealUsdcReserve, tokensIn)
	if r.UsdcOut.IsZero() {
		return nil, ErrZeroOutput
	}

	return &pool.CalcAmtOutResult{
		TokenAmountOut: &pool.TokenAmt{Token: tokenOut, Amount: *r.UsdcOut},
		Gas:            sellGas,
		SwapInfo: &SwapInfo{
			IsBuy:              false,
			Hook:               s.hook,
			Token:              s.Info.Tokens[1],
			AmountIn:           tokensIn.Clone(),
			NewTokensSold:      new(uint256.Int).Sub(s.extra.TokensSold, tokensIn),        // tokensIn <= TokensSold, checked above
			NewRealUsdcReserve: new(uint256.Int).Sub(s.extra.RealUsdcReserve, r.GrossOut), // GrossOut is capped at it
		},
	}, nil
}

func (s *PoolSimulator) UpdateState(params pool.UpdateStateParams) {
	info, ok := params.SwapInfo.(*SwapInfo)
	if !ok || info == nil || info.NewTokensSold == nil {
		return
	}
	s.extra.TokensSold = info.NewTokensSold
	s.extra.RealUsdcReserve = info.NewRealUsdcReserve
	if info.Graduates {
		// The graduating buy moves the launch to its V4 pool in the same transaction.
		s.extra.Status = statusGraduated
	}
}

func (s *PoolSimulator) CloneState() pool.IPoolSim {
	cloned := *s
	cloned.extra.TokensSold = new(uint256.Int).Set(s.extra.TokensSold)
	cloned.extra.RealUsdcReserve = new(uint256.Int).Set(s.extra.RealUsdcReserve)
	return &cloned
}

// GetApprovalAddress: the hook pulls both legs itself with transferFrom.
func (s *PoolSimulator) GetApprovalAddress(_, _ string) string {
	return s.hook
}

func (s *PoolSimulator) GetMetaInfo(_, tokenOut string) any {
	return MetaInfo{
		ApprovalAddress: s.hook,
		IsBuy:           s.GetTokenIndex(tokenOut) == 1,
		BlockNumber:     s.Info.BlockNumber,
	}
}
