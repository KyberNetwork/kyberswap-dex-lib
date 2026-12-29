package moonpot

import (
	"bytes"

	"github.com/ethereum/go-ethereum/accounts/abi"
)

// moonpotHookABIJson covers the MoonpotHook getters Track reads.
const moonpotHookABIJson = `[
	{"inputs": [], "name": "feeBps", "outputs": [{"internalType": "uint256", "name": "", "type": "uint256"}],
	 "stateMutability": "view", "type": "function"},
	{"inputs": [], "name": "tokenIsCurrency0", "outputs": [{"internalType": "bool", "name": "", "type": "bool"}],
	 "stateMutability": "view", "type": "function"},
	{"inputs": [], "name": "floorSqrtPriceX96",
	 "outputs": [{"internalType": "uint160", "name": "", "type": "uint160"}],
	 "stateMutability": "view", "type": "function"},
	{"inputs": [{"components": [
			{"internalType": "Currency", "name": "currency0", "type": "address"},
			{"internalType": "Currency", "name": "currency1", "type": "address"},
			{"internalType": "uint24", "name": "fee", "type": "uint24"},
			{"internalType": "int24", "name": "tickSpacing", "type": "int24"},
			{"internalType": "contract IHooks", "name": "hooks", "type": "address"}
		], "internalType": "struct PoolKey", "name": "key", "type": "tuple"}],
	 "name": "sellLimitSqrtPriceX96",
	 "outputs": [{"internalType": "uint160", "name": "limit", "type": "uint160"}],
	 "stateMutability": "view", "type": "function"}
]`

var MoonpotHookABI abi.ABI

func init() {
	var err error
	MoonpotHookABI, err = abi.JSON(bytes.NewReader([]byte(moonpotHookABIJson)))
	if err != nil {
		panic(err)
	}
}
