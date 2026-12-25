package parityprop

import (
	"errors"
	"slices"
	"time"

	"github.com/goccy/go-json"
	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/big256"
)

// Token index convention: Tokens[0] is always base, Tokens[1] is always
// quote -- set by pool_list_updater.go (base()/quote() are read in that
// order) and relied on throughout this file.
const (
	baseIdx  = 0
	quoteIdx = 1
)

type PoolSimulator struct {
	pool.Sim

	staticExtra StaticExtra
	extra       Extra

	baseScale, quoteScale *uint256.Int

	// quoteAt is the indexing clock (snapshot time); 0 means the wall clock.
	quoteAt int64
}

var _ = pool.RegisterFactory(DexType, func(params pool.FactoryParams) (*PoolSimulator, error) {
	sim, err := NewPoolSimulator(params.EntityPool)
	if err != nil {
		return nil, err
	}
	if t := pool.QuoteTime(params.Opts.StaleCheck, params.EntityPool.Timestamp); !t.IsZero() {
		sim.quoteAt = t.Unix()
	}
	return sim, nil
})

func NewPoolSimulator(ep entity.Pool) (*PoolSimulator, error) {
	if len(ep.Tokens) != 2 {
		return nil, errors.New("parity-prop: pool must have exactly 2 tokens")
	}

	var staticExtra StaticExtra
	if err := json.Unmarshal([]byte(ep.StaticExtra), &staticExtra); err != nil {
		return nil, err
	}

	if len(ep.Extra) == 0 {
		return nil, errors.New("parity-prop: pool extra is empty")
	}
	var extra Extra
	if err := json.Unmarshal([]byte(ep.Extra), &extra); err != nil {
		return nil, err
	}
	if extra.MaxSwapNotional == nil || extra.MaxBlockNotional == nil ||
		extra.MinBaseReserve == nil || extra.MinQuoteReserve == nil {
		return nil, errors.New("parity-prop: pool extra missing required fields")
	}

	baseScale, err := big256.NewUint256(staticExtra.BaseScale)
	if err != nil {
		return nil, err
	}
	quoteScale, err := big256.NewUint256(staticExtra.QuoteScale)
	if err != nil {
		return nil, err
	}

	sim, err := pool.SimFromEntity(ep)
	if err != nil {
		return nil, err
	}

	return &PoolSimulator{
		Sim:         sim,
		staticExtra: staticExtra,
		extra:       extra,
		baseScale:   baseScale,
		quoteScale:  quoteScale,
	}, nil
}

// now is the quote clock: the indexing snapshot time when set, else the wall clock.
func (s *PoolSimulator) now() int64 {
	if s.quoteAt > 0 {
		return s.quoteAt
	}
	return time.Now().Unix()
}

