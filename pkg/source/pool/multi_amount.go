package pool

import (
	"context"

	"github.com/holiman/uint256"
	"github.com/pkg/errors"
	"github.com/rs/zerolog/log"
)

// ErrInvalidAmountsIn is returned for a list of input amounts that is not ascending.
var ErrInvalidAmountsIn = errors.New("amounts in must be ascending")

// AmtOutQuote is the quote of one input amount: what CalcAmtOut returns for it.
type AmtOutQuote struct {
	Result *CalcAmtOutResult
	Err    error
}

// IMultiAmtOutSimulator is implemented by simulators that quote one swap at many input amounts for less than one
// CalcAmtOut per amount, for example by walking the pool's liquidity once for all of them. Each quote is the one
// CalcAmtOut returns for its amount, bit for bit, error included.
//
// Callers use CalcAmtOuts below rather than this interface directly: it falls back to CalcAmtOut per amount for
// simulators without an implementation of their own.
type IMultiAmtOutSimulator interface {
	IPoolSim

	// CalcAmtOuts quotes param's swap at each of amountsIn, which must be ascending (equal neighbours allowed);
	// otherwise it returns ErrInvalidAmountsIn. param.TokenAmountIn.Amount is ignored. The simulator's state does
	// not change.
	CalcAmtOuts(param CalcAmtOutParams, amountsIn []uint256.Int) ([]AmtOutQuote, error)

	// MultiAmtOutSimulator returns the simulator whose CalcAmtOut the quotes match, which is the receiver. A type
	// that embeds an implementation and changes CalcAmtOut also inherits CalcAmtOuts, which does not know the
	// change; its inherited MultiAmtOutSimulator returns the embedded simulator rather than itself, so CalcAmtOuts
	// below can tell and quote it one amount at a time.
	MultiAmtOutSimulator() IPoolSim
}

// ValidateAmountsIn returns ErrInvalidAmountsIn unless amountsIn is ascending (equal neighbours allowed).
func ValidateAmountsIn(amountsIn []uint256.Int) error {
	for i := 1; i < len(amountsIn); i++ {
		if amountsIn[i].Lt(&amountsIn[i-1]) {
			return ErrInvalidAmountsIn
		}
	}
	return nil
}

// CalcAmtOuts quotes the swap of tokenIn for tokenOut at each of amountsIn (ascending, see ValidateAmountsIn): by
// the simulator's own CalcAmtOuts when it has one, otherwise by CalcAmtOut per amount. A panic is recovered: in the
// simulator's CalcAmtOuts, every amount is then quoted by CalcAmtOut; in CalcAmtOut, it is that amount's error.
func CalcAmtOuts(ctx context.Context, sim IPoolSim, tokenIn, tokenOut string, limit SwapLimit,
	amountsIn []uint256.Int) ([]AmtOutQuote, error) {
	if err := ValidateAmountsIn(amountsIn); err != nil {
		return nil, err
	}
	if m, ok := sim.(IMultiAmtOutSimulator); ok {
		quotes, own, err := calcAmtOutsRecovered(ctx, sim, m, tokenIn, tokenOut, limit, amountsIn)
		if own && err == nil {
			return quotes, nil
		} else if own {
			lg := log.Ctx(ctx).Sample(errLogSampler)
			lg.Warn().Err(err).Str("pool", sim.GetAddress()).Msg("calcAmtOuts failed, quoting one amount at a time")
		}
	}
	quotes := make([]AmtOutQuote, len(amountsIn))
	for i := range amountsIn {
		quotes[i].Result, quotes[i].Err = calcAmtOutRecovered(ctx, sim, CalcAmtOutParams{
			TokenAmountIn: TokenAmt{Token: tokenIn, Amount: amountsIn[i]}, TokenOut: tokenOut, Limit: limit})
	}
	return quotes, nil
}

// calcAmtOutsRecovered is m.CalcAmtOuts when m's implementation is sim's own (own), with a panic turned into an
// error. The check sits under the recover too: comparing interfaces panics on an uncomparable simulator type.
func calcAmtOutsRecovered(ctx context.Context, sim IPoolSim, m IMultiAmtOutSimulator, tokenIn, tokenOut string,
	limit SwapLimit, amountsIn []uint256.Int) (quotes []AmtOutQuote, own bool, err error) {
	defer func() {
		if r := recover(); r != nil {
			quotes, err = nil, errors.Errorf("calcAmtOuts panicked: %v", r)
			lg := log.Ctx(ctx).Sample(errLogSampler)
			lg.Warn().Stack().Err(err).Str("pool", sim.GetAddress()).Send()
		}
	}()
	if own = m.MultiAmtOutSimulator() == sim; !own {
		return nil, false, nil
	}
	quotes, err = m.CalcAmtOuts(CalcAmtOutParams{TokenAmountIn: TokenAmt{Token: tokenIn}, TokenOut: tokenOut,
		Limit: limit}, amountsIn)
	if err == nil && len(quotes) != len(amountsIn) {
		err = errors.Errorf("calcAmtOuts returned %d quotes for %d amounts", len(quotes), len(amountsIn))
	}
	return quotes, own, err
}

// calcAmtOutRecovered is sim.CalcAmtOut with a panic turned into an error, as CalcAmountOut does.
func calcAmtOutRecovered(ctx context.Context, sim IPoolSim, param CalcAmtOutParams) (res *CalcAmtOutResult,
	err error) {
	defer func() {
		if r := recover(); r != nil {
			res, err = nil, errors.Errorf("calcAmountOut panicked: %v", r)
			lg := log.Ctx(ctx).Sample(errLogSampler)
			lg.Warn().Stack().Err(err).Str("pool", sim.GetAddress()).Send()
		}
	}()
	return sim.CalcAmtOut(param)
}
