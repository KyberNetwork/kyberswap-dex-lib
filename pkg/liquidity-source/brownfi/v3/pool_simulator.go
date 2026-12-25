package brownfiv3

import (
	"time"

	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/goccy/go-json"
	"github.com/holiman/uint256"
	"github.com/samber/lo"

	uniswapv2 "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/uniswap/v2"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/big256"
)

type PoolSimulator struct {
	pool.Sim
	approvalInfo pool.ApprovalInfo
	StaticExtra
	Extra
	reserves  [2]*uint256.Int
	tokenDecs [2]uint8
}

var _ = pool.RegisterFactory(DexType, NewPoolSimulator)

func NewPoolSimulator(params pool.FactoryParams) (*PoolSimulator, error) {
	entityPool := params.EntityPool
	if params.Opts.StaleCheck && time.Since(time.Unix(entityPool.Timestamp, 0)) > maxAge {
		return nil, ErrInvalidPrices
	}
	router, ok := Router[params.ChainID]
	if !ok {
		return nil, pool.ErrUnsupported
	}

	var extra Extra
	if err := json.Unmarshal([]byte(entityPool.Extra), &extra); err != nil {
		return nil, err
	}
	var staticExtra StaticExtra
	if err := json.Unmarshal([]byte(entityPool.StaticExtra), &staticExtra); err != nil {
		return nil, err
	}

	if len(entityPool.Tokens) != 2 {
		return nil, ErrInvalidToken
	}
	if len(entityPool.Reserves) != 2 {
		return nil, ErrInvalidReserve
	}
	if extra.KB == nil || extra.KQ == nil {
		return nil, ErrInvalidPrices
	}
	if extra.Price0 == nil || extra.Price1 == nil {
		return nil, ErrInvalidPrices
	}

	var reserves [2]*uint256.Int
	for i := range 2 {
		r, err := uint256.FromDecimal(entityPool.Reserves[i])
		if err != nil {
			return nil, ErrInvalidReserve
		}
		reserves[i] = r
	}

	sim, err := pool.SimFromEntity(entityPool)
	if err != nil {
		return nil, ErrInvalidReserve
	}

	return &PoolSimulator{
		Sim:          sim,
		approvalInfo: pool.ApprovalInfo{ApprovalAddress: hexutil.Encode(router[:])},
		StaticExtra:  staticExtra,
		Extra:        extra,
		reserves:     reserves,
		tokenDecs:    [2]uint8{entityPool.Tokens[0].Decimals, entityPool.Tokens[1].Decimals},
	}, nil
}

func (s *PoolSimulator) CalcAmtOut(param pool.CalcAmtOutParams) (*pool.CalcAmtOutResult, error) {
	tokenAmountIn, tokenOut := param.TokenAmountIn, param.TokenOut
	indexIn, indexOut := s.GetTokenIndex(tokenAmountIn.Token), s.GetTokenIndex(tokenOut)
	if indexIn < 0 || indexOut < 0 {
		return nil, ErrInvalidToken
	}

	amountIn := &tokenAmountIn.Amount
	if amountIn.Sign() <= 0 {
		return nil, ErrInvalidAmountIn
	}

	// the pair's _update reverts above uint112, and the 18-dec math would wrap for a huge input
	if uniswapv2.CheckUint112Overflow(s.reserves[indexIn], amountIn) {
		return nil, uniswapv2.ErrUint112Overflow
	}

	amountOut, err := s.doCalc(indexIn, indexOut, amountIn, true)
	if err != nil {
		return nil, err
	}

	return &pool.CalcAmtOutResult{
		TokenAmountOut: &pool.TokenAmt{Token: s.Info.Tokens[indexOut], Amount: *amountOut},
		Gas:            defaultGas,
		SwapInfo:       SwapInfo{PriceUpdateData: s.PriceUpdateData},
	}, nil
}

