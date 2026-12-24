package vaultT1

import (
	"slices"
	"strings"

	"github.com/goccy/go-json"
	"github.com/holiman/uint256"
	"github.com/samber/lo"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/big256"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/valueobject"
)

type PoolSimulator struct {
	pool.Sim
	StaticExtra
	Ratio *uint256.Int
}

var _ = pool.RegisterFactory0(DexType, NewPoolSimulator)

func NewPoolSimulator(entityPool entity.Pool) (*PoolSimulator, error) {
	var extra PoolExtra
	if err := json.Unmarshal([]byte(entityPool.Extra), &extra); err != nil {
		return nil, err
	}

	var staticExtra StaticExtra
	if err := json.Unmarshal([]byte(entityPool.StaticExtra), &staticExtra); err != nil {
		return nil, err
	}

	sim, err := pool.SimFromEntity(entityPool)
	if err != nil {
		return nil, err
	}

	return &PoolSimulator{
		Sim:         sim,
		StaticExtra: staticExtra,
		Ratio:       extra.Ratio,
	}, nil
}

func (s *PoolSimulator) CalcAmtOut(param pool.CalcAmtOutParams) (*pool.CalcAmtOutResult, error) {
	if param.TokenAmountIn.Amount.IsZero() {
		return nil, ErrInvalidAmountIn
	}
	if s.Ratio == nil {
		return nil, ErrInvalidRatio
	}

	reserveTokenOut, err := s.getReserveForToken(param.TokenOut)
	if err != nil {
		return nil, err
	}

	// ratio is scaled in 1e27. A quotient above 2^256 exceeds any reserve.
	var amountOut uint256.Int
	if _, overflow := amountOut.MulDivOverflow(&param.TokenAmountIn.Amount, s.Ratio, big256.TenPow(27)); overflow ||
		amountOut.Gt(reserveTokenOut) {
		return nil, ErrInsufficientReserve
	}

	return &pool.CalcAmtOutResult{
		TokenAmountOut: &pool.TokenAmt{Token: param.TokenOut, Amount: amountOut},
		Gas:            defaultGas.Liquidate,
		SwapInfo:       s.StaticExtra,
	}, nil
}

func (s *PoolSimulator) UpdateState(params pool.UpdateStateParams) {
	input, output := params.TokenAmountIn, params.TokenAmountOut
	for i := range s.Info.Tokens {
		if s.Info.Tokens[i] == input.Token {
			s.Info.Reserves[i].Add(&s.Info.Reserves[i], &input.Amount)
		}
		if s.Info.Tokens[i] == output.Token {
			s.Info.Reserves[i].Sub(&s.Info.Reserves[i], &output.Amount) // the quote rejects amountOut > reserve
		}
	}
}

// CloneState copies the reserves slice UpdateState writes by index.
func (s *PoolSimulator) CloneState() pool.IPoolSim {
	cloned := *s
	cloned.Info.Reserves = slices.Clone(s.Info.Reserves)
	return &cloned
}

func (s *PoolSimulator) GetMetaInfo(tokenIn, tokenOut string) any {
	return PoolMeta{
		BlockNumber:     s.Info.BlockNumber,
		ApprovalAddress: s.GetApprovalAddress(tokenIn, tokenOut),
	}
}

func (s *PoolSimulator) GetApprovalAddress(tokenIn, _ string) string {
	return lo.Ternary(valueobject.IsNative(tokenIn), "", s.GetAddress())
}

func (s *PoolSimulator) CanSwapFrom(address string) []string {
	return s.CanSwapTo(address)
}

func (s *PoolSimulator) CanSwapTo(address string) []string {
	if strings.EqualFold(address, s.Info.Tokens[1]) {
		return []string{}
	}

	result := make([]string, 0, len(s.Info.Tokens))
	var tokenIndex = s.GetTokenIndex(address)
	for i := 0; i < len(s.Info.Tokens); i++ {
		if i != tokenIndex {
			result = append(result, s.Info.Tokens[i])
		}
	}

	return result
}

func (s *PoolSimulator) SwapReceiveNativeIn(tokenIn, _ string, chainId valueobject.ChainID) bool {
	return valueobject.IsWrappedNative(tokenIn, chainId)
}

func (s *PoolSimulator) SwapReturnNativeOut(_, tokenOut string, chainId valueobject.ChainID) bool {
	return valueobject.IsWrappedNative(tokenOut, chainId)
}

// Helper function to get reserve for a specific token
func (s *PoolSimulator) getReserveForToken(token string) (*uint256.Int, error) {
	if idx := s.GetTokenIndex(token); idx >= 0 {
		return &s.Info.Reserves[idx], nil
	}

	return nil, ErrTokenNotFound
}
