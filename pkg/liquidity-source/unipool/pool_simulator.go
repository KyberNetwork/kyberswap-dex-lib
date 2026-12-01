package unipool

import (
	"errors"
	"math/big"
	"time"

	"github.com/goccy/go-json"
	"github.com/holiman/uint256"
	"github.com/samber/lo"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
)

var bpsDivisorU = uint256.NewInt(bpsDivisor)

// nowUnix is the wall clock route finding quotes at: the earliest block.timestamp the swap can execute at. It is a
// package var so tests can pin it to a block's timestamp.
var nowUnix = func() int64 { return time.Now().Unix() }

// PoolSimulator replays UniPool's swap math fully off-chain.
//
// State stored: the pair storage at lastUpdateTimestamp (real and virtual reserves, priceDecay, fees, the loan
// book of each token), and the vault and Aave records of both tokens. At quote time it replays what
// UniPoolPairSwap.swap does before pricing: State.updateState (virtual reserves, interest multipliers and vault
// yield accumulators projected to now) and Liquidate.liquidateUntilStable.
type PoolSimulator struct {
	pool.Pool

	reserve0 *uint256.Int
	reserve1 *uint256.Int

	vr0In  *uint256.Int
	vr0Out *uint256.Int
	vr1In  *uint256.Int
	vr1Out *uint256.Int

	lastUpdateTimestamp uint64
	priceDecay          uint64

	feeLpBps   *uint256.Int
	feePoolBps *uint256.Int

	totalBorrowed0 *uint256.Int
	totalBorrowed1 *uint256.Int

	swapPriceToleranceBps uint16

	borrowLimitBps uint64
	// side[s] is the loan book of token s, vault[i] the vault record of token i
	side        [2]lendingSide
	vault       [2]vaultAsset
	vaultPaused bool

	// routeTime is the block time of the swaps UpdateBalance applied: the next swaps of the route run in the
	// same block. 0 until a swap is applied.
	routeTime uint64
	// quoteAt is the snapshot time indexing quotes at (pool.QuoteTime); 0 for route finding, which quotes at the
	// wall clock.
	quoteAt uint64

	gas int64
}

var _ = pool.RegisterFactory(DexType, func(params pool.FactoryParams) (*PoolSimulator, error) {
	sim, err := NewPoolSimulator(params.EntityPool)
	if err != nil {
		return nil, err
	}
	if t := pool.QuoteTime(params.Opts.StaleCheck, params.EntityPool.Timestamp); !t.IsZero() {
		sim.quoteAt = uint64(t.Unix())
	}
	return sim, nil
})

func NewPoolSimulator(entityPool entity.Pool) (*PoolSimulator, error) {
	var extra Extra
	if err := json.Unmarshal([]byte(entityPool.Extra), &extra); err != nil {
		return nil, err
	}

	reserve0, err := fromBig(extra.Reserve0)
	if err != nil {
		return nil, err
	}
	reserve1, err := fromBig(extra.Reserve1)
	if err != nil {
		return nil, err
	}
	vr0In, err := fromBig(extra.VirtualReserve0In)
	if err != nil {
		return nil, err
	}
	vr0Out, err := fromBig(extra.VirtualReserve0Out)
	if err != nil {
		return nil, err
	}
	vr1In, err := fromBig(extra.VirtualReserve1In)
	if err != nil {
		return nil, err
	}
	vr1Out, err := fromBig(extra.VirtualReserve1Out)
	if err != nil {
		return nil, err
	}
	tb0, err := fromBig(extra.TotalBorrowed0)
	if err != nil {
		return nil, err
	}
	tb1, err := fromBig(extra.TotalBorrowed1)
	if err != nil {
		return nil, err
	}
	if extra.Lending == nil {
		return nil, ErrLendingStateMissing
	}
	sides, vault, err := lendingFromExtra(extra.Lending)
	if err != nil {
		return nil, err
	}

	tokens := lo.Map(entityPool.Tokens, func(t *entity.PoolToken, _ int) string { return t.Address })
	paused := extra.Lending.VaultPaused
	reserves := []*big.Int{swappableReserve(reserve0, tb0, paused), swappableReserve(reserve1, tb1, paused)}

	return &PoolSimulator{
		Info: pool.PoolInfo{
			Address:     entityPool.Address,
			Exchange:    entityPool.Exchange,
			Type:        entityPool.Type,
			Tokens:      tokens,
			Reserves:    reserves,
			BlockNumber: entityPool.BlockNumber,
		},
		reserve0:              reserve0,
		reserve1:              reserve1,
		vr0In:                 vr0In,
		vr0Out:                vr0Out,
		vr1In:                 vr1In,
		vr1Out:                vr1Out,
		lastUpdateTimestamp:   extra.LastUpdateTimestamp,
		priceDecay:            extra.PriceDecay,
		feeLpBps:              uint256.NewInt(uint64(extra.FeeLpBps)),
		feePoolBps:            uint256.NewInt(uint64(extra.FeePoolBps)),
		totalBorrowed0:        tb0,
		totalBorrowed1:        tb1,
		swapPriceToleranceBps: extra.SwapPriceToleranceBps,
		borrowLimitBps:        uint64(extra.Lending.BorrowLimitBps),
		side:                  sides,
		vault:                 vault,
		vaultPaused:           paused,
		gas:                   defaultGas,
	}, nil
}

