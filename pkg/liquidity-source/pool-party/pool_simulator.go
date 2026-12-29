package poolparty

import (
	"errors"
	"strings"

	"github.com/goccy/go-json"
	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/big256"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/valueobject"
)

type PoolSimulator struct {
	pool.Sim
	Extra
}

var _ = pool.RegisterFactory0(DexType, NewPoolSimulator)

var (
	ErrPoolNotAvailable      = errors.New("pool is currently not available")
	ErrInsufficientLiquidity = errors.New("amount exceeds available tokens")
	ErrInvalidRateToETH      = errors.New("invalid rate to ETH")
	ErrBalanceCallFailed     = errors.New("balanceOf call failed")
)

func NewPoolSimulator(entityPool entity.Pool) (*PoolSimulator, error) {
	sim, err := pool.SimFromEntity(entityPool)
	if err != nil {
		return nil, err
	}
	sim.Info.Address = strings.ToLower(sim.Info.Address)

	var extra Extra
	if err := json.Unmarshal([]byte(entityPool.Extra), &extra); err != nil {
		return nil, err
	}

	return &PoolSimulator{
		Sim:   sim,
		Extra: extra,
	}, nil
}

// Can only support sell ETH, buy target token
func (s *PoolSimulator) CanSwapFrom(token string) []string {
	if token == s.Info.Tokens[0] {
		return []string{s.Info.Tokens[1]}
	}

	return nil
}

func (s *PoolSimulator) CanSwapTo(token string) []string {
	if token == s.Info.Tokens[1] {
		return []string{s.Info.Tokens[0]}
	}

	return nil
}

func (s *PoolSimulator) CalcAmtOut(param pool.CalcAmtOutParams) (*pool.CalcAmtOutResult, error) {
	if !s.IsVisible || s.PoolStatus != poolStatusActive {
		return nil, ErrPoolNotAvailable
	}

	if s.RateToETH.IsZero() {
		return nil, ErrInvalidRateToETH
	}

	// An overflow of either step is far above PublicAmountAvailable.
	var amountOut, boostPrice uint256.Int
	if _, overflow := amountOut.MulDivOverflow(&param.TokenAmountIn.Amount, big256.BONE, s.RateToETH); overflow {
		return nil, ErrInsufficientLiquidity
	}

	if s.BoostPriceBps >= 0 {
		boostPrice.SetUint64(uint64(s.BoostPriceBps))
		big256.MulDivDown(&boostPrice, &amountOut, &boostPrice, big256.UBasisPoint)
		if _, overflow := amountOut.AddOverflow(&amountOut, &boostPrice); overflow {
			return nil, ErrInsufficientLiquidity
		}
	} else { // floor of a negative boost rounds its magnitude up
		boostPrice.SetUint64(uint64(-s.BoostPriceBps))
		big256.MulDivUp(&boostPrice, &amountOut, &boostPrice, big256.UBasisPoint)
		if _, underflow := amountOut.SubOverflow(&amountOut, &boostPrice); underflow {
			return nil, ErrInsufficientLiquidity
		}
	}

	if amountOut.Gt(s.PublicAmountAvailable) {
		return nil, ErrInsufficientLiquidity
	}

	return &pool.CalcAmtOutResult{
		TokenAmountOut: &pool.TokenAmt{
			Token:  s.Info.Tokens[1],
			Amount: amountOut,
		},
		Gas: defaultGas,
	}, nil
}

func (s *PoolSimulator) CloneState() pool.IPoolSim {
	cloned := *s
	return &cloned
}

func (s *PoolSimulator) UpdateState(params pool.UpdateStateParams) {
	// Reassigned, not written in place: clones share the pointer. A quoted amountOut never exceeds it;
	// floor at zero for any other.
	available := new(uint256.Int)
	if params.TokenAmountOut.Amount.Lt(s.PublicAmountAvailable) {
		available.Sub(s.PublicAmountAvailable, &params.TokenAmountOut.Amount)
	}
	s.PublicAmountAvailable = available
}

func (s *PoolSimulator) GetMetaInfo(_, _ string) any {
	return MetaInfo{Exchange: s.Exchange, BlockNumber: s.Info.BlockNumber}
}

func (s *PoolSimulator) SwapReceiveNativeIn(_, _ string, _ valueobject.ChainID) bool {
	return true // Only support wrap native in
}

func (s *PoolSimulator) SwapReturnNativeOut(_, _ string, _ valueobject.ChainID) bool {
	return false
}
