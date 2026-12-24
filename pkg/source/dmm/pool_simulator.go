package dmm

import (
	"fmt"
	"slices"
	"strings"

	"github.com/goccy/go-json"
	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/big256"
)

type PoolSimulator struct {
	pool.Sim
	Weights   []uint
	VReserves []uint256.Int
	swapFee   uint256.Int
	gas       Gas
}

var _ = pool.RegisterFactory0(DexTypeDMM, NewPoolSimulator)

func NewPoolSimulator(entityPool entity.Pool) (*PoolSimulator, error) {
	var extra Extra
	if err := json.Unmarshal([]byte(entityPool.Extra), &extra); err != nil {
		return nil, err
	}

	if len(entityPool.Reserves) != 2 || len(entityPool.Tokens) != 2 || len(extra.VReserves) != 2 {
		return nil, ErrInvalidPool
	}

	sim, err := pool.SimFromEntity(entityPool)
	if err != nil {
		return nil, err
	}
	sim.Info.Address = strings.ToLower(sim.Info.Address)

	s := &PoolSimulator{
		Sim:       sim,
		Weights:   []uint{defaultTokenWeight, defaultTokenWeight},
		VReserves: make([]uint256.Int, 2),
		gas:       defaultGas,
	}
	if err := s.swapFee.SetFromDecimal(extra.FeeInPrecision); err != nil {
		return nil, err
	}
	for i, r := range extra.VReserves {
		if err := s.VReserves[i].SetFromDecimal(r); err != nil {
			return nil, err
		}
	}
	return s, nil
}

func (t *PoolSimulator) CalcAmtOut(param pool.CalcAmtOutParams) (*pool.CalcAmtOutResult, error) {
	tokenAmountIn := param.TokenAmountIn
	tokenOut := param.TokenOut
	var tokenInIndex = t.GetTokenIndex(tokenAmountIn.Token)
	var tokenOutIndex = t.GetTokenIndex(tokenOut)

	if tokenInIndex < 0 || tokenOutIndex < 0 {
		return &pool.CalcAmtOutResult{}, fmt.Errorf("TokenInIndex: %v or TokenOutIndex: %v is not correct", tokenInIndex, tokenOutIndex)
	}

	amountOut, err := GetAmountOut(
		&tokenAmountIn.Amount,
		&t.Info.Reserves[tokenInIndex],
		&t.Info.Reserves[tokenOutIndex],
		&t.VReserves[tokenInIndex],
		&t.VReserves[tokenOutIndex],
		&t.swapFee,
	)
	if err != nil {
		return nil, err
	}

	var totalGas = t.gas.SwapBase
	if t.Weights[tokenInIndex] != t.Weights[tokenOutIndex] {
		totalGas = t.gas.SwapNonBase
	}

	if !amountOut.IsZero() {
		return &pool.CalcAmtOutResult{
			TokenAmountOut: &pool.TokenAmt{Token: tokenOut, Amount: *amountOut},
			Gas:            totalGas,
		}, nil
	}

	return &pool.CalcAmtOutResult{}, fmt.Errorf("invalid amount out: %v", amountOut.Dec())
}

// CloneState copies the reserve and virtual-reserve slices UpdateState writes by index.
func (t *PoolSimulator) CloneState() pool.IPoolSim {
	cloned := *t
	cloned.Info.Reserves = slices.Clone(t.Info.Reserves)
	cloned.VReserves = slices.Clone(t.VReserves)
	return &cloned
}

func (t *PoolSimulator) UpdateState(params pool.UpdateStateParams) {
	input, output := &params.TokenAmountIn, &params.TokenAmountOut
	var feeFactor, inputAmount uint256.Int
	// swapFee <= 1e18: GetAmountOut refuses a larger one.
	big256.MulDivDown(&inputAmount, &input.Amount, feeFactor.Sub(big256.BONE, &t.swapFee), big256.BONE)
	for i := range t.Info.Tokens {
		if t.Info.Tokens[i] == input.Token {
			t.Info.Reserves[i].Add(&t.Info.Reserves[i], &inputAmount)
			t.VReserves[i].Add(&t.VReserves[i], &inputAmount)
		}
		if t.Info.Tokens[i] == output.Token {
			// the quote keeps output below both the reserve and the virtual reserve
			t.Info.Reserves[i].Sub(&t.Info.Reserves[i], &output.Amount)
			t.VReserves[i].Sub(&t.VReserves[i], &output.Amount)
		}
	}
}

func (t *PoolSimulator) GetMetaInfo(tokenIn string, tokenOut string) any {
	return pool.MetaInfo{BlockNumber: t.Info.BlockNumber}
}
