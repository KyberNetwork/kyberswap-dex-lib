package someswapv2

import (
	"fmt"
	"slices"

	"github.com/ethereum/go-ethereum/common"
	"github.com/goccy/go-json"
	"github.com/holiman/uint256"
	"github.com/samber/lo"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	u256 "github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/big256"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/valueobject"
)

type PoolSimulator struct {
	pool.Sim
	reserves       []uint256.Int
	baseFee        *uint256.Int
	dynBps         *uint256.Int
	wToken0        *uint256.Int
	wToken1        *uint256.Int
	router         string
	token0, token1 string
	moduleMask     uint8
	userModule     common.Address
}

var _ = pool.RegisterFactory0(DexType, NewPoolSimulator)

func NewPoolSimulator(ep entity.Pool) (*PoolSimulator, error) {
	staticExtra := StaticExtra{
		BaseFee: 0,
		WToken0: 0,
		WToken1: uint32(bpsDen.Uint64()),
	}
	if ep.StaticExtra != "" {
		if err := json.Unmarshal([]byte(ep.StaticExtra), &staticExtra); err != nil {
			return nil, err
		}
	}

	var extra Extra
	if ep.Extra != "" {
		_ = json.Unmarshal([]byte(ep.Extra), &extra)
	}

	sim, err := pool.SimFromEntity(ep)
	if err != nil {
		return nil, err
	}

	return &PoolSimulator{
		Sim:        sim,
		reserves:   slices.Clone(sim.Info.Reserves),
		baseFee:    uint256.NewInt(uint64(staticExtra.BaseFee)),
		dynBps:     uint256.NewInt(uint64(extra.DynBps)),
		wToken0:    uint256.NewInt(uint64(staticExtra.WToken0)),
		wToken1:    uint256.NewInt(uint64(staticExtra.WToken1)),
		router:     staticExtra.Router,
		token0:     staticExtra.Token0,
		token1:     staticExtra.Token1,
		moduleMask: extra.ModuleMask,
		userModule: extra.UserModule,
	}, nil
}

func (s *PoolSimulator) CalcAmtOut(param pool.CalcAmtOutParams) (*pool.CalcAmtOutResult, error) {
	tokenAmountIn := param.TokenAmountIn
	tokenOut := param.TokenOut
	tokenInIndex := s.GetTokenIndex(tokenAmountIn.Token)
	tokenOutIndex := s.GetTokenIndex(tokenOut)
	if tokenInIndex < 0 || tokenOutIndex < 0 {
		return nil, fmt.Errorf("invalid token index")
	}

	amountIn := &tokenAmountIn.Amount
	if amountIn.Sign() <= 0 {
		return nil, fmt.Errorf("invalid amount in")
	}

	netOut, outTotal, inFee, err := s.calcAmountOutDetailed(amountIn, tokenInIndex, tokenOutIndex)
	if err != nil {
		return nil, err
	}

	return &pool.CalcAmtOutResult{
		TokenAmountOut: &pool.TokenAmt{
			Token:  tokenOut,
			Amount: *netOut,
		},
		Gas:      defaultGas,
		SwapInfo: lo.T2(outTotal, inFee),
	}, nil
}

func (s *PoolSimulator) CloneState() pool.IPoolSim {
	cloned := *s
	cloned.reserves = slices.Clone(s.reserves)
	return &cloned
}

func (s *PoolSimulator) UpdateState(params pool.UpdateStateParams) {
	tokenInIndex := s.GetTokenIndex(params.TokenAmountIn.Token)
	tokenOutIndex := s.GetTokenIndex(params.TokenAmountOut.Token)
	if tokenInIndex < 0 || tokenOutIndex < 0 {
		return
	}

	outTotal, inFee := params.SwapInfo.(lo.Tuple2[*uint256.Int, *uint256.Int]).Unpack()

	var inDelta uint256.Int
	// cannot wrap: inFee is at most the input, and outTotal = effIn*reserveOut/(reserveIn+effIn) < reserveOut
	inDelta.Sub(&params.TokenAmountIn.Amount, inFee)
	s.reserves[tokenInIndex].Add(&s.reserves[tokenInIndex], &inDelta)
	s.reserves[tokenOutIndex].Sub(&s.reserves[tokenOutIndex], outTotal)
}

