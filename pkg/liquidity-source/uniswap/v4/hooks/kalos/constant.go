package kalos

import (
	"errors"

	"github.com/ethereum/go-ethereum/common"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/valueobject"
)

const DexType = valueobject.ExchangeUniswapV4Kalos

// HookAddresses is KalosDynamic (KalosV4FeeHook), verified at https://github.com/fugakux/kalos-v4-hook. hook_live_test.go
// checks its runtime code hash.
var HookAddresses = []common.Address{
	common.HexToAddress("0x0559EF6bC07974bfaB2149d7fbC0E898914115CF"),
}

// Mirrors of KalosV4FeeHookBase's constants.
const (
	kindStandard uint8 = 0
	kindCreator  uint8 = 1

	feeNone      uint8 = 0
	feeCurrency0 uint8 = 1
	feeCurrency1 uint8 = 2

	pips = 1_000_000
	bps  = 10_000

	variableFeeDenominator = 1_000_000
)

// clockMarginSeconds: how far the wall clock may run ahead of the block timestamp the hook sees. A pool's fee never
// rises with time while no swap lands, so pricing a second early never charges less than the chain.
const clockMarginSeconds = 1

const retrackSeconds = 300

// poolsMappingSlot is the PoolManager's pools mapping slot: a pool's State (slot0 first) is at keccak256(id . 6).
const poolsMappingSlot = 6

// Hook gas measured on the live pools with V4Quoter gas estimates against an unhooked pool (TestLiveHookGas); creator
// pools and pools without a fee asset skip the fee book and cost less, so these overstate them.
const (
	gasFeeAssetIn  int64 = 73_500
	gasFeeAssetOut int64 = 88_800
)

var (
	ErrPoolNotRegistered = errors.New("kalos: pool is not registered with the hook or not tracked yet")
	ErrInvalidFeeState   = errors.New("kalos: invalid fee state")
	ErrAmountTooLarge    = errors.New("kalos: amount above int128 max")
	ErrPartialFill       = errors.New("kalos: the pool did not consume the whole input the hook charged its fee on")
	ErrStateMoved        = errors.New("kalos: the pool's price moved between the tracker's read and the hook's")
)
