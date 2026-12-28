# kyberswap-dex-lib — Agent Instructions

## Repository Overview

**kyberswap-dex-lib** is a library used by KyberSwap to integrate with decentralized
exchanges.

### Directory Structure

```text
.
├── pkg/
│   ├── liquidity-source/       # New DEX integrations; prefer this for new work
│   │   └── <dex>/              # constant/config/type, lister, tracker, simulator, ABI, tests
│   ├── source/                 # Legacy integrations and shared pool/list/tracker interfaces
│   │   └── pool/               # IPoolSim interface and simulator factory registry
│   ├── entity/                 # Persisted wire models such as entity.Pool
│   ├── pooltypes/              # Aggregates DEX imports so init() registration runs
│   ├── msgpack/                # Simulator serialization registration and generated bindings
│   ├── swaplimit/              # Shared-inventory limit tracking
│   ├── util/                   # Math, ABI, test helper packages
│   └── valueobject/            # Chain, exchange, address, and token constants
├── go.mod / go.sum             # Go module definition
└── AGENTS.md                   # Agent instructions for this repository
```

Typical new integration shape:

```text
pkg/liquidity-source/<dex>/
├── constant.go                 # DexType, gas constants, sentinel errors
├── type.go                     # Extra, StaticExtra, PoolMeta, SwapInfo, state structs
├── embed.go                    # go:embed wiring for ABI JSON
├── abi.go                      # Parsed ABI handles, call/event helpers if needed
├── abi/                        # Minimal ABI JSON used by the package
├── pool_list_updater.go        # Pool discovery and metadata cursor handling
├── pool_tracker.go             # Full/event-driven state refresh into entity.Pool
├── pool_simulator.go           # Pure in-memory pricing and UpdateState
├── math.go                     # On-chain math port when complex enough to isolate
└── *_test.go                   # Math, simulator, tracker, lister, and verification tests
```

## DEX Integration

### Protocol Exploration

- Confirm contracts are real and callable.
- Verify source facts against deployed behavior. Explorer source is preferred, docs and repos are hints.
- Identify the pool discovery mechanism.
- Identify the exact swap calculation logic, including pricing, fees, rounding, and operation order.
- Identify shared inventory/vault behavior early.
- Check native token support.
- Decide whether to reuse an existing integration or create a new one. Never allow two sources or pools over the same liquidity:
  when an existing source already serves a pool, extend it, do not add a new source or take its pools over.

### Naming Convention

Name a new source `<protocol>-<family>`. Use that same string for the directory under
`pkg/liquidity-source/`, for `DexType`, and for the `pkg/valueobject` exchange constant.

- For protocols with multiple generations, prefer nested packages (unipool/v3, brownfi/v3).
- Sources outside these families keep a plain name: `carbon`, `pendle`. Existing names stay.

Suffixes:
- -v2: Uniswap V2 / Solidly / Velodrome forks — e.g. aeon-v2, velodrome-v2
- -v3: Uniswap V3 forks — e.g. katana-v3
- -v4: Uniswap V4 / Algebra Integral / hooks — e.g. uniswap-v4-b20
- -lb: Liquidity Book
- -prop: Proprietary AMM — e.g. 1010-prop, wasabi-prop
- -fun: Launchpad bonding curve — e.g. alt-fun, virtual-fun

### Pool Discovery - IPoolsListUpdater

- Prefer discovering pools on-chain over off-chain indexes.
- Do not fetch or set reserves during discovery. Use 0 as a placeholder; the tracker will update the real reserves later.
- Do not fetch token symbol/decimals; they will be populated after pool listing. Assume decimals are available for the pool tracker/simulator. Only set the token address and swappable: true.
- Lowercase all pool addresses and token addresses.
- Always wrap native tokens when the protocol supports native swaps (some protocols use the zero address or 0xeeee...eeee).
- Persist immutable metadata the tracker and simulator need in `StaticExtra` of `entity.Pool`
- Listers must not scan blocks themselves: no block cursor or `FilterLogs` loop in an `IPoolsListUpdater`. Discover pools from
  creation logs with a `poolfactory` `IPoolFactoryDecoder` (`DecodePoolCreated`, `IsEventSupported`, plus `SupportedEventTopics`
  to narrow the scan). Historical scans run through `poolfactory.FilterLogsBackfiller`
  (`pkg/source/pool/poolfactory/backfill.go`), driven by the consumer's per-dex `backfill` config (sources, start block, range).
  Example: `pkg/liquidity-source/pons-v2/pool_factory.go`.
