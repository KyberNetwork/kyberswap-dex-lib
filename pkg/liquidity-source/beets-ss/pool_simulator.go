package beets_ss

import (
	"slices"
	"strings"

	"github.com/goccy/go-json"
	"github.com/holiman/uint256"
	"github.com/samber/lo"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/valueobject"
)

type PoolSimulator struct {
	pool.Sim

	totalSupply   *uint256.Int
	totalAssets   *uint256.Int
	depositPaused bool

	gas Gas
}

var _ = pool.RegisterFactory0(DexType, NewPoolSimulator)

func NewPoolSimulator(entityPool entity.Pool) (*PoolSimulator, error) {
	var extra Extra
	if err := json.Unmarshal([]byte(entityPool.Extra), &extra); err != nil {
		return nil, err
	}

	if extra.TotalAssets == nil || extra.TotalSupply == nil {
		return nil, ErrOverflow
	}

	sim, err := pool.SimFromEntity(entityPool)
	if err != nil {
		return nil, err
	}
	sim.Info.Tokens = lo.Map(entityPool.Tokens, func(t *entity.PoolToken, _ int) string { return t.Address })

	return &PoolSimulator{
		Sim:           sim,
		totalAssets:   extra.TotalAssets,
		totalSupply:   extra.TotalSupply,
		depositPaused: extra.DepositPaused,

		gas: defaultGas,
	}, nil
}

func (s *PoolSimulator) CalcAmtOut(param pool.CalcAmtOutParams) (*pool.CalcAmtOutResult, error) {
	var (
		tokenAmountIn = param.TokenAmountIn
		tokenOut      = param.TokenOut
	)

	indexIn, indexOut := s.GetTokenIndex(tokenAmountIn.Token), s.GetTokenIndex(tokenOut)
	if indexIn < 0 || indexOut < 0 {
		return nil, ErrInvalidToken
	}

	amountIn := new(uint256.Int).Set(&tokenAmountIn.Amount)
	if amountIn.IsZero() {
		return nil, ErrInsufficientInputAmount
	}

	amountOut, err := s.deposit(amountIn)
	if err != nil {
		return nil, err
	}

	return &pool.CalcAmtOutResult{
		TokenAmountOut: &pool.TokenAmt{Token: s.Info.Tokens[indexOut], Amount: *amountOut},
		Gas:            s.gas.Swap,
	}, nil
}

func (s *PoolSimulator) deposit(amountIn *uint256.Int) (*uint256.Int, error) {
	if amountIn.Cmp(MIN_DEPOSIT) < 0 {
		return nil, ErrDepositTooSmall
	}

	if s.depositPaused {
		return nil, ErrDepositPaused
	}

	return s.convertToShares(amountIn)
}

// convertToShares reverts on overflow, like the contract's checked assetAmount * totalShares.
func (s *PoolSimulator) convertToShares(assetAmount *uint256.Int) (*uint256.Int, error) {
	if s.totalAssets.IsZero() || s.totalSupply.IsZero() {
		return assetAmount, nil
	}

	shares, overflow := new(uint256.Int).MulOverflow(assetAmount, s.totalSupply)
	if overflow {
		return nil, ErrOverflow
	}

	return shares.Div(shares, s.totalAssets), nil
}

func (s *PoolSimulator) UpdateState(params pool.UpdateStateParams) {
	indexIn, indexOut := s.GetTokenIndex(params.TokenAmountIn.Token), s.GetTokenIndex(params.TokenAmountOut.Token)
	if indexIn < 0 || indexOut < 0 {
		return
	}

	s.Info.Reserves[indexIn].Add(&s.Info.Reserves[indexIn], &params.TokenAmountIn.Amount)
	if _, underflow := s.Info.Reserves[indexOut].SubOverflow(&s.Info.Reserves[indexOut],
		&params.TokenAmountOut.Amount); underflow {
		s.Info.Reserves[indexOut].Clear()
	}

	s.totalAssets = new(uint256.Int).Add(s.totalAssets, &params.TokenAmountIn.Amount)
	s.totalSupply = new(uint256.Int).Add(s.totalSupply, &params.TokenAmountOut.Amount)
}

func (s *PoolSimulator) CanSwapTo(token string) []string {
	if strings.EqualFold(token, Beets_Staked_Sonic_Address) {
		return []string{strings.ToLower(valueobject.WrappedNativeMap[valueobject.ChainIDSonic])}
	}
	return []string{}
}

func (s *PoolSimulator) CanSwapFrom(token string) []string {
	if strings.EqualFold(token, valueobject.WrappedNativeMap[valueobject.ChainIDSonic]) {
		return []string{Beets_Staked_Sonic_Address}
	}
	return []string{}
}

func (s *PoolSimulator) GetMetaInfo(_ string, _ string) any {
	return PoolMeta{
		BlockNumber: s.Info.BlockNumber,
	}
}

// CloneState copies the reserves slice, whose slots UpdateState writes. totalAssets and totalSupply are shared:
// UpdateState assigns new uint256s to them and never writes one in place.
func (p *PoolSimulator) CloneState() pool.IPoolSim {
	cloned := *p
	cloned.Info.Reserves = slices.Clone(p.Info.Reserves) // UpdateState writes into its slots
	return &cloned
}

func (s *PoolSimulator) SwapReceiveNativeIn(tokenIn, _ string, chainId valueobject.ChainID) bool {
	return valueobject.IsWrappedNative(tokenIn, chainId)
}

func (s *PoolSimulator) SwapReturnNativeOut(_, tokenOut string, chainId valueobject.ChainID) bool {
	return valueobject.IsWrappedNative(tokenOut, chainId)
}
