package redemption

import (
	"errors"
	"math"
	"slices"
	"time"

	"github.com/goccy/go-json"
	"github.com/holiman/uint256"
	"github.com/samber/lo"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/big256"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/valueobject"
)

// PoolSimulator prices EtherFiRedemptionManager.redeemEEth/redeemWeEth: eETH or weETH in, ETH
// (listed as WETH) or stETH out, never the reverse.
type PoolSimulator struct {
	pool.Pool
	Extra
	StaleCheck bool // exported so msgpack keeps it
}

var (
	_ = pool.RegisterFactory(DexType, NewPoolSimulator)

	_ pool.IPoolSim    = (*PoolSimulator)(nil)
	_ pool.ICalcAmtIn  = (*PoolSimulator)(nil)
	_ pool.ICalcAmtOut = (*PoolSimulator)(nil)

	_ pool.IPoolSupportNativeSwap = (*PoolSimulator)(nil)
)

func NewPoolSimulator(params pool.FactoryParams) (*PoolSimulator, error) {
	p := params.EntityPool
	if len(p.Tokens) != 4 || len(p.Reserves) != 4 {
		return nil, ErrInvalidPool
	}
	var extra Extra
	if err := json.Unmarshal([]byte(p.Extra), &extra); err != nil {
		return nil, err
	}
	return &PoolSimulator{Pool: pool.FromEntity(p), Extra: extra, StaleCheck: params.Opts.StaleCheck}, nil
}

func (s *PoolSimulator) CalcAmtOut(params pool.CalcAmtOutParams) (*pool.CalcAmtOutResult, error) {
	in, out := s.GetTokenIndex(params.TokenAmountIn.Token), s.GetTokenIndex(params.TokenOut)
	if !supported(in, out) {
		return nil, ErrUnsupportedSwap
	}
	amountOut, info, err := s.quote(in, out, &params.TokenAmountIn.Amount)
	if err != nil {
		return nil, err
	}
	return &pool.CalcAmtOutResult{
		TokenAmountOut: &pool.TokenAmt{Token: params.TokenOut, Amount: amountOut},
		Gas:            gas[info.out][in],
		SwapInfo:       info,
	}, nil
}

func supported(in, out int) bool {
	return (in == idxEETH || in == idxWeETH) && (out == idxStETH || out == idxWETH)
}

// quote mirrors _redeemEEth/_redeemWeEth, with the checks of every contract the redemption calls.
// It returns what the recipient's balance grows by.
func (s *PoolSimulator) quote(in, out int, amountIn *uint256.Int) (amountOut uint256.Int, info SwapInfo, err error) {
	if amountIn.IsZero() {
		return amountOut, info, ErrZeroAmount
	}
	info.out = lo.Ternary(out == idxWETH, outETH, outStETH)
	if err = s.checkOpen(in, info.out); err != nil {
		return amountOut, info, err
	}

	// eETH amounts are below 2^128 (the pool's own cap), so products with shares fit 256 bits.
	if amountIn.BitLen() > 128 {
		return amountOut, info, ErrExceededRedeemable
	}
	var amount uint256.Int
	if in == idxWeETH {
		amount = s.amountForShare(amountIn) // weETH.getEETHByWeETH
	} else {
		amount.Set(amountIn)
	}
	avail := s.redeemable(info.out)
	if amount.Gt(&avail) {
		return amountOut, info, ErrExceededRedeemable
	}
	var t, r uint256.Int
	// bucket consumption is rounded up to 1e12 wei
	info.bucket = t.Div(t.AddUint64(&amount, uBucketUnit.Uint64()-1), uBucketUnit).Uint64()
	cfg := &s.Outputs[info.out]
	if info.bucket > cfg.Bucket {
		return amountOut, info, ErrExceededRedeemable
	}

	// _calcRedemption
	shares := s.sharesForAmount(&amount)
	t.Mul(&shares, t.SetUint64(10000-cfg.FeeBps))
	t.Div(&t, big256.UBasisPoint)
	info.amount = s.amountForShare(&t)
	var toBurn uint256.Int // sharesForWithdrawalAmount rounds up
	t.Mul(&info.amount, &s.TotalShares)
	toBurn.DivMod(&t, &s.TotalPooledEther, &r)
	if !r.IsZero() {
		toBurn.AddUint64(&toBurn, 1)
	}
	if info.amount.IsZero() || toBurn.IsZero() || toBurn.Gt(&shares) {
		return amountOut, info, ErrZeroAmount
	}
	var fee, treasury, stakers uint256.Int
	fee.Sub(&shares, &toBurn)
	treasury.Div(t.Mul(&fee, t.SetUint64(cfg.SplitBps)), big256.UBasisPoint)
	stakers.Sub(&fee, &treasury)
	info.burned.Add(&toBurn, &stakers)

	// eETH.burnShares draws on its bucket twice, at the totals after each burn.
	var pooled, total uint256.Int
	if _, underflow := pooled.SubOverflow(&s.TotalPooledEther, &info.amount); underflow ||
		!info.burned.Lt(&s.TotalShares) {
		return amountOut, info, ErrExceededRedeemable
	}
	total.Sub(&s.TotalShares, &toBurn)
	info.burn = gweiUp(&toBurn, &pooled, &total)
	total.Sub(&total, &stakers)
	info.burn += gweiUp(&stakers, &pooled, &total)
	if info.burn > s.BurnLimit {
		return amountOut, info, ErrBurnRateLimit
	}

	if info.out == outETH {
		return info.amount, info, nil
	}
	// stETH transfers shares: the recipient gets what the rounded down shares are worth.
	info.stShares.Div(t.Mul(&info.amount, &s.StETHInternalShares), &s.StETHInternalEther)
	amountOut.Div(t.Mul(&info.stShares, &s.StETHInternalEther), &s.StETHInternalShares)
	if amountOut.IsZero() {
		return amountOut, info, ErrZeroAmount
	}
	return amountOut, info, nil
}

