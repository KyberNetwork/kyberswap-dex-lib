package syntropiaprop

import (
	"math"
	"time"

	"github.com/goccy/go-json"
	"github.com/samber/lo"

	orderbook "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/order-book"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
)

type PoolSimulator struct {
	*orderbook.PoolSimulator
	pool      string
	lastQuote int64
	quoteTime time.Time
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
	if result.TokenAmountOut.Amount.Sign() <= 0 {
		return nil, ErrZeroAmountOut
	}
	return result, nil
}

func (s *PoolSimulator) CalcAmountIn(params pool.CalcAmountInParams) (*pool.CalcAmountInResult, error) {
	if s.expired() {
		return nil, ErrPriceExpired
	}
	return s.PoolSimulator.CalcAmountIn(params)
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
