package dexv2

import (
	"github.com/KyberNetwork/int256"
	"github.com/ethereum/go-ethereum/common"
	"github.com/holiman/uint256"
)

type StructsOverallTokenData struct {
	BorrowRate             *uint256.Int
	SupplyRate             *uint256.Int
	Fee                    *uint256.Int
	IsSupplyPaused         bool
	IsWithdrawPaused       bool
	IsBorrowPaused         bool
	IsPaybackPaused        bool
	IsPaused               bool
	LastStoredUtilization  *uint256.Int
	StorageUpdateThreshold *uint256.Int
	LastUpdateTimestamp    *uint256.Int
	SupplyExchangePrice    *uint256.Int
	BorrowExchangePrice    *uint256.Int
	SupplyRawInterest      *uint256.Int
	SupplyInterestFree     *uint256.Int
	BorrowRawInterest      *uint256.Int
	BorrowInterestFree     *uint256.Int
	TotalSupply            *uint256.Int
	TotalBorrow            *uint256.Int
	Revenue                *uint256.Int
	MaxUtilization         *uint256.Int
	RateData               StructsRateData
}

// StructsRateData is an auto generated low-level Go binding around an user-defined struct.
type StructsRateData struct {
	Version    *uint256.Int
	RateDataV1 StructsRateDataV1Params
	RateDataV2 StructsRateDataV2Params
}

// StructsRateDataV1Params is an auto generated low-level Go binding around an user-defined struct.
type StructsRateDataV1Params struct {
	Token                 common.Address
	Kink                  *uint256.Int
	RateAtUtilizationZero *uint256.Int
	RateAtUtilizationKink *uint256.Int
	RateAtUtilizationMax  *uint256.Int
}

// StructsRateDataV2Params is an auto generated low-level Go binding around an user-defined struct.
type StructsRateDataV2Params struct {
	Token                  common.Address
	Kink1                  *uint256.Int
	Kink2                  *uint256.Int
	RateAtUtilizationZero  *uint256.Int
	RateAtUtilizationKink1 *uint256.Int
	RateAtUtilizationKink2 *uint256.Int
	RateAtUtilizationMax   *uint256.Int
}

// StructsUserBorrowData is an auto generated low-level Go binding around an user-defined struct.
type StructsUserBorrowData struct {
	ModeWithInterest       bool
	IsBorrowPaused         bool
	IsPaybackPaused        bool
	IsPaused               bool
	Borrow                 *uint256.Int
	BorrowLimit            *uint256.Int
	LastUpdateTimestamp    *uint256.Int
	ExpandPercent          *uint256.Int
	ExpandDuration         *uint256.Int
	BaseBorrowLimit        *uint256.Int
	MaxBorrowLimit         *uint256.Int
	BorrowableUntilLimit   *uint256.Int
	Borrowable             *uint256.Int
	BorrowLimitUtilization *uint256.Int
}

// StructsUserSupplyData is an auto generated low-level Go binding around an user-defined struct.
type StructsUserSupplyData struct {
	ModeWithInterest       bool
	IsSupplyPaused         bool
	IsWithdrawPaused       bool
	IsPaused               bool
	Supply                 *uint256.Int
	WithdrawalLimit        *uint256.Int
	LastUpdateTimestamp    *uint256.Int
	ExpandPercent          *uint256.Int
	ExpandDuration         *uint256.Int
	BaseWithdrawalLimit    *uint256.Int
	WithdrawableUntilLimit *uint256.Int
	Withdrawable           *uint256.Int
	DecayEndTimestamp      *uint256.Int
	DecayAmount            *uint256.Int
}

// TokenBaseState is an auto generated low-level Go binding around an user-defined struct.
type TokenBaseState struct {
	FloatBalance                *uint256.Int
	MaxCap                      *uint256.Int
	UnaccountedBorrow           *int256.Int
	DexSupplyAtLiquidity        StructsUserSupplyData
	DexBorrowAtLiquidity        StructsUserBorrowData
	LiquidityTokenData          StructsOverallTokenData
	AvailableForSwapOut         *uint256.Int
	AvailableForSwapOutWithdraw *uint256.Int
	AvailableForSwapOutBorrow   *uint256.Int
}

