package liquistatefun

import (
	"math/big"
	"time"

	"github.com/KyberNetwork/logger"
	"github.com/goccy/go-json"
	"github.com/holiman/uint256"
	"github.com/samber/lo"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/bignumber"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/valueobject"
)

var _ = pool.RegisterFactory0(DexType, NewPoolSimulator)

// nowUnix is the clock the opening fee and the minimum curve age are read against.
var nowUnix = func() uint64 { return uint64(time.Now().Unix()) }

// PoolSimulator prices one Liquistate curve. Token 0 is wrapped native (the curve takes and pays
// native ETH) and token 1 the coin, so a swap into token 1 is a buy and the other way a sell.
type PoolSimulator struct {
	pool.Pool

	coin      string
	graduated bool
	curve     curveState

	gas Gas
}

func NewPoolSimulator(entityPool entity.Pool) (*PoolSimulator, error) {
	var extra Extra
	if err := json.Unmarshal([]byte(entityPool.Extra), &extra); err != nil {
		return nil, err
	}
	var staticExtra StaticExtra
	if err := json.Unmarshal([]byte(entityPool.StaticExtra), &staticExtra); err != nil {
		return nil, err
	}
	for _, v := range []*uint256.Int{extra.RealQuote, extra.TokenReserve, extra.PriceUsd,
		staticExtra.VirtualQuote, staticExtra.LaunchSupply, staticExtra.GradMcapUsd} {
		if v == nil {
			return nil, ErrFailedCall
		}
	}
	if len(entityPool.Tokens) != 2 || staticExtra.Coin == "" || extra.FeeBps >= bpsDenom {
		return nil, ErrInvalidToken
	}

	return &PoolSimulator{
		Pool: pool.Pool{Info: pool.PoolInfo{
			Address:     entityPool.Address,
			Exchange:    entityPool.Exchange,
			Type:        entityPool.Type,
			Tokens:      lo.Map(entityPool.Tokens, func(t *entity.PoolToken, _ int) string { return t.Address }),
			Reserves:    lo.Map(entityPool.Reserves, func(r string, _ int) *big.Int { return bignumber.NewBig10(r) }),
			SwapFee:     new(big.Int).SetUint64(extra.FeeBps),
			BlockNumber: entityPool.BlockNumber,
		}},
		coin:      staticExtra.Coin,
		graduated: extra.Graduated,
		curve: curveState{
			virtualQuote: *staticExtra.VirtualQuote,
			launchSupply: *staticExtra.LaunchSupply,
			gradMcapUsd:  *staticExtra.GradMcapUsd,
			realQuote:    *extra.RealQuote,
			tokenReserve: *extra.TokenReserve,
			priceUsd:     *extra.PriceUsd,
			launchedAt:   staticExtra.LaunchedAt,
			feeBps:       extra.FeeBps,
		},
		gas: defaultGas,
	}, nil
}

func (p *PoolSimulator) checkTradable(now uint64) error {
	if p.graduated {
		return ErrGraduated
	}
	if now < p.curve.launchedAt+minCurveAge {
		return ErrCurveTooYoung
	}
	return nil
}

func (p *PoolSimulator) CalcAmountOut(params pool.CalcAmountOutParams) (*pool.CalcAmountOutResult, error) {
	tokenIn, tokenOut := params.TokenAmountIn.Token, params.TokenOut
	indexIn, indexOut := p.GetTokenIndex(tokenIn), p.GetTokenIndex(tokenOut)
	if indexIn < 0 || indexOut < 0 || indexIn == indexOut {
		return nil, ErrInvalidToken
	}
	now := nowUnix()
	if err := p.checkTradable(now); err != nil {
		return nil, err
	}
	var amountIn uint256.Int
	if overflow := amountIn.SetFromBig(params.TokenAmountIn.Amount); overflow || amountIn.Sign() <= 0 {
		return nil, ErrInvalidAmount
	}

	swapInfo := &SwapInfo{IsBuy: indexIn == 0, Curve: p.Info.Address, Coin: p.coin}
	var amountOut, fee, nextQuote, nextToken uint256.Int
	gas := p.gas.Sell
	if swapInfo.IsBuy {
		tokensOut, regular, opening, err := p.curve.quoteBuy(&amountIn, now)
		if err != nil {
			return nil, err
		}
		amountOut.Set(&tokensOut)
		fee.Add(&regular, &opening)
		// The curve keeps the net: realQuote += amountIn - fees; the fees are paid out.
		nextQuote.Sub(&amountIn, &fee)
		nextQuote.Add(&nextQuote, &p.curve.realQuote)
		nextToken.Sub(&p.curve.tokenReserve, &tokensOut)
		graduates, err := p.curve.graduatesAt(&nextQuote, &nextToken)
		if err != nil {
			return nil, err
		}
		swapInfo.NewGraduated = graduates
		gas = p.gas.Buy
		if graduates {
			gas += p.gas.Graduation
		}
	} else {
		quoteOut, sellFee, gross, err := p.curve.quoteSell(&amountIn)
		if err != nil {
			return nil, err
		}
		amountOut.Set(&quoteOut)
		fee.Set(&sellFee)
		nextQuote.Sub(&p.curve.realQuote, &gross)
		if _, overflow := nextToken.AddOverflow(&p.curve.tokenReserve, &amountIn); overflow {
			return nil, ErrArithmetic
		}
	}
	swapInfo.NewRealQuote, swapInfo.NewTokenReserve = &nextQuote, &nextToken

	amountOutBI := amountOut.ToBig()
	if amountOutBI.Cmp(p.Info.Reserves[indexOut]) > 0 {
		return nil, ErrInvalidReserve
	}
	return &pool.CalcAmountOutResult{
		TokenAmountOut: &pool.TokenAmount{Token: tokenOut, Amount: amountOutBI},
		// Always on the ETH leg, whichever way the trade goes, as on chain.
		Fee:      &pool.TokenAmount{Token: p.Info.Tokens[0], Amount: fee.ToBig()},
		Gas:      gas,
		SwapInfo: swapInfo,
	}, nil
}

