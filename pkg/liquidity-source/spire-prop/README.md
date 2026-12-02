# Spire proprietary AMM (`spire-prop`)

Spire (BaiBai) v2.2 on Base: makers run `PropVault`s created by a `PropVaultFactory`. The long-lived entrypoint proxy (`BaibaiRouterV2`) keeps the v1 taker ABI and adds `swapVault(vault, base, tokenIn, amountIn, minOut, to)` for any factory vault. The earlier CurveBook entrypoint no longer exists on chain, so this package replaces that integration.

Protocol documentation: [overview](https://docs.baibai.cx/takers/overview), [quoting and swapping](https://docs.baibai.cx/takers/quoting-and-swapping), [deployments](https://docs.baibai.cx/takers/deployments).

| Contract | Base |
|---|---|
| Entrypoint / approval target | `0x98c1D9E102Eb2806D902b13186BDc7892aC4fFBa` |
| PropVaultFactory | `0x2363121350056E9E278E457a543CA3BE65FfDa0C` |

## Discovery

`factory.vaults()`, keep `isApprovedVault`, enumerate `vault.listedBases()`. One pool per `(vault, base)`; several vaults can list the same base. New vaults and bases need no configuration. The tracker re-checks approval and the default pricer on every refresh and marks the pair unquotable otherwise. Pool id is the low 20 bytes of `keccak256(vault || base)`.

Config: `entrypoint`, `factory`, `executor` (the `msg.sender` the router sees), `executionLagBlocks` (default 2), `priorityTipWei` (default 0).

## Pricing

Ported from the verified `PropVaultMath`/`PropVaultBase` (default `KinkedCurvePricer`): kinked curve, quote word fees with age cliff and slope, caller surcharge, protocol fee, collar, outflow buckets, free-balance solvency. Pairs whose pricer is not the factory `DEFAULT_PRICER` (the extension's custom-pricer test) are unquotable. Quote age is evaluated at snapshot block + `executionLagBlocks`. The priority-fee surcharge is read from `vault.priorityFeePips(base, priorityTipWei)`; with tip 0 it is 0, matching executors below the vault's tip floor. A stale-state gate (30s from the block timestamp) applies only with `Opts.StaleCheck`.

`CalcAmountIn` inverts the curve (`MinInForOut`), falling back to a bounded search and reporting `RemainingTokenAmountOut` when depth, a bucket or a shared limit caps the fill. The quote token balance and bucket are shared by all pairs of a vault; routes track them with one `SwapLimit` key per vault (`min(free, bucket)`, merged with the minimum).

## Execution

The executor runs `executeGeneric`: approve the entrypoint (it pulls tokenIn with `pullFromTaker`), then `entrypoint.swapVault(vault, base, tokenIn, amountIn, 0, recipient)` with the amountIn patched in. The caller the vault sees is the executor, as in the surcharge read. The enclosing router enforces the final minimum output.

## Validation

```sh
go test ./pkg/liquidity-source/spire-prop ./pkg/msgpack/... ./pkg/pooltypes
SPIRE_RPC_URL=<Base RPC> SPIRE_FIXTURE_PATH=$PWD/pkg/liquidity-source/spire-prop/testdata/base-fixture.json \
  go test -tags integration ./pkg/liquidity-source/spire-prop -run TestLiveParity -v
```

`testdata/base-fixture.json` holds tracked pool state and `vault.quoteAt` results at several block offsets (before the age cliff, past it, at expiry); `TestMatchesVaultQuoteAt` compares to the wei. `TestLiveParity` regenerates it from a live RPC.
