package metricpropamm

import (
	"slices"
	"time"

	"github.com/goccy/go-json"
	"github.com/holiman/uint256"
	"github.com/pkg/errors"
	"github.com/samber/lo"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/big256"
)

type PoolSimulator struct {
	pool.Sim
	poolTimestamp int64
	noStaleCheck  bool // set by the factory when Opts.StaleCheck is false (indexing)
	extra         Extra
	staticExtra   StaticExtra
	decimalsDiff  int
}

var (
	ErrInvalidToken          = errors.New("invalid token")
	ErrInsufficientLiquidity = errors.New("insufficient liquidity")
	ErrUnavailableQuote      = errors.New("quote not available")
	ErrStalePoolData         = errors.New("stale pool data")
)

// NewPoolSimulatorFromParams is the registered factory. Indexing (Opts.StaleCheck=false) skips the age check.
func NewPoolSimulatorFromParams(params pool.FactoryParams) (*PoolSimulator, error) {
	s, err := NewPoolSimulator(params.EntityPool)
	if err == nil {
		s.noStaleCheck = !params.Opts.StaleCheck
	}
	return s, err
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

	reserves := make([]uint256.Int, len(entityPool.Reserves))
	for i, r := range entityPool.Reserves {
		if err := reserves[i].SetFromDecimal(r); err != nil {
			return nil, err
		}
	}

	return &PoolSimulator{
		Sim: pool.Sim{Info: pool.SimInfo{
			Address:  entityPool.Address,
			Exchange: entityPool.Exchange,
			Type:     entityPool.Type,
			Tokens: lo.Map(entityPool.Tokens,
				func(item *entity.PoolToken, _ int) string { return item.Address }),
			Reserves:    reserves,
			BlockNumber: entityPool.BlockNumber,
		}},
		poolTimestamp: entityPool.Timestamp,
		extra:         extra,
		staticExtra:   staticExtra,
		decimalsDiff:  int(entityPool.Tokens[0].Decimals) - int(entityPool.Tokens[1].Decimals),
	}, nil
}

func (s *PoolSimulator) CalcAmtOut(params pool.CalcAmtOutParams) (*pool.CalcAmtOutResult, error) {
	if !s.extra.QuoteAvailable {
		return nil, ErrUnavailableQuote
	}

	if !s.noStaleCheck && s.poolTimestamp+s.extra.MaxAge < time.Now().Unix() {
		return nil, ErrStalePoolData
	}

	zeroToOne := params.TokenAmountIn.Token == s.Info.Tokens[0]

	amountOut, err := s.getRate(zeroToOne, &params.TokenAmountIn.Amount)
	if err != nil {
		return nil, err
	}

	indexOut := s.GetTokenIndex(params.TokenOut)
	if indexOut == -1 {
		return nil, ErrInvalidToken
	}

	if amountOut.Gt(&s.Info.Reserves[indexOut]) {
		return nil, ErrInsufficientLiquidity
	}

	return &pool.CalcAmtOutResult{
		TokenAmountOut: &pool.TokenAmt{
			Token:  params.TokenOut,
			Amount: *amountOut,
		},
		Gas: baseGas + int64(s.extra.Extensions)*gasPerExtension,
	}, nil
}

func (s *PoolSimulator) UpdateState(params pool.UpdateStateParams) {
	indexIn, indexOut := s.GetTokenIndex(params.TokenAmountIn.Token), s.GetTokenIndex(params.TokenAmountOut.Token)
	if indexIn == -1 || indexOut == -1 {
		return
	}
	reserveIn, reserveOut := &s.Info.Reserves[indexIn], &s.Info.Reserves[indexOut]
	reserveIn.Add(reserveIn, &params.TokenAmountIn.Amount)
	if _, underflow := reserveOut.SubOverflow(reserveOut, &params.TokenAmountOut.Amount); underflow {
		reserveOut.Clear()
	}
	amountIn, amountOut := &params.TokenAmountIn.Amount, &params.TokenAmountOut.Amount

	if indexIn == 0 {
		s.extra.Bids, s.extra.InitBid = consumeBins(s.extra.Bids, s.extra.InitBid, amountIn, amountOut)
	} else {
		s.extra.Asks, s.extra.InitAsk = consumeBins(s.extra.Asks, s.extra.InitAsk, amountIn, amountOut)
	}
}

// consumeBins takes amountOut of maker volume off the front of bins, which start at price start. The bins the
// swap fills are dropped; the one it ends in keeps its unfilled volume, and the start price moves to where the
// fill ended, interpolated within that bin as getRateLegacy interpolates. Every bin left has its cumulative volume
// lowered by amountOut and its cumulative input, when the pool tracks it, by amountIn, which keeps walkDepth's
// per-bin input and output. It returns new bins and a new start price, and does not modify its arguments (a clone
// shares the prices with its original).
//
// It moves the swapped side only. The contract keeps one position for both sides, so a swap also moves the other
// side's start price and adds the crossed bins to it as liquidity. Left as it was, the other side quotes slightly
// less than the chain does after the swap (0.06-2 bps on an Ethereum fork), never more. Consecutive swaps in the
// same direction match the contract exactly.
func consumeBins(bins []Bin, start, amountIn, amountOut *uint256.Int) ([]Bin, *uint256.Int) {
	prevVolume, prevPrice := big256.U0, start
	for i, bin := range bins {
		if !bin.CumulativeVolume.Gt(amountOut) {
			prevVolume, prevPrice = bin.CumulativeVolume, bin.Price
			continue
		}
		var inBin, filled uint256.Int
		inBin.Sub(bin.CumulativeVolume, prevVolume)
		filled.Sub(amountOut, prevVolume)
		price := interpolate(prevPrice, bin.Price, &filled, &inBin)

		left := make([]Bin, len(bins)-i)
		for j, b := range bins[i:] {
			left[j] = Bin{BinIdx: b.BinIdx, Price: b.Price, CumulativeVolume: new(uint256.Int).Sub(b.CumulativeVolume, amountOut)}
			if b.CumulativeInput != nil {
				// a bin whose input the swap has used up has none left; walkDepth skips it
				left[j].CumulativeInput = new(uint256.Int)
				if b.CumulativeInput.Gt(amountIn) {
					left[j].CumulativeInput.Sub(b.CumulativeInput, amountIn)
				}
			}
		}
		return left, price
	}
	return []Bin{}, prevPrice
}

