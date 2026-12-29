package quartzbackstop

import (
	"github.com/goccy/go-json"
	"github.com/holiman/uint256"
	"github.com/samber/lo"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/big256"
)

// PoolSimulator prices QuartzBackstopVault.instantExit: Tokens[0] is the share token, Tokens[1]
// the payout asset, and only that direction exists. It reproduces quoteInstantExit on the
// tracked snapshot to the wei, in uint256 only.
type PoolSimulator struct {
	pool.Sim
	Extra
	Kind    uint8
	MinFace *uint256.Int
	Gas     int64
}

var (
	_ = pool.RegisterFactory(DexType, NewPoolSimulator)

	_ pool.IPoolSim    = (*PoolSimulator)(nil)
	_ pool.ICalcAmtIn  = (*PoolSimulator)(nil)
	_ pool.ICalcAmtOut = (*PoolSimulator)(nil)
)

func NewPoolSimulator(params pool.FactoryParams) (*PoolSimulator, error) {
	p := params.EntityPool
	if len(p.Tokens) != 2 || p.Tokens[0] == nil || p.Tokens[1] == nil {
		return nil, ErrInvalidPool
	}
	var staticExtra StaticExtra
	if err := json.Unmarshal([]byte(p.StaticExtra), &staticExtra); err != nil {
		return nil, err
	}
	if staticExtra.MinFace == nil || staticExtra.MinFace.IsZero() ||
		(staticExtra.Kind != kindCooldown && staticExtra.Kind != kindAxis) {
		return nil, ErrInvalidPool
	}
	var extra Extra
	if err := json.Unmarshal([]byte(p.Extra), &extra); err != nil {
		return nil, err
	}
	// A listed pool that was never tracked has no state: it quotes nothing.
	for _, field := range []**uint256.Int{&extra.ReferenceAssets, &extra.TotalPendingFace, &extra.IdleCash,
		&extra.EpochRoom, &extra.ShareTotalAssets, &extra.ShareTotalSupply, &extra.CooldownDuration} {
		if *field == nil {
			*field = new(uint256.Int)
			extra.SourceOK = false
		}
	}

	sim, err := pool.SimFromEntity(p)
	if err != nil {
		return nil, err
	}

	return &PoolSimulator{
		Sim:     sim,
		Extra:   extra,
		Kind:    staticExtra.Kind,
		MinFace: staticExtra.MinFace,
		Gas:     lo.Ternary[int64](staticExtra.Kind == kindAxis, gasAxis, gasCooldown),
	}, nil
}

// quote is QuartzBackstopVault.quoteInstantExit: it fails exactly when executable is false (or
// the view reverts on overflow), and otherwise returns the face and payoutOut. The checks fail in
// the order instantExit reverts in. A successful payout is positive (d < face).
func (s *PoolSimulator) quote(shares *uint256.Int) (face, payout uint256.Int, err error) {
	if shares.IsZero() {
		return face, payout, ErrZeroAmount
	}
	t := s.ReferenceAssets
	if t.IsZero() {
		return face, payout, ErrNoLiquidity
	}
	if !s.SourceOK {
		return face, payout, ErrSourceUnavailable
	}
	var ok bool
	if face, ok = shareFace(s.Kind, shares, s.ShareTotalAssets, s.ShareTotalSupply); !ok || face.IsZero() {
		return face, payout, ErrSourceUnavailable
	}
	switch {
	case s.CooldownDuration.IsZero() || s.CooldownDuration.Gt(uMaxTenor):
		return face, payout, ErrTenor
	case face.Lt(s.MinFace):
		return face, payout, ErrFaceTooSmall
	case face.Gt(big256.UMaxU128):
		return face, payout, ErrFaceTooLarge
	}
	within, err := withinCap(s.TotalPendingFace, &face, t)
	if err != nil {
		return face, payout, err
	} else if !within {
		return face, payout, ErrUtilizationCap
	}
	d, err := discount(s.TotalPendingFace, &face, t)
	if err != nil {
		return face, payout, err
	} else if !d.Lt(&face) {
		return face, payout, ErrDiscountTooLarge
	}
	payout.Sub(&face, &d)

	// cap = t * MAX_EPOCH_BUY_BPS / BPS is computed before the limits; epochRoom() is cap - level.
	if _, err = mul(t, uEpochBuyBps); err != nil {
		return face, payout, err
	}
	single, _ := mul(t, uSingleBuyBps) // below t * MAX_EPOCH_BUY_BPS, which fits
	single.Div(&single, uBps)
	switch {
	case payout.Gt(&single):
		return face, payout, ErrSingleBuyCap
	case payout.Gt(s.EpochRoom):
		return face, payout, ErrEpochCap
	case payout.Gt(s.IdleCash):
		return face, payout, ErrInsufficientIdle
	}
	return face, payout, nil
}

