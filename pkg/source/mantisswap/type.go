package mantisswap

import "github.com/holiman/uint256"

type PoolState struct {
	Paused      bool           `json:"Paused"`
	SwapAllowed bool           `json:"SwapAllowed"`
	BaseFee     *uint256.Int   `json:"BaseFee"`
	LpRatio     *uint256.Int   `json:"LpRatio"`
	SlippageA   *uint256.Int   `json:"SlippageA"`
	SlippageN   *uint256.Int   `json:"SlippageN"`
	SlippageK   *uint256.Int   `json:"SlippageK"`
	LPs         map[string]*LP `json:"LPs"`
}

type Extra struct {
	Paused      bool           `json:"Paused"`
	SwapAllowed bool           `json:"SwapAllowed"`
	BaseFee     *uint256.Int   `json:"BaseFee"`
	LpRatio     *uint256.Int   `json:"LpRatio"`
	SlippageA   *uint256.Int   `json:"SlippageA"`
	SlippageN   *uint256.Int   `json:"SlippageN"`
	SlippageK   *uint256.Int   `json:"SlippageK"`
	LPs         map[string]*LP `json:"LPs"`
}

type swapInfo struct {
	lps map[string]*LP
}

type LP struct {
	Address        string       `json:"address"`
	Decimals       uint8        `json:"decimals"`
	Asset          *uint256.Int `json:"asset"`
	Liability      *uint256.Int `json:"liability"`
	LiabilityLimit *uint256.Int `json:"liabilityLimit"`
}

type Gas struct {
	Swap int64
}
