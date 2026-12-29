package someswapv1

import (
	"github.com/goccy/go-json"
	"github.com/holiman/uint256"
	"github.com/samber/lo"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
)

type PoolSimulator struct {
	pool.Sim
	reserves [2]uint256.Int
	feeBps   *uint256.Int
	StaticExtra
}

var _ = pool.RegisterFactory0(DexType, NewPoolSimulator)

func NewPoolSimulator(entityPool entity.Pool) (*PoolSimulator, error) {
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
		reserves:    [2]uint256.Int{sim.Info.Reserves[0], sim.Info.Reserves[1]},
		feeBps:      uint256.NewInt(uint64(entityPool.SwapFee * bps)),
		StaticExtra: staticExtra,
	}, nil
}

func (p *PoolSimulator) CalcAmtOut(param pool.CalcAmtOutParams) (*pool.CalcAmtOutResult, error) {
	tokenAmountIn, tokenOut := param.TokenAmountIn, param.TokenOut
	tokenInIndex, tokenOutIndex := p.GetTokenIndex(tokenAmountIn.Token), p.GetTokenIndex(tokenOut)
	if tokenInIndex < 0 || tokenOutIndex < 0 {
		return nil, ErrInvalidTokenIndex
	}

	amountIn := tokenAmountIn.Amount // a copy: calcAmountOut overwrites it
	if amountIn.Sign() <= 0 {
		return nil, ErrInvalidAmountIn
	}

	netOut, outTotal, inFee, err := p.calcAmountOut(&amountIn, tokenInIndex, tokenOutIndex)
	if err != nil {
		return nil, err
	}

	return &pool.CalcAmtOutResult{
		TokenAmountOut: &pool.TokenAmt{Token: tokenOut, Amount: *netOut},
		Gas:            defaultGas,
		SwapInfo:       lo.T2(outTotal, inFee),
	}, nil
}

func (p *PoolSimulator) CloneState() pool.IPoolSim {
	cloned := *p
	return &cloned
}

func (p *PoolSimulator) UpdateState(params pool.UpdateStateParams) {
	tokenInIndex, tokenOutIndex := p.GetTokenIndex(params.TokenAmountIn.Token), p.GetTokenIndex(params.TokenAmountOut.Token)
	if tokenInIndex < 0 || tokenOutIndex < 0 {
		return
	}

	outTotal, inFee := params.SwapInfo.(lo.Tuple2[*uint256.Int, *uint256.Int]).Unpack()

	var inDelta uint256.Int
	// cannot wrap: inFee is a fraction of the input, and outTotal = effIn*reserveOut/(reserveIn+effIn) < reserveOut
	inDelta.Sub(&params.TokenAmountIn.Amount, inFee)
	p.reserves[tokenInIndex].Add(&p.reserves[tokenInIndex], &inDelta)
	p.reserves[tokenOutIndex].Sub(&p.reserves[tokenOutIndex], outTotal)
}

func (p *PoolSimulator) GetMetaInfo(_, _ string) any {
	return pool.MetaInfo{BlockNumber: p.Info.BlockNumber}
}

func (p *PoolSimulator) calcAmountOut(amountIn *uint256.Int, tokenInIndex, tokenOutIndex int) (*uint256.Int,
	*uint256.Int, *uint256.Int, error) {
	if amountIn == nil || amountIn.Sign() <= 0 {
		return nil, nil, nil, ErrInvalidAmountIn
	}

	reserveIn, reserveOut := &p.reserves[tokenInIndex], &p.reserves[tokenOutIndex]
	if reserveIn.Sign() <= 0 || reserveOut.Sign() <= 0 {
		return nil, nil, nil, ErrInvalidReserves
	}

	weight := p.WTokens[tokenInIndex]

	var inBps, outBps uint256.Int
	inBps.MulDivOverflow(p.feeBps, weight, weightDen)
	if inBps.Gt(p.feeBps) {
		inBps.Set(p.feeBps)
	}
	outBps.Sub(p.feeBps, &inBps)

	inFee, _ := inBps.MulDivOverflow(amountIn, &inBps, bpsDen)
	effIn := amountIn.Sub(amountIn, inFee)
	if effIn.Sign() <= 0 {
		return nil, nil, nil, ErrAmountInTooSmall
	}

	var outTotal uint256.Int
	denom := outTotal.Add(reserveIn, effIn)
	outTotal.MulDivOverflow(effIn, reserveOut, denom)
	if outTotal.Sign() <= 0 {
		return nil, nil, nil, ErrInvalidTotalOut
	}

	outFee, _ := outBps.MulDivOverflow(&outTotal, &outBps, bpsDen)
	netOut := outFee.Sub(&outTotal, outFee)
	if netOut.Sign() <= 0 {
		return nil, nil, nil, ErrInvalidNetOut
	}

	return netOut, &outTotal, inFee, nil
}
