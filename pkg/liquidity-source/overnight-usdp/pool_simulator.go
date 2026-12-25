package overnightusdp

import (
	"github.com/goccy/go-json"
	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/big256"
)

type PoolSimulator struct {
	pool.Sim

	isPaused  bool
	buyFee    *uint256.Int
	redeemFee *uint256.Int

	usdPlusDecimals int64
	assetDecimals   int64 // USDC

	gas int64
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

	return &PoolSimulator{
		Sim:             sim,
		isPaused:        extra.IsPaused,
		buyFee:          extra.BuyFee,
		redeemFee:       extra.RedeemFee,
		usdPlusDecimals: staticExtra.UsdPlusDecimals,
		assetDecimals:   staticExtra.AssetDecimals,
		gas:             defaultGas,
	}, nil
}

func (s *PoolSimulator) CalcAmtOut(params pool.CalcAmtOutParams) (*pool.CalcAmtOutResult, error) {
	if s.isPaused {
		return nil, ErrPoolIsPaused
	}

	amountIn := &params.TokenAmountIn.Amount
	if amountIn.IsZero() {
		return nil, ErrorInvalidAmountIn
	}

	var gross uint256.Int
	var isBuy bool
	switch params.TokenAmountIn.Token {
	case s.Info.Tokens[0]:
		isBuy = true
		if err := s.mint(&gross, amountIn); err != nil {
			return nil, err
		}
	case s.Info.Tokens[1]:
		if err := s.redeem(&gross, amountIn); err != nil {
			return nil, err
		}
	default:
		return nil, ErrorInvalidTokenIn
	}

	amountOut, err := s.takeFee(&gross, isBuy)
	if err != nil {
		return nil, err
	}
	if amountOut.IsZero() {
		return nil, ErrorInvalidAmountOut
	}

	return &pool.CalcAmtOutResult{
		TokenAmountOut: &pool.TokenAmt{Token: params.TokenOut, Amount: amountOut},
		Gas:            s.gas,
	}, nil
}

// CloneState returns nil: cloning is unsupported.
func (s *PoolSimulator) CloneState() pool.IPoolSim { return nil }

func (s *PoolSimulator) UpdateState(_ pool.UpdateStateParams) {}

func (s *PoolSimulator) GetMetaInfo(_ string, _ string) any {
	return PoolMeta{
		Asset:       s.Info.Tokens[0],
		UsdPlus:     s.Info.Tokens[1],
		BlockNumber: s.Info.BlockNumber,
	}
}

// takeFee returns amount minus the buy or redeem fee.
func (s *PoolSimulator) takeFee(amount *uint256.Int, isBuy bool) (uint256.Int, error) {
	rate, denominator := s.redeemFee, redeemFeeDenominator
	if isBuy {
		rate, denominator = s.buyFee, buyFeeDenominator
	}

	var feeAmount, out uint256.Int
	if _, overflow := feeAmount.MulDivOverflow(amount, rate, denominator); overflow {
		return out, ErrorInvalidAmountIn
	}
	if _, underflow := out.SubOverflow(amount, &feeAmount); underflow {
		return out, ErrorInvalidAmountOut
	}
	return out, nil
}

func (s *PoolSimulator) mint(res, amountIn *uint256.Int) error {
	if s.assetDecimals > s.usdPlusDecimals {
		res.Div(amountIn, big256.TenPow(s.assetDecimals-s.usdPlusDecimals))
	} else if _, overflow := res.MulOverflow(amountIn, big256.TenPow(s.usdPlusDecimals-s.assetDecimals)); overflow {
		return ErrorInvalidAmountIn
	}
	return nil
}

func (s *PoolSimulator) redeem(res, amountIn *uint256.Int) error {
	if s.assetDecimals <= s.usdPlusDecimals {
		res.Div(amountIn, big256.TenPow(s.usdPlusDecimals-s.assetDecimals))
	} else if _, overflow := res.MulOverflow(amountIn, big256.TenPow(s.assetDecimals-s.usdPlusDecimals)); overflow {
		return ErrorInvalidAmountIn
	}
	return nil
}