// gweiUp is eETH._toBucketUnit(amountForShare(share)) at the given totals.
func gweiUp(share, pooled, total *uint256.Int) uint64 {
	var t uint256.Int
	t.Div(t.Mul(share, pooled), total)
	t.Div(t.AddUint64(&t, uGwei.Uint64()-1), uGwei)
	if !t.IsUint64() {
		return math.MaxUint64
	}
	return t.Uint64()
}

func (s *PoolSimulator) checkOpen(in, out int) error {
	now := uint64(time.Now().Unix())
	closed := func(paused bool, until uint64) bool { return paused || until >= now }
	if closed(s.Paused, s.PausedUntil) ||
		in == idxWeETH && closed(s.WeETHPaused, s.WeETHUntil) {
		return ErrPaused
	}
	if out == outETH {
		return lo.Ternary(closed(s.LPPaused, s.LPPausedUntil), ErrPaused, nil)
	}
	switch {
	case closed(s.StETHPaused, s.StETHUntil):
		return ErrPaused
	case s.PriceAnswer.IsZero():
		return ErrInvalidStETHPrice
	case s.StaleCheck && s.PriceUpdatedAt+s.StalePriceWindow < now:
		return ErrStaleStETHPrice
	}
	var maxPrice uint256.Int
	if s.PriceAnswer.Gt(maxPrice.Add(uShareUnit, &s.MaxPriceThreshold)) {
		return ErrInvalidStETHPrice
	}
	return nil
}

// redeemable is totalRedeemableAmount: the liquidity above the low watermark, capped by the
// manager's rate limit.
func (s *PoolSimulator) redeemable(out int) (avail uint256.Int) {
	cfg := &s.Outputs[out]
	if out == outETH {
		avail.Set(&s.TotalValueInLp)
	} else {
		var t uint256.Int // lido.balanceOf(restaker)
		avail.Div(t.Mul(&s.RestakerStETHShares, &s.StETHInternalEther), &s.StETHInternalShares)
	}
	var watermark uint256.Int
	watermark.Div(watermark.Mul(&s.TotalPooledEther, watermark.SetUint64(cfg.WatermarkBps)), big256.UBasisPoint)
	if _, underflow := avail.SubOverflow(&avail, &watermark); underflow {
		avail.Clear()
		return avail
	}
	var limit uint256.Int
	limit.Mul(limit.SetUint64(cfg.Bucket), uBucketUnit)
	if avail.Gt(&limit) {
		avail.Set(&limit)
	}
	return avail
}

func (s *PoolSimulator) sharesForAmount(amount *uint256.Int) (shares uint256.Int) {
	var t uint256.Int
	shares.Div(t.Mul(amount, &s.TotalShares), &s.TotalPooledEther)
	return shares
}

func (s *PoolSimulator) amountForShare(share *uint256.Int) (amount uint256.Int) {
	var t uint256.Int
	amount.Div(t.Mul(share, &s.TotalPooledEther), &s.TotalShares)
	return amount
}

// maxAmountIn is the largest input within the output's redeemable amount.
func (s *PoolSimulator) maxAmountIn(in, out int) uint256.Int {
	avail := s.redeemable(out)
	if in == idxEETH || avail.IsZero() {
		return avail
	}
	// the largest share count whose amount, rounded down, is still <= avail
	var t, maxShares uint256.Int
	t.Mul(t.AddUint64(&avail, 1), &s.TotalShares)
	maxShares.Div(t.SubUint64(&t, 1), &s.TotalPooledEther)
	return maxShares
}

