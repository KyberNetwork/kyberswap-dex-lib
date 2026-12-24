package gohm

import (
	"slices"
	"strings"

	"github.com/goccy/go-json"
	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
)

// PoolSimulator implements pool.IPoolSimulator for the gOHM (OlympusDAO staking) protocol.
// It supports six swap directions between OHM, sOHM, and gOHM using index-based pricing.
//
// Pricing:
//   - OHM <-> sOHM: 1:1 (both 9-decimal rebasing tokens)
//   - OHM/sOHM -> gOHM: balanceTo(amount, index) = amount * 1e18 / index
//   - gOHM -> OHM/sOHM: balanceFrom(amount, index) = amount * index / 1e18
//
// Binding constraints (enforced per CalcAmountOut):
//   - OHM->sOHM:  amountIn  <= SOHMReserve (staking must hold enough sOHM to transfer out 1:1)
//   - sOHM->OHM:  amountIn  <= OHMReserve  (on-chain require(amount_ <= OHM.balanceOf(this)))
//   - gOHM->OHM:  balanceFrom(amountIn) <= OHMReserve
//   - gOHM->sOHM: balanceFrom(amountIn) <= SOHMReserve
//   - OHM->gOHM:  no staking-balance cap (gOHM.mint is uncapped)
//   - sOHM->gOHM: no staking-balance cap (sOHM circulating supply, not staking balance)
//
// Token positions in pool.Info.Tokens — set by the lister, never reordered.
const (
	idxOHM  = 0
	idxSOHM = 1
	idxGOHM = 2
)

type PoolSimulator struct {
	pool.Sim

	index        *uint256.Int
	warmupPeriod uint64

	// ohmReserve is OHM.balanceOf(staking); sohmReserve is sOHM.balanceOf(staking).
	// Both are fetched by the tracker each refresh cycle and used to enforce
	// binding liquidity caps in CalcAmountOut.
	ohmReserve  *uint256.Int
	sohmReserve *uint256.Int
}

var _ = pool.RegisterFactory0(DexType, NewPoolSimulator)

func NewPoolSimulator(ep entity.Pool) (*PoolSimulator, error) {
	var extra PoolExtra
	if err := json.Unmarshal([]byte(ep.Extra), &extra); err != nil {
		return nil, err
	}

	// Resolve reserve fields. Pools created before the balance-cap change will
	// have nil OHMReserve/SOHMReserve in their serialized Extra. Use zero as a
	// safe sentinel — the cap check treats zero-reserve as "no liquidity available"
	// which correctly blocks routing until the tracker refreshes with real values.
	ohmReserve := extra.OHMReserve
	if ohmReserve == nil {
		ohmReserve = new(uint256.Int)
	}
	sohmReserve := extra.SOHMReserve
	if sohmReserve == nil {
		sohmReserve = new(uint256.Int)
	}
	sim, err := pool.SimFromEntity(ep)
	if err != nil {
		return nil, err
	}
	sim.Info.Address = strings.ToLower(sim.Info.Address)

	return &PoolSimulator{
		Sim:          sim,
		index:        extra.Index,
		warmupPeriod: extra.WarmupPeriod,
		ohmReserve:   ohmReserve,
		sohmReserve:  sohmReserve,
	}, nil
}

