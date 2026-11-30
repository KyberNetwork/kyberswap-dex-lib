package aquaspace

import (
	"github.com/ethereum/go-ethereum/common"
	"github.com/holiman/uint256"

	uniswapv3 "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/uniswap/v3"
)

var (
	pips       = uint256.NewInt(1_000_000)
	authorPips = uint256.NewInt(authorFeePips)
)

func (h *Hook) quote(zeroForOne bool, amountIn uint256.Int) (uint256.Int, swapState, int, error) {
	state := h.State
	var gross uint256.Int
	if (h.Venue == common.Address{}) || h.Fee >= uint32(uniswapv3.FeeMax) || h.TickSpacing <= 0 ||
		state.Price.Lt(uniswapv3.MinSqrtRatioU256) || state.Price.Gt(uniswapv3.MaxSqrtRatioU256) ||
		state.Liquidity.BitLen() > 128 {
		return gross, state, 0, ErrInvalidState
	}
	in, out := 0, 1
	if !zeroForOne {
		in, out = 1, 0
	}
	if !state.Balances[in].Eq(&state.Reserves[in]) {
		return gross, state, 0, ErrUnreconciled
	}
	var nextReserveIn uint256.Int
	if _, overflow := nextReserveIn.AddOverflow(&state.Reserves[in], &amountIn); overflow || nextReserveIn.BitLen() > 128 {
		return gross, state, 0, ErrInvalidAmount
	}

	nearest := h.Ticks[state.Nearest]
	if nearest == nil {
		return gross, state, 0, ErrInsufficientDepth
	}
	next := state.Nearest
	if !zeroForOne {
		next = nearest.Next
	}
	crosses := 0
	remaining := amountIn
	takerFee := uint256.NewInt(uint64(h.Fee))
	for !remaining.IsZero() {
		var boundary uint256.Int
		if err := uniswapv3.GetSqrtRatioAtTick(next, &boundary); err != nil {
			return gross, state, 0, err
		}
		if (zeroForOne && boundary.Gt(&state.Price)) || (!zeroForOne && boundary.Lt(&state.Price)) {
			return gross, state, 0, ErrInvalidState
		}

		newPrice := boundary
		cross := true
		if !state.Liquidity.IsZero() {
			var maxIn, stepOut, fee uint256.Int
			inDelta, outDelta := uniswapv3.GetAmount0DeltaV2, uniswapv3.GetAmount1DeltaV2
			if !zeroForOne {
				inDelta, outDelta = outDelta, inDelta
			}
			if err := inDelta(&state.Price, &boundary, &state.Liquidity, false, &maxIn); err != nil {
				return gross, state, 0, err
			}
			// AquaQuote crosses on equality only in the increasing direction.
			cross = remaining.Gt(&maxIn) || (!zeroForOne && remaining.Eq(&maxIn))
			if cross {
				remaining.Sub(&remaining, &maxIn)
			} else {
				if err := uniswapv3.GetNextSqrtPriceFromInput(&state.Price, &state.Liquidity, &remaining,
					zeroForOne, &newPrice); err != nil {
					return gross, state, 0, err
				}
				if zeroForOne && (newPrice.Lt(&boundary) || !newPrice.Lt(&state.Price)) {
					// AquaQuote also uses the overflow fallback for a non-decreasing rounded price.
					var padded, denominator uint256.Int
					padded.Lsh(&state.Liquidity, 96)
					denominator.Div(&padded, &state.Price).Add(&denominator, &remaining)
					uniswapv3.DivRoundingUp(&padded, &denominator, &newPrice)
				}
				remaining.Clear()
			}
			if err := outDelta(&state.Price, &newPrice, &state.Liquidity, false, &stepOut); err != nil {
				return gross, state, 0, err
			}
			if err := uniswapv3.MulDivRoundingUpV2(&stepOut, takerFee, pips, &fee); err != nil {
				return gross, state, 0, err
			}
			stepOut.Sub(&stepOut, &fee)
			if _, overflow := gross.AddOverflow(&gross, &stepOut); overflow {
				return gross, state, 0, ErrInvalidAmount
			}
		}
		state.Price = newPrice
		if !cross {
			break
		}

		crosses++
		crossed := h.Ticks[next]
		if crossed == nil || crosses > maxCrosses || next <= uniswapv3.MinTick || next >= uniswapv3.MaxTick {
			return gross, state, 0, ErrInsufficientDepth
		}
		if next%h.TickSpacing != 0 || crossed.Previous >= next || crossed.Next <= next {
			return gross, state, 0, ErrInvalidState
		}
		// AquaSpace segregates lower and upper ticks by parity, so its stored liquidity is unsigned.
		lower := (next/h.TickSpacing)%2 == 0
		if lower != zeroForOne {
			if _, overflow := state.Liquidity.AddOverflow(&state.Liquidity, &crossed.Liquidity); overflow ||
				state.Liquidity.BitLen() > 128 {
				return gross, state, 0, ErrInvalidState
			}
		} else if _, underflow := state.Liquidity.SubOverflow(&state.Liquidity, &crossed.Liquidity); underflow {
			return gross, state, 0, ErrInvalidState
		}
		if zeroForOne {
			state.Nearest, next = crossed.Previous, crossed.Previous
		} else {
			state.Nearest, next = next, crossed.Next
		}
	}

	if gross.IsZero() || gross.BitLen() > 127 || gross.Gt(&state.Reserves[out]) || gross.Gt(&state.Balances[out]) {
		return gross, state, 0, ErrInsufficientDepth
	}
	state.Reserves[in], state.Balances[in] = nextReserveIn, nextReserveIn
	state.Reserves[out].Sub(&state.Reserves[out], &gross)
	state.Balances[out].Sub(&state.Balances[out], &gross)

	var fee uint256.Int
	// The hook bounds gross to int128.max, so multiplying by 300 fits in uint256.
	fee.Mul(&gross, authorPips).Div(&fee, pips)
	gross.Sub(&gross, &fee)
	if protocolFee := h.ProtocolFee[in]; protocolFee != 0 {
		if protocolFee >= uint32(uniswapv3.FeeMax) {
			return gross, state, 0, ErrInvalidState
		}
		if err := uniswapv3.MulDivRoundingUpV2(&gross, uint256.NewInt(uint64(protocolFee)), pips, &fee); err != nil {
			return gross, state, 0, err
		}
		gross.Sub(&gross, &fee)
	}
	if gross.IsZero() {
		return gross, state, 0, ErrInsufficientDepth
	}
	return gross, state, crosses, nil
}
