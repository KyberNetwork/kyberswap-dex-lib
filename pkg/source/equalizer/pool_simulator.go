package equalizer

import (
	"fmt"
	"math/big"
	"slices"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/bignumber"

	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/big256"
)

type PoolSimulator struct {
	pool.Sim
	stable   bool
	swapFee  *uint256.Int
	reserves []uint256.Int
	decimals []*uint256.Int
	gas      Gas
}

var _ = pool.RegisterFactory0(DexTypeEqualizer, NewPoolSimulator)

func NewPoolSimulator(entityPool entity.Pool) (*PoolSimulator, error) {
	// big.Float keeps the 64-bit rounding of fee*1e18, which float64 multiplication does not
	swapFeeBI, _ := new(big.Float).Mul(big.NewFloat(entityPool.SwapFee), bignumber.BoneFloat).Int(nil)
	swapFee, overflow := uint256.FromBig(swapFeeBI)
	if overflow {
		return nil, fmt.Errorf("swapFee overflow")
	}

	sim, err := pool.SimFromEntity(entityPool)
	if err != nil {
		return nil, err
	}

	decimals := []*uint256.Int{
		big256.TenPow(entityPool.Tokens[0].Decimals),
		big256.TenPow(entityPool.Tokens[1].Decimals),
	}

	staticExtra, err := extractStaticExtra(entityPool.StaticExtra)
	if err != nil {
		return nil, err
	}

	return &PoolSimulator{
		Sim:      sim,
		stable:   staticExtra.Stable,
		swapFee:  swapFee,
		reserves: slices.Clone(sim.Info.Reserves),
		decimals: decimals,
		gas:      DefaultGas,
	}, nil
}

func (p *PoolSimulator) CalcAmtOut(param pool.CalcAmtOutParams) (*pool.CalcAmtOutResult, error) {
	tokenAmountIn := param.TokenAmountIn
	tokenOut := param.TokenOut
	tokenInIndex := p.GetTokenIndex(tokenAmountIn.Token)
	tokenOutIndex := p.GetTokenIndex(tokenOut)

	if tokenInIndex < 0 || tokenOutIndex < 0 {
		return &pool.CalcAmtOutResult{}, fmt.Errorf("tokenInIndex %v or tokenOutIndex %v is not correct", tokenInIndex, tokenOutIndex)
	}

	amountOut, err := getAmountOut(
		&tokenAmountIn.Amount,
		&p.reserves[tokenInIndex],
		&p.reserves[tokenOutIndex],
		p.decimals[tokenInIndex],
		p.decimals[tokenOutIndex],
		p.swapFee,
		p.stable,
	)
	if err != nil {
		return &pool.CalcAmtOutResult{}, err
	}

	if amountOut.IsZero() {
		return &pool.CalcAmtOutResult{}, fmt.Errorf("amountOut is 0")
	}

	if amountOut.Cmp(&p.reserves[tokenOutIndex]) > 0 {
		return &pool.CalcAmtOutResult{}, fmt.Errorf("amountOut exceeds reserve")
	}

	return &pool.CalcAmtOutResult{
		TokenAmountOut: &pool.TokenAmt{Token: tokenOut, Amount: *amountOut},
		Gas:            p.gas.Swap,
	}, nil
}

func (p *PoolSimulator) UpdateState(params pool.UpdateStateParams) {
	indexIn := p.GetTokenIndex(params.TokenAmountIn.Token)
	indexOut := p.GetTokenIndex(params.TokenAmountOut.Token)
	if indexIn < 0 || indexOut < 0 {
		return
	}

	amountInAfterFee := calAmountAfterFee(&params.TokenAmountIn.Amount, p.swapFee)

	p.reserves[indexIn].Add(&p.reserves[indexIn], amountInAfterFee)
	// cannot wrap for a quoted swap: its output is at most the reserve
	p.reserves[indexOut].Sub(&p.reserves[indexOut], &params.TokenAmountOut.Amount)
}

func (p *PoolSimulator) CloneState() pool.IPoolSim {
	cloned := *p
	cloned.reserves = slices.Clone(p.reserves)
	return &cloned
}

func (p *PoolSimulator) GetMetaInfo(_ string, _ string) any {
	return MetaInfo{Stable: p.stable, BlockNumber: p.Info.BlockNumber}
}
