package gmx

import (
	"github.com/KyberNetwork/int256"
	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/big256"
)

type PriceFeed struct {
	RoundID *uint256.Int           `json:"roundId,omitempty"`
	Answer  *int256.Int            `json:"answer,omitempty"`
	Answers map[string]*int256.Int `json:"answers,omitempty"`
}

type RoundData struct {
	RoundId         *uint256.Int
	Answer          *int256.Int
	StartedAt       *uint256.Int
	UpdatedAt       *uint256.Int
	AnsweredInRound *uint256.Int
}

func NewPriceFeed() *PriceFeed {
	return &PriceFeed{
		Answers: make(map[string]*int256.Int),
	}
}

const (
	priceFeedMethodLatestRoundData = "latestRoundData"
	priceFeedMethodGetRoundData    = "getRoundData"
	minRoundCount                  = 2
)

func (pf *PriceFeed) LatestRound() *uint256.Int {
	return pf.RoundID
}

func (pf *PriceFeed) LatestAnswer() *int256.Int {
	return pf.Answer
}

// GetRoundData returns roundId, answer, startedAt, updatedAt, answeredInRound
func (pf *PriceFeed) GetRoundData(roundID *uint256.Int) (*uint256.Int, *int256.Int, *uint256.Int, *uint256.Int,
	*uint256.Int) {
	return roundID, pf.Answers[roundID.String()], big256.U0, big256.U0, big256.U0
}
