package hyfiprop

import (
	"errors"

	"github.com/ethereum/go-ethereum/common"
	"github.com/holiman/uint256"
)

// gasDirect is the executor's executeGeneric frame (minus the approve) for HyFi.swapExactInDirect on
// Base: the integer average of 4 Tenderly route simulations (USDC in 2x65024, cbBTC in 2x61105). The
// v4 simulator adds DefaultGas.BaseGas for the PoolManager swap, which the direct path never runs.
const gasDirect int64 = (2*65024 + 2*61105) / 4

const (
	numTicks  = 68 // ticks per book side
	headTicks = 4  // ticks stored in the tip word
	wordTicks = 32 // ticks per tail word
	pips      = 1_000_000
)

var (
	ErrInvalidAmount         = errors.New("hyfi: invalid swap amount")
	ErrPairNotConfigured     = errors.New("hyfi: pair not configured")
	ErrBookExpired           = errors.New("hyfi: book expired")
	ErrInsufficientLiquidity = errors.New("hyfi: book exhausted")
	ErrInsufficientInv       = errors.New("hyfi: contract balance insufficient")
	ErrOverflow              = errors.New("hyfi: arithmetic overflow")
	ErrZeroOutput            = errors.New("hyfi: zero output")
	ErrUnexpectedResponse    = errors.New("hyfi: unexpected RPC response")
)

// HookAddresses are the HyFi contracts, one per chain.
var HookAddresses = []common.Address{
	common.HexToAddress("0x66111aAE1d1f96fbD3442Fe93E27bd10f9876888"), // ethereum
	common.HexToAddress("0x3faBB080A180B89Acbf09834c3D688731efE2888"), // base
	common.HexToAddress("0x21c6Fa93bBc4B5FBE84551986180307e9C166888"), // robinhood
	common.HexToAddress("0x43AE4CbC1421Ed3FB7411ed6a16ba2D31Bf3A888"), // monad
	common.HexToAddress("0x10CCE60F770818F01CC0A01D510E51B2738DE888"), // arbitrum
	common.HexToAddress("0x4aEf20A13650e29dbABd071a95203c12Ad832888"), // unichain
	common.HexToAddress("0x2e699EeE4f2cc309Fb6F35ee34b2ef054757E888"), // bsc
	common.HexToAddress("0xdE8d3D6BfB878fF36CA8d4aC2c7aD1C198772888"), // polygon
}

// uScale is HyFi.SCALE = 1e24.
var uScale = uint256.MustFromDecimal("1000000000000000000000000")
