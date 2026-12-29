package gmx

import "github.com/holiman/uint256"

type PancakePair struct {
	Reserves      []*uint256.Int `json:"reserves,omitempty"`
	TimestampLast uint32         `json:"timestampLast,omitempty"`
}

func NewPancakePair() *PancakePair {
	return &PancakePair{}
}

const (
	pancakePairMethodGetReserves = "getReserves"
)

func (p *PancakePair) GetReserves() (*uint256.Int, *uint256.Int, uint32) {
	return p.Reserves[0], p.Reserves[1], p.TimestampLast
}