func liquidityLimitsFromRPC(b TokenBaseState, allowed [4]bool) (*LiquidityLimits, error) {
	s := &LiquidityLimits{Allowed: allowed}
	if b.DexSupplyAtLiquidity.WithdrawalLimit == nil {
		return nil, ErrUnsupportedLiquidityState
	}
	s.DepositSafe = b.DexSupplyAtLiquidity.WithdrawalLimit.Sign() > 0
	for _, entry := range []struct {
		src *uint256.Int
		dst *uint256.Int
	}{{b.FloatBalance, &s.Float}, {b.DexSupplyAtLiquidity.Withdrawable, &s.Withdraw}, {b.DexBorrowAtLiquidity.Borrowable, &s.Borrow}, {b.DexBorrowAtLiquidity.Borrow, &s.Debt}} {
		if entry.src == nil {
			return nil, ErrUnsupportedLiquidityState
		}
		entry.dst.Set(entry.src)
	}
	s.Cash = s.Withdraw
	if s.Borrow.Gt(&s.Cash) {
		s.Cash = s.Borrow
	}
	var supply, borrow, price, other, precision, unit uint256.Int
	if b.LiquidityTokenData.TotalSupply == nil || b.LiquidityTokenData.TotalBorrow == nil || b.LiquidityTokenData.SupplyExchangePrice == nil || b.LiquidityTokenData.BorrowExchangePrice == nil {
		return nil, ErrUnsupportedLiquidityState
	}
	supply.Set(b.LiquidityTokenData.TotalSupply)
	borrow.Set(b.LiquidityTokenData.TotalBorrow)
	price.Set(b.LiquidityTokenData.SupplyExchangePrice)
	other.Set(b.LiquidityTokenData.BorrowExchangePrice)
	precision.SetUint64(1000000000000)
	if price.Lt(&precision) || other.Lt(&precision) || price.BitLen() > 64 || other.BitLen() > 64 {
		return nil, ErrUnsupportedLiquidityState
	}
	if other.Gt(&price) {
		price = other
	}
	// Bound cumulative gross input and output per token to the current largest
	// aggregate. Thus neither aggregate can grow beyond twice this value, and
	// the rounding allowance also covers successive operations across pools.
	if borrow.Gt(&supply) {
		supply = borrow
	}
	if supply.IsZero() || supply.BitLen() > 125 {
		return nil, ErrUnsupportedLiquidityState
	}
	s.Growth = supply
	// Four times the initial aggregate leaves room for rounded raw positions;
	// 32 56-bit quanta cover per-operation user, limit and aggregate rounding,
	// plus exchange-price conversions. Deposits are debited separately, so
	// no benefit from their potentially rounded-down decay amount is assumed.
	shift := max(supply.BitLen()+2-56, 0)
	unit.Add(&price, &precision).SubUint64(&unit, 1).Div(&unit, &precision)
	s.RoundingBuffer.SetOne().Lsh(&s.RoundingBuffer, uint(shift))
	if _, overflow := s.RoundingBuffer.MulOverflow(&s.RoundingBuffer, &unit); overflow {
		return nil, ErrOverflow
	}
	factor := uint256.Int{}
	factor.SetUint64(32)
	if _, overflow := s.RoundingBuffer.MulOverflow(&s.RoundingBuffer, &factor); overflow {
		return nil, ErrOverflow
	}
	if !s.DepositSafe {
		var base, current uint256.Int
		if b.DexSupplyAtLiquidity.BaseWithdrawalLimit == nil || b.DexSupplyAtLiquidity.Supply == nil {
			return nil, ErrUnsupportedLiquidityState
		}
		base.Set(b.DexSupplyAtLiquidity.BaseWithdrawalLimit)
		current.Set(b.DexSupplyAtLiquidity.Supply)
		if base.Gt(&current) {
			s.DepositHeadroom.Sub(&base, &current)
			if s.DepositHeadroom.Gt(&s.RoundingBuffer) {
				s.DepositHeadroom.Sub(&s.DepositHeadroom, &s.RoundingBuffer)
			} else {
				s.DepositHeadroom.Clear()
			}
		}
	}
	return s, nil
}

// The deployed Ethereum user module uses bit 255 as a blanket pause. The
// newer resolver's per-operation pause flags alone do not capture that rule.
func liquidityPermissions(b TokenBaseState, supply, borrow, config, status *uint256.Int, timestamp uint64) ([4]bool, error) {
	if supply == nil || borrow == nil || config == nil || status == nil {
		return [4]bool{}, ErrUnsupportedLiquidityState
	}
	tokenAllowed := config[3]>>63 == 0 && (!status.IsUint64() || status.Uint64() != 2)
	supplyAllowed := !supply.IsZero() && supply[3]>>63 == 0
	borrowAllowed := !borrow.IsZero() && borrow[3]>>63 == 0

	s, r, t := b.DexSupplyAtLiquidity, b.DexBorrowAtLiquidity, b.LiquidityTokenData
	return [4]bool{
		tokenAllowed && supplyAllowed && !s.IsPaused && !s.IsSupplyPaused && !t.IsPaused && !t.IsSupplyPaused,
		tokenAllowed && supplyAllowed && !s.IsPaused && !s.IsWithdrawPaused && !t.IsPaused && !t.IsWithdrawPaused,
		tokenAllowed && borrowAllowed && !r.IsPaused && !r.IsBorrowPaused && !t.IsPaused && !t.IsBorrowPaused,
		tokenAllowed && borrowAllowed && !r.IsPaused && !r.IsPaybackPaused && !t.IsPaused && !t.IsPaybackPaused,
	}, nil
}
