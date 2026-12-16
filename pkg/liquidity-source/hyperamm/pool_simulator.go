package hyperamm

import (
	"math/big"
	"time"

	"github.com/goccy/go-json"
	"github.com/holiman/uint256"
	"github.com/samber/lo"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/big256"
	bignum "github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/bignumber"
)

// PoolSimulator is the in-memory swap simulator for HyperAMM.
//
// HyperAMM is an oracle-priced AMM on Hyperliquid EVM.  Swaps are quoted from
// HyperCore oracle prices (via HyperAMMSwapFeeModule.fairPriceInScale18) with a
// dynamic fee that includes a base fee, an imbalance component, a market-impact
// component, and a premium adjustment.
//
// The fee grows with the swap amount (up to baseFeeBps + maxImbalancePenaltyBps)
// and depends on HyperCore L1 state that is only readable through precompiles at
// the latest block, so the tracker samples getSwapFeeInBips across a grid of
// amounts and the simulator interpolates the curve per quote (see fee.go).
type PoolSimulator struct {
	pool.Pool
	Extra
	StaticExtra
	reserves  [2]*uint256.Int
	precision *uint256.Int
	// consumed is the gross input already swapped per direction in this route
	// plan; the chain fees same-direction swaps on consumed+amount. UpdateBalance
	// reassigns it to a fresh pointer (copy-on-write), so the shallow CloneState
	// copy never shares mutable state.
	consumed [2]*uint256.Int
}

var _ = pool.RegisterFactory(DexType, NewPoolSimulator)

func NewPoolSimulator(params pool.FactoryParams) (*PoolSimulator, error) {
	ep := params.EntityPool
	if params.Opts.StaleCheck && time.Since(time.Unix(ep.Timestamp, 0)) > MaxAge {
		return nil, ErrStale
	}

	var extra Extra
	if err := json.Unmarshal([]byte(ep.Extra), &extra); err != nil {
		return nil, err
	} else if extra.IsPaused {
		return nil, ErrPoolPaused
	}

	var staticExtra StaticExtra
	if err := json.Unmarshal([]byte(ep.StaticExtra), &staticExtra); err != nil {
		return nil, err
	}

	if ep.Tokens[0].Decimals == 0 || ep.Tokens[1].Decimals == 0 {
		return nil, ErrZeroDecimals
	}

	tokens := lo.Map(ep.Tokens, func(t *entity.PoolToken, _ int) string { return t.Address })
	reserves := lo.Map(ep.Reserves, func(r string, _ int) *big.Int { return bignum.NewBig(r) })

	s := &PoolSimulator{
		Info: pool.PoolInfo{
			Address:     ep.Address,
			Exchange:    ep.Exchange,
			Type:        ep.Type,
			Tokens:      tokens,
			Reserves:    reserves,
			BlockNumber: ep.BlockNumber,
		},
		Extra:       extra,
		StaticExtra: staticExtra,
		reserves:    [2]*uint256.Int{uint256.MustFromDecimal(ep.Reserves[0]), uint256.MustFromDecimal(ep.Reserves[1])},
		precision:   big256.TenPow(18 + ep.Tokens[1].Decimals - ep.Tokens[0].Decimals),
	}
	if params.Opts.StaleCheck {
		s.SetExpiresAt(pool.StaleAt(ep.Timestamp, MaxAge))
	}
	return s, nil
}

