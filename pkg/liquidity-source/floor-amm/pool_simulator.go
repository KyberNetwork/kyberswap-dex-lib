package flooramm

import (
	"math/big"

	"github.com/goccy/go-json"
	"github.com/holiman/uint256"
	"github.com/samber/lo"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	floorv2 "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/floor-amm/math/v2"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/bignumber"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/valueobject"
)

var _ = pool.RegisterFactory(DexType, func(params pool.FactoryParams) (*PoolSimulator, error) {
	return NewPoolSimulator(params.EntityPool, params.ChainID)
})

// PoolSimulator quotes one launch on its book, as the program's book walk (`math/v2`, a port of the protocol's reference
// math held to its golden walks bit for bit) runs it. On chain a buy then splits its first-time money and every
// trade lays C + K again under the price; neither is ported, so one quote from a fresh state is exact, but the book
// after a trade (UpdateBalance) is the walk's, not the program's, and a later walk on it can differ. UpdateBalance
// therefore marks the simulator stale and every later quote returns ErrStaleAfterSwap until the tracker refreshes
// the state from chain (a new simulator).
type PoolSimulator struct {
	pool.Pool
	book       floorv2.Book
	tokenScale uint256.Int // token chain units per math unit (10^(decimals − 6))
	floorAmm   string
	launchID   uint64
	isNative   bool
	chainID    valueobject.ChainID // a native launch's quote side is at the wrapped-native entry's decimals (Arc: 6, not 18)
	stale      bool                // a trade was applied: the book is no longer the program's
}

func NewPoolSimulator(ep entity.Pool, chainID valueobject.ChainID) (*PoolSimulator, error) {
	var se StaticExtra
	if err := json.Unmarshal([]byte(ep.StaticExtra), &se); err != nil {
		return nil, err
	}
	var ex Extra
	if err := json.Unmarshal([]byte(ep.Extra), &ex); err != nil {
		return nil, err
	}
	if len(ep.Tokens) != 2 {
		return nil, ErrInvalidToken
	}
	// the quote is Tokens[0], the launch's token Tokens[1]
	dec := ep.Tokens[1].Decimals
	if dec < tokenMathDecimals {
		return nil, ErrTokenDecimals
	}
	if err := ex.Book.Check(); err != nil {
		return nil, ErrInvalidSnapshot
	}
	var scale uint256.Int
	scale.Exp(uint256.NewInt(10), uint256.NewInt(uint64(dec-tokenMathDecimals)))
	return &PoolSimulator{
		Pool: pool.Pool{Info: pool.PoolInfo{
			Address:     ep.Address,
			Exchange:    ep.Exchange,
			Type:        ep.Type,
			Tokens:      lo.Map(ep.Tokens, func(t *entity.PoolToken, _ int) string { return t.Address }),
			Reserves:    lo.Map(ep.Reserves, func(r string, _ int) *big.Int { return bignumber.NewBig(r) }),
			BlockNumber: ep.BlockNumber,
		}},
		book:       ex.Book,
		tokenScale: scale,
		floorAmm:   se.FloorAmm,
		launchID:   se.LaunchID,
		isNative:   se.IsNative,
		chainID:    chainID,
	}, nil
}

