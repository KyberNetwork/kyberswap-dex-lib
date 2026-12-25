package liquid

import (
	"errors"

	"github.com/KyberNetwork/blockchain-toolkit/number"
	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/big256"

	"github.com/goccy/go-json"
	"github.com/samber/lo"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
)

var (
	ErrPaused            = errors.New("teller is paused")
	ErrShareLocked       = errors.New("share lock period is set")
	ErrInvalidRate       = errors.New("invalid accountant rate")
	ErrInvalidToken      = errors.New("invalid token for swap")
	ErrAssetNotSupported = errors.New("asset not supported")
	ErrMinimumMintNotMet = errors.New("minimum mint not met")
)

type PoolSimulator struct {
	pool.Sim
	extra       Extra
	staticExtra StaticExtra
	ONE_SHARE   *uint256.Int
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
	sim.Info.Tokens = lo.Map(entityPool.Tokens, func(t *entity.PoolToken, _ int) string { return t.Address })

	return &PoolSimulator{
		Sim:         sim,
		extra:       extra,
		staticExtra: staticExtra,
		ONE_SHARE:   big256.TenPow(entityPool.Tokens[0].Decimals),
	}, nil
}

func (s *PoolSimulator) CanSwapTo(token string) []string {
	if token == s.Info.Tokens[0] {
		res := make([]string, 0, len(s.Info.Tokens)-1)
		for i, t := range s.Info.Tokens[1:] {
			if s.extra.AssetData[i].AllowDeposits {
				res = append(res, t)
			}
		}

		return res
	}

	return nil
}

func (s *PoolSimulator) CanSwapFrom(token string) []string {
	for i, t := range s.Info.Tokens[1:] {
		if t == token && s.extra.AssetData[i].AllowDeposits {
			return []string{s.Info.Tokens[0]}
		}
	}

	return nil
}

func (s *PoolSimulator) CalcAmtOut(param pool.CalcAmtOutParams) (*pool.CalcAmtOutResult, error) {
	if s.extra.IsTellerPaused {
		return nil, ErrPaused
	} else if s.extra.ShareLockPeriod > 0 {
		// Locked shares can't be transferred out of the executor.
		return nil, ErrShareLocked
	}

	// Index 0 is the share token, which can only be minted, never deposited.
	indexIn := s.GetTokenIndex(param.TokenAmountIn.Token)
	if indexIn < 1 || indexIn-1 >= len(s.extra.AssetData) || indexIn-1 >= len(s.extra.RateInQuote) {
		return nil, ErrInvalidToken
	}

	if s.GetTokenIndex(param.TokenOut) != 0 {
		return nil, ErrInvalidToken
	}

	asset := s.extra.AssetData[indexIn-1]
	if !asset.AllowDeposits {
		return nil, ErrAssetNotSupported
	}

	rate := s.extra.RateInQuote[indexIn-1]
	if rate == nil || rate.IsZero() { // getRateInQuoteSafe reverts while the accountant is paused
		return nil, ErrInvalidRate
	}

	var shares, tmp uint256.Int
	if _, overflow := shares.MulDivOverflow(&param.TokenAmountIn.Amount, s.ONE_SHARE, rate); overflow {
		return nil, number.ErrOverflow
	}

	if asset.SharePremium > 0 {
		// a premium above 100% would make the shares negative
		if _, underflow := tmp.SubOverflow(big256.UBasisPoint, uint256.NewInt(uint64(asset.SharePremium))); underflow {
			if !shares.IsZero() {
				return nil, ErrMinimumMintNotMet
			}
		} else {
			shares.MulDivOverflow(&shares, &tmp, big256.UBasisPoint)
		}
	}

	return &pool.CalcAmtOutResult{
		TokenAmountOut: &pool.TokenAmt{Token: param.TokenOut, Amount: shares},
		Gas:            lo.Ternary(s.staticExtra.SimpleTeller, simpleTellerGas, defaultGas),
	}, nil
}

func (s *PoolSimulator) UpdateState(pool.UpdateStateParams) {}

func (s *PoolSimulator) CloneState() pool.IPoolSim { return nil }

func (s *PoolSimulator) GetMetaInfo(_ string, _ string) any {
	approval := s.staticExtra.LiquidRefer
	if s.staticExtra.SimpleTeller {
		approval = s.staticExtra.Depositor // pulls tokens from the executor
	}
	return MetaInfo{
		LiquidRefer:     s.staticExtra.LiquidRefer,
		Teller:          s.staticExtra.Teller,
		ApprovalAddress: approval,
		Depositor:       s.staticExtra.Depositor,
		Accountant:      s.staticExtra.Accountant,
		CommunityCode:   s.staticExtra.CommunityCode,
		BlockNumber:     s.Info.BlockNumber,
	}
}