// CalcAmountOut computes the output amount for an exact-input swap.
//
// Formula (mirrors the on-chain HyperAMM swap path, verified wei-exact against
// the executor call HyperAMMSwapRouter.swap(DirectSwapParams) and its fill
// boundaries; see TestPoolSimulator_ExecutorPath):
//
//	amountInAfterFee = amountIn × 10000 / (10000 + feeBps)
//	amountOut        = amountInAfterFee × fairPrice / 1e18
//
// where feeBps is interpolated from the tracked fee curve at amountIn and
// fairPrice is `SwapFeeModule.fairPriceInScale18(isZeroToOne)`.  The premium
// adjustment is already folded into the fair price by the fee module.
func (s *PoolSimulator) CalcAmountOut(params pool.CalcAmountOutParams) (*pool.CalcAmountOutResult, error) {
	tokenIn, tokenOut := params.TokenAmountIn.Token, params.TokenOut
	indexIn, indexOut := s.GetTokenIndex(tokenIn), s.GetTokenIndex(tokenOut)
	if indexIn < 0 || indexOut < 0 {
		return nil, ErrInvalidToken
	}

	fairPrice := s.FairPriceFrom[indexIn]
	if fairPrice == nil || fairPrice.IsZero() {
		return nil, ErrZeroFairPrice
	}

	var amountIn uint256.Int
	if overflow := amountIn.SetFromBig(params.TokenAmountIn.Amount); overflow || amountIn.IsZero() {
		return nil, ErrZeroAmountIn
	}

	feeBps, err := s.feeFor(indexIn, &amountIn)
	if err != nil {
		return nil, err
	}
	if feeBps >= 10000 {
		// Fee >= 100 % – refuse to quote.
		return nil, ErrZeroAmountOut
	}
	// The chain treats the fee as a markup on the input: it divides by
	// (10000 + feeBps) rather than deducting feeBps from the input.
	var bpsPlusFee uint256.Int
	bpsPlusFee.AddUint64(big256.UBasisPoint, feeBps)

	b := &calcAmountOutBacking{}
	big256.MulDivDown(&b.netIn, &amountIn, big256.UBasisPoint, &bpsPlusFee)

	// Apply the oracle price.
	var amountOut uint256.Int
	if indexIn == 0 {
		// amountOut = amountInAfterFee * pricePrec / fairPrice
		big256.MulDivDown(&amountOut, &b.netIn, s.precision, fairPrice)
	} else {
		// amountOut = amountInAfterFee * fairPrice / pricePrec
		big256.MulDivDown(&amountOut, &b.netIn, fairPrice, s.precision)
	}
	if amountOut.IsZero() {
		return nil, ErrZeroAmountOut
	}

	// Check that the pool has enough reserve to cover the output.
	if reserveOut := s.reserves[indexOut]; amountOut.Gt(reserveOut) {
		return nil, ErrInsufficientReserve
	}

	b.out = pool.TokenAmount{Token: tokenOut, Amount: big256.ToBigBacked(&b.outBI, &b.outWords, &amountOut)}
	b.fee = pool.TokenAmount{Token: tokenIn, Amount: big256.ToBigBacked(&b.feeBI, &b.feeWords, big256.U0)}
	b.res = pool.CalcAmountOutResult{
		TokenAmountOut: &b.out,
		Fee:            &b.fee,
		Gas:            defaultGas,
		SwapInfo:       SwapInfo{AmountInAfterFee: &b.netIn},
	}
	return &b.res, nil
}

// calcAmountOutBacking holds everything a CalcAmountOut result points to, so a quote costs
// one allocation (SwapInfo is a single-pointer struct and boxes into the interface for free).
type calcAmountOutBacking struct {
	res                pool.CalcAmountOutResult
	out, fee           pool.TokenAmount
	netIn              uint256.Int
	outBI, feeBI       big.Int
	outWords, feeWords [4]big.Word
}

// CloneState returns a deep copy of the simulator.
func (s *PoolSimulator) CloneState() pool.IPoolSimulator {
	cloned := *s
	return &cloned
}

// UpdateBalance adjusts the in-memory reserves after a swap is included in a
// route plan. The lens liquidity is backed by an async HyperCore hedge, so it
// does not follow simple reserve arithmetic: token1 input is never credited
// (the lens may not grow token1 inventory at all), and token0 input is credited
// net of fee, a lower bound of the observed credit. This keeps every output cap
// at or below what the lens reports after the swap.
func (s *PoolSimulator) UpdateBalance(params pool.UpdateBalanceParams) {
	indexIn, indexOut := s.GetTokenIndex(params.TokenAmountIn.Token), s.GetTokenIndex(params.TokenAmountOut.Token)
	amountOut, _ := uint256.FromBig(params.TokenAmountOut.Amount)
	s.reserves[indexOut] = new(uint256.Int).Sub(s.reserves[indexOut], amountOut)
	if indexIn == 0 {
		if si, ok := params.SwapInfo.(SwapInfo); ok && si.AmountInAfterFee != nil {
			s.reserves[0] = new(uint256.Int).Add(s.reserves[0], si.AmountInAfterFee)
		}
	}
	// Carry the gross input consumed per direction into the next fee lookup; an
	// opposite-direction swap does not reset it (that only over-fees, conservative).
	consumed, _ := uint256.FromBig(params.TokenAmountIn.Amount)
	if c := s.consumed[indexIn]; c != nil {
		consumed.Add(consumed, c)
	}
	s.consumed[indexIn] = consumed
}

// GetMetaInfo returns the direction flag needed by the transaction builder.
func (s *PoolSimulator) GetMetaInfo(tokenIn, _ string) any {
	return MetaInfo{
		ApprovalAddress: Router,
		BlockNumber:     s.Info.BlockNumber,
		IsZeroToOne:     tokenIn == s.GetTokens()[0],
	}
}
