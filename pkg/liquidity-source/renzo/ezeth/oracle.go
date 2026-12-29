package ezeth

import (
	"github.com/KyberNetwork/int256"
	"github.com/holiman/uint256"
)

type Oracle struct {
	RoundId         *uint256.Int `json:"-"`
	Answer          *int256.Int  `json:"answer"`
	StartedAt       *uint256.Int `json:"-"`
	UpdatedAt       *uint256.Int `json:"updatedAt"`
	AnsweredInRound *uint256.Int `json:"-"`
}

func (o *Oracle) LatestRoundData() (*int256.Int, *uint256.Int) {
	return o.Answer, o.UpdatedAt
}
