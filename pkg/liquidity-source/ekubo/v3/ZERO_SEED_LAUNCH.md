# Zero-seed launch pools

This adapter targets the packed-metadata/tick-rate revision of
[Ekubo's zero-seed launch extension](https://github.com/EkuboProtocol/evm-contracts/blob/1d74ed414a5a91100440b128ef07fbe15acf37a5/docs/zero-seed-launch.md).
The reviewed source is `1d74ed414a5a91100440b128ef07fbe15acf37a5`; canonical main
`fac9631e8fad77271f241733177060fc98be3545` has the same tree.

## Chains

The extension `0x517621Ea1bf51F31826819b118fa4dfEb4D198D2` and its periphery
`0x52378E3Cf26554bc83bBA4fa9ADe6d70Cfa23921` are deployed at the same addresses,
with the same runtime code, on every chain that has the canonical Core
`0x00000000000014aA86C5d3c41765bb24e11bd701`. Launch pools are recognised by
`poolKey.extension` alone: there is no chain check and no configuration field, so
every chain configured for `ekubo-v3` discovers and quotes them. Other launch
addresses use earlier ABIs and are not aliases for this implementation.

Extension deployment blocks, for indexers that start from a block:

| Chain | ID | Block |
|---|---|---|
| Ethereum | 1 | 26572476 |
| Optimism | 10 | 160488606 |
| BNB Chain | 56 | 137798202 |
| Gnosis | 100 | 49651882 |
| Unichain | 130 | 65827630 |
| Polygon | 137 | 98580329 |
| Monad | 143 | 128489372 |
| World Chain | 480 | 38620175 |
| MegaETH | 4326 | 33778978 |
| Robinhood | 4663 | 106030313 |
| Base | 8453 | 66928056 |
| Arbitrum One | 42161 | 530841901 |
| Ink | 57073 | 63077576 |
| Elysium | 99901 | 18632184 |

## Discovery, state and quotes

Discovery includes the extension in the existing Core initialization subgraph
query. The tracker reads Core state/ticks and `getLaunch(poolId)` at one header's
block number, stores that header's timestamp, and verifies its hash again after
the reads. Launch refreshes use RPC even when Core logs are supplied: fee decay
must not depend on the last swap or wall-clock time.

The creator fee is rounded up on actual output for exact input; exact output
grosses up actual input. The returned fee asset is the calculated token. Core's
pool fee is zero. Incomplete fills retain their unconsumed specified amount.
Native currency uses the existing wrapped-native discovery and native execution
conventions.

## Execution

Swaps must go through `Core.forward(extension, abi.encode(poolKey,
swapParameters))`; the extension rejects direct Core swaps. This is the same
forward payload and `(PoolBalanceUpdate, PoolState)` return encoding as
MEVCapture, so the quote metadata (`forward`, skip-ahead 1, and the installed
range bound as the price limit) uses the existing forwarded-swap path. A launch
swap stops at the range bound instead of reverting, so a large hop fills
partially and the executor settles only the returned deltas, as for any price
limit. Exact-output requests whose fee-inclusive input exceeds `int128` revert on
chain and return an overflow error here.

The gas estimate adds 16,311 to the concentrated-liquidity estimate: the measured
difference between a launch hop and the same swap on a plain fee-free
concentrated pool with the same range, liquidity and price, with cold accounts
and a non-zero creator fee ledger.

## Checks

`CI=true go test ./pkg/liquidity-source/ekubo/v3/...` covers:

- the twelve frozen trade vectors (both token orders, 18/18 and 18/6 decimals),
  five fee-curve digests, maximum-fee, overflow and partial-fill limits,
  discovery, serialization and a pinned/reorg RPC fixture;
- `testdata/zero-seed-launch-ethereum-fork.json`: 47 swaps executed on a pinned
  Ethereum mainnet fork (block 26573300) against the deployed Core, extension and
  periphery, through `Core.forward` with this adapter's metadata. Eight launches
  cover buys and sells, exact input and output, native ETH and ERC-20 quotes,
  both token orders, 6- and 18-decimal quotes, fee decay, partial fills to both
  range bounds, maximum and near-maximum fees, an `int128` overflow and trading
  before the start time. The test replays every step and requires identical
  consumed and calculated amounts, creator fee, price limit, and price and
  liquidity after each swap, and an error for every step that reverted on chain.
  The deployed contracts installed exactly the frozen fixture's ranges and
  liquidity.

The Core compact-price rounding fix is shared with #1843.
