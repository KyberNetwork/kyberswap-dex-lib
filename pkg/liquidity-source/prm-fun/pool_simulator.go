package prmfun

import (
	"slices"
	"strings"

	"github.com/ethereum/go-ethereum/common"
	"github.com/goccy/go-json"
	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/big256"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/valueobject"
)

// Token index convention: 0 = pair token (wrapped native for ETH), 1 = meme.
// All three pair types share curve math. Graduated pools belong to the v4 source.
const (
	indexDesk = 0
	indexMeme = 1
)

type PoolSimulator struct {
	pool.Sim

	routerAddress  string
	curveAddress   string
	graduationDesk *uint256.Int
	isNativeQuote  bool

	phase       uint8
	virtualMeme *uint256.Int
	virtualDesk *uint256.Int
	memeSold    *uint256.Int
	deskRaised  *uint256.Int
}

var (
	_                             = pool.RegisterFactory0(DexType, NewPoolSimulator)
	_ pool.IPoolSupportNativeSwap = (*PoolSimulator)(nil)
)

func NewPoolSimulator(ep entity.Pool) (*PoolSimulator, error) {
	var extra Extra
	if err := json.Unmarshal([]byte(ep.Extra), &extra); err != nil {
		return nil, err
	}

	// Persisted rows from the released ETH-only source have no nQ field.
	// New ERC-20 rows always explicitly serialize false.
	staticExtra := StaticExtra{IsNativeQuote: true}
	if err := json.Unmarshal([]byte(ep.StaticExtra), &staticExtra); err != nil {
		return nil, err
	}

	graduationDesk, err := uint256.FromDecimal(staticExtra.GraduationDesk)
	if err != nil {
		return nil, err
	}

	if len(ep.Tokens) != 2 || len(ep.Reserves) != 2 || ep.Tokens[0] == nil || ep.Tokens[1] == nil ||
		!common.IsHexAddress(ep.Tokens[0].Address) || !common.IsHexAddress(ep.Tokens[1].Address) ||
		common.HexToAddress(ep.Tokens[0].Address) == (common.Address{}) || common.HexToAddress(ep.Tokens[1].Address) == (common.Address{}) ||
		strings.EqualFold(ep.Tokens[0].Address, ep.Tokens[1].Address) ||
		!strings.EqualFold(ep.Tokens[1].Address, staticExtra.MemeToken) ||
		!common.IsHexAddress(staticExtra.RouterAddress) || common.HexToAddress(staticExtra.RouterAddress) == (common.Address{}) ||
		!common.IsHexAddress(staticExtra.CurveAddress) || common.HexToAddress(staticExtra.CurveAddress) == (common.Address{}) ||
		!strings.EqualFold(ep.Address, staticExtra.CurveAddress) || !validState(extra, graduationDesk) {
		return nil, ErrInvalidState
	}
	for _, value := range ep.Reserves {
		if _, err := uint256.FromDecimal(value); err != nil {
			return nil, ErrInvalidState
		}
	}
	sim, err := pool.SimFromEntity(ep)
	if err != nil {
		return nil, err
	}

	return &PoolSimulator{
		Sim:            sim,
		routerAddress:  staticExtra.RouterAddress,
		curveAddress:   staticExtra.CurveAddress,
		graduationDesk: graduationDesk,
		isNativeQuote:  staticExtra.IsNativeQuote,
		phase:          extra.Phase,
		virtualMeme:    extra.VirtualMeme,
		virtualDesk:    extra.VirtualDesk,
		memeSold:       extra.MemeSold,
		deskRaised:     extra.DeskRaised,
	}, nil
}

func (s *PoolSimulator) CalcAmtOut(params pool.CalcAmtOutParams) (*pool.CalcAmtOutResult, error) {
	tokenAmountIn, tokenOut := params.TokenAmountIn, params.TokenOut

	indexIn, indexOut := s.GetTokenIndex(tokenAmountIn.Token), s.GetTokenIndex(tokenOut)
	if indexIn < 0 || indexOut < 0 || indexIn == indexOut {
		return nil, ErrInvalidToken
	}

	if s.phase != PhaseTrading {
		return nil, ErrPoolNotTrading
	}

	amountIn := &tokenAmountIn.Amount
	if amountIn.IsZero() {
		return nil, ErrZeroAmount
	}

	isBuy := indexIn == indexDesk

	if isBuy {
		return s.calcBuy(tokenOut, amountIn)
	}
	return s.calcSell(tokenOut, amountIn)
}

