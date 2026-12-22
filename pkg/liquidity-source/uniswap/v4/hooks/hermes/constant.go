package hermes

import (
	"github.com/ethereum/go-ethereum/common"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/valueobject"
)

// HookAddresses lists the Hermes hook on Elysium (chainId 99901). Hermes runs "sister" pools next
// to a token's launchpad pool. When the two prices drift apart, a swap through the sister pool
// first closes the gap inside the same transaction (an arbitrage between the two pools, run by the
// hook) and splits the profit between the sister pool's LPs, the protocol and the swapper.
var HookAddresses = []common.Address{
	common.HexToAddress("0x2378c8F9c005c3F46545779E6219f37A4F9220c0"),
}

// exchange keeps Hermes pools under the exchange the generic hook handling already routes them
// as, so registering the hook changes only their gas, not how or where they are listed.
const exchange = valueobject.Exchange("uniswap-v4-fee")

// hookGas is the gas a swap through a Hermes pool can spend in the hook on top of the pool's own
// swap. The captures of one swap, before and after it together, are capped onchain at
// CAPTURE_GAS = 800,000 (full captures); the two LP payouts, the profit splits and the loop
// bookkeeping add a constant part on top. A capture that runs short of gas is caught and does not
// revert the swap, but it can leave too little gas for the PoolManager settlement that follows,
// so the hop needs this budget whenever a gap is open. Without it, Elysium buys of TROY routed
// through the sister pool ran out of gas in PoolManager.take (traced on 2026-12-21).
const hookGas = 1_000_000
