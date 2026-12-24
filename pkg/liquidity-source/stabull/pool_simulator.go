package stabull

import (
	"errors"

	"github.com/goccy/go-json"
	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/big256"
)

type PoolSimulator struct {
	pool.Sim
	decs     [2]*uint256.Int
	reserves [2]uint256.Int
	Extra
}

var _ = pool.RegisterFactory0(DexType, NewPoolSimulator)

func NewPoolSimulator(ep entity.Pool) (*PoolSimulator, error) {
	var extra Extra
	if err := json.Unmarshal([]byte(ep.Extra), &extra); err != nil {
		return nil, err
	}

	sim, err := pool.SimFromEntity(ep)
	if err != nil {
		return nil, err
	}

	return &PoolSimulator{
		Sim:      sim,
		reserves: [2]uint256.Int{sim.Info.Reserves[0], sim.Info.Reserves[1]},
		decs:     [2]*uint256.Int{big256.TenPow(ep.Tokens[0].Decimals), big256.TenPow(ep.Tokens[1].Decimals)},
		Extra:    extra,
	}, nil
}

// CalcAmountOut calculates the expected output amount for a given input
// Uses cached reserve and curve parameter state from pool tracker
//
// implements the Stabull curve swap calculation logic
// Stabull uses a sophisticated invariant-based curve with oracle integration
// The actual contract uses viewOriginSwap(origin, target, amount) which implements:
// 1. Hybrid constant product and constant sum invariant
// 2. Dynamic pricing based on pool balance vs oracle rate
// 3. Curve parameters (alpha, beta, delta, epsilon, lambda) define the shape
// 4. Dynamic fee based on epsilon and pool imbalance
//
// We implement the curve math using the greek parameters from pool state
func (s *PoolSimulator) CalcAmtOut(param pool.CalcAmtOutParams) (*pool.CalcAmtOutResult, error) {
	tokenAmountIn, tokenOut := param.TokenAmountIn, param.TokenOut
	indexIn, indexOut := s.GetTokenIndex(tokenAmountIn.Token), s.GetTokenIndex(tokenOut)
	if indexIn < 0 || indexOut < 0 || indexIn == indexOut {
		return nil, ErrInvalidToken
	}

	amountIn := tokenAmountIn.Amount // a copy: the numeraire conversion overwrites it
	if amountIn.Sign() <= 0 {
		return nil, ErrInvalidAmount
	}

	reserveIn, reserveOut := &s.reserves[indexIn], &s.reserves[indexOut]
	if reserveIn.Sign() <= 0 {
		return nil, errors.New("insufficient reserve in")
	} else if reserveOut.Sign() <= 0 {
		return nil, errors.New("insufficient reserve out")
	}

	inputOracleRate, outputOracleRate := s.OracleRates[indexIn], s.OracleRates[indexOut]
	if inputOracleRate == nil || inputOracleRate.Sign() <= 0 {
		if indexIn == 0 {
			return nil, errors.New("missing or invalid BaseOracleRate for input token")
		}
		return nil, errors.New("missing or invalid QuoteOracleRate for input token")
	} else if outputOracleRate == nil || outputOracleRate.Sign() <= 0 {
		if indexOut == 0 {
			return nil, errors.New("missing or invalid BaseOracleRate for output token")
		}
		return nil, errors.New("missing or invalid QuoteOracleRate for output token")
	}

	// Convert input to numeraire: (amountIn * inputOracleRate) / 1e8
	amtInNumeraire, _ := amountIn.MulDivOverflow(&amountIn, inputOracleRate, OracleDecimals)
	amtInNumeraire = divu(amtInNumeraire, s.decs[indexIn])

	var tmp1, tmp2 uint256.Int
	tmp1.MulDivOverflow(reserveIn, inputOracleRate, OracleDecimals)
	resInNumeraire := divu(&tmp1, s.decs[indexIn])

	tmp2.MulDivOverflow(reserveOut, outputOracleRate, OracleDecimals)
	resOutNumeraire := divu(&tmp2, s.decs[indexOut])

	// Use the Stabull curve formula with greek parameters
	amtOutNumeraire, err := calculateTrade(amtInNumeraire, resInNumeraire, resOutNumeraire, s.Alpha, s.Beta, s.Delta,
		s.Lambda)
	if err != nil {
		return nil, err
	}
	// Apply epsilon fee: result = result * (ONE - epsilon) / ONE
	// In the contract: _amt = _amt.us_mul(ONE - curve.epsilon)
	fee := tmp1.Sub(big256.U2Pow64, s.Epsilon)
	amtOutNumeraire = usMul(amtOutNumeraire, fee)

	amountOut := mulu(amtOutNumeraire, s.decs[indexOut])
	// Convert output from numeraire to token decimals: (amountOutNumeraire * 1e8) / outputOracleRate
	amountOut.MulDivOverflow(amountOut, OracleDecimals, outputOracleRate)

	return &pool.CalcAmtOutResult{
		TokenAmountOut: &pool.TokenAmt{Token: tokenOut, Amount: *amountOut},
		Gas:            defaultGas,
	}, nil
}

func (s *PoolSimulator) CloneState() pool.IPoolSim {
	cloned := *s
	return &cloned
}

func (s *PoolSimulator) UpdateState(params pool.UpdateStateParams) {
	indexIn, indexOut := s.GetTokenIndex(params.TokenAmountIn.Token), s.GetTokenIndex(params.TokenAmountOut.Token)
	if indexIn < 0 || indexOut < 0 {
		return
	}

	s.reserves[indexIn].Add(&s.reserves[indexIn], &params.TokenAmountIn.Amount)
	// cannot wrap for a quoted swap: calculateTrade rejects an output of reserveOut or more
	s.reserves[indexOut].Sub(&s.reserves[indexOut], &params.TokenAmountOut.Amount)
}

// GetMetaInfo returns metadata about the pool
func (s *PoolSimulator) GetMetaInfo(_, _ string) any {
	return pool.MetaInfo{BlockNumber: s.Info.BlockNumber}
}