// swappableReserve is the reserve of a token as Kyber reads it, the most a swap can take out: the pair's reserve
// less the tokens lent out of it (amountOut < reserveOut - totalBorrowedOut, UniPoolPairSwap.sol:146-149), and
// nothing while the vault reverts every swap. The simulator prices on the reserve itself.
func swappableReserve(reserve, totalBorrowed *uint256.Int, vaultPaused bool) *big.Int {
	if vaultPaused || !reserve.Gt(totalBorrowed) {
		return big.NewInt(0)
	}
	return new(uint256.Int).Sub(reserve, totalBorrowed).ToBig()
}

func fromBig(v *big.Int) (*uint256.Int, error) {
	if v == nil {
		return new(uint256.Int), nil
	}
	out, overflow := uint256.FromBig(v)
	if overflow {
		return nil, ErrInvalidReserve
	}
	return out, nil
}

// u256 reads an optional Extra value, nil being 0.
func u256(v *uint256.Int) uint256.Int {
	if v == nil {
		return uint256.Int{}
	}
	return *v
}

// swapAmount reads a swap amount as SwapParams holds it: a uint128 above 0 (UniPoolPairSwap.sol:110).
func swapAmount(v *big.Int) (*uint256.Int, bool) {
	if v == nil || v.Sign() <= 0 || v.BitLen() > 128 {
		return nil, false
	}
	return uint256.MustFromBig(v), true
}

// swapFee is the part of amountIn the curve does not price: getAmountOut prices amountIn * (BPS - fee), so the fee
// is amountIn * (feeLpBps + feePoolBps) / BPS, of which floor(amountIn * feePoolBps / BPS) goes to the pair's pool
// fee accumulator. amountIn is a uint128 and the fee below BPS: the product fits.
func swapFee(amountIn, totalFee *uint256.Int) *big.Int {
	var fee uint256.Int
	return fee.Mul(amountIn, totalFee).Div(&fee, bpsDivisorU).ToBig()
}

// lendingFromExtra checks the loan book the tracker read against what the pair can hold: populated ticks within
// TickMath's range, strictly ascending and none below the stored lowest tick, which is the first of them.
func lendingFromExtra(l *Lending) ([2]lendingSide, [2]vaultAsset, error) {
	var sides [2]lendingSide
	var vault [2]vaultAsset
	for s, e := range l.Sides {
		side := &sides[s]
		side.InterestMultiplier = u256(e.InterestMultiplier)
		side.TotalLoans = u256(e.TotalLoans)
		side.Params = interestParams{
			OptimalPointBps:        uint64(e.OptimalPointBps),
			InterestRateBaseBps:    uint64(e.InterestRateBaseBps),
			InterestRateOptimalBps: uint64(e.InterestRateOptimalBps),
			InterestRateAddBps:     uint64(e.InterestRateAddBps),
		}
		side.LowestTick = e.LowestTick
		side.Ticks = make([]loanTick, len(e.Ticks))
		for i, t := range e.Ticks {
			if t.Tick < minTick || t.Tick > maxTick || t.Tick < e.LowestTick ||
				i > 0 && t.Tick <= e.Ticks[i-1].Tick {
				return sides, vault, ErrInvalidLendingState
			}
			side.Ticks[i] = loanTick{Tick: t.Tick, Loans: u256(t.Loans), Amount: u256(t.Amount), Shares: u256(t.Shares)}
		}
		if len(e.Ticks) == 0 && !side.TotalLoans.IsZero() {
			return sides, vault, ErrInvalidLendingState
		}
	}
	for i, e := range l.Vault {
		vault[i] = vaultAsset{
			TotalBalance:   u256(e.TotalBalance),
			TotalShares:    u256(e.TotalShares),
			IsIdle:         e.IsIdle,
			AaveSupported:  e.AaveSupported,
			AavePaused:     e.AavePaused,
			LiquidityIndex: u256(e.LiquidityIndex),
			LiquidityRate:  u256(e.LiquidityRate),
			AaveUpdatedAt:  e.AaveUpdatedAt,
			ScaledBalance:  u256(e.ScaledBalance),
			AaveLiquidity:  u256(e.AaveLiquidity),
		}
	}
	return sides, vault, nil
}