func (s *PoolSimulator) GetMetaInfo(tokenIn, _ string) any {
	tokenInIndex := s.GetTokenIndex(tokenIn)
	return PoolMeta{
		BaseFee:     uint32(s.baseFee.Uint64()),
		WToken0:     uint32(s.wToken0.Uint64()),
		WToken1:     uint32(s.wToken1.Uint64()),
		Router:      s.router,
		TokenIn:     lo.Ternary(tokenInIndex == 0, s.token0, s.token1),
		TokenOut:    lo.Ternary(tokenInIndex == 0, s.token1, s.token0),
		ModuleMask:  s.moduleMask,
		BlockNumber: s.Info.BlockNumber,
		UserModule:  s.userModule,
	}
}

func (s *PoolSimulator) SwapReceiveNativeIn(tokenIn, tokenOut string, _ valueobject.ChainID) bool {
	meta := s.GetMetaInfo(tokenIn, tokenOut).(PoolMeta)
	return valueobject.IsZero(meta.TokenIn)
}

func (s *PoolSimulator) SwapReturnNativeOut(tokenIn, tokenOut string, _ valueobject.ChainID) bool {
	meta := s.GetMetaInfo(tokenIn, tokenOut).(PoolMeta)
	return valueobject.IsZero(meta.TokenOut)
}

func (s *PoolSimulator) calcAmountOutDetailed(amountIn *uint256.Int, tokenInIndex, tokenOutIndex int) (*uint256.Int, *uint256.Int, *uint256.Int, error) {
	if amountIn == nil || amountIn.Sign() <= 0 {
		return nil, nil, nil, fmt.Errorf("invalid amount in")
	}

	reserveIn, reserveOut := &s.reserves[tokenInIndex], &s.reserves[tokenOutIndex]
	if reserveIn.Sign() <= 0 || reserveOut.Sign() <= 0 {
		return nil, nil, nil, fmt.Errorf("invalid reserves")
	}

	weight := s.wToken0
	if tokenInIndex == 1 {
		weight = s.wToken1
	}

	totalFee := new(uint256.Int).Add(s.baseFee, s.dynBps)
	maxFee := new(uint256.Int).Sub(bpsDen, u256.U1)
	if totalFee.Cmp(maxFee) > 0 {
		totalFee = maxFee
	}

	inFee, _ := new(uint256.Int).MulDivOverflow(totalFee, weight, bpsDen)

	outFee := new(uint256.Int)
	if totalFee.Gt(inFee) {
		outFee.Sub(totalFee, inFee)
	}

	feeMultiplier := new(uint256.Int).Sub(bpsDen, inFee)
	effIn, _ := new(uint256.Int).MulDivOverflow(amountIn, feeMultiplier, bpsDen)
	if effIn.Sign() <= 0 {
		return nil, nil, nil, fmt.Errorf("amount in too small")
	}

	inFeeAmount := new(uint256.Int).Mul(amountIn, inFee)
	inFeeAmount.Div(inFeeAmount, bpsDen)

	outTotal := new(uint256.Int).Mul(effIn, reserveOut)
	denom := new(uint256.Int).Add(reserveIn, effIn)
	outTotal.Div(outTotal, denom)
	if outTotal.Sign() <= 0 {
		return nil, nil, nil, fmt.Errorf("invalid total out")
	}

	outFeeMultiplier := new(uint256.Int).Sub(bpsDen, outFee)
	netOut, _ := new(uint256.Int).MulDivOverflow(outTotal, outFeeMultiplier, bpsDen)
	if netOut.Sign() <= 0 {
		return nil, nil, nil, fmt.Errorf("invalid net out")
	}

	return netOut, outTotal, inFeeAmount, nil
}
