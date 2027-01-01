# kyberswap-dex-lib

## What?

KyberSwap uses this lib for off-chain tracking and computation, specifically

1. Fetch pools;
2. Track latest pool states; and
3. Simulate expected output for a given input swap amount

in order to search for the optimal aggregated swapping route.

## How to Contribute?

**Off-chain:** add a package under `pkg/liquidity-source` (`pkg/source` holds legacy code). Implement:

1. `PoolsListUpdater` or `IPoolFactoryDecoder`: discovers pools.
2. `PoolTracker`: updates pool state from logs or over RPC.
3. `PoolSimulator`: quotes exact-in (`CalcAmountOut`) and exact-out (`CalcAmountIn`), and implements `CloneState`. Use
   `uint256.Int`/`int256.Int`, not `big.Int`, for all math and state. We do not accept new `big.Int` simulators.

**On-chain:** contribute encoding to https://github.com/KyberNetwork/ks-dex-adapter-lib

Read [AGENTS.md](AGENTS.md) for naming, testing, registration, and pull request rules.

## How pool state is updated

The service that uses this library calls `PoolTracker.GetNewPoolState`. It does not call it on every block. The usual triggers are:

| Trigger | `Logs` | `BlockHeaders` |
|---|---|---|
| Pool found by the lists updater or a backfill | empty | empty |
| Pool found from a live factory event | the creation log, if the factory decoder routes it to the pool | headers of the delivered blocks |
| The pool or one of its dependencies emits a log | those logs | headers of the delivered blocks |
| Periodic refresh, if we enable an interval for your DEX | empty | empty |

`Logs` can contain a zero-value log (zero address, no topics). It is not an event, so skip it. Read the full state
over RPC when `Logs` holds no event or the pool has no state yet.

**Factory or singleton contract.** Logs are matched to a pool by the address that emits them. If one contract emits
for many pools, implement `IPoolFactoryDecoder` and `DecodePoolAddressesFromFactoryLog`, and register it with
`poolfactory`:

- `DecodePoolCreated` builds a new pool from its creation log, so pools appear without polling.
- `DecodePoolAddressesFromFactoryLog` returns the pools that each log of the contract belongs to.
- We can backfill older pools with one `eth_getLogs` scan of the contract (`poolfactory.FilterLogsBackfiller`).

Take contract addresses from your `Config`, and list the ones your decoder reads in your pull request. See
`pkg/liquidity-source/ekubo/v3/event_parser.go`, and `pool_tracker.go` next to it for applying events with an RPC
fallback.

**Separate contracts (oracle, fee provider, vault).** Implement `IPoolTrackerWithDependencies`. You then receive the
logs of the pool and of every dependency in one call, sorted by block and log index. Use `log.Address` to tell them
apart.

- Return lowercase hex addresses from `GetDependencies`.
- Keep the "stored" flag in the pool's `Extra`, and reset it when a dependency changes.
- Logs that a dependency emitted before your pool's first update may not reach you.
- Dependencies may not apply to tick-based pools, so confirm with us before you rely on them.

**Reorgs.** `Logs` contains the logs of reverted blocks, with `Removed = true`, mixed with the logs of the new blocks.
If `eth.HasRevertedLog(logs)`, read the full state over RPC and return without applying the logs.

**Missed events.** Delivery is not guaranteed. Prefer events that carry resulting values over deltas, skip logs that
your state already includes, and ask us to enable a periodic refresh so that the state repairs itself.

**Expiring state.** No call happens when state expires without a log, and `CalcAmountOut` receives no block number.
Store the expiry as a unix time in `Extra` (estimate it from the expiry block and the block time, with a margin) and
reject expired quotes in the simulator only when `pool.FactoryParams.Opts.StaleCheck` is true.

## Lens contracts

Some trackers read a pool through a contract that runs inside one `eth_call` and is never deployed
(`pkg/util/ephemeral`). The contracts' Solidity is in `pkg/util/ephemeral/contracts`, and each
package embeds its built contract as JSON, such as `abis/lens.json`. After changing the Solidity,
rebuild every file with:

```sh
go generate -run ephemeral/contracts ./pkg/...
```

This needs [Foundry](https://getfoundry.sh) (`forge`), and nothing else in this repository does:
without `forge` the command leaves the files as they are. `foundry.toml` there fixes the compiler
and its settings, so an unchanged contract builds to the same file on every machine.

The command also records in `pkg/util/ephemeral/contracts/sources.json` the SHA-256 of each file it
wrote and of each file the contract was built from. A test checks it without `forge`, so a contract
file edited by hand, or Solidity changed without a rebuild, fails `go test ./...`.