// now is the block time of the swap: the time the route's swaps run at once UpdateBalance applied one, else the
// snapshot time when indexing or the wall clock when routing, never before the last update of the pair or of the
// Aave reserves it reads.
func (s *PoolSimulator) now() uint64 {
	if s.routeTime != 0 {
		return s.routeTime
	}
	now := s.quoteAt
	if now == 0 {
		now = uint64(max(nowUnix(), 0))
	}
	return max(now, s.lastUpdateTimestamp, s.vault[0].AaveUpdatedAt, s.vault[1].AaveUpdatedAt)
}

func (s *PoolSimulator) CalcAmountOut(params pool.CalcAmountOutParams) (*pool.CalcAmountOutResult, error) {
	tokenAmountIn, tokenOut := params.TokenAmountIn, params.TokenOut
	indexIn, indexOut := s.GetTokenIndex(tokenAmountIn.Token), s.GetTokenIndex(tokenOut)
	if indexIn < 0 || indexOut < 0 {
		return nil, ErrInvalidToken
	}

	amountIn, ok := swapAmount(tokenAmountIn.Amount)
	if !ok {
		return nil, ErrInvalidAmountIn
	}

	totalFee := new(uint256.Int).Add(s.feeLpBps, s.feePoolBps)
	if totalFee.Cmp(bpsDivisorU) >= 0 {
		return nil, ErrFeeExceedsMax
	}

	now := s.now()
	preview, exec, err := s.liquidations(now)
	if err != nil {
		return nil, err
	}

	// indexOut == 0 means token0 is the output (isToken0Out).
	isToken0Out := indexOut == 0
	// the executor prices the swap on getReservesAndFees, then pair.swap checks it on its own state
	effIn, effOut := preview.effectiveReserves(isToken0Out)
	amountOut := getAmountOut(amountIn, effIn, effOut, totalFee)
	if err := s.checkSwap(exec, isToken0Out, amountIn, amountOut); err != nil {
		return nil, err
	}

	return &pool.CalcAmountOutResult{
		TokenAmountOut: &pool.TokenAmount{Token: s.Info.Tokens[indexOut], Amount: amountOut.ToBig()},
		Fee:            &pool.TokenAmount{Token: s.Info.Tokens[indexIn], Amount: swapFee(amountIn, totalFee)},
		Gas:            s.swapGas(exec),
		SwapInfo: &SwapInfo{state: exec, now: now, isToken0Out: isToken0Out, amountIn: *amountIn,
			amountOut: *amountOut},
	}, nil
}

// liquidations returns the two states a swap at now sees: preview is what the executor prices on
// (pair.getReservesAndFees = Getters.previewReserves(block.timestamp): previewUpdateState, then one pass of
// computeLiquidation per side with each tick's collateral previewed independently, UniPoolPairGetters.sol:121-138,
// 207-220), and exec is the state pair.swap checks the swap on (updateState, then liquidateUntilStable with the
// vault withdrawals in sequence). They differ only when a liquidation is pending.
func (s *PoolSimulator) liquidations(now uint64) (preview, exec *pairState, err error) {
	st, err := s.updatedState(now)
	if err != nil {
		return nil, nil, err
	}
	pending, err := st.pending()
	if err != nil {
		return nil, nil, err
	}
	if !pending {
		return st, st, nil
	}
	previewState, execState := *st, *st
	if _, err := previewState.liquidatePass(now, false); err != nil {
		return nil, nil, err
	}
	if err := execState.liquidateUntilStable(now); err != nil {
		return nil, nil, err
	}
	return &previewState, &execState, nil
}

// updatedState ports State.updateState at now (UniPoolPairState.sol:98-105): the four virtual reserves
// projected (Getters.previewVirtualReservesElapsed), the interest multipliers grown by the elapsed time
// (calcInterestMultiplier) and the yield accumulators read from the vault (State.sol:312-319).
func (s *PoolSimulator) updatedState(now uint64) (*pairState, error) {
	if s.vaultPaused {
		return nil, ErrVaultPaused
	}
	st := &pairState{side: s.side, vault: s.vault}
	st.reserve[0].Set(s.reserve0)
	st.reserve[1].Set(s.reserve1)
	st.totalBorrowed[0].Set(s.totalBorrowed0)
	st.totalBorrowed[1].Set(s.totalBorrowed1)
	v0In, v0Out, v1In, v1Out := s.projectVirtualReserves(now)
	st.vr[vr0In].Set(v0In)
	st.vr[vr0Out].Set(v0Out)
	st.vr[vr1In].Set(v1In)
	st.vr[vr1Out].Set(v1Out)

	elapsed := now - min(now, s.lastUpdateTimestamp)
	for i := range 2 {
		side := &s.side[i]
		if err := calcInterestMultiplier(&st.multiplier[i], elapsed, s.borrowLimitBps, &st.totalBorrowed[i],
			&st.reserve[i], &side.InterestMultiplier, &side.Params); err != nil {
			return nil, err
		}
		// the loans of token i are collateralised in token 1-i
		if err := st.vault[1-i].yieldAccumulator(&st.yieldAcc[i], now); err != nil {
			return nil, err
		}
	}
	return st, nil
}