func (s *PoolSimulator) CalcAmtIn(param pool.CalcAmtInParams) (*pool.CalcAmtInResult, error) {
	tokenAmountOut, tokenIn := param.TokenAmountOut, param.TokenIn
	indexIn, indexOut := s.GetTokenIndex(tokenIn), s.GetTokenIndex(tokenAmountOut.Token)
	if indexIn < 0 || indexOut < 0 {
		return nil, ErrInvalidToken
	}

	amountOut := &tokenAmountOut.Amount
	if amountOut.Sign() <= 0 {
		return nil, ErrInvalidAmountOut
	}

	// scaling a huge amountOut to 18 decimals would wrap past the reserve check
	if !amountOut.Lt(s.reserves[indexOut]) {
		return nil, ErrInsufficientLiquidity
	}

	amountIn, err := s.doCalc(indexIn, indexOut, amountOut, false)
	if err != nil {
		return nil, err
	}
	if uniswapv2.CheckUint112Overflow(s.reserves[indexIn], amountIn) {
		return nil, uniswapv2.ErrUint112Overflow
	}

	return &pool.CalcAmtInResult{
		TokenAmountIn: &pool.TokenAmt{Token: s.Info.Tokens[indexIn], Amount: *amountIn},
		Gas:           defaultGas,
	}, nil
}

func (s *PoolSimulator) doCalc(indexIn, indexOut int, input *uint256.Int, isCalcOut bool) (*uint256.Int, error) {
	priceIn, priceOut, adjPrice, kappa, isSell, err := s.swapContext(indexOut)
	if err != nil {
		return nil, err
	}
	inDec, outDec := s.tokenDecs[indexIn], s.tokenDecs[indexOut]

	return lo.Ternary(isCalcOut, calcAmountOut, calcAmountIn)(
		inDec, outDec,
		input, s.reserves[indexIn], s.reserves[indexOut],
		priceIn, priceOut, adjPrice, kappa,
		s.Gamma, s.Fee, isSell,
	)
}

// swapContext calls computeSwapPrices off-chain with the current reserves to derive
// direction-aware priceIn/priceOut (Q64 dollar prices) and adjPrice (Q64 relative price).
func (s *PoolSimulator) swapContext(indexOut int) (priceIn, priceOut, adjPrice, kappa *uint256.Int, isSell bool,
	err error) {
	quoteIdx := int(s.QuoteTokenIndex)
	baseIdx := 1 - quoteIdx
	// isSell = tokenOut is the base token
	// quoteTokenIndex==0 → token0=quote, token1=base → SELL iff indexOut==1
	// quoteTokenIndex==1 → token1=quote, token0=base → SELL iff indexOut==0
	isSell = indexOut != quoteIdx

	reserveBase18 := parseRawToDefaultDecimals(s.reserves[baseIdx], s.tokenDecs[baseIdx])
	reserveQuote18 := parseRawToDefaultDecimals(s.reserves[quoteIdx], s.tokenDecs[quoteIdx])

	conf0, conf1 := s.Conf0, s.Conf1
	if conf0 == nil {
		conf0 = big256.U0
	}
	if conf1 == nil {
		conf1 = big256.U0
	}

	priceIn, priceOut, adjPrice, err = computeSwapPrices(
		s.Price0, s.Price1, conf0, conf1,
		s.AmmPrice,
		reserveBase18, reserveQuote18,
		s.QuoteTokenIndex,
		s.PythWeight, s.FixS, s.Compress,
		s.SSell, s.SBuy, s.SBound, s.DisThreshold,
		s.Lambda,
		s.Fee,
		isSell,
	)
	if err != nil {
		return nil, nil, nil, nil, false, err
	}

	if isSell {
		kappa = s.KB
	} else {
		kappa = s.KQ
	}
	return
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
	s.reserves[indexIn] = new(uint256.Int).Add(s.reserves[indexIn], &params.TokenAmountIn.Amount)
	// quotes keep amountOut below reserveOut
	s.reserves[indexOut] = new(uint256.Int).Sub(s.reserves[indexOut], &params.TokenAmountOut.Amount)
}

func (s *PoolSimulator) GetMetaInfo(_, _ string) any {
	return PoolMeta{
		ApprovalAddress: s.approvalInfo.ApprovalAddress,
		BlockNumber:     s.Info.BlockNumber,
		Fee:             s.Fee,
	}
}