// interpolate returns floor(from + (to-from)*num/den); den = 0 gives from.
func interpolate(from, to, num, den *uint256.Int) *uint256.Int {
	var res uint256.Int
	if den.IsZero() {
		return res.Set(from)
	}
	if to.Lt(from) {
		return res.Sub(from, big256.MulDivUp(&res, res.Sub(from, to), num, den))
	}
	res.MulDivOverflow(res.Sub(to, from), num, den)
	return res.Add(from, &res)
}

func (s *PoolSimulator) GetMetaInfo(tokenIn, tokenOut string) any {
	return PoolMeta{
		SwapDirection:        tokenIn == s.Info.Tokens[0],
		PriceProviderAddress: s.staticExtra.PriceProviderAddress,
		BlockNumber:          s.Info.BlockNumber,
	}
}

// CloneState shallow-copies Asks and Bids because UpdateState replaces the
// consumed side via consumeBins (which allocates a new slice and new integers)
// and never mutates existing Bin slices or their integers in place.
func (s *PoolSimulator) CloneState() pool.IPoolSim {
	cloned := *s
	cloned.Info.Reserves = slices.Clone(s.Info.Reserves)
	return &cloned
}

// getRate walks the depth per Metric's "Estimate a fill from depth". Pools stored without
// cumulative input (before it was tracked) use the legacy price-averaging estimate.
func (s *PoolSimulator) getRate(zeroToOne bool, amountIn *uint256.Int) (*uint256.Int, error) {
	if bins := lo.Ternary(zeroToOne, s.extra.Bids, s.extra.Asks); len(bins) > 0 && bins[0].CumulativeInput != nil {
		return s.walkDepth(!zeroToOne, bins, amountIn)
	}
	return s.getRateLegacy(zeroToOne, amountIn)
}

func (s *PoolSimulator) getRateLegacy(zeroToOne bool, amountIn *uint256.Int) (*uint256.Int, error) {
	currentPrice, prevVolume := lo.Ternary(zeroToOne, s.extra.InitBid, s.extra.InitAsk), big256.U0
	remaining := *amountIn

	var weightedPrice, filled uint256.Int // sums over the fills of price*volume and volume

	for _, bin := range lo.Ternary(zeroToOne, s.extra.Bids, s.extra.Asks) {
		// Convert the bin's maker volume to taker volume at the bin's price, to compare with remaining.
		var volume, binIn uint256.Int
		if _, underflow := volume.SubOverflow(bin.CumulativeVolume, prevVolume); underflow ||
			s.calculateAmountFromPrice(&binIn, !zeroToOne, &volume, bin.Price) {
			return nil, ErrUnavailableQuote
		}

		last := !remaining.Gt(&binIn)
		exitPrice, taken := bin.Price, &binIn
		if last {
			exitPrice, taken = interpolate(currentPrice, bin.Price, &remaining, &binIn), &remaining
		}

		var fillPrice uint256.Int
		fillPrice.Rsh(fillPrice.Add(currentPrice, exitPrice), 1)
		_, of1 := fillPrice.MulOverflow(&fillPrice, taken)
		_, of2 := weightedPrice.AddOverflow(&weightedPrice, &fillPrice)
		if of1 || of2 {
			return nil, ErrUnavailableQuote
		}
		filled.Add(&filled, taken)
		remaining.Sub(&remaining, taken)
		if last {
			break
		}
		currentPrice, prevVolume = bin.Price, bin.CumulativeVolume
	}

	if !remaining.IsZero() {
		return nil, ErrInsufficientLiquidity
	}
	if filled.IsZero() {
		// Should not possible, just safety check to avoid division by zero.
		return nil, ErrUnavailableQuote
	}

	var amountOut uint256.Int
	if s.calculateAmountFromPrice(&amountOut, zeroToOne, amountIn, weightedPrice.Div(&weightedPrice, &filled)) {
		return nil, ErrUnavailableQuote
	}
	return &amountOut, nil
}

// calculateAmountFromPrice sets res to amountIn converted at price, and reports an overflow.
func (s *PoolSimulator) calculateAmountFromPrice(res *uint256.Int, zeroToOne bool, amountIn, price *uint256.Int) (overflow bool) {
	if !zeroToOne {
		return mulDivScaled(res, amountIn, big256.U2Pow64, price, s.decimalsDiff)
	}
	if s.decimalsDiff >= 0 {
		return mulDivScaled(res, amountIn, price, big256.U2Pow64, -s.decimalsDiff)
	}
	// floor before scaling up, as the estimate always has
	_, of1 := res.MulDivOverflow(amountIn, price, big256.U2Pow64)
	_, of2 := res.MulOverflow(res, big256.TenPow(-s.decimalsDiff))
	return of1 || of2
}