// effectiveReserves are the reserves UniPoolPairSwap.swap prices a direction on (UniPoolPairSwap.sol:121-133):
// effIn = max(VR in of the input token, its reserve), effOut = min(VR out of the output token, its reserve).
func (st *pairState) effectiveReserves(isToken0Out bool) (effIn, effOut *uint256.Int) {
	if isToken0Out {
		return max256(&st.vr[vr1In], &st.reserve[1]), min256(&st.vr[vr0Out], &st.reserve[0])
	}
	return max256(&st.vr[vr0In], &st.reserve[0]), min256(&st.vr[vr1Out], &st.reserve[1])
}

// checkSwap runs the checks UniPoolPairSwap.swap applies to (amountIn, amountOut) on the state left by
// updateState and liquidateUntilStable (UniPoolPairSwap.sol:110, 141-209): the swap reverts on any of them.
func (s *PoolSimulator) checkSwap(st *pairState, isToken0Out bool, amountIn, amountOut *uint256.Int) error {
	// SwapParams.amountIn is a uint128
	if amountIn.Gt(u128Max) {
		return ErrInvalidAmountIn
	}
	if amountOut.Sign() <= 0 {
		return ErrInsufficientOutputAmount
	}
	in, out := 0, 1
	if isToken0Out {
		in, out = 1, 0
	}
	realIn, realOut := &st.reserve[in], &st.reserve[out]
	effIn, effOut := st.effectiveReserves(isToken0Out)
	if amountOut.Cmp(effOut) >= 0 {
		return ErrInsufficientSwapLiquidity
	}

	// Borrowed tokens are lent out and cannot be transferred: amountOut < realOut - totalBorrowedOut.
	if realOut.Cmp(&st.totalBorrowed[out]) <= 0 {
		return ErrInsufficientLiquidity
	}
	var available uint256.Int
	available.Sub(realOut, &st.totalBorrowed[out])
	if amountOut.Cmp(&available) >= 0 {
		return ErrInsufficientSwapLiquidity
	}

	// _validateSpreads runs on the post-swap reserves and the virtual reserves left by the liquidations.
	var newReserveIn, newReserveOut uint256.Int
	netAmountIn := poolFeeNetIn(amountIn, s.feePoolBps)
	if err := addU128(&newReserveIn, realIn, netAmountIn); err != nil {
		return err
	}
	newReserveOut.Sub(realOut, amountOut)
	if err := s.validateSpreads(isToken0Out, &newReserveIn, &newReserveOut,
		&st.vr[vr0In], &st.vr[vr0Out], &st.vr[vr1In], &st.vr[vr1Out]); err != nil {
		return err
	}
	if err := checkK(effIn, effOut, amountIn, amountOut, new(uint256.Int).Add(s.feeLpBps, s.feePoolBps)); err != nil {
		return err
	}
	// the storage update writes VRin = effIn + netAmountIn, a checked uint128 add, when effIn != reserveIn
	// (UniPoolPairSwap.sol:216-218)
	if !effIn.Eq(realIn) {
		var vrIn uint256.Int
		return addU128(&vrIn, effIn, netAmountIn)
	}
	return nil
}

// checkK ports the K check of UniPoolPairSwap.swap (UniPoolPairSwap.sol:166-209). The executor's amountOut is
// getAmountOut on its preview: on the reserves of a cascade that the preview does not see, it can break K.
func checkK(effIn, effOut, amountIn, amountOut, totalFee *uint256.Int) error {
	// reserveInAdjusted = (effIn + amountIn) * BPS - amountIn * fee < 2^143 for uint128 inputs
	var inAdj, outAdj, t, lhs, product uint256.Int
	inAdj.Add(effIn, amountIn).Mul(&inAdj, bpsDivisorU)
	t.Mul(amountIn, totalFee)
	inAdj.Sub(&inAdj, &t)
	outAdj.Sub(effOut, amountOut).Mul(&outAdj, bpsDivisorU)
	product.Mul(effIn, effOut)
	if _, overflow := lhs.MulOverflow(&inAdj, &outAdj); overflow {
		// check with a division when the exact product overflows
		if err := fullMulDiv(&lhs, &inAdj, &outAdj, bpsSqU); err != nil {
			return err
		}
		if lhs.Lt(&product) {
			return ErrInvalidK
		}
		return nil
	}
	if product.IsZero() {
		return errArithmetic // division by zero in BPS_DIVISOR_SQUARED <= max / product
	}
	if _, overflow := product.MulOverflow(&product, bpsSqU); overflow {
		return ErrInvalidK
	}
	if lhs.Lt(&product) {
		return ErrInvalidK
	}
	return nil
}