// CalcAmtOut ports PmmPool.sol's _quote(): paused/zero-amount are checked
// here (they don't need oracle/param state), then Quote (math.go) replicates
// the oracle-sanity / staleness / spread / notional-cap / reserve-floor
// guards and the linear bid/ask pricing formula in the exact on-chain order.
func (s *PoolSimulator) CalcAmtOut(params pool.CalcAmtOutParams) (*pool.CalcAmtOutResult, error) {
	if s.extra.Paused {
		return nil, ErrPoolPaused
	}

	tokenIn := params.TokenAmountIn.Token
	tokenOut := params.TokenOut
	indexIn := s.GetTokenIndex(tokenIn)
	indexOut := s.GetTokenIndex(tokenOut)
	if indexIn < 0 || indexOut < 0 || indexIn == indexOut {
		return nil, ErrInvalidToken
	}

	amountIn := &params.TokenAmountIn.Amount
	if amountIn.IsZero() {
		return nil, ErrZeroAmount
	}

	tokenInIsBase := indexIn == baseIdx

	outIdx := quoteIdx
	outFloor := s.extra.MinQuoteReserve
	if !tokenInIsBase {
		outIdx = baseIdx
		outFloor = s.extra.MinBaseReserve
	}
	if len(s.Info.Reserves) <= outIdx {
		return nil, ErrInsufficientReserve
	}

	// accumulated = (lastSwapBlock == block.number) ? blockNotional : 0.
	// The simulator's closest analog of "block.number" is the block its
	// state snapshot was taken at (Info.BlockNumber); UpdateState is
	// responsible for keeping LastSwapBlock/BlockNotional consistent with
	// that same reference block across chained swaps within one route.
	accumulated := new(uint256.Int)
	if s.extra.BlockNotional != nil && s.Info.BlockNumber != 0 && s.extra.LastSwapBlock == s.Info.BlockNumber {
		accumulated.Set(s.extra.BlockNotional)
	}

	result, err := Quote(QuoteParams{
		TokenInIsBase:            tokenInIsBase,
		AmountIn:                 amountIn,
		Bid:                      s.extra.OracleBid,
		Mid:                      s.extra.OracleMid,
		Ask:                      s.extra.OracleAsk,
		PriceUpdatedAt:           s.extra.OracleUpdatedAt,
		NowTimestamp:             uint64(s.now()),
		MaxStaleness:             s.extra.MaxStaleness,
		MaxSpreadBps:             s.extra.MaxSpreadBps,
		FeeBps:                   s.extra.FeeBps,
		BaseScale:                s.baseScale,
		QuoteScale:               s.quoteScale,
		MaxSwapNotional:          s.extra.MaxSwapNotional,
		MaxBlockNotional:         s.extra.MaxBlockNotional,
		AccumulatedBlockNotional: accumulated,
		OutBalance:               &s.Info.Reserves[outIdx],
		OutReserveFloor:          outFloor,
	})
	if err != nil {
		return nil, err
	}

	return &pool.CalcAmtOutResult{
		TokenAmountOut: &pool.TokenAmt{Token: tokenOut, Amount: *result.AmountOut},
		Gas:            defaultGas,
		SwapInfo: SwapInfo{
			Notional:      result.Notional,
			SwapBlock:     s.Info.BlockNumber,
			BlockNotional: new(uint256.Int).Add(accumulated, result.Notional),
		},
	}, nil
}

// UpdateState consumes the SwapInfo produced by CalcAmtOut to update
// reserves and the per-block notional accounting (LastSwapBlock/
// BlockNotional), mirroring PmmPool.swap()'s on-chain state transition.
func (s *PoolSimulator) UpdateState(params pool.UpdateStateParams) {
	indexIn := s.GetTokenIndex(params.TokenAmountIn.Token)
	indexOut := s.GetTokenIndex(params.TokenAmountOut.Token)
	if indexIn < 0 || indexOut < 0 || indexIn == indexOut {
		return
	}

	in, out := &s.Info.Reserves[indexIn], &s.Info.Reserves[indexOut]
	in.Add(in, &params.TokenAmountIn.Amount)
	if out.Cmp(&params.TokenAmountOut.Amount) >= 0 {
		out.Sub(out, &params.TokenAmountOut.Amount)
	} else {
		out.Clear()
	}

	// CalcAmtOut already resolved the on-chain accumulate-or-reset branch
	// (lastSwapBlock == block.number) into SwapInfo.BlockNotional -- this is
	// a blind wholesale assign of that result, not a re-derivation. See the
	// `accumulated :=` comment in CalcAmtOut above.
	if swapInfo, ok := params.SwapInfo.(SwapInfo); ok {
		s.extra.LastSwapBlock = swapInfo.SwapBlock
		s.extra.BlockNotional = swapInfo.BlockNotional
	}
}

// CloneState copies Info.Reserves (written by index above). extra's pointer
// fields are shared: UpdateState only reassigns s.extra.BlockNotional, never
// writes through it.
func (s *PoolSimulator) CloneState() pool.IPoolSim {
	cloned := *s
	cloned.Info.Reserves = slices.Clone(s.Info.Reserves)
	return &cloned
}

func (s *PoolSimulator) GetMetaInfo(_, _ string) any {
	return MetaInfo{BlockNumber: s.Info.BlockNumber}
}