func (s *PoolSimulator) calcBuy(tokenOut string, deskIn *uint256.Int) (*pool.CalcAmtOutResult, error) {
	// Required to avoid an underflow in math.go's room := graduationDesk - deskRaised; a
	// sold-out pool (memeSold == saleSupply) is caught below via result.MemeOut.IsZero().
	if s.deskRaised.Cmp(s.graduationDesk) >= 0 {
		return nil, ErrPoolNotTrading
	}

	// Solidity checks virtualDesk + accepted net input for overflow. This also
	// bounds the quote denominator before the pure math helpers run.
	feeOnAll := big256.MulDivUp(new(uint256.Int), deskIn, uFeeBps, uBps)
	net := new(uint256.Int).Sub(deskIn, feeOnAll)                // fee is ceil of a fraction below 1
	room := new(uint256.Int).Sub(s.graduationDesk, s.deskRaised) // deskRaised < graduationDesk, checked above
	if net.Gt(room) {
		net.Set(room)
	}
	var nextDesk uint256.Int
	if _, overflow := nextDesk.AddOverflow(s.virtualDesk, net); overflow {
		return nil, ErrOverflow
	}
	result := QuoteBuy(deskIn, s.virtualMeme, s.virtualDesk, s.memeSold, s.deskRaised, s.graduationDesk, uSaleSupply)
	if result.MemeOut.IsZero() || result.DeskUsed.IsZero() {
		return nil, ErrInvalidAmount
	}

	var remainingIn *pool.TokenAmt
	if deskIn.Gt(result.DeskUsed) {
		remainingIn = &pool.TokenAmt{
			Token:  s.Info.Tokens[indexDesk],
			Amount: *new(uint256.Int).Sub(deskIn, result.DeskUsed), // deskIn > DeskUsed, checked above
		}
	}

	next := s.stateCopy()
	net.Sub(result.DeskUsed, result.Fee) // Fee is the part of DeskUsed above net
	next.DeskRaised.Add(next.DeskRaised, net)
	next.VirtualDesk.Set(&nextDesk)
	next.VirtualMeme.Sub(next.VirtualMeme, result.MemeOut) // MemeOut <= remaining supply, below VirtualMeme
	next.MemeSold.Add(next.MemeSold, result.MemeOut)
	gas := int64(buyGas)
	if next.DeskRaised.Eq(s.graduationDesk) {
		next.Phase = PhaseGraduated
		gas += graduationGas
	}
	return &pool.CalcAmtOutResult{
		TokenAmountOut:         &pool.TokenAmt{Token: tokenOut, Amount: *result.MemeOut},
		RemainingTokenAmountIn: remainingIn,
		Gas:                    gas,
		SwapInfo: &SwapInfo{
			IsBuy: true, CurveAddress: s.curveAddress, IsNativeQuote: s.isNativeQuote, NewState: next,
		},
	}, nil
}

func (s *PoolSimulator) calcSell(tokenOut string, memeIn *uint256.Int) (*pool.CalcAmtOutResult, error) {
	if memeIn.Gt(s.memeSold) {
		return nil, ErrInsufficientLiquidity
	}

	var nextMeme uint256.Int
	if _, overflow := nextMeme.AddOverflow(s.virtualMeme, memeIn); overflow {
		return nil, ErrOverflow
	}
	gross, result := QuoteSell(memeIn, s.virtualMeme, s.virtualDesk)
	if gross.Gt(s.deskRaised) {
		// Mirrors MemeCurve.sol's quoteSell returning (0, 0) here - the curve does not
		// have enough recorded desk-token principal to honor this sell.
		return nil, ErrInsufficientLiquidity
	}
	if result.DeskOut.IsZero() {
		return nil, ErrInvalidAmount
	}

	next := s.stateCopy()
	next.MemeSold.Sub(next.MemeSold, memeIn) // memeIn <= MemeSold, checked in CalcAmtOut
	next.VirtualMeme.Set(&nextMeme)
	next.VirtualDesk.Sub(next.VirtualDesk, gross) // gross <= VirtualDesk - nextDesk
	next.DeskRaised.Sub(next.DeskRaised, gross)   // gross <= DeskRaised, checked above
	return &pool.CalcAmtOutResult{
		TokenAmountOut: &pool.TokenAmt{Token: tokenOut, Amount: *result.DeskOut},
		Gas:            sellGas,
		SwapInfo: &SwapInfo{
			IsBuy: false, CurveAddress: s.curveAddress, IsNativeQuote: s.isNativeQuote, NewState: next,
		},
	}, nil
}

