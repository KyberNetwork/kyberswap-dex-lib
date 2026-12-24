package tessera

import (
	"slices"
	"strings"

	"github.com/goccy/go-json"
	"github.com/holiman/uint256"
	"github.com/rs/zerolog/log"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/valueobject"
)

type PoolSimulator struct {
	pool.Sim
	extra Extra

	tesseraSwap string
}

var _ = pool.RegisterFactory0(DexType, NewPoolSimulator)
var _ = pool.RegisterUseSwapLimit(valueobject.ExchangeTessera)

func NewPoolSimulator(entityPool entity.Pool) (*PoolSimulator, error) {
	var extra Extra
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
		extra:       extra,
		tesseraSwap: staticExtra.TesseraSwap,
	}, nil
}

func (s *PoolSimulator) CalcAmtOut(params pool.CalcAmtOutParams) (*pool.CalcAmtOutResult, error) {
	tokenOut := strings.ToLower(params.TokenOut)
	amountOut, err := s.quote(params.TokenAmountIn.Token, tokenOut, &params.TokenAmountIn.Amount)
	if err != nil {
		return nil, err
	}

	if limit := params.Limit; limit != nil {
		if inventoryLimit := limit.GetLimit(tokenOut); inventoryLimit != nil && amountOut.Gt(inventoryLimit) {
			return nil, ErrSwapReverted
		}
	}

	return &pool.CalcAmtOutResult{
		TokenAmountOut: &pool.TokenAmt{Token: tokenOut, Amount: *amountOut},
		Gas:            defaultGas,
	}, nil
}

// quote returns the amount out for amountIn before any inventory limit. Token addresses are lowercase.
func (s *PoolSimulator) quote(tokenIn, tokenOut string, amountIn *uint256.Int) (*uint256.Int, error) {
	tokenIn = strings.ToLower(tokenIn)
	if s.GetTokenIndex(tokenIn) < 0 || s.GetTokenIndex(tokenOut) < 0 {
		return nil, ErrInvalidToken
	}

	if !s.extra.TradingEnabled {
		return nil, ErrTradingDisabled
	}

	if !s.extra.IsInitialised {
		return nil, ErrNotInitialised
	}

	var isBaseToQuote bool
	if strings.EqualFold(tokenIn, s.Info.Tokens[0]) {
		isBaseToQuote = true
	}

	// Now only support swaps up to max prefetch points
	// Quoter may accept larger amounts but interpolation has no data points beyond this range
	// This prevents price deviation when swapping beyond the highest price level
	var maxPrefetchAmount *uint256.Int
	var prefetches []PrefetchRate
	if isBaseToQuote {
		maxPrefetchAmount = s.extra.MaxBaseToQuoteAmount
		prefetches = s.extra.BaseToQuotePrefetches
	} else {
		maxPrefetchAmount = s.extra.MaxQuoteToBaseAmount
		prefetches = s.extra.QuoteToBasePrefetches
	}

	if maxPrefetchAmount != nil && amountIn.Cmp(maxPrefetchAmount) > 0 {
		return nil, ErrSwapReverted
	}

	return GetClosestRate(amountIn, prefetches)
}

func (s *PoolSimulator) CloneState() pool.IPoolSim {
	cloned := *s

	cloned.Info.Reserves = slices.Clone(s.Info.Reserves)

	cloned.extra.BaseToQuotePrefetches = make([]PrefetchRate, len(s.extra.BaseToQuotePrefetches))
	for i, p := range s.extra.BaseToQuotePrefetches {
		cloned.extra.BaseToQuotePrefetches[i] = PrefetchRate{
			AmountIn: p.AmountIn.Clone(),
			Rate:     p.Rate.Clone(),
		}
	}

	cloned.extra.QuoteToBasePrefetches = make([]PrefetchRate, len(s.extra.QuoteToBasePrefetches))
	for i, p := range s.extra.QuoteToBasePrefetches {
		cloned.extra.QuoteToBasePrefetches[i] = PrefetchRate{
			AmountIn: p.AmountIn.Clone(),
			Rate:     p.Rate.Clone(),
		}
	}

	if s.extra.MaxBaseToQuoteAmount != nil {
		cloned.extra.MaxBaseToQuoteAmount = s.extra.MaxBaseToQuoteAmount.Clone()
	}
	if s.extra.MaxQuoteToBaseAmount != nil {
		cloned.extra.MaxQuoteToBaseAmount = s.extra.MaxQuoteToBaseAmount.Clone()
	}

	return &cloned
}