- Never hardcode contract addresses (factory, singleton, modules, quoter, extensions) or per-chain address tables in a source.
  Every address is a `Config` field filled from the consumer's per-dex `properties`, validated at construction (error when missing
  or malformed, no chain defaults). Example: `pkg/liquidity-source/doppler-amm/config.go`.

### Pool Tracker - IPoolTracker

- Before writing a tracker, read "How pool state is updated" in [README.md](README.md): triggers, reorgs, dependencies.
- Track reserves and keep reserve order aligned with token order.
- Batch independent reads via multicall when the chain and ABI support it.
- Pin all multicalls to the same block when a refresh needs multiple multicalls to keep pool state consistent.
- Store mutable state in `Extra`, immutable state in `StaticExtra`.
- Track all pool state required by the simulator for `CalcAmtOut`, `CalcAmtIn`, and `UpdateState`, including every flag/check used by the on-chain swap path (e.g. paused, swapEnabled, caps/limits), so the simulator can reject swaps that would revert on-chain.
- For a stateful on-chain DEX, propagate a valid refresh snapshot block to `entity.Pool.BlockNumber` and return it directly from `GetMetaInfo` with `json:"blockNumber"`.
- Use the block from `Aggregate`, `TryBlockAndAggregate`, an existing `GetBlockNumber`, or established event-log state. Pin dependent reads to that block.
- Do not change `Call`/`TryAggregate` merely to get a block number. Verify revert tolerance, `msg.sender`, overrides, pinning, and protocol behavior first; use RPC fixtures and targeted tests when uncertain.
- Fixed-rate/no-op, RFQ/HTTP-only, orderbook, deprecated, and wrapper-only sources without independent on-chain state are N/A; never fabricate a block number.

**Optional: batch RPC** — implement `IBatchRPCPoolTracker` (`pkg/source/pool/batch_rpc.go`) to enable cross-pool RPC batching by the consumer. `LazyNewPoolState` returns an `ILazyRequest` (call descriptors) and an `applyResult` closure (builds `entity.Pool` after results arrive). For sources already using the ethrpc library, use `LazyRequest.AddCall` which converts each `ethrpc.Call` into a raw `ethereum.CallMsg` so the consumer can dispatch via `go-ethereum`'s `BatchCallContext`; sources using other RPC patterns must populate `ILazyRequest` directly. In `applyResult`, validate required fields are non-nil — individual calls can revert independently — and return an error rather than producing corrupt state.

### Pool Simulator - IPoolSim

- `CalcAmtOut` must be pure and must not mutate state on success or failure.
- `UpdateState` must consume the `SwapInfo` returned by `CalcAmtOut`; never recompute swap results.
- `CloneState()` must deep-copy every slice/map/pointer `UpdateState` writes by index or in place; shallow already covers value arrays and fields reassigned wholesale (copy-on-write).
- Repeated quoting and repeated state updates must behave deterministically.
- Mirror on-chain integer math exactly to the wei.
- Always perform overflow checks and ensure state and swap results do not share mutable integer pointers.
- Successful quotes must return positive output amounts; zero-output swap should return an error.
- If a swap does not consume the full input amount, the remaining amount must be returned.
- Gas estimation should reflect the actual swap execution cost.
- Use `uint256.Int`/`int256.Int` for all simulator math and pool state. New `big.Int` code there is not accepted: route finding calls `CalcAmtOut` thousands of times per route, and `big.Int` is 100x+ slower with far more allocations. `big.Int` is fine only at the edges (ABI/RPC decoding in trackers); convert before storing. Reuse helpers in `pkg/util` (`big256`, `int256`, ...) instead of reimplementing.

**Optional capabilities**:
- Implement `CalcLimit()` and support `pool.SwapLimit` when the protocol has shared inventory/vault behavior.
- Implement `SupportsNativeSwap()` when the protocol supports native token.