func validState(e Extra, target *uint256.Int) bool {
	return target != nil && !target.IsZero() && e.Phase <= PhasePaused &&
		e.VirtualMeme != nil && !e.VirtualMeme.IsZero() && e.VirtualDesk != nil && !e.VirtualDesk.IsZero() &&
		e.MemeSold != nil && e.MemeSold.Cmp(uSaleSupply) <= 0 && e.DeskRaised != nil && e.DeskRaised.Cmp(target) <= 0 &&
		e.VirtualDesk.Cmp(e.DeskRaised) >= 0 &&
		e.VirtualMeme.Cmp(new(uint256.Int).Sub(uSaleSupply, e.MemeSold)) >= 0 // MemeSold <= saleSupply, checked on the line above
}

func (s *PoolSimulator) stateCopy() Extra {
	return Extra{Phase: s.phase, VirtualMeme: s.virtualMeme.Clone(), VirtualDesk: s.virtualDesk.Clone(),
		MemeSold: s.memeSold.Clone(), DeskRaised: s.deskRaised.Clone()}
}

func (s *PoolSimulator) UpdateState(params pool.UpdateStateParams) {
	info, ok := params.SwapInfo.(*SwapInfo)
	if !ok || info == nil || info.CurveAddress != s.curveAddress || !validState(info.NewState, s.graduationDesk) {
		return
	}
	// Never use the caller's offered input: the final buy may have a refund.
	// Copy the quote's result so neither clones nor later updates mutate SwapInfo.
	e := info.NewState
	s.phase = e.Phase
	s.virtualMeme, s.virtualDesk = e.VirtualMeme.Clone(), e.VirtualDesk.Clone()
	s.memeSold, s.deskRaised = e.MemeSold.Clone(), e.DeskRaised.Clone()
	s.Info.Reserves = []uint256.Int{*s.virtualDesk, *s.virtualMeme}
	if s.phase != PhaseTrading {
		s.Info.Reserves = make([]uint256.Int, 2)
	}
}

func (s *PoolSimulator) CloneState() pool.IPoolSim {
	cloned := *s
	cloned.Info.Tokens = slices.Clone(s.Info.Tokens)
	cloned.Info.Reserves = slices.Clone(s.Info.Reserves)
	cloned.virtualMeme, cloned.virtualDesk = s.virtualMeme.Clone(), s.virtualDesk.Clone()
	cloned.memeSold, cloned.deskRaised = s.memeSold.Clone(), s.deskRaised.Clone()
	cloned.graduationDesk = s.graduationDesk.Clone()
	return &cloned
}

func (s *PoolSimulator) SwapReceiveNativeIn(tokenIn, tokenOut string, chainID valueobject.ChainID) bool {
	return s.isNativeQuote && s.GetTokenIndex(tokenIn) == indexDesk && s.GetTokenIndex(tokenOut) == indexMeme && valueobject.IsWrappedNative(tokenIn, chainID)
}

func (s *PoolSimulator) SwapReturnNativeOut(tokenIn, tokenOut string, chainID valueobject.ChainID) bool {
	return s.isNativeQuote && s.GetTokenIndex(tokenOut) == indexDesk && s.GetTokenIndex(tokenIn) == indexMeme && valueobject.IsWrappedNative(tokenOut, chainID)
}

func (s *PoolSimulator) GetMetaInfo(_, _ string) any {
	return PoolMeta{
		ApprovalAddress: s.routerAddress,
		BlockNumber:     s.Info.BlockNumber,
		IsNativeQuote:   s.isNativeQuote,
	}
}
