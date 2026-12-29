package etherfiebtc

import (
	"github.com/holiman/uint256"

	"github.com/ethereum/go-ethereum/common"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
)

type InitialPool struct {
	Teller     string             `json:"teller"`
	Accountant string             `json:"accountant"`
	Base       string             `json:"base"`
	Decimals   uint8              `json:"decimals"`
	Tokens     []entity.PoolToken `json:"tokens"`
}

type Gas struct {
	Deposit int64
}

type Extra struct {
	IsTellerPaused  bool                        `json:"isTellerPaused"`
	ShareLockPeriod uint64                      `json:"shareLockPeriod"`
	Assets          map[string]Asset            `json:"assets"`
	AccountantState AccountantState             `json:"accountantState"`
	RateProviders   map[string]RateProviderData `json:"rateProviders"`
}

type StaticExtra struct {
	Accountant string `json:"accountant"`
	Base       string `json:"base"`
	Decimals   uint8  `json:"decimals"`
}

type PoolMeta struct {
	BlockNumber     uint64 `json:"blockNumber"`
	ApprovalAddress string `json:"approvalAddress"`
	Teller          string `json:"teller"`
}

type Asset struct {
	AllowDeposits  bool   `json:"allowDeposits"`
	AllowWithdraws bool   `json:"allowWithdraws"`
	SharePremium   uint16 `json:"sharePremium"`
}

type AccountantState struct {
	PayoutAddress                  common.Address `json:"-"`
	HighwaterMark                  *uint256.Int   `json:"-"`
	FeesOwedInBase                 *uint256.Int   `json:"-"`
	TotalSharesLastUpdate          *uint256.Int   `json:"-"`
	ExchangeRate                   *uint256.Int   `json:"exchangeRate"`
	AllowedExchangeRateChangeUpper uint16         `json:"-"`
	AllowedExchangeRateChangeLower uint16         `json:"-"`
	LastUpdateTimestamp            uint64         `json:"lastUpdateTimestamp"`
	IsPaused                       bool           `json:"isPaused"`
	MinimumUpdateDelayInSeconds    uint32         `json:"-"`
	ManagementFee                  uint16         `json:"-"`
	PerformanceFee                 uint16         `json:"-"`
}

type RateProviderData struct {
	IsPeggedToBase bool           `json:"isPeggedToBase"`
	RateProvider   common.Address `json:"rateProvider"`
}
