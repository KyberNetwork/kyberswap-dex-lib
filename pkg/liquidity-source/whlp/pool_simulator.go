package whlp

import (
	"errors"

	"github.com/goccy/go-json"
	"github.com/holiman/uint256"
	"github.com/samber/lo"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/big256"
)

var (
	ErrInvalidToken      = errors.New("invalid token for swap")
	ErrInvalidRate       = errors.New("invalid rate")
	ErrMinimumMintNotMet = errors.New("minimum mint not met")
	ErrOverflow          = errors.New("overflow")
)

type PoolSimulator struct {
	pool.Sim
	extra       Extra
	staticExtra StaticExtra
	oneShare    *uint256.Int
}

var _ = pool.RegisterFactory0(DexType, NewPoolSimulator)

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
	// keep the stored casing: the lister writes checksummed addresses
	sim.Info.Tokens = lo.Map(entityPool.Tokens, func(t *entity.PoolToken, _ int) string { return t.Address })

	return &PoolSimulator{
		Sim:         sim,
		extra:       extra,
		staticExtra: staticExtra,
		oneShare:    big256.TenPow(entityPool.Tokens[0].Decimals),
	}, nil
}

func (s *PoolSimulator) CanSwapTo(token string) []string {
	if token == s.Info.Tokens[0] {
		return []string{s.Info.Tokens[1]}
	}

	return nil
}

func (s *PoolSimulator) CanSwapFrom(token string) []string {
	if token == s.Info.Tokens[1] {
		return []string{s.Info.Tokens[0]}
	}

	return nil
}

func (s *PoolSimulator) CalcAmtOut(param pool.CalcAmtOutParams) (*pool.CalcAmtOutResult, error) {
	indexIn := s.GetTokenIndex(param.TokenAmountIn.Token)
	if indexIn != 1 {
		return nil, ErrInvalidToken
	}

	if s.extra.RateInQuote == nil || s.extra.RateInQuote.IsZero() {
		return nil, ErrInvalidRate
	}

	var shares uint256.Int
	if _, overflow := shares.MulDivOverflow(&param.TokenAmountIn.Amount, s.oneShare, s.extra.RateInQuote); overflow {
		return nil, ErrOverflow
	}

	if shares.IsZero() {
		return nil, ErrMinimumMintNotMet
	}

	return &pool.CalcAmtOutResult{
		TokenAmountOut: &pool.TokenAmt{Token: param.TokenOut, Amount: shares},
		Gas:            defaultGas,
	}, nil
}

// CloneState returns nil: cloning is unsupported.
func (s *PoolSimulator) CloneState() pool.IPoolSim { return nil }

func (s *PoolSimulator) UpdateState(param pool.UpdateStateParams) {}

func (s *PoolSimulator) GetMetaInfo(_ string, _ string) any {
	return MetaInfo{
		Depositor:       s.staticExtra.Depositor,
		Accountant:      s.staticExtra.Accountant,
		CommunityCode:   s.staticExtra.CommunityCode,
		ApprovalAddress: s.staticExtra.Depositor,
		BlockNumber:     s.Info.BlockNumber,
	}
}