func (s *PoolSimulator) CalcAmtOut(params pool.CalcAmtOutParams) (*pool.CalcAmtOutResult, error) {
	if params.TokenAmountIn.Token != s.Info.Tokens[0] || params.TokenOut != s.Info.Tokens[1] {
		return nil, ErrUnsupportedSwap
	}
	face, payout, err := s.quote(&params.TokenAmountIn.Amount)
	if err != nil {
		return nil, err
	}
	return &pool.CalcAmtOutResult{
		TokenAmountOut: &pool.TokenAmt{Token: s.Info.Tokens[1], Amount: payout},
		Gas:            s.Gas,
		SwapInfo:       SwapInfo{Face: &face},
	}, nil
}

// CalcAmtIn returns the fewest shares whose payout covers the amount out. The vault is exact-in
// only, so this searches the exact-in quote; above the most one sale can pay it returns that sale
// and the rest as remaining.
func (s *PoolSimulator) CalcAmtIn(params pool.CalcAmtInParams) (*pool.CalcAmtInResult, error) {
	if params.TokenIn != s.Info.Tokens[0] || params.TokenAmountOut.Token != s.Info.Tokens[1] {
		return nil, ErrUnsupportedSwap
	}
	want := &params.TokenAmountOut.Amount
	if want.IsZero() {
		return nil, ErrZeroAmount
	}
	first, last, err := s.saleRange()
	if err != nil {
		return nil, err
	}

	shares := last
	var remaining *pool.TokenAmt
	if _, maxPayout, _ := s.quote(&last); want.Gt(&maxPayout) {
		remaining = &pool.TokenAmt{Token: s.Info.Tokens[1]}
		remaining.Amount.Sub(want, &maxPayout)
	} else {
		shares = search(first, last, func(x *uint256.Int) bool {
			_, payout, err := s.quote(x)
			return err == nil && !payout.Lt(want)
		})
	}
	face, _, err := s.quote(&shares)
	if err != nil {
		return nil, err
	}
	return &pool.CalcAmtInResult{
		TokenAmountIn:           &pool.TokenAmt{Token: s.Info.Tokens[0], Amount: shares},
		RemainingTokenAmountOut: remaining,
		Gas:                     s.Gas,
		SwapInfo:                SwapInfo{Face: &face},
	}, nil
}

// saleRange is the smallest and (up to rounding) the largest executable sale, in shares.
func (s *PoolSimulator) saleRange() (first, last uint256.Int, err error) {
	var ok bool
	if first, ok = sharesForFace(s.Kind, s.MinFace, s.ShareTotalAssets, s.ShareTotalSupply); !ok {
		return first, last, ErrSourceUnavailable
	}
	if _, _, err = s.quote(&first); err != nil {
		return first, last, err
	}
	// Faces above maxFace break the utilization cap or uint128; first is within both, so the
	// subtraction holds and t * 9000 fits.
	maxPending, _ := mul(s.ReferenceAssets, uMaxUtilBps)
	maxPending.Div(&maxPending, uBps)
	var maxFace, beyond uint256.Int
	maxFace.Sub(&maxPending, s.TotalPendingFace)
	beyond.AddUint64(big256.Min(&maxFace, big256.UMaxU128), 1)
	end, ok := sharesForFace(s.Kind, &beyond, s.ShareTotalAssets, s.ShareTotalSupply)
	if !ok {
		end.SetAllOne()
	}
	// The last share amount below end that still quotes: payouts grow with shares, so the caps
	// cut the range once (up to a wei of rounding).
	good, bad := first, end
	var mid uint256.Int
	for {
		if mid.Sub(&bad, &good); !mid.Gt(big256.U1) {
			break
		}
		mid.Rsh(&mid, 1).Add(&mid, &good)
		if _, _, err := s.quote(&mid); err == nil {
			good = mid
		} else {
			bad = mid
		}
	}
	return first, good, nil
}

