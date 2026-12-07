package syntropiaprop

import (
	"math"
	"time"

	"github.com/goccy/go-json"
	"github.com/samber/lo"

	orderbook "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/order-book"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
)

// PoolSimulator quotes from the levels the tracker read off the lens. The venue's pricing
// is not reimplemented here.
type PoolSimulator struct {
	*orderbook.PoolSimulator
	staticExtra StaticExtra
	expiry      int64
	quoteTime   time.Time
}

var (
	_ = pool.RegisterFactory(DexType, NewPoolSimulator)
	// Every pair is paid out of one vault.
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
		staticExtra:   staticExtra,
		expiry:        extra.Expiry,
		quoteTime:     pool.QuoteTime(params.Opts.StaleCheck, params.EntityPool.Timestamp),
	}, nil
}

// CalcAmountOut refuses a price that expires before the swap can land, and a zero output,
// which the pool reverts on.
func (s *PoolSimulator) CalcAmountOut(params pool.CalcAmountOutParams) (*pool.CalcAmountOutResult, error) {
	if err := s.checkExpiry(); err != nil {
		return nil, err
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
	if err := s.checkExpiry(); err != nil {
		return nil, err
	}
	return s.PoolSimulator.CalcAmountIn(params)
}

// checkExpiry is evaluated at the snapshot's time while indexing and at the wall clock when
// routing. The pool reverts Inactive once block time is past the expiry.
func (s *PoolSimulator) checkExpiry() error {
	now := s.quoteTime
	if now.IsZero() {
		now = time.Now()
	}
	if now.Unix() > s.expiry-int64(expiryMargin/time.Second) {
		return ErrPriceExpired
	}
	return nil
}

func (s *PoolSimulator) CloneState() pool.IPoolSimulator {
	cloned := *s
	cloned.PoolSimulator = s.PoolSimulator.CloneState().(*orderbook.PoolSimulator)
	return &cloned
}

// GetMetaInfo names the pool, which implements IPropAMM: the executor transfers tokenIn to
// it and calls swap(tokenIn, tokenOut, amountIn, minAmountOut, recipient, deadline), or
// approves it and calls swapWithAllowance with the same arguments.
func (s *PoolSimulator) GetMetaInfo(_, _ string) any {
	return pool.MetaInfo{ApprovalAddress: s.staticExtra.Pool, BlockNumber: s.Info.BlockNumber}
}
