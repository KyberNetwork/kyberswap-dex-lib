package hermes

import (
	"errors"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/valueobject"
)

// HookAddresses lists the Hermes hook on Elysium (chainId 99901). Hermes runs "sister" pools next
// to a token's launchpad ("main") pool and arbitrages the two inside the sister's swaps.
var HookAddresses = []common.Address{
	common.HexToAddress("0x2378c8F9c005c3F46545779E6219f37A4F9220c0"),
}

// exchange is in valueobject.SingleSwapSourceSet: the afterSwap capture moves the sister price only if it
// is profitable, which the main pool's own hook decides, so a route cannot price a second swap.
const exchange = valueobject.ExchangeUniswapV4Hermes

const (
	// hookGas is the gas a swap through a Hermes pool can spend in the hook on top of the pool's own
	// swap: the captures are capped onchain at CAPTURE_GAS = 800,000 plus the profit bookkeeping.
	hookGas = 1_000_000

	// roundingMargin is taken off the capture's input, in wei: PoolManager rounds the capture and the
	// user's swap separately, the simulator prices both as one swap.
	roundingMargin = 2

	// The main pool's swaps log nothing on the sister pool, so the state is re-read on a schedule.
	refreshSecs      = 5
	livenessInterval = 20 * time.Second
	maxAgeSecs       = 60

	defaultMarginBps = 45 // pools not in poolMarginBps: the p95 over all pools
)

// poolMarginBps is the shortfall only 5% of a pool's swaps exceed when its quote lands 5s later, as the
// main pool moves and the capture grows. Replayed from 8.5k Elysium swaps up to block 29.49M.
var poolMarginBps = map[string]uint64{
	"0x0b166a272087235104aee75794451620ecd88afbfeca60c5c82694654cf56c45": 151,
	"0xb46e31cafe542e716e8d1a9acaca1f4ec43b0fc05ede11d0d9fb741949f43d74": 23,
	"0xf0360c2a50bbda976c3304d61a84401f0823a485c6690ecbcf99fa46c1fb2c6d": 8,
	"0x1fc5a3a1b25f8aef0ccf9e58d704ba12dd9e49ac0b968da9f4f1f51a1cbdca32": 0,
	"0x22a6a4e22b3f193a51ac1ab70b052124584d79d0bee0e704db9c080ac0225497": 0,
	"0x3002978591ad369b9fd4757bf1c979d3d8d60ffaf1184da3fe1f780721d78ec0": 0,
	"0x4e41f6e266cb699f7574ea15d74c01ab65df7946e5720271ac187e34a75e8466": 0,
	"0x65c05fce5e09248f52131ff684239ecb54ec36eb07ec9e86018a8e92a983e10b": 0,
	"0x719c84606eda52712ad78896c18b31296f1ad95a8e52387e7c07196cb8852603": 0,
	"0x8851cc5e31bd88187e7df9a46d91b682041d66c94fac9accbb62a4ad5b353c9d": 0,
	"0x9b2982f71b0b3315ae5c122ccbcbdeb1c645f4fa7b13fbe7905d862423c7da63": 0,
	"0xc0b4b500b476c61dac849aac8dabec6d8ad6f1e625a46b0d3ee3486306849592": 0,
	"0xd532cbc1281d4768fc54371c1b7877b499f4e7cc4eaa02574f44813c99c8dd76": 0,
}

var (
	ErrNotTracked  = errors.New("hermes: sister pool state not tracked")
	ErrStale       = errors.New("hermes: main pool state too old")
	ErrAcrossTicks = errors.New("hermes: capture crosses an initialized tick")

	uQ96  = new(uint256.Int).Lsh(uint256.NewInt(1), 96)
	u1e6  = uint256.NewInt(1e6)
	u1e18 = uint256.NewInt(1e18)
	u1e30 = uint256.MustFromDecimal("1000000000000000000000000000000")
	u1e36 = uint256.MustFromDecimal("1000000000000000000000000000000000000")
)
