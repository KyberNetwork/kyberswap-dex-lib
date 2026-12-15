package syntropiaprop

import (
	"math"
	"time"

	"github.com/goccy/go-json"
	"github.com/holiman/uint256"
	"github.com/samber/lo"

	orderbook "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/order-book"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
)

type PoolSimulator struct {
	*orderbook.PoolSimulator
	pool      string
	lastQuote int64
	quoteTime time.Time
	expiry    int64
	decayMax  uint64
	decayWin  uint64
}

var (
	_ = pool.RegisterFactory(DexType, NewPoolSimulator)
	_ = pool.RegisterUseSwapLimit(DexType)
)

func NewPoolSimulator(params pool.FactoryParams) (*PoolSimulator, error) {
	base, err := orderbook.NewPoolSimulatorWith(params.EntityPool,
		lo.Ternary[time.Duration](params.Opts.StaleCheck, maxAge, math.MaxInt64))
	if err != nil {
		return nil, err
	}
	base.Gas = orderbook.Gas{Base: defaultGas}

	var staticExtra StaticExtra
	if err := json.Unmarshal([]byte(params.EntityPool.StaticExtra), &staticExtra); err != nil {
		return nil, err
	}
	var extra Extra
	if err := json.Unmarshal([]byte(params.EntityPool.Extra), &extra); err != nil {
		return nil, err
	}

	return &PoolSimulator{
		PoolSimulator: base,
		pool:          staticExtra.Pool,
		lastQuote:     extra.Expiry - int64(expiryMargin/time.Second),
		quoteTime:     pool.QuoteTime(params.Opts.StaleCheck, params.EntityPool.Timestamp),
		expiry:        extra.Expiry,
		decayMax:      uint64(extra.DecayMax),
		decayWin:      uint64(extra.DecayWindow),
	}, nil
}

func (s *PoolSimulator) CalcAmountOut(params pool.CalcAmountOutParams) (*pool.CalcAmountOutResult, error) {
	if s.expired() {
		return nil, ErrPriceExpired
	}
	result, err := s.PoolSimulator.CalcAmountOut(params)
	if err != nil {
		return nil, err
	}
	if keep := s.keepPips(); keep < pipsOne {
		var out uint256.Int
		out.SetFromBig(result.TokenAmountOut.Amount)
		out.MulDivOverflow(&out, uint256.NewInt(keep), pipsOneU256) // result <= out: cannot overflow
		result.TokenAmountOut.Amount = out.ToBig()
	}
	if result.TokenAmountOut.Amount.Sign() <= 0 {
		return nil, ErrZeroAmountOut
	}
	return result, nil
}

func (s *PoolSimulator) CalcAmountIn(params pool.CalcAmountInParams) (*pool.CalcAmountInResult, error) {
	if s.expired() {
		return nil, ErrPriceExpired
	}
	keep := s.keepPips()
	if keep == pipsOne {
		return s.PoolSimulator.CalcAmountIn(params)
	}
	// Ask the book for enough output to still deliver amountOut after the decay.
	var out uint256.Int
	out.SetFromBig(params.TokenAmountOut.Amount)
	if _, overflow := out.MulDivOverflow(&out, pipsOneU256, uint256.NewInt(keep)); overflow {
		return nil, orderbook.ErrInsufficientLiquidity
	}
	out.AddUint64(&out, 1)
	grossed := params
	grossed.TokenAmountOut.Amount = out.ToBig()
	return s.PoolSimulator.CalcAmountIn(grossed)
}

// keepPips is the share of the output, in millionths, left after the decay fee. The swap lands
// about expiryMargin after the quote, so the fee is read there: it ramps linearly from 0 to
// decayMax over the last decayWin seconds before expiry.
func (s *PoolSimulator) keepPips() uint64 {
	if s.decayMax == 0 || s.decayWin == 0 {
		return pipsOne
	}
	landing := lo.Ternary(s.quoteTime.IsZero(), time.Now(), s.quoteTime).Unix() + int64(expiryMargin/time.Second)
	elapsed := min(max(int64(s.decayWin)-(s.expiry-landing), 0), int64(s.decayWin))
	return pipsOne - (s.decayMax*uint64(elapsed)+s.decayWin-1)/s.decayWin
}

func (s *PoolSimulator) expired() bool {
	return lo.Ternary(s.quoteTime.IsZero(), time.Now(), s.quoteTime).Unix() > s.lastQuote
}

func (s *PoolSimulator) CloneState() pool.IPoolSimulator {
	cloned := *s
	cloned.PoolSimulator = s.PoolSimulator.CloneState().(*orderbook.PoolSimulator)
	return &cloned
}

func (s *PoolSimulator) GetMetaInfo(_, _ string) any {
	return pool.MetaInfo{ApprovalAddress: s.pool, BlockNumber: s.Info.BlockNumber}
}