func (s *PoolSimulator) CalcAmtOut(params pool.CalcAmtOutParams) (*pool.CalcAmtOutResult, error) {
	tokenIn := strings.ToLower(params.TokenAmountIn.Token)
	tokenOut := strings.ToLower(params.TokenOut)
	// out is call-local: simulators are shared across concurrent requests.
	var out uint256.Int
	amountIn := &params.TokenAmountIn.Amount

	if amountIn.IsZero() {
		return nil, ErrZeroAmount
	}

	action, err := ActionFor(tokenIn, tokenOut, s.Info.Tokens[idxOHM], s.Info.Tokens[idxSOHM], s.Info.Tokens[idxGOHM])
	if err != nil {
		return nil, err
	}

	if action == ActionStakeToSOHM || action == ActionUnstakeSOHM {
		// 1:1 swap — no index arithmetic needed.
		// Cap check: staking must hold enough of the output token.
		//   OHM->sOHM: require amountIn <= sOHM.balanceOf(staking)
		//   sOHM->OHM: require amountIn <= OHM.balanceOf(staking)
		if action == ActionStakeToSOHM {
			if amountIn.Gt(s.sohmReserve) {
				return nil, ErrInsufficientLiquidity
			}
		} else {
			if amountIn.Gt(s.ohmReserve) {
				return nil, ErrInsufficientLiquidity
			}
		}
		gasEstimate := dfGas.Stake
		if action == ActionUnstakeSOHM {
			gasEstimate = dfGas.Unstake
		}
		return &pool.CalcAmtOutResult{
			TokenAmountOut: &pool.TokenAmt{Token: params.TokenOut, Amount: params.TokenAmountIn.Amount},
			Gas:            gasEstimate,
			SwapInfo:       SwapInfo{Action: action},
		}, nil
	}

	if s.warmupPeriod > 0 {
		return nil, ErrWarmupActive
	}

	var gasEstimate int64

	if s.index.IsZero() {
		return nil, ErrIndexZero
	}

	switch action {
	case ActionStakeToGOHM:
		// OHM->gOHM (stake rebasing=false): no staking-balance cap.
		// gOHM.mint is uncapped — the only limit is OHM total supply.
		// balanceTo: result = amountIn * 1e18 / index
		out.Mul(amountIn, number_1e18)
		out.Div(&out, s.index)
		gasEstimate = dfGas.Stake
	case ActionWrap:
		// sOHM->gOHM (wrap): no staking-balance cap.
		// Limited by sOHM circulating supply, not staking balance.
		// balanceTo: result = amountIn * 1e18 / index
		out.Mul(amountIn, number_1e18)
		out.Div(&out, s.index)
		gasEstimate = dfGas.Wrap
	case ActionUnstakeGOHM:
		// gOHM->OHM (unstake rebasing=false): cap on outbound OHM.
		// On-chain: require(amount_ <= OHM.balanceOf(this))
		// The OHM output = balanceFrom(amountIn) = amountIn * index / 1e18.
		// Compute output first, then cap-check.
		out.Mul(amountIn, s.index)
		out.Div(&out, number_1e18)
		if out.Gt(s.ohmReserve) {
			return nil, ErrInsufficientLiquidity
		}
		gasEstimate = dfGas.Unstake
	case ActionUnwrap:
		// gOHM->sOHM (unwrap): cap on outbound sOHM.
		// Staking safeTransfers sOHM to recipient; must hold enough.
		// The sOHM output = balanceFrom(amountIn) = amountIn * index / 1e18.
		// Compute output first, then cap-check.
		out.Mul(amountIn, s.index)
		out.Div(&out, number_1e18)
		if out.Gt(s.sohmReserve) {
			return nil, ErrInsufficientLiquidity
		}
		gasEstimate = dfGas.Unwrap
	default:
		return nil, ErrInvalidTokenIn
	}

	return &pool.CalcAmtOutResult{
		TokenAmountOut: &pool.TokenAmt{Token: params.TokenOut, Amount: out},
		Gas:            gasEstimate,
		SwapInfo:       SwapInfo{Action: action},
	}, nil
}

func (s *PoolSimulator) UpdateState(params pool.UpdateStateParams) {
	info, ok := params.SwapInfo.(SwapInfo)
	if !ok {
		return
	}
	amountIn, amountOut := &params.TokenAmountIn.Amount, &params.TokenAmountOut.Amount

	switch info.Action {
	case ActionStakeToSOHM: // OHM in, sOHM out (1:1).
		s.ohmReserve.Add(s.ohmReserve, amountIn)
		s.sohmReserve.Sub(s.sohmReserve, amountOut)
	case ActionUnstakeSOHM: // sOHM in, OHM out (1:1).
		s.sohmReserve.Add(s.sohmReserve, amountIn)
		s.ohmReserve.Sub(s.ohmReserve, amountOut)
	case ActionStakeToGOHM: // OHM in (held by staking), gOHM out (minted externally).
		s.ohmReserve.Add(s.ohmReserve, amountIn)
	case ActionUnstakeGOHM: // gOHM in (burned externally), OHM out.
		s.ohmReserve.Sub(s.ohmReserve, amountOut)
	case ActionWrap: // sOHM in (held by staking), gOHM out (minted externally).
		s.sohmReserve.Add(s.sohmReserve, amountIn)
	case ActionUnwrap: // gOHM in (burned externally), sOHM out.
		s.sohmReserve.Sub(s.sohmReserve, amountOut)
	}
}

func (s *PoolSimulator) CloneState() pool.IPoolSim {
	cloned := *s
	if s.index != nil {
		cloned.index = new(uint256.Int).Set(s.index)
	}
	if s.ohmReserve != nil {
		cloned.ohmReserve = new(uint256.Int).Set(s.ohmReserve)
	}
	if s.sohmReserve != nil {
		cloned.sohmReserve = new(uint256.Int).Set(s.sohmReserve)
	}
	cloned.Info.Reserves = slices.Clone(s.Info.Reserves)
	return &cloned
}

func (s *PoolSimulator) GetMetaInfo(_ string, _ string) any {
	return PoolMeta{
		BlockNumber: s.Info.BlockNumber,
		OHM:         s.Info.Tokens[idxOHM],
		SOHM:        s.Info.Tokens[idxSOHM],
		GOHM:        s.Info.Tokens[idxGOHM],
	}
}

func ActionFor(tokenIn, tokenOut, ohm, sohm, gohm string) (Action, error) {
	switch tokenIn {
	case ohm:
		switch tokenOut {
		case sohm:
			return ActionStakeToSOHM, nil
		case gohm:
			return ActionStakeToGOHM, nil
		}
		return 0, ErrInvalidTokenOut
	case sohm:
		switch tokenOut {
		case ohm:
			return ActionUnstakeSOHM, nil
		case gohm:
			return ActionWrap, nil
		}
		return 0, ErrInvalidTokenOut
	case gohm:
		switch tokenOut {
		case ohm:
			return ActionUnstakeGOHM, nil
		case sohm:
			return ActionUnwrap, nil
		}
		return 0, ErrInvalidTokenOut
	}
	return 0, ErrInvalidTokenIn
}