// CalcAmtIn searches the exact-in quote, which never decreases with the input.
func (s *PoolSimulator) CalcAmtIn(params pool.CalcAmtInParams) (*pool.CalcAmtInResult, error) {
	in, out := s.GetTokenIndex(params.TokenIn), s.GetTokenIndex(params.TokenAmountOut.Token)
	if !supported(in, out) {
		return nil, ErrUnsupportedSwap
	}
	want := &params.TokenAmountOut.Amount
	if want.IsZero() {
		return nil, ErrZeroAmount
	}
	maxIn := s.maxAmountIn(in, lo.Ternary(out == idxWETH, outETH, outStETH))
	maxOut, info, err := s.quote(in, out, &maxIn)
	if errors.Is(err, ErrBurnRateLimit) {
		// the eETH burn bucket binds below the manager's limit
		maxIn = search(maxIn, func(x *uint256.Int) bool {
			_, _, err := s.quote(in, out, x)
			return errors.Is(err, ErrBurnRateLimit)
		})
		maxIn.SubUint64(&maxIn, 1)
		maxOut, info, err = s.quote(in, out, &maxIn)
	}
	if err != nil {
		return nil, err
	}

	amountIn := maxIn
	var remaining *pool.TokenAmt
	if want.Gt(&maxOut) {
		remaining = &pool.TokenAmt{Token: params.TokenAmountOut.Token}
		remaining.Amount.Sub(want, &maxOut)
	} else {
		amountIn = search(maxIn, func(x *uint256.Int) bool {
			amountOut, _, err := s.quote(in, out, x)
			return err == nil && !amountOut.Lt(want)
		})
		if _, info, err = s.quote(in, out, &amountIn); err != nil {
			return nil, err
		}
	}
	return &pool.CalcAmtInResult{
		TokenAmountIn:           &pool.TokenAmt{Token: params.TokenIn, Amount: amountIn},
		RemainingTokenAmountOut: remaining,
		Gas:                     gas[info.out][in],
		SwapInfo:                info,
	}, nil
}

// search returns the smallest x in (0, last] for which ok holds, given ok(last) and ok monotone.
func search(last uint256.Int, ok func(*uint256.Int) bool) uint256.Int {
	var bad, mid uint256.Int
	good := last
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

// UpdateState books a redemption: the ether leaves the pool, the shares are burned, both rate
// limits are drawn down and stETH leaves the restaker.
func (s *PoolSimulator) UpdateState(params pool.UpdateStateParams) {
	info, ok := params.SwapInfo.(SwapInfo)
	if !ok {
		return
	}
	s.TotalPooledEther.Sub(&s.TotalPooledEther, &info.amount)
	s.TotalShares.Sub(&s.TotalShares, &info.burned)
	s.Outputs[info.out].Bucket -= min(info.bucket, s.Outputs[info.out].Bucket)
	s.BurnLimit -= min(info.burn, s.BurnLimit)
	if info.out == outETH {
		s.TotalValueInLp.Sub(&s.TotalValueInLp, &info.amount)
	} else {
		s.RestakerStETHShares.Sub(&s.RestakerStETHShares, &info.stShares)
	}
}

// CloneState is a full copy: UpdateState writes only value fields.
func (s *PoolSimulator) CloneState() pool.IPoolSim {
	cloned := *s
	return &cloned
}

// GetReserves is [eETH, weETH, stETH, WETH]: the redeemable amounts, and for the inputs the most
// either output takes.
func (s *PoolSimulator) GetReserves() []uint256.Int {
	eth, steth := s.redeemable(outETH), s.redeemable(outStETH)
	in := eth
	if steth.Gt(&in) {
		in = steth
	}
	weeth := s.sharesForAmount(&in)
	return []uint256.Int{in, weeth, steth, eth}
}

// CalcLimit returns nil: one pool owns the whole inventory.
func (s *PoolSimulator) CalcLimit() map[string]*uint256.Int { return nil }

func (s *PoolSimulator) CanSwapTo(address string) []string {
	if i := s.GetTokenIndex(address); i == idxStETH || i == idxWETH {
		return slices.Clone(s.Info.Tokens[:idxStETH])
	}
	return nil
}

func (s *PoolSimulator) CanSwapFrom(address string) []string {
	if i := s.GetTokenIndex(address); i == idxEETH || i == idxWeETH {
		return slices.Clone(s.Info.Tokens[idxStETH:])
	}
	return nil
}

// SwapReceiveNativeIn is false: the inputs are eETH and weETH.
func (s *PoolSimulator) SwapReceiveNativeIn(_, _ string, _ valueobject.ChainID) bool { return false }

// SwapReturnNativeOut: the manager pays native ETH for the WETH output.
func (s *PoolSimulator) SwapReturnNativeOut(_, tokenOut string, chainID valueobject.ChainID) bool {
	return valueobject.IsWrappedNative(tokenOut, chainID)
}

// GetApprovalAddress is the manager: it pulls eETH or weETH from the caller.
func (s *PoolSimulator) GetApprovalAddress(_, _ string) string { return s.Info.Address }

func (s *PoolSimulator) GetMetaInfo(_, _ string) any {
	return PoolMeta{BlockNumber: s.Info.BlockNumber, ApprovalAddress: s.Info.Address}
}
