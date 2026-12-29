package wildcard

import (
	"slices"
	"sort"

	"github.com/goccy/go-json"
	"github.com/holiman/uint256"
	"github.com/samber/lo"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
)

var _ = pool.RegisterFactory0(DexType, NewPoolSimulator)

type PoolSimulator struct {
	pool.Sim
	Extra
	Decimals []uint8
}

func NewPoolSimulator(p entity.Pool) (*PoolSimulator, error) {
	var extra Extra
	if err := json.Unmarshal([]byte(p.Extra), &extra); err != nil {
		return nil, err
	}

	sim, err := pool.SimFromEntity(p)
	if err != nil {
		return nil, err
	}

	return &PoolSimulator{
		Sim:      sim,
		Extra:    extra,
		Decimals: lo.Map(p.Tokens, func(e *entity.PoolToken, _ int) uint8 { return e.Decimals }),
	}, nil
}

func (s *PoolSimulator) CalcAmtOut(params pool.CalcAmtOutParams) (*pool.CalcAmtOutResult, error) {
	var (
		tokenAmountIn = params.TokenAmountIn
		tokenOut      = params.TokenOut
	)

	indexIn, indexOut := s.GetTokenIndex(tokenAmountIn.Token), s.GetTokenIndex(tokenOut)
	if indexIn < 0 || indexOut < 0 || len(s.Info.Tokens) != 2 {
		return nil, ErrInvalidToken
	}

	if len(s.Samples[indexIn]) == 0 {
		return nil, ErrInsufficientLiquidity
	}

	samples := s.Samples[indexIn]
	idx := sort.Search(len(samples), func(i int) bool {
		return samples[i][0].Gt(&tokenAmountIn.Amount)
	})
	sampleIndex := max(idx-1, 0)
	var amountOut uint256.Int
	_, overflow := amountOut.MulDivOverflow(&tokenAmountIn.Amount, samples[sampleIndex][1], samples[sampleIndex][0])

	// an amount above 256 bits exceeds any reserve
	if overflow || !amountOut.Lt(&s.Info.Reserves[indexOut]) {
		return nil, ErrInsufficientLiquidity
	}
	return &pool.CalcAmtOutResult{
		TokenAmountOut: &pool.TokenAmt{Token: tokenOut, Amount: amountOut},
		Gas:            defaultGas,
	}, nil
}

func (s *PoolSimulator) UpdateState(params pool.UpdateStateParams) {
	indexIn, indexOut := s.GetTokenIndex(params.TokenAmountIn.Token), s.GetTokenIndex(params.TokenAmountOut.Token)
	if indexIn < 0 || indexOut < 0 {
		return
	}

	s.Info.Reserves[indexIn].Add(&s.Info.Reserves[indexIn], &params.TokenAmountIn.Amount)
	// an emptied reserve stays at zero, which rejects every later quote as a negative one did
	reserveOut := &s.Info.Reserves[indexOut]
	if _, underflow := reserveOut.SubOverflow(reserveOut, &params.TokenAmountOut.Amount); underflow {
		reserveOut.Clear()
	}
}

func (s *PoolSimulator) CloneState() pool.IPoolSim {
	cloned := *s
	cloned.Info.Reserves = slices.Clone(s.Info.Reserves)
	return &cloned
}

func (s *PoolSimulator) GetMetaInfo(tokenIn, tokenOut string) any {
	indexIn, indexOut := s.GetTokenIndex(tokenIn), s.GetTokenIndex(tokenOut)
	if indexIn < 0 || indexOut < 0 {
		return PoolExtra{BlockNumber: s.Info.BlockNumber}
	}
	return PoolExtra{
		TokenInIsNative:  s.IsNative[indexIn],
		TokenOutIsNative: s.IsNative[indexOut],
		BlockNumber:      s.Info.BlockNumber,
	}
}
