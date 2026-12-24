package angstrom

import (
	"github.com/holiman/uint256"

	"github.com/ethereum/go-ethereum/common"
)

type HookExtra struct {
	UnlockedFee         *uint256.Int `json:"uFee"`
	ProtocolUnlockedFee *uint256.Int `json:"pFee"`

	LatestAttestations     []Attestation `json:"latestAttestations,omitempty"`
	LatestAttestationsTime int64         `json:"latestAttestationsTime,omitempty"`
}

type SwapInfo struct {
	Adapter      common.Address
	Attestations []Attestation
}

type Attestation struct {
	BlockNumber int    `json:"blockNumber"`
	UnlockData  string `json:"unlockData"`
}

type AttestationsResponse struct {
	Success      bool          `json:"success"`
	Attestations []Attestation `json:"attestations"`
}
