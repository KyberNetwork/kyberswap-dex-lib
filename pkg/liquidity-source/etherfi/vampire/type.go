package etherfivampire

import (
	"github.com/holiman/uint256"

	"github.com/ethereum/go-ethereum/common"
)

type PoolExtra struct {
	StETH struct {
		TotalPooledEther *uint256.Int
		TotalShares      *uint256.Int
	}

	StETHTokenInfo struct {
		DiscountInBasisPoints      *uint256.Int
		TotalDepositedThisPeriod   *uint256.Int
		TotalDeposited             *uint256.Int
		TimeBoundCapClockStartTime uint32
		TimeBoundCapInEther        uint32
		TotalCapInEther            uint32
	}

	Vampire struct {
		QuoteStEthWithCurve         bool
		TimeBoundCapRefreshInterval uint32
	}

	LiquidityPool struct {
		TotalPooledEther *uint256.Int
	}

	EETH struct {
		TotalShares *uint256.Int
	}

	CurveStETHToETH CurvePoolInfo
}

type CurvePoolInfo struct {
	Reserves    []string
	Extra       string
	StaticExtra string
}

type CurvePlainExtra struct {
	InitialA     *uint256.Int
	FutureA      *uint256.Int
	InitialATime int64
	FutureATime  int64
	SwapFee      *uint256.Int
	AdminFee     *uint256.Int
}

type VampireTokenInfo struct {
	StrategyShare                  *uint256.Int
	EthAmountPendingForWithdrawals *uint256.Int
	Strategy                       common.Address
	IsWhitelisted                  bool
	DiscountInBasisPoints          uint16
	TimeBoundCapClockStartTime     uint32
	TimeBoundCapInEther            uint32
	TotalCapInEther                uint32
	TotalDepositedThisPeriod       *uint256.Int
	TotalDeposited                 *uint256.Int
	IsL2Eth                        bool
}

type SwapInfo struct {
	dx    *uint256.Int
	share *uint256.Int
}
