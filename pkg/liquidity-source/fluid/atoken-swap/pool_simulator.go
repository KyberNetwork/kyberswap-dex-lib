package atokenswap

import (
	"slices"

	"github.com/goccy/go-json"
	"github.com/holiman/uint256"
	"github.com/samber/lo"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/big256"
)

type PoolSimulator struct {
	pool.Sim
	Extra
	shortSymbols []string
}

var _ = pool.RegisterFactory0(DexType, NewPoolSimulator)

func NewPoolSimulator(entityPool entity.Pool) (*PoolSimulator, error) {
	var extra Extra
	if err := json.Unmarshal([]byte(entityPool.Extra), &extra); err != nil {
		return nil, err
	}

	prefixLen := len(entityPool.Tokens[0].Symbol) - 4
	sim, err := pool.SimFromEntity(entityPool)
	if err != nil {
		return nil, err
	}

	return &PoolSimulator{
		Sim:   sim,
		Extra: extra,
		shortSymbols: lo.Map(entityPool.Tokens[1:], func(token *entity.PoolToken, _ int) string {
			return token.Symbol[prefixLen:]
		}),
	}, nil
}

func (s *PoolSimulator) CalcAmtOut(param pool.CalcAmtOutParams) (*pool.CalcAmtOutResult, error) {
	// Check if contract is paused
	if s.Paused {
		return nil, ErrContractPaused
	}

	amountIn := &param.TokenAmountIn.Amount
	if amountIn.IsZero() {
		return nil, ErrInvalidAmountIn
	}

	idxIn, idxOut := s.GetTokenIndex(param.TokenAmountIn.Token), s.GetTokenIndex(param.TokenOut)
	if idxIn == -1 || idxOut == -1 {
		return nil, ErrInvalidToken
	}

	// idxOut must be >= 1 (output tokens are at index 1, 2, ...)
	if idxOut < 1 || idxOut-1 >= len(s.OutputStates) {
		return nil, ErrInvalidToken
	}

	state := s.OutputStates[idxOut-1]

	// Check if amountIn exceeds maxSwap
	if amountIn.Cmp(state.MaxSwap) > 0 {
		return nil, ErrExcessiveSwapAmount
	}

	// Calculate amountOut using rate with premium
	amountOut, err := s.calculateAmountOut(amountIn, state.RateWithPremium, state.AvailableLiquidity)
	if err != nil {
		return nil, err
	}

	return &pool.CalcAmtOutResult{
		TokenAmountOut: &pool.TokenAmt{Token: param.TokenOut, Amount: *amountOut},
		Gas:            defaultGas,
		SwapInfo:       SwapInfo{ShortSymbol: s.shortSymbols[idxOut-1]},
	}, nil
}

func (s *PoolSimulator) CalcAmtIn(param pool.CalcAmtInParams) (*pool.CalcAmtInResult, error) {
	// Check if contract is paused
	if s.Paused {
		return nil, ErrContractPaused
	}

	amountOut := &param.TokenAmountOut.Amount
	if amountOut.IsZero() {
		return nil, ErrInvalidAmountOut
	}

	idxIn, idxOut := s.GetTokenIndex(param.TokenIn), s.GetTokenIndex(param.TokenAmountOut.Token)
	if idxIn == -1 || idxOut == -1 {
		return nil, ErrInvalidToken
	}

	// idxOut must be >= 1 (output tokens are at index 1, 2, ...)
	if idxOut < 1 || idxOut-1 >= len(s.OutputStates) {
		return nil, ErrInvalidToken
	}

	state := s.OutputStates[idxOut-1]

	// Calculate amountIn using rate with premium (reverse calculation)
	amountIn, err := s.calculateAmountIn(amountOut, state.RateWithPremium, state.AvailableLiquidity)
	if err != nil {
		return nil, err
	}

	// Check if amountIn exceeds maxSwap
	if amountIn.Cmp(state.MaxSwap) > 0 {
		return nil, ErrExcessiveSwapAmount
	}

	return &pool.CalcAmtInResult{
		TokenAmountIn: &pool.TokenAmt{Token: param.TokenIn, Amount: *amountIn},
		Gas:           defaultGas,
		SwapInfo:      SwapInfo{ShortSymbol: s.shortSymbols[idxOut-1]},
	}, nil
}

func (s *PoolSimulator) CloneState() pool.IPoolSim {
	cloned := *s
	return &cloned
}

func (s *PoolSimulator) UpdateState(params pool.UpdateStateParams) {
	input, output := params.TokenAmountIn, params.TokenAmountOut
	// Find which output token was swapped
	idxOut := s.GetTokenIndex(output.Token)
	if idxOut < 1 || idxOut-1 >= len(s.OutputStates) {
		return // Invalid output token index
	}

	s.OutputStates = slices.Clone(s.OutputStates)
	state := &s.OutputStates[idxOut-1]

	// Update AvailableLiquidity (subtract output amount) and MaxSwap (subtract input amount).
	// New pointers: the old ones are shared with clones. The quote bounds both amounts.
	state.AvailableLiquidity = new(uint256.Int).Sub(state.AvailableLiquidity, &output.Amount)
	state.MaxSwap = new(uint256.Int).Sub(state.MaxSwap, &input.Amount)
}

func (s *PoolSimulator) CanSwapTo(address string) []string {
	// Can swap TO any output token from the input token
	idx := s.GetTokenIndex(address)
	if idx < 1 {
		return nil
	}
	// Output tokens are at indices 1, 2, ...
	return []string{s.Info.Tokens[0]} // Can swap from input to this output
}

func (s *PoolSimulator) CanSwapFrom(address string) []string {
	// Can swap FROM input token to any output token
	idx := s.GetTokenIndex(address)
	// Input token is at index 0
	if idx == 0 {
		return s.Info.Tokens[1:] // Can swap from input to all outputs
	}
	// Can't swap FROM output tokens
	return nil
}

func (s *PoolSimulator) GetMetaInfo(_, _ string) any {
	return PoolMeta{
		BlockNumber: s.Info.BlockNumber,
	}
}

// calculateAmountOut calculates output amount for a given input amount
// Formula: amountOut = (amountIn * 1e18) / rateWithPremium
func (s *PoolSimulator) calculateAmountOut(amountIn, rateWithPremium, availableLiquidity *uint256.Int) (*uint256.Int,
	error) {
	// Calculate amountOut using rate with premium
	// amountOut = (amountIn * 1e18) / rateWithPremium
	amountOut := big256.MulDiv(amountIn, big256.BONE, rateWithPremium)

	// Check if amountOut exceeds available liquidity
	if amountOut.Cmp(availableLiquidity) > 0 {
		return nil, ErrInsufficientLiquidity
	}

	return amountOut, nil
}

// calculateAmountIn calculates input amount for a given output amount
// Formula: amountIn = (amountOut * rateWithPremium) / 1e18
func (s *PoolSimulator) calculateAmountIn(amountOut, rateWithPremium, availableLiquidity *uint256.Int) (*uint256.Int,
	error) {
	// Check if amountOut exceeds available liquidity
	if amountOut.Cmp(availableLiquidity) > 0 {
		return nil, ErrInsufficientLiquidity
	}

	// Calculate amountIn using rate with premium
	// amountIn = (amountOut * rateWithPremium) / 1e18
	amountIn := big256.MulDiv(amountOut, rateWithPremium, big256.BONE)

	return amountIn, nil
}
