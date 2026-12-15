# LunarBase V2 on BNB Smart Chain

Use `lunarbase-v2` alongside the existing `lunarbase` source. This adapter
prices direct Core swaps using a Go port of
[@lunarbase-gg/v2-math 0.1.0](https://www.npmjs.com/package/@lunarbase-gg/v2-math/v/0.1.0)
under the [MIT license](LICENSE-MIT). It targets lane storage version 5.

## Configure discovery

Start with the [BSC registry](https://github.com/Lunarbase-Lab/LunarBaseIntegrations/blob/main/mainnet/diamond-v2.json).
Replace the two placeholders with the actual Core caller and transaction
origin. Keep lanes disabled until each passes a funded executor simulation.

```json
{
  "chainID": 56,
  "dexID": "lunarbase-v2",
  "core": "0x00008A130e1a6B9195c17818cACF5d9990AA1B99",
  "cash": "0x55d398326f99059fF775485246999027B3197955",
  "router": "<immediate caller of Core>",
  "origin": "<transaction origin>",
  "lanes": [
    {"id": 0, "asset": "0xEeeeeEeeeEeEeeEeEeEeeEEEeeeeEeeeeeeeEEeE", "enabled": false},
    {"id": 2, "asset": "0x7130d2A12B9BCbFAe4f2634d864A1Ee1Ce3Ead9c", "enabled": false},
    {"id": 1, "asset": "0x02Fca66C1D1aFB4E2A7884261eB00F63598a7436", "enabled": false}
  ]
}
```

Each BSC pool has a synthetic key `<lowercase core>:<decimal lane ID>`.
Discovery checks `cash()` and `laneId(asset)` against Core. The tracker
populates balances and prices. Refresh on every head, even without logs,
using a provider that supports batched EIP-1898 canonical hash reads.
The simulator evaluates expiry at its snapshot block. Discard stale heads
and failed refreshes before routing.

## Route and settle

- Token order is base, USDT. A bid sells base and an ask buys base.
  BNB appears as WBNB in Kyber. Use the ordered `assetIn` and `assetOut`
  returned by `GetMetaInfo` to pass the native sentinel to Core.
- Merge all lane limits via `pool.MergeSwapLimits` and create one
  `swaplimit.NewInventory` per route. Pass it to both quote methods and
  `UpdateBalance` for every leg. Clone the inventory and simulators when
  branching. Apply fills serially. A nil inventory only supports isolated
  lane simulations. The opaque cash record updates balances, fee buckets
  and rounding remainder together. Mixed heads and caller contexts fail
  the inventory check.
- Fee exemption depends on the immediate caller's partner membership and
  the origin's blacklist status. Confirm allowlisting with LunarBase for
  each new executor. Refresh with the correct context if the caller or
  origin changes. Never reuse a quote across fee contexts.
- Use the Core address from metadata as the execution target and ERC-20
  spender. Use the single-tuple `swapExactIn` or `swapExactOut` overload
  in the [trading ABI](https://github.com/Lunarbase-Lab/LunarBaseIntegrations/blob/main/abi/DiamondV2.trading.abi.json).
  Native input requires `msg.value` equal to the exact input or maximum
  input. Handle WBNB conversion and forward unused BNB on exact output.
- This library supplies discovery, simulation and execution metadata.
  The router must implement the direct Core call and simulate its full
  transaction with real approvals, sender, recipient, gas policy, limits
  and deadline. The source does not implement the BNB PropAMM interface.
  Quotes fail closed on either pause, invalid prices, insufficient funds,
  enabled Pancake or Moolah guards, or nonzero MEV tax scale.

## Verify

Run `go test -race ./pkg/liquidity-source/lunarbase-v2`. The offline suite
includes funded fork vectors, shared cash, oracle age and reorg checks.

For a read-only comparison of all 12 quote and swap combinations, use a
local BSC fork with all lanes funded, configured, unpaused and freshly
priced. Fund a single test EOA with BNB, BTCB, NVDAB and USDT and approve
Core for the ERC-20 inputs. The test only sends RPC reads and `eth_call`.

```sh
LUNARBASE_V2_RPC=http://127.0.0.1:8545 \
LUNARBASE_V2_ROUTER="$FUNDED_EOA" LUNARBASE_V2_ORIGIN="$FUNDED_EOA" \
LUNARBASE_V2_TEST_SWAPS=1 \
go test ./pkg/liquidity-source/lunarbase-v2 -run TestRPCFork -count=1 -v
```

Omit `LUNARBASE_V2_TEST_SWAPS` to check discovery and refresh alone.