// swapGas is defaultGas plus the measured cost of the ticks the swap liquidates.
func (s *PoolSimulator) swapGas(st *pairState) int64 {
	if st.liquidatedTicks == 0 {
		return s.gas
	}
	return s.gas + liquidationFirstTickGas + liquidationNextTickGas*int64(st.liquidatedTicks-1)
}

// poolFeeNetIn returns the input the swap credits to the reserve, as UniPoolPairSwap.swap computes it:
// poolFeeAmount = floor(amountIn * feePoolBps / BPS), netAmountIn = amountIn - poolFeeAmount. The pool
// fee is rounded down, so the net input is rounded up.
func poolFeeNetIn(amountIn, feePoolBps *uint256.Int) *uint256.Int {
	var poolFee uint256.Int
	poolFee.Mul(amountIn, feePoolBps).Div(&poolFee, bpsDivisorU)
	return new(uint256.Int).Sub(amountIn, &poolFee)
}

// CalcAmountIn is the exact-out counterpart of CalcAmountOut: given a desired amountOut, it returns the
// minimum amountIn whose CalcAmountOut covers it. amountIn is UniPoolPairSwap.getAmountIn on the effective
// reserves the executor prices on, which rounds the division UP. The swap then executed is the exact-in swap
// of that amountIn, so it must pass the same checks as CalcAmountOut, the spread and K checks included.
func (s *PoolSimulator) CalcAmountIn(params pool.CalcAmountInParams) (*pool.CalcAmountInResult, error) {
	tokenAmountOut, tokenIn := params.TokenAmountOut, params.TokenIn
	indexIn, indexOut := s.GetTokenIndex(tokenIn), s.GetTokenIndex(tokenAmountOut.Token)
	if indexIn < 0 || indexOut < 0 {
		return nil, ErrInvalidToken
	}

	amountOut, ok := swapAmount(tokenAmountOut.Amount)
	if !ok {
		return nil, ErrInvalidAmountOut
	}

	totalFee := new(uint256.Int).Add(s.feeLpBps, s.feePoolBps)
	if totalFee.Cmp(bpsDivisorU) >= 0 {
		return nil, ErrFeeExceedsMax
	}

	now := s.now()
	preview, exec, err := s.liquidations(now)
	if err != nil {
		return nil, err
	}
	isToken0Out := indexOut == 0
	amountIn, executorOut, err := s.executorAmountIn(preview, exec, isToken0Out, amountOut, totalFee)
	if err != nil {
		return nil, err
	}

	return &pool.CalcAmountInResult{
		TokenAmountIn: &pool.TokenAmount{Token: s.Info.Tokens[indexIn], Amount: amountIn.ToBig()},
		Fee:           &pool.TokenAmount{Token: s.Info.Tokens[indexIn], Amount: swapFee(amountIn, totalFee)},
		Gas:           s.swapGas(exec),
		SwapInfo: &SwapInfo{state: exec, now: now, isToken0Out: isToken0Out, amountIn: *amountIn,
			amountOut: *executorOut},
	}, nil
}

// maxAmountInSearch bounds the steps of executorAmountIn. Each step raises a strict lower bound of the answer,
// so stopping only ever reports an exact-out swap as impossible.
const maxAmountInSearch = 64

// executorAmountIn returns the least amountIn whose CalcAmountOut covers amountOut, with that output: the
// executor pays executorOut = getAmountOut(amountIn) on the preview, and pair.swap accepts it.
//
// It starts at getAmountIn of amountOut on the preview (UniPoolPairSwap.getAmountIn, rounded up: the least
// input whose executor output covers amountOut). Every check of pair.swap but K only tightens as the input and
// its output grow, so their failure is final. K on (in, out) holds iff out <= getAmountOut(in) on the state
// after the liquidations (both are the same inequality on effIn*BPS + in*(BPS-fee)); when it fails for the
// executor's out, no input below getAmountIn(out) on that state passes, which is the next candidate. Without a
// pending cascade the two states give the same reserves and the first candidate passes K.
func (s *PoolSimulator) executorAmountIn(preview, exec *pairState, isToken0Out bool,
	amountOut, totalFee *uint256.Int) (amountIn, executorOut *uint256.Int, err error) {
	effIn, effOut := preview.effectiveReserves(isToken0Out)
	// getAmountIn is only defined below the effective output reserve.
	if amountOut.Cmp(effOut) >= 0 {
		return nil, nil, ErrInsufficientSwapLiquidity
	}
	execIn, execOut := exec.effectiveReserves(isToken0Out)
	amountIn = getAmountInRoundUp(amountOut, effIn, effOut, totalFee)
	var twoAbove uint256.Int
	for range maxAmountInSearch {
		if amountIn.Sign() <= 0 {
			return nil, nil, ErrInvalidAmountIn
		}
		executorOut = getAmountOut(amountIn, effIn, effOut, totalFee)
		if err = s.checkSwap(exec, isToken0Out, amountIn, executorOut); !errors.Is(err, ErrInvalidK) {
			return amountIn, executorOut, err
		}
		// With p(in) and x(in) the real-valued outputs on the preview and on the liquidated state, p - x >= 1
		// is a quadratic in in that is negative at 0; when the preview's out reserve is the larger,
		// it has a single positive root, so once p - x > 1 (outputs 2 apart) K fails for every larger input.
		if effOut.Gt(execOut) &&
			executorOut.Cmp(twoAbove.AddUint64(getAmountOut(amountIn, execIn, execOut, totalFee), 2)) >= 0 {
			return nil, nil, ErrInvalidK
		}
		// executorOut < execOut here: checkSwap checks it before K
		amountIn = getAmountInRoundUp(executorOut, execIn, execOut, totalFee)
	}
	return nil, nil, ErrInvalidK
}

