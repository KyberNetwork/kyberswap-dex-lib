package arenabc

import (
	"math/big"

	"github.com/ethereum/go-ethereum/common"
	"github.com/goccy/go-json"
	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/valueobject"
)

type TokenParametersResult struct {
	CurveScaler           *uint256.Int
	A                     uint16
	B                     uint8
	LpDeployed            bool
	LpPercentage          uint8
	SalePercentage        uint8
	CreatorFeeBasisPoints uint8
	CreatorAddress        common.Address
	PairAddress           common.Address
	TokenContractAddress  common.Address
}

func (t *TokenParametersResult) ToTokenParameters() *TokenParameters {
	return &TokenParameters{
		CurveScaler:           t.CurveScaler,
		A:                     t.A,
		B:                     t.B,
		LpDeployed:            t.LpDeployed,
		LpPercentage:          t.LpPercentage,
		SalePercentage:        t.SalePercentage,
		CreatorFeeBasisPoints: t.CreatorFeeBasisPoints,
		PairAddress:           t.PairAddress,
	}
}

type TokenParameters struct {
	CurveScaler           *uint256.Int   `json:"cS"`
	A                     uint16         `json:"a"`
	B                     uint8          `json:"b"`
	LpDeployed            bool           `json:"lD"`
	LpPercentage          uint8          `json:"lP"`
	SalePercentage        uint8          `json:"sP"`
	CreatorFeeBasisPoints uint8          `json:"cFBP"`
	PairAddress           common.Address `json:"pA"`
}

type FeeData struct {
	ProtocolFee    *uint256.Int
	CreatorFee     *uint256.Int
	ReferralFee    *uint256.Int
	TotalFeeAmount *uint256.Int
}

type Extra struct {
	IsPaused              bool             `json:"p"`
	CanDeployLp           bool             `json:"cD"`
	TokenParams           *TokenParameters `json:"tP"`
	TokenSupply           *uint256.Int     `json:"tS"`
	TokenBalance          *uint256.Int     `json:"tB"`
	MaxTokensForSale      *uint256.Int     `json:"mTFS"`
	ProtocolFeeBasisPoint uint8            `json:"pFBP"`
	ReferralFeeBasisPoint uint8            `json:"rFBP"`
	AllowedTokenSupply    *uint256.Int     `json:"aTS"`
}

type StaticExtra struct {
	ChainId      valueobject.ChainID `json:"cI"`
	TokenManager string              `json:"tM"`
	TokenId      *uint256.Int        `json:"tI"`
	LpDeployed   bool                `json:"lD,omitempty"`
}

type MetaInfo struct {
	BlockNumber     uint64 `json:"blockNumber"`
	ApprovalAddress string `json:"approvalAddress,omitempty"`
}

type SwapInfo struct {
	TokenManager            string       `json:"tM"`
	IsBuy                   bool         `json:"iB"`
	TokenId                 *uint256.Int `json:"tI"`
	SwapAmount              *uint256.Int `json:"sA,omitempty"`
	MinScaledTokenAmountOut uint64       `json:"miSA,omitempty"`
	MaxScaledTokenAmountOut uint64       `json:"maSA,omitempty"`

	remainingTokenIn *pool.TokenAmt
	totalSupply      *uint256.Int
	nativeBalance    *uint256.Int
}

// MarshalJSON writes the token id as a plain number: releases that hold it in a *big.Int cannot read a
// quoted one, and a route can be quoted by one version and built by another.
func (s SwapInfo) MarshalJSON() ([]byte, error) {
	type fields SwapInfo
	return json.Marshal(struct {
		fields
		TokenId *big.Int `json:"tI"`
	}{fields(s), s.TokenId.ToBig()})
}
