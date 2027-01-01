# Zero-seed launch pools

This adapter targets the packed-metadata/tick-rate revision of
[Ekubo's zero-seed launch extension](https://github.com/EkuboProtocol/evm-contracts/blob/1d74ed414a5a91100440b128ef07fbe15acf37a5/docs/zero-seed-launch.md).
The reviewed source is `1d74ed414a5a91100440b128ef07fbe15acf37a5`; canonical main
`fac9631e8fad77271f241733177060fc98be3545` has the same tree.

## Chains

The extension `0x517621Ea1bf51F31826819b118fa4dfEb4D198D2` is deployed at the same address, with the same runtime
code, on every chain that has the canonical Core. Set it as `zeroSeedLaunch` in the source config. Other launch
addresses use earlier ABIs and are not aliases for this implementation.

## Discovery, state and quotes

Discovery includes the extension in the Core initialization subgraph query. `getLaunch(poolId)` is set once at
creation, so it rides in the quote data multicall and Core logs refresh the pool without RPC. The simulator charges
the decaying fee at the current time: the fee never rises, so execution charges no more.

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
  discovery, serialization and the RPC/log refresh;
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