// getAmountInRoundUp ports UniPoolPairSwap.getAmountIn (fullMulDivUpChecked):
//
//	amountIn = ⌈(reserveIn * amountOut * BPS) / ((reserveOut - amountOut) * (BPS - totalFee))⌉
//
// On-chain reserves and amountOut are uint128, so reserveIn * amountOut fits in
// uint256 (2 * 128 bits). Multiplying by BPS (~14 bits) can push the
// intermediate above 2^256 in adversarial inputs. We do the rounded-up
// 3-factor multiplication in math/big to stay precision-correct in all cases;
// the cost is negligible since this runs once per CalcAmountIn call.
func getAmountInRoundUp(amountOut, reserveIn, reserveOut, totalFee *uint256.Int) *uint256.Int {
	if reserveOut.Cmp(amountOut) <= 0 {
		// amountOut >= reserveOut: undefined output, return 0 (caller rejects).
		return new(uint256.Int)
	}

	rIn := reserveIn.ToBig()
	aOut := amountOut.ToBig()
	rOut := reserveOut.ToBig()
	fee := totalFee.ToBig()
	bps := big.NewInt(int64(bpsDivisor))

	numerator := new(big.Int).Mul(rIn, aOut)
	numerator.Mul(numerator, bps)

	denominator := new(big.Int).Sub(rOut, aOut)
	denominator.Mul(denominator, new(big.Int).Sub(bps, fee))
	if denominator.Sign() == 0 {
		return new(uint256.Int)
	}

	// ceil(num / den) = (num + den - 1) / den
	tmp := new(big.Int).Sub(denominator, big.NewInt(1))
	tmp.Add(tmp, numerator)
	tmp.Quo(tmp, denominator)

	out, overflow := uint256.FromBig(tmp)
	if overflow {
		// amountIn that overflows uint256 is unreachable on-chain anyway
		// (the contract caps amounts to uint128). Return 0 so the caller's
		// `Sign() <= 0` guard kicks in and rejects the request.
		return new(uint256.Int)
	}
	return out
}

func (s *PoolSimulator) CloneState() pool.IPoolSimulator {
	cloned := *s
	cloned.reserve0 = new(uint256.Int).Set(s.reserve0)
	cloned.reserve1 = new(uint256.Int).Set(s.reserve1)
	cloned.vr0In = new(uint256.Int).Set(s.vr0In)
	cloned.vr0Out = new(uint256.Int).Set(s.vr0Out)
	cloned.vr1In = new(uint256.Int).Set(s.vr1In)
	cloned.vr1Out = new(uint256.Int).Set(s.vr1Out)
	cloned.totalBorrowed0 = new(uint256.Int).Set(s.totalBorrowed0)
	cloned.totalBorrowed1 = new(uint256.Int).Set(s.totalBorrowed1)
	// side and vault hold values, copied with the struct. The tick lists are shared (copy-on-write): no tick is
	// written in place, a liquidation re-slices the list and UpdateBalance assigns it whole.

	// Deep-copy the embedded pool.Pool.Info.Reserves slice — `cloned := *s`
	// only shallow-copies the slice header, so the backing array would
	// otherwise be shared and UpdateBalance on the clone would mutate the
	// original.
	if s.Info.Reserves != nil {
		clonedReserves := make([]*big.Int, len(s.Info.Reserves))
		for i, r := range s.Info.Reserves {
			if r != nil {
				clonedReserves[i] = new(big.Int).Set(r)
			}
		}
		cloned.Info.Reserves = clonedReserves
	}
	return &cloned
}

