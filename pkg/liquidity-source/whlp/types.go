package whlp

import (
	"github.com/ethereum/go-ethereum/common"
	"github.com/holiman/uint256"
)

type StaticExtra struct {
	Accountant    common.Address `json:"accountant"`
	Depositor     common.Address `json:"depositor"`
	CommunityCode string         `json:"communityCode"`
}

type Extra struct {
	RateInQuote *uint256.Int `json:"rateInQuote"`
}

type MetaInfo struct {
	Depositor       common.Address `json:"depositor"`
	Accountant      common.Address `json:"accountant"`
	CommunityCode   string         `json:"communityCode"`
	ApprovalAddress common.Address `json:"approvalAddress"`
	BlockNumber     uint64         `json:"blockNumber"`
}
