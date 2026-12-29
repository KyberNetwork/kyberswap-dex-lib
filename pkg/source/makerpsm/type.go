package makerpsm

import (
	"github.com/holiman/uint256"

	"github.com/ethereum/go-ethereum/common"
)

type DexConfig struct {
	Dai  Token       `json:"dai"`
	PSMs []PSMConfig `json:"psms"`
}

type PSMConfig struct {
	Address string `json:"address"`
	Gem     Token  `json:"gem"`
}

type Token struct {
	Address  string `json:"address"`
	Decimals uint8  `json:"decimals"`
}

type PSM struct {
	TIn        *uint256.Int   `json:"tIn"`
	TOut       *uint256.Int   `json:"tOut"`
	Vat        *Vat           `json:"vat"`
	VatAddress common.Address `json:"-"`
	ILK        [32]byte       `json:"-"`

	To18ConversionFactor *uint256.Int
	BlockNumber          uint64 `json:"-"`
	HasBlockNumber       bool   `json:"-"`
}

type Vat struct {
	ILK            ILK          `json:"ilk"`
	Debt           *uint256.Int `json:"debt"` // Total Dai Issued    [rad]
	Line           *uint256.Int `json:"line"` // Total Debt Ceiling  [rad]
	BlockNumber    uint64       `json:"-"`
	HasBlockNumber bool         `json:"-"`
}

type ILK struct {
	Art  *uint256.Int `json:"art"`  // Total Normalised Debt     [wad]
	Rate *uint256.Int `json:"rate"` // Accumulated Rates         [ray]
	Line *uint256.Int `json:"line"` // Debt Ceiling              [rad]
	Spot *uint256.Int `json:"-"`
	Dust *uint256.Int `json:"-"`
}

type Extra struct {
	PSM PSM `json:"psm"`
}

type Gas struct {
	BuyGem  int64
	SellGem int64
}