// UpdateBalance applies the swap of SwapInfo so that the next quotes on the same simulator (the next chunks of a
// split route, in the same block) see the pair's storage after that swap. The state in SwapInfo is the pair
// after State.updateState and Liquidate.liquidateUntilStable (virtual reserves, interest multipliers and
// lastUpdateTimestamp; reserves, totalBorrowed, loan counts, ticks and lowest ticks of the liquidations; the
// vault and Aave balances their withdrawals moved). On it, the storage update of UniPoolPairSwap.swap
// (UniPoolPairSwap.sol:212-221): reserveIn += netAmountIn, reserveOut -= amountOut, VRin = effIn + netAmountIn
// only if effIn != reserveIn, and VRout = effOut - amountOut only if effOut != reserveOut, compared with the
// PRE-swap reserves.
func (s *PoolSimulator) UpdateBalance(params pool.UpdateBalanceParams) {
	info, ok := params.SwapInfo.(*SwapInfo)
	if !ok || info == nil || info.state == nil {
		return
	}
	indexIn := s.GetTokenIndex(params.TokenAmountIn.Token)
	indexOut := s.GetTokenIndex(params.TokenAmountOut.Token)
	if indexIn < 0 || indexOut < 0 || info.isToken0Out != (indexOut == 0) || indexIn == indexOut {
		return
	}

	st := *info.state
	in, out, vrIn, vrOut := 0, 1, vr0In, vr1Out
	if info.isToken0Out {
		in, out, vrIn, vrOut = 1, 0, vr1In, vr0Out
	}
	netAmountIn := poolFeeNetIn(&info.amountIn, s.feePoolBps)
	// swap compares with the pre-swap reserves: take the effective reserves by value before writing
	effIn, effOut := st.effectiveReserves(info.isToken0Out)
	effIn, effOut = new(uint256.Int).Set(effIn), new(uint256.Int).Set(effOut)
	oldReserveIn, oldReserveOut := st.reserve[in], st.reserve[out]
	st.reserve[in].Add(&oldReserveIn, netAmountIn)
	st.reserve[out].Sub(&oldReserveOut, &info.amountOut)
	if !effIn.Eq(&oldReserveIn) {
		st.vr[vrIn].Add(effIn, netAmountIn)
	}
	if !effOut.Eq(&oldReserveOut) {
		st.vr[vrOut].Sub(effOut, &info.amountOut)
	}

	s.reserve0 = new(uint256.Int).Set(&st.reserve[0])
	s.reserve1 = new(uint256.Int).Set(&st.reserve[1])
	s.vr0In = new(uint256.Int).Set(&st.vr[vr0In])
	s.vr0Out = new(uint256.Int).Set(&st.vr[vr0Out])
	s.vr1In = new(uint256.Int).Set(&st.vr[vr1In])
	s.vr1Out = new(uint256.Int).Set(&st.vr[vr1Out])
	s.totalBorrowed0 = new(uint256.Int).Set(&st.totalBorrowed[0])
	s.totalBorrowed1 = new(uint256.Int).Set(&st.totalBorrowed[1])
	for i := range 2 {
		s.side[i] = st.side[i]
		// updateState stored the multiplier it projected
		s.side[i].InterestMultiplier = st.multiplier[i]
	}
	s.vault = st.vault
	s.lastUpdateTimestamp = info.now
	s.routeTime = info.now

	s.Info.Reserves[0] = swappableReserve(s.reserve0, s.totalBorrowed0, s.vaultPaused)
	s.Info.Reserves[1] = swappableReserve(s.reserve1, s.totalBorrowed1, s.vaultPaused)
}

func (s *PoolSimulator) GetMetaInfo(_, _ string) any {
	return pool.MetaInfo{BlockNumber: s.Info.BlockNumber}
}

// projectVirtualReserves replays UniPoolPairGetters.previewVirtualReservesElapsed:
//
//	if elapsed >= decay : VR  = reserve
//	else                : VR  = (VR_stored*(decay-elapsed) + reserve*elapsed) / decay
//
// We use *uint256.Int to stay within the contract's domain (uint128 reserves,
// uint128 VRs, decay <= a few minutes — no overflow risk in the multiplications).
func (s *PoolSimulator) projectVirtualReserves(now uint64) (vr0In, vr0Out, vr1In, vr1Out *uint256.Int) {
	// Match the contract's three-way split in previewVirtualReservesElapsed:
	//   elapsed == 0          -> stored VRs (no time passed)
	//   elapsed >= priceDecay -> VR == reserve (fully converged; covers decay==0)
	//   else                  -> linear interpolation
	if now <= s.lastUpdateTimestamp {
		return new(uint256.Int).Set(s.vr0In), new(uint256.Int).Set(s.vr0Out),
			new(uint256.Int).Set(s.vr1In), new(uint256.Int).Set(s.vr1Out)
	}
	elapsed := now - s.lastUpdateTimestamp
	if s.priceDecay == 0 || elapsed >= s.priceDecay {
		return new(uint256.Int).Set(s.reserve0), new(uint256.Int).Set(s.reserve0),
			new(uint256.Int).Set(s.reserve1), new(uint256.Int).Set(s.reserve1)
	}

	decay := uint256.NewInt(s.priceDecay)
	elapsedU := uint256.NewInt(elapsed)
	diffU := new(uint256.Int).Sub(decay, elapsedU)

	r0Elapsed := new(uint256.Int).Mul(elapsedU, s.reserve0)
	r1Elapsed := new(uint256.Int).Mul(elapsedU, s.reserve1)

	vr0In = interpolate(s.vr0In, diffU, r0Elapsed, decay)
	vr0Out = interpolate(s.vr0Out, diffU, r0Elapsed, decay)
	vr1In = interpolate(s.vr1In, diffU, r1Elapsed, decay)
	vr1Out = interpolate(s.vr1Out, diffU, r1Elapsed, decay)
	return
}