// CalcAmountIn is the exact-out inverse of CalcAmountOut: the least input whose exact-in quote
// covers TokenAmountOut.
func (p *PoolSimulator) CalcAmountIn(params pool.CalcAmountInParams) (*pool.CalcAmountInResult, error) {
	tokenIn, tokenOut := params.TokenIn, params.TokenAmountOut.Token
	indexIn, indexOut := p.GetTokenIndex(tokenIn), p.GetTokenIndex(tokenOut)
	if indexIn < 0 || indexOut < 0 || indexIn == indexOut {
		return nil, ErrInvalidToken
	}
	now := nowUnix()
	if err := p.checkTradable(now); err != nil {
		return nil, err
	}
	var want uint256.Int
	if overflow := want.SetFromBig(params.TokenAmountOut.Amount); overflow || want.Sign() <= 0 {
		return nil, ErrInvalidAmount
	}
	var amountIn uint256.Int
	var err error
	if indexIn == 0 {
		amountIn, err = p.curve.buyAmountIn(&want, now)
	} else {
		amountIn, err = p.curve.sellAmountIn(&want)
	}
	if err != nil {
		return nil, err
	}
	res, err := p.CalcAmountOut(pool.CalcAmountOutParams{
		TokenAmountIn: pool.TokenAmount{Token: tokenIn, Amount: amountIn.ToBig()},
		TokenOut:      tokenOut,
	})
	if err != nil {
		return nil, err
	}
	return &pool.CalcAmountInResult{
		TokenAmountIn: &pool.TokenAmount{Token: tokenIn, Amount: amountIn.ToBig()},
		Fee:           res.Fee,
		Gas:           res.Gas,
		SwapInfo:      res.SwapInfo,
	}, nil
}

func (p *PoolSimulator) CloneState() pool.IPoolSimulator {
	cloned := *p
	cloned.Info.Reserves = lo.Map(p.Info.Reserves, func(r *big.Int, _ int) *big.Int { return new(big.Int).Set(r) })
	return &cloned
}

func (p *PoolSimulator) UpdateBalance(params pool.UpdateBalanceParams) {
	si, ok := params.SwapInfo.(*SwapInfo)
	if !ok || si == nil || si.NewRealQuote == nil || si.NewTokenReserve == nil {
		logger.Warn("failed to UpdateBalance for liquistate-fun pool, wrong swapInfo type")
		return
	}
	p.curve.realQuote.Set(si.NewRealQuote)
	p.curve.tokenReserve.Set(si.NewTokenReserve)
	if si.NewGraduated {
		p.graduated = true
	}
	p.Info.Reserves = []*big.Int{p.curve.realQuote.ToBig(), p.curve.tokenReserve.ToBig()}
}

func (p *PoolSimulator) GetMetaInfo(tokenIn, tokenOut string) any {
	return PoolMeta{
		Curve:           p.Info.Address,
		Coin:            p.coin,
		ApprovalAddress: p.GetApprovalAddress(tokenIn, tokenOut),
		IsBuy:           p.GetTokenIndex(tokenOut) == 1,
		BlockNumber:     p.Info.BlockNumber,
	}
}

// GetApprovalAddress is the curve for a sell, which pulls the coin with transferFrom. A buy is
// paid as msg.value and needs no approval.
func (p *PoolSimulator) GetApprovalAddress(tokenIn, _ string) string {
	if p.GetTokenIndex(tokenIn) == 0 {
		return ""
	}
	return p.Info.Address
}

func (p *PoolSimulator) SwapReceiveNativeIn(tokenIn, _ string, _ valueobject.ChainID) bool {
	return p.GetTokenIndex(tokenIn) == 0
}

func (p *PoolSimulator) SwapReturnNativeOut(_, tokenOut string, _ valueobject.ChainID) bool {
	return p.GetTokenIndex(tokenOut) == 0
}