// search returns the smallest x in [first, last] for which ok holds, given ok(last).
func search(first, last uint256.Int, ok func(*uint256.Int) bool) uint256.Int {
	if ok(&first) {
		return first
	}
	bad, good := first, last
	var mid uint256.Int
	for {
		if mid.Sub(&good, &bad); !mid.Gt(big256.U1) {
			return good
		}
		mid.Rsh(&mid, 1).Add(&mid, &bad)
		if ok(&mid) {
			good = mid
		} else {
			bad = mid
		}
	}
}

// UpdateState books a sale the way instantExit does (_priceAndCharge): the vault pays out of idle
// cash, fills the epoch bucket (in one block, epochRoom drops by the payout) and adds the face to
// utilization; the source burns the shares and moves the face out of its assets. referenceAssets
// does not move (idle cash becomes pending cost). It consumes the SwapInfo of the quote; it does
// not recompute the sale.
func (s *PoolSimulator) UpdateState(params pool.UpdateStateParams) {
	info, ok := params.SwapInfo.(SwapInfo)
	if !ok || info.Face == nil {
		return
	}
	shares, payout := &params.TokenAmountIn.Amount, &params.TokenAmountOut.Amount
	// Copy-on-write: every field is replaced, never written in place, so a clone that shares the
	// old pointers keeps its own state.
	s.TotalPendingFace = new(uint256.Int).Add(s.TotalPendingFace, info.Face)
	s.IdleCash = subFloor(s.IdleCash, payout)
	s.EpochRoom = subFloor(s.EpochRoom, payout)
	s.ShareTotalAssets = subFloor(s.ShareTotalAssets, info.Face)
	s.ShareTotalSupply = subFloor(s.ShareTotalSupply, shares)
}

// CloneState copies the struct. That is a full copy of the state UpdateState changes: it replaces
// each of those pointers (copy-on-write) and writes nothing in place, so the clone and the
// original never share a mutable integer.
func (s *PoolSimulator) CloneState() pool.IPoolSim {
	cloned := *s
	return &cloned
}

// GetReserves is [shares, payout asset] of the largest sale the vault can take right now: the
// most one sale can pay (idle cash, single-buy cap, epoch room) and the shares whose face is that
// much. It moves with UpdateState.
func (s *PoolSimulator) GetReserves() []uint256.Int {
	shares, payout := maxSale(s.Kind, &s.Extra)
	return []uint256.Int{shares, payout}
}

// CalcLimit returns nil: each vault has its own inventory.
func (s *PoolSimulator) CalcLimit() map[string]*uint256.Int { return nil }

func (s *PoolSimulator) CanSwapTo(address string) []string {
	if address == s.Info.Tokens[1] {
		return []string{s.Info.Tokens[0]}
	}
	return nil
}

func (s *PoolSimulator) CanSwapFrom(address string) []string {
	if address == s.Info.Tokens[0] {
		return []string{s.Info.Tokens[1]}
	}
	return nil
}

// GetApprovalAddress is the vault: instantExit pulls the shares from the caller.
func (s *PoolSimulator) GetApprovalAddress(_, _ string) string { return s.Info.Address }

func (s *PoolSimulator) GetMetaInfo(_, _ string) any {
	return PoolMeta{BlockNumber: s.Info.BlockNumber, Vault: s.Info.Address, ApprovalAddress: s.Info.Address}
}

func subFloor(x, y *uint256.Int) *uint256.Int {
	if x.Lt(y) {
		return new(uint256.Int)
	}
	return new(uint256.Int).Sub(x, y)
}