func interpolate(vrStored, diff, reserveElapsed, decay *uint256.Int) *uint256.Int {
	tmp := new(uint256.Int).Mul(vrStored, diff)
	tmp.Add(tmp, reserveElapsed)
	return tmp.Div(tmp, decay)
}

// getAmountOut is the port of UniPoolPairSwap.getAmountOut (CPMM with bps fees):
//
//	amountInWithFee = amountIn * (BPS - totalFee)
//	amountOut       = reserveOut.fullMulDivChecked(amountInWithFee, reserveIn * BPS + amountInWithFee)
//
// amountIn and the reserves are uint128, so amountInWithFee and the denominator fit 256 bits and the product takes
// the 512-bit path, as fullMulDiv does; the result is below reserveOut.
func getAmountOut(amountIn, reserveIn, reserveOut, totalFee *uint256.Int) *uint256.Int {
	var amountInWithFee, denominator uint256.Int
	amountInWithFee.Sub(bpsDivisorU, totalFee).Mul(&amountInWithFee, amountIn)
	denominator.Mul(reserveIn, bpsDivisorU).Add(&denominator, &amountInWithFee)
	amountOut := new(uint256.Int)
	if denominator.IsZero() {
		return amountOut
	}
	amountOut.MulDivOverflow(reserveOut, &amountInWithFee, &denominator)
	return amountOut
}

func max256(a, b *uint256.Int) *uint256.Int {
	if a.Cmp(b) >= 0 {
		return a
	}
	return b
}

func min256(a, b *uint256.Int) *uint256.Int {
	if a.Cmp(b) <= 0 {
		return a
	}
	return b
}

// validateSpreads is the port of UniPoolPairSwap._validateSpreads.
//
// It only checks the spread on the side OPPOSITE to the swap direction, using the
// pre-swap (projected) virtual reserves. The active side is intentionally NOT
// checked so that healing swaps (e.g. after a liquidation that left the active
// side above tolerance) are not blocked; MEV stays bounded by the opposite-side
// check. The contract reverts with UniPoolPairExcessiveSpread when:
//
//	|reserveIn*max - reserveOut*min| * BPS  >  tolerance * min(reserveOut*min, reserveIn*max)
//
// where (max, min) select the opposite-side virtual reserves. reserveIn/Out are
// the POST-swap reserves. Reserves and virtual reserves are uint128, so both
// products fit 256 bits; `abs * BPS` and `tolerance * comp` are checked
// multiplications of Solidity 0.8 that revert when they overflow.
func (s *PoolSimulator) validateSpreads(
	isToken0Out bool,
	newReserveIn, newReserveOut *uint256.Int,
	vr0In, vr0Out, vr1In, vr1Out *uint256.Int,
) error {
	if s.swapPriceToleranceBps == swapPriceToleranceDisabled {
		return nil
	}

	// Select the opposite-side virtual reserves.
	var maxVal, minVal *uint256.Int
	if isToken0Out {
		maxVal, minVal = max256(newReserveOut, vr0In), min256(newReserveIn, vr1Out)
	} else {
		maxVal, minVal = max256(newReserveOut, vr1In), min256(newReserveIn, vr0Out)
	}

	var inMax, outMin, abs, lhs, rhs uint256.Int
	inMax.Mul(newReserveIn, maxVal)
	outMin.Mul(newReserveOut, minVal)
	comp := &inMax
	if inMax.Gt(&outMin) {
		abs.Sub(&inMax, &outMin)
		comp = &outMin
	} else {
		abs.Sub(&outMin, &inMax)
	}
	if _, overflow := lhs.MulOverflow(&abs, bpsDivisorU); overflow {
		return errArithmetic
	}
	if _, overflow := rhs.MulOverflow(uint256.NewInt(uint64(s.swapPriceToleranceBps)), comp); overflow {
		return errArithmetic
	}
	if lhs.Gt(&rhs) {
		return ErrExcessiveSpread
	}
	return nil
}
