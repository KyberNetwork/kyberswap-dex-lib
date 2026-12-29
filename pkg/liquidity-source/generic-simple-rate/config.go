package generic_simple_rate

import "github.com/holiman/uint256"

type Config struct {
	DexID           string       `json:"dexID"`
	PoolPath        string       `json:"poolPath"`
	PausedMethod    string       `json:"pausedMethod"`
	RateMethod      string       `json:"rateMethod"`
	DefaultRate     *uint256.Int `json:"defaultRate"`
	RateUnit        *uint256.Int `json:"rateUnit"`
	IsRateInversed  bool         `json:"isRateInversed"`
	IsRateUpdatable bool         `json:"isRateUpdatable"`
	IsBidirectional bool         `json:"isBidirectional"`
	DefaultGas      *uint256.Int `json:"defaultGas"`

	// If IsRateInversed = true, amountToken0 = amountToken1 * rateUnit / rate
	// If IsRateInversed = false, amountToken0 = amountToken1 * rate / rateUnit
}
