# Oort on Base

Use `oort-prop` for both the pool type and exchange on Base (chain ID 8453).
The lister factory supplies the exchange ID. Pass the following properties
for the [WETH–USDC PairPool](https://basescan.org/address/0x707b3E81a70e4578e7908eA5d25EE40B5c0E8B6b)
listed in the Oort integrations guide.

```json
{
  "pools": ["0x707b3E81a70e4578e7908eA5d25EE40B5c0E8B6b"],
  "executors": ["<aggregator executor that calls the pair>"]
}
```

Discovery reads the ordered ERC-20 pair (WETH first, USDC second). The
tracker reads active reserves and registers the current PairOracle as a
dependency. The RPC provider must support canonical block hash selectors
for both `eth_call` and `eth_getStorageAt` (EIP-1898).

## Priority fee cap

`swapExactIn` reverts with `PriorityFeeTooHigh` when `tx.gasprice - basefee`
exceeds the cap in the oracle's latest publication (1 wei in most of them),
unless the pair exempts `msg.sender`. The tracker reads the exemption flag
(selector `0x1d1d63d9`) for each of `executors`, and the simulator quotes only
when all of them are exempt.

The owner can also enable a MEV tax (`setMevTax`) that shrinks the output of a
tipped swap, exempt or not, while the quote views ignore it. It is off today. The
tracker reads it (selector `0x49f202cb`) and the simulator stops quoting while
its `maxBps` is above zero.

## Updates and recovery

KyberSwap chooses how often to refresh the pool. The adapter has no timer.
When `Logs` is empty or contains only zero-value placeholders,
`GetNewPoolState` reads the full state via RPC at a single block, including
paged LP positions when shares are outstanding.

Between refreshes, deliver pool and oracle logs together for each block.
The tracker orders them and applies complete operations in memory. Removed
logs, incomplete operations, invalid state or an oracle replacement trigger
a fresh read. A failed read leaves the previous pool unchanged. A missed
whole operation or events missed during dependency registration can remain
undetected until the next successful refresh.

## Routing

Use `pool.FactoryPoolSim` with `Opts.StaleCheck` enabled. The simulator checks
the stored deadline at construction and on every quote. The deadline uses
the chain timestamp, Base's 200 ms block interval and a one-block margin.
It estimates expiry and can close a route early. Indexers can disable the
wall-clock check for historical data. An oracle already stale or unavailable
at the snapshot block still prevents quoting.

- `CalcAmtOut` and `CalcAmtIn` quote locally in token atoms. The inverse finds
  the smallest input and applies exact-input rounding. Pass its `SwapInfo`
  to `UpdateState` on a clone to account for the actual output and signed fees.
- Output liquidity and the 112-bit input reserve limit can produce partial
  fills. Check `RemainingTokenAmountIn` or `RemainingTokenAmountOut` before
  using a result. Pauses, zero output and uncovered rebates return errors.
- Pricing follows oort-math `c652e23` and oort-contracts `ae26ed4`, including
  oracle spread and LP rebate limits. It excludes priority fees, MEV tax and
  account-specific adjustments. Execution may charge more or revert.
  Transaction construction belongs to the router.
- The routing estimate of 210,000 gas rounds up an isolated Foundry trace
  of `SwapsTest.testPrepaidInputNeedsNoPoolAllowance` at `ae26ed4` (147,314
  gas for the pool call plus 34,304 for the separate input transfer).
  Real token and routing costs vary.