func (s *PoolSimulator) CalcAmountOut(params pool.CalcAmountOutParams) (*pool.CalcAmountOutResult, error) {
	if s.stale {
		return nil, ErrStaleAfterSwap
	}
	in, out := s.GetTokenIndex(params.TokenAmountIn.Token), s.GetTokenIndex(params.TokenOut)
	if in < 0 || out < 0 || in == out {
		return nil, ErrInvalidToken
	}
	rawIn := params.TokenAmountIn.Amount
	if in == 0 && s.isNative {
		rawIn = valueobject.UnwrapNativeAmount(s.chainID, rawIn) // the launch's money is native base units
	}
	amountIn, overflow := uint256.FromBig(rawIn)
	if overflow || amountIn.BitLen() > 128 {
		return nil, ErrOverflow
	}
	book := s.book // a copy: the quote never touches the simulator's state
	if in == 0 {
		r, err := floorv2.Buy(&book, *amountIn, 0)
		if err != nil {
			return nil, err
		}
		if r.Tokens == 0 {
			return nil, ErrZeroOut
		}
		var outTokens uint256.Int
		outTokens.Mul(uint256.NewInt(r.Tokens), &s.tokenScale)
		res := &pool.CalcAmountOutResult{
			TokenAmountOut: &pool.TokenAmount{Token: s.Info.Tokens[1], Amount: outTokens.ToBig()},
			Fee:            &pool.TokenAmount{Token: s.Info.Tokens[0], Amount: s.quoteAmount(feeSum(&r.Fees))},
			Gas:            buyGas,
			SwapInfo: &SwapInfo{IsBuy: true, LaunchID: s.launchID, FloorAmm: s.floorAmm, Refund: r.Refund.Dec(),
				after: &book},
		}
		if !r.Refund.IsZero() {
			res.RemainingTokenAmountIn = &pool.TokenAmount{Token: s.Info.Tokens[0], Amount: s.quoteAmount(&r.Refund)}
		}
		return res, nil
	}
	// a sell takes whole math units; the sub-unit rest stays with the trader
	var units, rest uint256.Int
	units.DivMod(amountIn, &s.tokenScale, &rest)
	if units.IsZero() {
		return nil, ErrSubUnit
	}
	if !units.IsUint64() {
		return nil, ErrOverflow
	}
	r, err := floorv2.Sell(&book, units.Uint64(), uint256.Int{})
	if err != nil {
		return nil, err
	}
	if r.Out.IsZero() {
		return nil, ErrZeroOut
	}
	res := &pool.CalcAmountOutResult{
		TokenAmountOut: &pool.TokenAmount{Token: s.Info.Tokens[0], Amount: s.quoteAmount(&r.Out)},
		Fee:            &pool.TokenAmount{Token: s.Info.Tokens[0], Amount: s.quoteAmount(feeSum(&r.Fees))},
		Gas:            sellGas,
		SwapInfo:       &SwapInfo{IsBuy: false, LaunchID: s.launchID, FloorAmm: s.floorAmm, after: &book},
	}
	// tokens the book could not take (the walk's step bound, nothing left to bid) come back with the sub-unit rest
	var back uint256.Int
	back.Mul(uint256.NewInt(r.Unfilled), &s.tokenScale).Add(&back, &rest)
	if !back.IsZero() {
		res.RemainingTokenAmountIn = &pool.TokenAmount{Token: s.Info.Tokens[1], Amount: back.ToBig()}
	}
	return res, nil
}

// quoteAmount is a money amount (the launch's base units) at the pool's quote token's decimals: the same but for a native
// launch on Arc, whose wrapped-native entry (6 decimals) shares the native coin's balance (18), rounded down.
func (s *PoolSimulator) quoteAmount(v *uint256.Int) *big.Int {
	if s.isNative {
		return valueobject.WrapNativeAmount(s.chainID, v.ToBig())
	}
	return v.ToBig()
}

func feeSum(f *[floorv2.FeeLegs]uint256.Int) *uint256.Int {
	var t uint256.Int
	for i := range f {
		t.Add(&t, &f[i])
	}
	return &t
}

func (s *PoolSimulator) UpdateBalance(params pool.UpdateBalanceParams) {
	si, ok := params.SwapInfo.(*SwapInfo)
	if !ok || si.after == nil {
		return
	}
	s.book = *si.after
	s.stale = true
	s.Info.Reserves = bookReserves(&s.book, &s.tokenScale, s.isNative, s.chainID)
}

// bookReserves is the launch's liquidity: the quote side F + C + K (the bid money) + the money in place (the Bonding flat's,
// before graduation), the token side every token the book holds, in chain units; a native launch's quote side at the
// wrapped-native entry's decimals (Arc's differ). A new slice.
func bookReserves(b *floorv2.Book, scale *uint256.Int, isNative bool, chainID valueobject.ChainID) []*big.Int {
	quote := b.MoneyHeld()
	held := b.TokensHeld()
	held.Mul(&held, scale)
	q := quote.ToBig()
	if isNative {
		q = valueobject.WrapNativeAmount(chainID, q)
	}
	return []*big.Int{q, held.ToBig()}
}

// CloneState: the state is a value (arrays only), so a struct copy is a deep copy.
func (s *PoolSimulator) CloneState() pool.IPoolSimulator {
	cloned := *s
	return &cloned
}

func (s *PoolSimulator) GetMetaInfo(tokenIn, _ string) any {
	return MetaInfo{IsBuy: s.GetTokenIndex(tokenIn) == 0, BlockNumber: s.Info.BlockNumber, FloorAmm: s.floorAmm, LaunchID: s.launchID, IsNative: s.isNative}
}

func (s *PoolSimulator) SwapReceiveNativeIn(tokenIn, _ string, _ valueobject.ChainID) bool {
	return s.isNative && s.GetTokenIndex(tokenIn) == 0
}

func (s *PoolSimulator) SwapReturnNativeOut(tokenIn, _ string, _ valueobject.ChainID) bool {
	return s.isNative && s.GetTokenIndex(tokenIn) == 1
}
