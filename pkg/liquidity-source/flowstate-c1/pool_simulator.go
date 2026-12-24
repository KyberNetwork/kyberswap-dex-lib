package flowstatec1

import (
	"errors"
	"strings"

	"github.com/goccy/go-json"
	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/big256"
)

type PoolSimulator struct {
	pool.Sim
	StaticExtra
	Extra
}

var _ = pool.RegisterFactory0(DexType, NewPoolSimulator)

var (
	ErrPoolNotAvailable      = errors.New("pool is currently not available")
	ErrInsufficientLiquidity = errors.New("amount exceeds available tokens")
	ErrInvalidProbe          = errors.New("invalid probe rate")
	ErrZeroAmountOut         = errors.New("amountOut is zero")
	ErrQuoteFailed           = errors.New("quote or balance call failed")
)

func NewPoolSimulator(entityPool entity.Pool) (*PoolSimulator, error) {
	sim, err := pool.SimFromEntity(entityPool)
	if err != nil {
		return nil, err
	}
	sim.Info.Address = strings.ToLower(sim.Info.Address)

	var staticExtra StaticExtra
	if err := json.Unmarshal([]byte(entityPool.StaticExtra), &staticExtra); err != nil {
		return nil, err
	}

	var extra Extra
	if err := json.Unmarshal([]byte(entityPool.Extra), &extra); err != nil {
		return nil, err
	}

	return &PoolSimulator{
		Sim:         sim,
		StaticExtra: staticExtra,
		Extra:       extra,
	}, nil
}

// CanSwapFrom: buy-only, quote asset in (token[0]), inventory token out (token[1]).
func (s *PoolSimulator) CanSwapFrom(token string) []string {
	if token == s.Info.Tokens[0] {
		return []string{s.Info.Tokens[1]}
	}

	return nil
}

func (s *PoolSimulator) CanSwapTo(token string) []string {
	if token == s.Info.Tokens[1] {
		return []string{s.Info.Tokens[0]}
	}

	return nil
}

func (s *PoolSimulator) CalcAmtOut(param pool.CalcAmtOutParams) (*pool.CalcAmtOutResult, error) {
	if !s.Available {
		return nil, ErrPoolNotAvailable
	}

	if s.ProbeQuoteCost.IsZero() || s.ProbeAmount.IsZero() {
		return nil, ErrInvalidProbe
	}

	// No curve price impact up to FillableAmount (vendor spec 3.1): the unit rate
	// sampled at ProbeAmount holds for any size, so scale linearly.
	var amountOut uint256.Int
	big256.MulDivDown(&amountOut, &param.TokenAmountIn.Amount, s.ProbeAmount, s.ProbeQuoteCost)

	if amountOut.IsZero() {
		return nil, ErrZeroAmountOut
	}

	if amountOut.Gt(s.FillableAmount) {
		return nil, ErrInsufficientLiquidity
	}

	return &pool.CalcAmtOutResult{
		TokenAmountOut: &pool.TokenAmt{
			Token:  s.Info.Tokens[1],
			Amount: amountOut,
		},
		Gas: defaultGas,
	}, nil
}

func (s *PoolSimulator) CloneState() pool.IPoolSim {
	cloned := *s
	return &cloned
}

// UpdateState reassigns FillableAmount to a new *uint256.Int rather than mutating
// the existing one in place: CloneState is a shallow copy, and a clone's pointer
// would otherwise alias the original's.
func (s *PoolSimulator) UpdateState(params pool.UpdateStateParams) {
	// cannot wrap for a quoted amount: CalcAmtOut rejects amountOut > FillableAmount.
	s.FillableAmount = new(uint256.Int).Sub(s.FillableAmount, &params.TokenAmountOut.Amount)
}

func (s *PoolSimulator) GetApprovalAddress(_, _ string) string { return s.Market }

func (s *PoolSimulator) GetMetaInfo(_, _ string) any {
	return MetaInfo{
		Market:          s.Market,
		ApprovalAddress: s.Market,
		Pool:            s.StaticExtra.Pool,
		QuoteAsset:      s.QuoteAsset,
		BlockNumber:     s.Info.BlockNumber,
	}
}