**Required for PROP and ORDER BOOK sources**: every proprietary AMM (`-prop`, pmm/RFQ-style) and every order book (`-ob`, clob) source must honour `pool.FactoryParams.Opts.StaleCheck` (`pkg/source/pool/factory.go`) in its factory. When true, reject pools whose data is older than the source's max age; when false, never reject on age. A consumer may set it true or false, so every stale gate (pool age, quote expiry, timestamp) must be skipped when it is false. Reference: `pkg/liquidity-source/kuru-ob/pool_simulator.go` (`lo.Ternary(params.Opts.StaleCheck, orderbook.MaxAge, math.MaxInt64)`).

#### Exact-Out Quotes - CalcAmtIn

Implement `CalcAmtIn` (`pool.ICalcAmtIn`) for every source. It must be the inverse
of `CalcAmtOut`. Registering the simulator factory exposes it in `pool.CanCalcAmountIn` automatically.

- Given `TokenAmountOut`, return the minimal `TokenAmountIn` such that `CalcAmtOut` covers it, plus `Gas`. Exact-in fees and rounding apply; do not add an exact-out branch the chain does not have.
- Keep it pure like `CalcAmtOut`: no state mutation on success or failure.
- When liquidity or a limit caps the fill, return the unfilled part in `RemainingTokenAmountOut`; `nil` or zero means fully filled. Honour `Limit` when the pool uses swap limits.

Every implementation must pass `testutil.TestCalcAmountIn`. Build a real `poolSim` from an
`entity.Pool` fixture and call the helper, as in `pkg/liquidity-source/brownfi/v3/pool_simulator_test.go`:

```go
func TestPoolSimulator_CalcAmountIn(t *testing.T) {
	t.Parallel()
	testutil.TestCalcAmountIn(t, testutil.LegacySim{IPoolSim: poolSim})
}
```

The helper quotes every `CanSwapFrom` pair, derives amounts from `CalcAmtOut`, retries partial
fills, and asserts the round trip. Pass a smaller run count only for a slow simulator
(`testutil.TestCalcAmountIn(t, testutil.LegacySim{IPoolSim: poolSim}, 16)`).

### Testing

- Cover pricing, limits, and protocol constraints; port on-chain or documented math cases.
- Pin exact-in values with `testutil.TestCalcAmountOut(t, testutil.LegacySim{IPoolSim: poolSim}, map[idxIn]map[idxOut]map[amtIn]expectedOut)`; an empty expected value means the call must error.
- The helpers above take the `testutil.LegacySim` wrapper. These take the simulator itself: `testutil.TestCalcAmtOutIPoolSim` and `testutil.TestCalcAmountInIPoolSim` pin values, `testutil.TestCloneStateIPoolSim` and `testutil.TestCloneIsolationU256` check `CloneState`. Prefer them in new tests.
- Build test simulators from real `entity.Pool` fixtures. Keep fixtures small and current.

#### Tombstone tests

A tombstone test only proves that a one-time change was safe, such as a hash of the old code's output or a sweep over
every simulator. Afterwards it fails on every intended change and explains nothing.

1. Commit the tombstone test and check that it passes.
2. Before the PR is merged, remove it in a new commit, with its fixtures, scripts and dependencies. Do not amend the
   first commit: the PR history keeps the proof.
3. If it alone covers a behavior, add a small test of that behavior in the removal commit.

Keep tests that state a rule, such as a regression test for a fixed bug or a value taken from the chain.

#### Test data size

This repo is a dependency of other services, so bloated `testdata/` is a cost
paid on every downstream `go get`. Keep fixtures targeted, not exhaustive grid/block dumps, and
don't ship coverage for a code path that isn't live yet.

Every package's `testdata/` must have its own `go.mod` (module path = parent + `/testdata`, no
deps) — Go's module-zip packer excludes any subdirectory with its own `go.mod`, so downstream
`go get` skips it entirely; read fixtures with `os.ReadFile`, which still works from a checkout.
Don't use `go:embed` on a `testdata/` path: it requires the file be in the same module, which
breaks this nested-module boundary — use `os.ReadFile` instead, always.
Exception: skip this for a package using `//go:embed testdata/...`, which requires same-module.

### Registration & wiring

Register the simulator, lister, and tracker factories (keyed by `DexType`; double registration panics). Also required:

1. Add an exchange constant in `pkg/valueobject`.
2. Add the dex type to `pkg/pooltypes`.
3. Run `go generate ./pkg/msgpack/...` to register the simulator type for serialization.

## uint256 Performance Rules

### Stack allocation
- `var x uint256.Int` stays on stack if it doesn’t escape. `new(uint256.Int)` returns a pointer and may escape (heap); prefer stack locals (`var x uint256.Int`) in hot paths.
- Return by value (`(hi, lo uint256.Int)`) avoids heap escape for multi-return.
- `&localVar` passed to a function stays on stack as long as the function doesn't store the pointer.

### Aliasing safety
These ops read all inputs before writing the result, so z==x or z==y is safe:
`Add`, `Sub`, `Mul`, `Div`, `Lsh`, `Rsh`, `And`, `AddOverflow`, `MulDivOverflow`.

### Never use MulMod to compute the high word of a 512-bit product
- `MulMod(x, y, UMax)` triggers `Reciprocal(UMax)` (Barrett reduction precompute) + `reduce4` (5×5 multiply) inside holiman/uint256 — expensive CPU.
- Use 128-bit split: split x,y into 128-bit halves, compute cross-terms, track 256-bit overflow carries with `AddOverflow`, add each carry as `u256.U2Pow128` to hi. See `pkg/liquidity-source/carbon/match.go:mul512` for the full implementation.
- `AddOverflow(x, y)` returns `(*Int, bool)`; ignore the `*Int` with `_` when you just need the carry bool.

### MulDiv vs Mul then Div
- `big256.MulDivUp/Down` use a stack-allocated `[8]uint64` internally — no heap. Safe to call in hot loops.
  Prefer over `MulMod`-based remainder checks.
- Use MulDiv when `x*y` can exceed 256 bits (or you can't prove it can't), or the contract uses a full-precision mulDiv.
- When the product provably fits (bounded inputs; note the bound in a comment), a plain `Mul` then `Div` on a
  stack temp is also zero-alloc and ~20% faster.
- Mirroring Solidity checked `a*b/c`: use `MulOverflow` and return an error on overflow (the chain reverts).
- Mirroring two sequential on-chain divisions (`x / a / b`): keep both floors; don't fuse.

## Addresses

- Encode a `common.Address` with `hexutil.Encode(address[:])`, not `strings.ToLower(address.String())` or `.Hex()`.

## Before committing

Build, test, and lint the packages you changed:

```sh
go build ./... && go test ./pkg/liquidity-source/<dex>/... && golangci-lint run ./pkg/liquidity-source/<dex>/...
```

Run against every changed `.go` file (diffed from `origin/main`, excluding deletions):

```sh
(){sed -i '/^import (/,/^)/{/^$/d}' $*; goimports -local `grep -oP 'module \K.+' go.mod` -w $*} `git diff origin/main --name-status | grep -v '^D' | awk '{print $NF}' | grep '.go$'`
```

This strips blank lines inside `import (...)` blocks, then runs `goimports -local` (using this module's path) to regroup/format imports on exactly the changed files — not the whole tree.

If any changed file adds/removes a registered `IPoolSim` (new `DexType`, new pool type), also regenerate serialization bindings:

```sh
go generate ./pkg/msgpack/...
```

If a change touches the Solidity in `pkg/util/ephemeral/contracts/`, rebuild the contract files the
packages embed and commit them with it:

```sh
go generate -run ephemeral/contracts ./pkg/...
```

It needs `forge` (Foundry); without it the files are left as they are. Never edit a contract file
(`abis/lens.json` and the like) by hand. A package that embeds a new contract puts the line that
writes it right above its `//go:embed`. Commit `pkg/util/ephemeral/contracts/sources.json` with
them: `TestContractFilesMatchTheirSources` checks each file against the hashes in it, and
`TestEveryContractFileIsGenerated` checks the line:

```go
//go:generate go run github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/ephemeral/contracts V3Lens abis/lens.json
//go:embed abis/lens.json
var lensJSON []byte
```

## Pull Request

Create a PR from your feature branch to **kyberswap-dex-lib** `main`.
The PR must contain brief explanation about the DEX background, pricing logic, links to existing documentation, important contract addresses, and anything you think could help us review your code faster.
Add supporting evidence when available, such as explorer links, sample transactions, contract sources, fixtures, or quote comparison results.
