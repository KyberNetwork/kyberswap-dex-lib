package shared

import (
	"github.com/ethereum/go-ethereum/common"
	"github.com/holiman/uint256"
)

type StaticExtra struct {
	Hook                      string   `json:"hook,omitempty"`
	HookType                  HookType `json:"hookT,omitempty"`
	BufferTokens              []string `json:"buffs,omitempty"`
	HasUnreviewedRateProvider bool     `json:"unreviewedRP,omitempty"`
}

type Extra struct {
	HooksConfig                `json:"hook"`
	StaticSwapFeePercentage    *uint256.Int   `json:"fee,omitempty"`
	AggregateSwapFeePercentage *uint256.Int   `json:"aggrFee,omitempty"`
	BalancesLiveScaled18       []*uint256.Int `json:"balsE18,omitempty"`
	DecimalScalingFactors      []*uint256.Int `json:"decs,omitempty"`
	TokenRates                 []*uint256.Int `json:"rates,omitempty"`
	Buffers                    []*ExtraBuffer `json:"buffs,omitempty"`
}

type RpcResult struct {
	HooksConfigRPC
	StaticSwapFeePercentage *uint256.Int
	PoolDataRPC
	Buffers        func() []*ExtraBuffer
	IsPoolDisabled bool
	BlockNumber    uint64
}

type ExtraBuffer struct {
	DepositRates []*uint256.Int `json:"dRate,omitempty"`
	RedeemRates  []*uint256.Int `json:"rRate,omitempty"`
	MaxDeposit   *uint256.Int   `json:"dMax,omitempty"`
	MaxRedeem    *uint256.Int   `json:"rMax,omitempty"`
}

type Rate struct {
	DepositRate *uint256.Int
	RedeemRate  *uint256.Int
}

type PoolDataRPC struct {
	PoolData struct {
		PoolConfigBits        [32]byte
		Tokens                []common.Address
		TokenInfo             []TokenInfo
		BalancesRaw           []*uint256.Int
		BalancesLiveScaled18  []*uint256.Int
		TokenRates            []*uint256.Int
		DecimalScalingFactors []*uint256.Int
	}
}

type HooksConfig struct {
	EnableHookAdjustedAmounts       bool `json:"adjAmts,omitempty"`
	ShouldCallComputeDynamicSwapFee bool `json:"dynFee,omitempty"`
	ShouldCallBeforeSwap            bool `json:"befSwap,omitempty"`
	ShouldCallAfterSwap             bool `json:"aftSwap,omitempty"`
}

type HooksConfigRPC struct {
	HooksConfigData struct {
		EnableHookAdjustedAmounts       bool
		ShouldCallBeforeInitialize      bool
		ShouldCallAfterInitialize       bool
		ShouldCallComputeDynamicSwapFee bool
		ShouldCallBeforeSwap            bool
		ShouldCallAfterSwap             bool
		ShouldCallBeforeAddLiquidity    bool
		ShouldCallAfterAddLiquidity     bool
		ShouldCallBeforeRemoveLiquidity bool
		ShouldCallAfterRemoveLiquidity  bool
		HooksContract                   common.Address
	}
}

type SwapInfo struct {
	Buffers                []*ExtraBuffer
	AggregateFee           *uint256.Int
	AmountInBeforeConvert  *uint256.Int // vault amount in (pool-token units), set by CalcAmountIn
	AmountOutBeforeConvert *uint256.Int // vault amount out (pool-token units), set by CalcAmountOut
}

type PoolMetaInfo struct {
	BufferTokenIn   string `json:"buffIn,omitempty"`
	BufferTokenOut  string `json:"buffOut,omitempty"`
	BufferSwap      string `json:"buffSwap,omitempty"`
	ApprovalAddress string `json:"approvalAddress,omitempty"`
	BlockNumber     uint64 `json:"blockNumber"`
}

type VaultSwapParams struct {
	Kind           SwapKind
	IndexIn        int
	IndexOut       int
	AmountGivenRaw *uint256.Int
}

type PoolSwapParams struct {
	Kind                    SwapKind
	OnSwap                  OnSwapFn
	StaticSwapFeePercentage *uint256.Int
	AmountGivenScaled18     *uint256.Int
	BalancesScaled18        []*uint256.Int
	IndexIn                 int
	IndexOut                int
}

type OnSwapFn func(param PoolSwapParams) (*uint256.Int, error)

type AfterSwapParams struct {
	Kind                     SwapKind
	IndexIn                  int
	IndexOut                 int
	AmountInScaled18         *uint256.Int
	AmountOutScaled18        *uint256.Int
	TokenInBalanceScaled18   *uint256.Int
	TokenOutBalanceScaled18  *uint256.Int
	AmountCalculatedScaled18 *uint256.Int
	AmountCalculatedRaw      *uint256.Int
}

type TokenInfo struct {
	TokenType     uint8
	RateProvider  common.Address
	PaysYieldFees bool
}