func (s *PoolSimulator) UpdateState(params pool.UpdateStateParams) {
	tokenIn := params.TokenAmountIn.Token
	tokenOut := params.TokenAmountOut.Token

	amtIn := params.TokenAmountIn.Amount
	amtOut := params.TokenAmountOut.Amount

	if strings.EqualFold(tokenIn, s.Info.Tokens[0]) {
		s.addReserves(0, &amtIn, &amtOut)
		s.extra.BaseToQuotePrefetches = s.updatePrefetches(s.extra.BaseToQuotePrefetches, &amtIn, &amtOut)
		if s.extra.MaxBaseToQuoteAmount != nil {
			s.extra.MaxBaseToQuoteAmount = subTill0U(s.extra.MaxBaseToQuoteAmount, &amtIn)
		}
	} else {
		s.addReserves(1, &amtIn, &amtOut)
		s.extra.QuoteToBasePrefetches = s.updatePrefetches(s.extra.QuoteToBasePrefetches, &amtIn, &amtOut)
		if s.extra.MaxQuoteToBaseAmount != nil {
			s.extra.MaxQuoteToBaseAmount = subTill0U(s.extra.MaxQuoteToBaseAmount, &amtIn)
		}
	}

	if limit := params.SwapLimit; limit != nil {
		_, _, err := limit.UpdateLimit(tokenOut, tokenIn, &amtOut, &amtIn)
		if err != nil {
			log.Err(err).Msg("tessera.UpdateState failed")
		}
	}
}

// addReserves adds amtIn to reserve in and takes amtOut from the other one. A quote without a limit may exceed
// the reserve: it floors at 0, which refuses every later limited quote as a negative reserve did.
func (s *PoolSimulator) addReserves(in int, amtIn, amtOut *uint256.Int) {
	rIn, rOut := &s.Info.Reserves[in], &s.Info.Reserves[1-in]
	rIn.Add(rIn, amtIn)
	if _, underflow := rOut.SubOverflow(rOut, amtOut); underflow {
		rOut.Clear()
	}
}

func (s *PoolSimulator) CalcLimit() map[string]*uint256.Int {
	tokens, reserves := s.GetTokens(), s.GetReserves()
	inventory := make(map[string]*uint256.Int, len(tokens))
	for i, token := range tokens {
		inventory[token] = reserves[i].Clone()
	}
	return inventory
}

func (s *PoolSimulator) GetMetaInfo(_, _ string) any {
	return struct {
		BlockNumber uint64 `json:"blockNumber"`
		TesseraSwap string `json:"tesseraSwap"`
	}{
		BlockNumber: s.Info.BlockNumber,
		TesseraSwap: s.tesseraSwap,
	}
}

func (s *PoolSimulator) updatePrefetches(prefetches []PrefetchRate, amtIn, amtOut *uint256.Int) []PrefetchRate {
	for i := range prefetches {
		prefetches[i].AmountIn = subTill0U(prefetches[i].AmountIn, amtIn)
		if prefetches[i].Rate != nil {
			prefetches[i].Rate = subTill0U(prefetches[i].Rate, amtOut)
		}
	}

	for len(prefetches) > 0 && prefetches[0].AmountIn.IsZero() {
		prefetches = prefetches[1:]
	}

	return prefetches
}

func subTill0U(a, b *uint256.Int) *uint256.Int {
	if a.Cmp(b) <= 0 {
		return uint256.NewInt(0)
	}
	return new(uint256.Int).Sub(a, b)
}
