# efficient-prop

Efficient PropAMM listings. A PropAMM front holds any number of listings. Each listing is one pair on one pool: its
maker posts quotes and depth on chain, and the front fills a taker from them out of the pool's custody. Every listing
is reached through its own listing door, an immutable `IPropAMM` contract with one pair, created by the front's door
factory at the CREATE2 address of the listing id (`doorOf(listing)`):

| Entry | What it does |
|---|---|
| `quote(tokenIn, tokenOut, amountIn)` | View: what a fill of `amountIn` pays now; reverts where the listing does not fill it |
| `swapFrom(tokenIn, tokenOut, amountIn, minOut, recipient, deadline)` | Pull entry: takes `amountIn` from the caller by allowance and fills it |
| `FRONT`, `LISTING`, `TOKEN0`, `TOKEN1` | Immutables: the front, the listing id and the pair |

A fill is all or nothing. Nothing routes until the dex is enabled in config with an approved desk and a listing of
that desk is live on the front.

## Chains

The front proxy and core protocol contracts hold deterministic addresses across the five production chains, each chain running its own build behind the front proxy:

| Chain | Build / Lane | Clock | Read |
|---|---|---|---|
| Ethereum (`1`) | builder build (`laneKind=0`): a maker's update lands only in a block a builder builds with it | `clockMode=0` (12 s blocks) | `/state` (Ethereum) |
| Base (`8453`) | storage build with the packed desk (`laneKind=1`): a maker's word stands in storage | `clockMode=2` (200 ms blocks via `BaseTime`) | the head (Storage chains) |
| BNB Chain (`56`) | builder build (`laneKind=2`), Ethereum's desk code | `clockMode=3` (450 ms blocks; reads whole seconds until BEP-706 is active on-chain) | `/state` (BNB Chain) |
| Arbitrum One (`42161`) | storage build with the packed desk (`laneKind=1`): a maker's word stands in storage | `clockMode=0`, sub-second blocks (varies with activity, whole-second timestamp) | the head (Storage chains) |
| Robinhood Chain (`4663`) | storage build with the packed desk (`laneKind=1`): a maker's word stands in storage | `clockMode=0`, sub-second blocks (varies with activity, whole-second timestamp) | the head (Storage chains) |

Deterministic protocol addresses and per-chain deployment status across the five chains:

| Contract | Address | Deployment status |
|---|---|---|
| `PropAMMFront` (deterministic cross-chain proxy) | `0x0000000000aA12e24c43369A03A4b916D3Cd7CED` | Live on Ethereum (`1`) & BNB Chain (`56`); deterministic address not yet deployed on Base (`8453`), Arbitrum One (`42161`), Robinhood Chain (`4663`) |
| `ListingDoors` (door factory) | `0x96aff8335B2Ad024557885e76338A519DE788e95` | Live on Ethereum (`1`) & BNB Chain (`56`); deterministic address not yet deployed on Base (`8453`), Arbitrum One (`42161`), Robinhood Chain (`4663`) |
| `PropAMMSwapDoor` | `0x2602b4eCe95f2c2Eb39b11012Bd9E90320280cb1` | Live on Ethereum (`1`) & BNB Chain (`56`); deterministic address not yet deployed on Base (`8453`), Arbitrum One (`42161`), Robinhood Chain (`4663`) |
| `PropAMMFeeDoors` (fee-door factory) | `0x85eCC0d5747c76d928AB50AC7697D3B8d99120A4` | Live on Ethereum (`1`) (keep `feeDoorFactory` unset until per-listing fee doors are opened) |
| `FLAMMFactory` | `0x3a3c16fc371CE630Dd4E672b7fDEC632DAD7Ea69` | Live on all 5 chains (`1`, `8453`, `56`, `42161`, `4663`) |
| `PropAMMLauncher` | `0x2E95bEe8dC99C8d3B39960b18692F618de3becc9` | Live on all 5 chains (`1`, `8453`, `56`, `42161`, `4663`) |
| `MMRouter` | `0x45B01A518de2742F21f7083ef6A8cd90622f249b` | Live on all 5 chains (`1`, `8453`, `56`, `42161`, `4663`) |
| `PriceFeed` | `0x45f0A880759A4F8dc15e3d7840A44C07Afa82dC6` | Live on all 5 chains (`1`, `8453`, `56`, `42161`, `4663`) |
| `PropAMMBlockDoor` (BAP-710 block door) | `0x5c763d9c322ab8E6e5EF550d4B9793aE67b9E93d` | Live on BNB Chain (`56`) |

The source reads one generation of the front: the one whose desks answer a 128-bit quote, its desk code hash
(`CELL_CODEHASH()`, read once and kept, and which no upgrade of a front may change) `0x531dbe74…9e07`
(`0x531dbe74be7f7326b30d9d2bf030853193a26aadf59185a30b26f4a3c17a9e07`) on its builder build (Ethereum, BNB Chain) and
provisional storage packed-desk code hash `0xade6bed4…aef0`
(`0xade6bed471ff001d34bbcfe90483318afba0d247129f26795e32f0c9817daef0`, to be confirmed on-chain once the Base, Arbitrum
One, and Robinhood Chain storage fronts deploy) on its storage build. Its `doorView` answers 25 words, the listing's
step base last. A front of any other desk code hash, or a `doorView` answer of any other length, is refused by name
(`ErrGeneration`): never read as a listing never reserved.

Everything below holds on every chain unless a chain's section says otherwise.

## What is listed and quoted

One pool per door: the pool address is the door, the tokens are `TOKEN0` and `TOKEN1`, and `StaticExtra` holds the
front, the listing id and the listing's pool (`custody`). Listing ids run from 1 in order, so the
lister reads `front.doorView(id)` and `factory.doorOf(id)` in batches of 64 pinned to one block, at most `maxListings`
(4,096) a poll. Only the front's state says a listing is live, so the whole list is read on every poll, and a poll
returns the doors the last one did not list: the metadata names them, so a listing relisted is returned again.

Anyone may open a desk, a listing and a price source on the front, so nothing is quoted for being there. A listing is
listed and quoted only where:

- **its maker is approved**: its desk's contract is one `approvedDesks` names (Config). The set is empty by default;
- its door is genuine: the CREATE2 child of the configured factory under the factory's own `DOOR_CODEHASH()`, with
  immutables naming the configured front, the listing and its pair;
- every price source it reads is in `approvedSources`, read from the front's storage at each refresh, so a listing
  rebound to another source is dropped at the next refresh;
- the front's implementation (its proxy's ERC-1967 slot, read at every refresh) is in `implementations`: the source
  reads the front's storage by its layout, which an upgrade may change;
- its tip cap is at least `minTipCapWei`, or 0, which on a builder build (Ethereum, BNB Chain) means no cap and on
  a storage build (Base, Arbitrum One, Robinhood Chain) fills nothing, so such a listing is idle there. A fill sent at
  a higher priority fee than its listing's cap reverts (`TipCapped`), and nothing in a route says what the taker will
  tip, so the cap is also in the pool meta (`tipCapWei`);
- `listingGas` names it with figures of its own, or `creditListings` where it has a credit mode: no class gas figure
  is published yet until standalone whole-transaction executor measurements exist (Execution and gas);
- each side's "left", as the source reads it from the quote's high half and the side's board, is the chain's own
  answer in `doorView`, and the listing is not under its dark flags (its controls refuse every fill, frozen, or its
  maker's pause);
- on Ethereum and BNB Chain, its maker's update for the next block is in a `/state` answer (Ethereum, BNB Chain).

Not quoted at all: a SESSION listing in a closed phase, a tied listing, and a listing with a credit mode that
`creditListings` does not name.

**How to approve a source.** A source's code runs inside the quote and again inside the fill, and it can tell the two
apart, so it can fill a real transaction for less than the `eth_call` quoted, down to the route's minimum output.
Approve a source only where its code cannot change and its answer comes from its own stored prices and the clock
alone. Approval is by address. The same holds for a listing's two tokens, which this source does not screen: route
through a listing only where its tokens' code cannot change and moves exactly the amounts asked.

## Pricing

The source runs none of the front's pricing. Each refresh reads the listing, its pool's balances and the front's clock
at one block, then asks the door's own `quote` at a ladder of sizes in both directions in one multicall pinned to that
block:

- Sizes come from the shared `ladder` grid, dense at the last ladder's knee, and each side's top (the door's
  `quoteFillable` of the most the front takes). A size the door refuses is no point. A direction's ladder is the run of
  passing sizes up to the first refusal or falling output, at most 64 points. No size is asked in the top 0.1% of the
  depth (`depth - depth/1024` is asked in its place): a fill is all or nothing, so one near the depth reverts once a
  price moves for the taker before it lands. On Ethereum and BNB Chain a state no
  answer covered holds no ladder, so the tracker keeps the listing's last ladder and draws the next quoted refresh's
  grid from it (sizes only, never a price).
- A side's quote states its size in its high half (`doorView`'s `depth[0]`): a hard total in board units of the token
  the side pays, net of everything the side has paid past the edge its maker's reference names (rounded up); a first
  tier at the side's quoted price; and up to 16 rungs, each a step further from the anchor, the step `(m + 1) x base x
  2^x` with the listing's step base. The source reads it to the unit (`quote_high.go`, ported from the front with the
  front's own test vectors), and only for sizes and checks:
  - each side's "left" must be the chain's own `depth[2]` (the bid) and `depth[3]` (the ask), else the listing is not
    quoted, and a ladder whose top passes it is dropped;
  - a side with nothing left (sold, or off by its quote) is asked nothing;
  - the grid holds every level's end, and the middle of each level: between two sizes the walk is on one level, at one
    price. On a listing that reads no price the ends are exact; on one that reads a print the fence can hold the first
    levels to its price, and a size then lies near its level's end. A listing with a credit mode gets no level sizes.
- The grid holds a size at the listing's minimum fill (credit mode or none), read from its settings word in the head read. With the quote in
  it is an input, the size the minimum itself; with the base in it is an output, and the sizes are the two inputs that
  bracket it on the last ladder's first point.
- The ladder holds for its whole window: every size is sampled again at the window's last block, and on a guarded
  source at each block of its hold, by an `eth_call` with a block override, and the least output of each size is kept.
  No level moves with age. Each sample reads its block's time and number beside its quotes, so a node that ignores the
  override is caught: a side whose window is not sampled is quoted no later than its block's own second.
- The simulator never pays more than the door at the refresh block. The front's output is a floored concave function
  of the input: at a sampled size the simulator pays the door's answer, between two sizes the floored chord, and under
  the smallest or past the largest nothing. A fill is all or nothing: the front refuses an order its walk does not take
  whole.
- **Exact-out (`CalcAmountIn`).** Inverts `CalcAmountOut` through the public exact-in entry under the same gates,
  custody and shared swap limits, returning the least input whose quote reaches the requested output (or
  `RemainingTokenAmountOut` where capped); `CanSwapFrom`/`CanSwapTo` list only quotable directions.
- It pays no more than the listing's pool holds of the output token. Listings of one pool share a swap limit keyed by
  pool and token.
- **One fill a direction in a route.** The front moves a side's board by each fill's output, rounded up to a board
  unit of the output token, so a later fill of the same side can start past a level's end, or find the side's total
  reached, where the route's own amounts would not. A listing with a credit mode takes one fill a route in all, since
  a fill moves the custody and the debt its route reads.
- **One swap a route on the source** (`valueobject.SingleSwapSourceSet`), so a route never fills two listings of one
  pool.
- `StaleCheck`: route finding refuses a ladder older than 10 s and stops `inclusionAllowance` seconds before the
  ladder's `validUntil`: the word's end or the maker's consent's (the controls' nonce plus 14 days), whichever is first.
  With `StaleCheck` off, no age gate applies.

## Refresh

- **Schedule.** The tracker implements `NextUpdateAt`: one second after the state's block time, or after its read
  (`readAt`) where that is later; on Ethereum a second
  after its read, or at `validUntil` where that is sooner, and at once where that has passed, until a newer
  answer comes; on BNB Chain, whose second is two blocks and more,
  at once, including a state still waiting for its block's update. It depends on the state alone, so it falls due
  whether it is asked once or many times. What that asks of the urls and the node is bounded by the
  router's scheduler tick and by the front's shared `/state` fetch and head probe (100 ms on BNB Chain). A listing not
  quoted for a standing reason (its desk not approved, its tip cap, no gas figure, not live) is read every 5 s.
- **Logs.** The event parser (a `poolfactory` decoder) maps each log that moves a listing to its door, a batch at a time
  (`Decode`) or one log at a time (`DecodePoolAddressesFromFactoryLog`): the front's
  logs naming a listing, a desk or a pair; a desk contract's `DeskPush` and `LaneFill`; an approved price lane's
  `Posted`; and a fill's `Swapped`, which on Ethereum and BNB Chain the listing's quote contract logs. A `Swapped` from
  an address that is no approved desk's maps to nothing, and a desk's, a lane's or a front-wide log maps to the listings
  of approved desks alone. On the storage chains (Base, Arbitrum One, Robinhood Chain) the
  packed desk logs `DeskPush` only where its record asks and no `LaneFill`, so a post it does not log is quoted at the
  listing's next scheduled refresh.
- **Node load.** The tracker keeps, a listing, what the chain's head fixes, under the head's hash (never its number, so
  a head replaced at the same height reads again), and the result priced under the bytes of the listing's own override.
  The head's hash is asked of the node once a front per 250 ms, 100 ms on BNB Chain (`eth_getBlockByNumber`), whatever
  the number of its listings. The head read under an override asks, in its own multicall, the door's quotes at the sizes
  the listing's last quoted refresh drew for the next, and beside it, in the same batch, the window's samples at them; a
  refresh that needs a size not asked there reads the pinned read after it. Every gate is decided on the head read as
  before, and a listing a gate refused under its answer asks nothing ahead until it is quoted again. At a new head the
  head read is asked beside the head's facts, on the binding and slots of the head before, and is asked again where the
  facts name others. A refresh of a quoted listing that reads a price source (a primary and a backup), on Ethereum, then
  makes at a new head 2 `eth_call` and 3 `eth_getStorageAt` (on a tracker's first refresh, which reads the front's code
  hashes and holds no sizes, 5 and 7; 6 and 7 where the listing and its word carry into the next block); at a new head
  no answer covers yet, 1 `eth_call` and 3 `eth_getStorageAt`; at the same head under a new override (the maker's
  update), 1 `eth_call`; at the same head under the same override, no node call (`TestBuilderRefreshNodeLoad`,
  `TestBuilderHeadCacheSavesTheNodeCalls`, `TestBuilderPrefetchedReadIsTheReadItSaves`,
  `TestBuilderNewHeadAsksTheHeadReadBesideTheFacts`, `TestBuilderListingNoAnswerCoversReadsTheFactsAlone`,
  `TestPrefetchedReadPassesNoGate`, `TestBuilderListingsRefreshedTogetherShareOneStateFetch`). The listings of a front
  refreshed within 250 ms (100 ms on BNB Chain) share one `/state` read of each url. On BNB Chain the window also
  samples the second after the target block's, and the head read asks the millisecond precompile, one more call in the
  facts read, the head read and every window sample. At the head a refresh makes 3 to 16 `eth_call` by the listing's
  kind.

## Execution and gas

Two execution routes are supported, selected per listing at refresh time:

- **Front route** (default when `feeDoorFactory` is unset, or when a listing's fee door is not open or fails
  verification): each pool carries the front and the listing (`StaticExtra` and `PoolMeta`: `front`, `listing`), and
  the consumer builds two-word executor data, `abi.encode(front, listing)`. `PoolMeta.approvalAddress` is the front.
  The adapter reads `doorView(listing)` once for the listing's `creditMode` and `pool`: a listing with a credit mode
  fills through `swapSender`, the front approved for exactly the input, which it pulls whole; a listing with none,
  where `doorView(listing).pool` is nonzero, pays the input to that pool and calls the front's paid entry,
  `swapExactInPaid`. Note that `payPoolOf` returns a credit listing's pool from the scheduled front upgrade's execution
  (not before), whereas the adapter inspects `doorView(listing)` directly so credit-mode listings always take
  `swapSender`. A credit listing's figures (`creditListings`) are measured on that pull.
- **Fee door route** (when `feeDoorFactory` is set on the front in config and the listing's fee door is open and
  verified): the tracker reads `FRONT()` and `DOOR_CODEHASH()` once from `feeDoorFactory`, derives each listing's
  `PropAMMFeeDoor` address locally via CREATE2 (no `doorOf` call), verifies deployed contract bytecode (rejecting
  empty code and 23-byte EIP-7702 delegations) and matching immutables (`FRONT`, `LISTING`, `TOKEN0`, `TOKEN1`,
  `CLAIMANT`, `MAX_EXTRA_FEE_PPM == 50_000`), and carries the verified address in `Extra.FeeDoor` and `PoolMeta.feeDoor`
  (`Extra` is the sole source of truth, so emptying `feeDoorFactory` switches every pool back to the front on its next
  refresh). Any factory or door lookup failure logs once, backs off (`backoff`), and routes that listing to the front
  without failing the refresh. On a door route, `PoolMeta.approvalAddress` is the fee door, and executor data is four
  words: `abi.encode(front, listing, feeDoor, extraFeePpm)` (or five words with `minAmountOut`). **Word 3 (0-indexed; 4th word, bytes 96..127:
  `extraFeePpm`) is written by the router's encoder per swap and is never carried in `PoolMeta`; this source always
  quotes GROSS output (identical to the front route's quote).** The adapter checks the door has contract code and that
  its `FRONT()` and `LISTING()` match words 0 and 1 before approving `feeDoor` and calling `swapWithExtraFees`.

Quotes come from the door's `quote`, which answers the gross output the front's fill pays.

Gas is one figure an input token and a listing: what the fill adds to its transaction's receipt, the adapter call
frame's gas less the refund the fill earns through Kyber's executor (Refunds). Class figures are keyed on the chain and
the listing pool's on-chain `poolCodeVersion()` (`constant.go`, unknown versions and unmeasured chains fail closed).
No class gas figure is published yet (every chain and class for `poolCodeVersion() == 5` — Ethereum, Base, BNB Chain,
Arbitrum One, Robinhood Chain — and `gasFeeDoor` stay `0` until standalone whole-transaction executor measurements
exist on each deployed front), so listings are quoted only via explicit per-listing `listingGas` (for non-credit
listings) or `creditListings` (for credit-mode listings). A front with `feeDoorFactory` configured requires either a
measured `gasFeeDoor` or an explicit positive `feeDoorGas` override (resolved in one place, added to `Gas` and to any
non-zero `SwapInfo.GasLimit` whenever a pool routes through its fee door). Measure each on a fork holding the front,
through the adapter and the front's (or fee door's) own entries, from a caller that held none of the input, the
recipient holding the output token; take the dearer of the listing's PRINT and WORD binding where it may move between
them.

- **A pool holding none of the input.** Such a fill writes the pool's balance from zero and costs 17,044 more. The
  state marks it (`noneHeld`), and the simulator charges it until a fill of the route, through any listing of the
  pool, pays the pool some.
- **Refunds.** Kyber's executor runs the adapter in its own frame and keeps one base unit of each token it has routed.
  A fill returns the executor's input balance to that unit, which earns 2,800. A figure measured from a caller that
  held none of the input earns 19,900: add 17,100. A refund is paid up to one fifth of its
  transaction's gas.
- **Gas limits.** Every figure is what a fill adds to a receipt, never a limit: each call forwards at most 63/64 of the
  gas left. Set a route's limit at 1.3 times its expected gas or more.

## Ethereum

A maker's update on Ethereum (its quote contract's quote for one block and, where the listing reads one, its price
print) lands only in a block a builder built with it ahead of a fill, and stands for that block alone. At the head a
door refuses every size. So on chain 1 the source reads the state the next block will hold:

- **The read path.** Each front names a `titan` block: the urls answering `titan_getPammStateOverrides` (or
  `titan_getPammVenues`, set by the front's `stateMethod`; the old method stays the default, and either answer shape is
  read whichever method asked), dialled and awaited in parallel as Kyber's `titan` package does, until every url has
  answered or failed, or until the merge window expires after the first answer that holds an account, or the fetch
  timeout (`defaultStateTimeout`, 1 s on Ethereum; 400 ms on BNB Chain). An answer names its target block, its beacon
  slot and, per quote contract, the slots that block's update writes; a venues answer names them per venue, and its
  venues are grouped by block and slot, each read at the slot it names. An answer above 4 MiB (`maxStateBytes`) is a
  failed read of its url.
- **One answer per listing.** The answers are never merged: a listing is read from the first answer, in the configured
  url order, of those for the head's next block, that holds the listing's own update whole. What another maker's entry
  names or writes has no part in it; an answer that writes the listing's own desk contract for a later block (the node is
  behind the api) leaves the listing unquoted for that refresh, and is logged against its url, once a minute at most.
  This assumes a builder never names two coming blocks of one desk in one reading. A slot two entries of one answer
  disagree on is left out. An account that cannot be read whole leaves out the listings that read it (its desk's, or its
  price contract's) and no others, and an entry whose `stateOverride` cannot be read is the account's it stands under:
  its key, or its `quoteAddress` in a venues answer. An answer that names either contract for the next block at two
  slots covers none of those listings.
- **The slot rule** (`slot_rule.go`). A maker has one desk contract, the CREATE2 child of the front under its
  `CELL_CODEHASH()`, which must be the `cellCodehash` the config names. An answer covers a listing only where it
  writes the listing's quote word with the target block's stamp, of the desk epoch the head holds, with the desk not
  stopped. An answer that writes any other kind of slot of the desk contract covers none of that desk's listings.
- **What is quoted.** A listing is quoted only where the answer's block is the head's next and its `slot` the head's
  slot plus one. Every sample runs pinned to the head with the target block's number and time as block overrides and,
  as state overrides, the listing's quote contract and bound price contracts alone.
- **Validity.** A state is good for its target block alone, and the simulator holds it to the millisecond: its end
  (`validUntilMs`) is that block's time and its allowance (`allowanceMs`) is `inclusionAllowance` (1 s by default here),
  so route finding quotes a fill only while now plus the allowance is not past the end. `validUntil` stays beside them
  in whole seconds, the end less the allowance, rounded down. Where both the listing and the quote carry, the next block
  is sampled too and the lower output of each size kept.
- **The `NoWord` exposure.** A route that lands in a block without the maker's update reverts at the front (`NoWord`),
  and the taker pays the reverted transaction's gas. The route's minimum output does not prevent it; the allowance
  bounds how often it happens.

### Credit-mode listings

A listing with a credit mode fills inside its pool's custody where that fills it whole and, past it, through the
pool's credit route, which may borrow the token it pays out. The door's `quote` answers what either fill pays and the
adapter fills both; the gas differs several times over. So such a listing is quoted, on every chain, only where
`creditListings` names it with figures measured on its own pool:

- Beside each `quote`, the refresh asks the front's plan for the size (`quoteFrom` with `PLAN_ONLY`), which says
  whether the size is routed: in each block a state is sampled in on a builder chain, and at each moment the window
  samples on the storage chains (Base, Arbitrum One, Robinhood Chain), whose fronts have the same credit route and
  entries. A side's ladder is its custody points, then its routed points, and the simulator quotes nothing strictly
  between the two (`ErrCreditStep`).
- A route borrows or repays, which moves what every listing of the pool fills: a route is quoted only on a pool no
  fill of the route has touched, and once taken no listing of that pool is quoted again in that route.
- The route reads state the sample cannot pin (the lending venue's rate, a feed update). A fill that meets a change
  reverts at the taker's gas, as a `NoWord` does.
- **Measured per pool.** A route's gas is its pool's (its lending venue, its tokens), and one route figure a side
  stands for every state and path the route may take: it is the least, so a dearer fill is under-charged, and
  `routeLimitBaseIn` and `routeLimitQuoteIn` state the gas limit the dearest needs. Measure the figures on the live
  pool, and again after any change of its settings.

## BNB Chain

**A fill on BNB Chain lands in its block builder's blocks.** The builder places a desk's update ahead of the
transactions that read it. A fill in another builder's block finds no update, unless a carried word stands, and reverts
(`NoWord`). The source is in `valueobject`'s fallback set, so the router embeds a candidate edge and a fallback route:
the swap then runs on another source instead.

The builder is 48club, which only pushes its quotes: a front sets `stateMethod` to `pamm_subscribe` and names its
websocket in `titan.urls` (`wss://pamm.48.club`). `club48.apiKey` is sent with the subscription: without a key 48club
pushes only some of the venues. A frame's `blockNumber` is the block its quotes are for, as
an answer's is. A url that answers `titan_getPammStateOverrides` for chain 56 is read as on Ethereum.

BNB Chain's front is the builder build with Ethereum's desk code, so it is read as on Ethereum, through `/state`
(`layout`, `cellCodehash` and `titan` are required), on BNB Chain's own clock:

- **Blocks.** 450 ms apart (450.4 ms on average over the 30,000 blocks to 135,693,393). An answer's `slot` is its
  block's number, or absent, and gives no time. Its block must be the head's next. The target block is taken at the
  head's milliseconds (`0x70`'s reading where it answers, else `milliTimestamp` in the node's block, else the start of
  its second) plus 450 ms. The window samples that block's second and the second after, where a block comes late, and
  where the listing and its word carry, the block after, 450 ms on; each size keeps its least output.
- **Validity.** `validUntilMs` is the target block's time in milliseconds, and the allowance (`inclusionAllowanceMs`)
  is 100 ms by default: route finding stops 100 ms before the block. An allowance of a block or more is refused, as is
  one under 50 ms. The 100 ms is not measured: how long before a block the builder must hold a fill to place the
  desk's update ahead of it is unknown (the builder's stated 100 ms is its cut-off for a desk's update). Where the
  `/state` answer for a block comes later than the allowance before it, nothing is quoted from it, and the tracker
  logs that once a minute at most a front. `validUntil`, in whole seconds, is the last second wholly before the end
  less the allowance, so a reader that counts any moment of a second as in it never quotes past the end.
- **The clock.** The front's clock is mode 3: it reads BNB Chain's millisecond precompile (BEP-706, address `0x70`)
  and, while that answers nothing, falls back to the block's second plus `ageSlackMs`. On live BSC geth, `0x70` answers
  the block's exact `milliTimestamp` at the head, and `eth_call` block overrides place the sub-second remainder (`0..999`)
  via `prevRandao` (`BEP-520`/`BEP-706`). Every refresh verifies `0x70` at the head (recovering `headMs` from `0x70`
  when `eth_getBlockByNumber` omits `milliTimestamp`, and refusing if `0x70` disagrees with `milliTimestamp` — even
  across seconds — or falls outside the head's second) and in each target, late (`(T+1).999`, covering the whole late
  second) and carried (`+450 ms`) block override, failing closed if the node ignores `prevRandao`.
- **Gas.** A listing is quoted only where `listingGas` or `creditListings` names it with figures measured on its own
  pool, and is idle otherwise.
- **Tip cap.** `minTipCapWei` defaults to 0.1 gwei. BNB Chain's base fee is 0; on 25 Nov 2026 a block's tips were 0.05
  gwei at the 10th percentile and 0.1 gwei at the 90th. A cap of 0 is no cap, as on Ethereum.
- **Timings.** One `/state` fetch and one head probe serve a front's listings for 100 ms; a fetch waits 100 ms for the
  other urls once one answer holds an account, and times out at 400 ms unless `titan.timeout` says otherwise, at most
  450 ms, one block. A state that is not idle is asked for again at once (Refresh).
- **Logs.** A fill's `Swapped` is the desk contract's, as on Ethereum. The builder's own door, which
  settles the bundles it places, logs none.

## Storage chains (Base, Arbitrum One, Robinhood Chain)

Base (`8453`), Arbitrum One (`42161`), and Robinhood Chain (`4663`) target the storage build with the packed desk
(`laneKind=1`, provisional `CELL_CODEHASH() == 0xade6bed4…aef0`, storage fronts not yet deployed and desk code hash to
be confirmed on-chain at deployment): a maker's word stands in the desk's storage until it ends, so every listing is
read at the head and its window sampled by block overrides (Pricing). `layout`, `cellCodehash`, `titan`,
and `inclusionAllowanceMs` are refused. All three have sub-second blocks (200 ms on Base; sub-second blocks — varies
with activity, whole-second timestamp — on Arbitrum One and Robinhood Chain), so `inclusionAllowance` defaults to `1` s
(`subSecondChains`).

- **The clock.**
  - On **Base (`8453`)**, the front's clock is the block count (`clockMode=2`) from an anchor block, 200 ms a block.
    `baseTime` names the OP Stack predeploy `0x4200000000000000000000000000000000000030`, whose stored sub-second a
    sample sets by an override.
  - On **Arbitrum One (`42161`)** and **Robinhood Chain (`4663`)**, the front's clock uses the block's whole-second
    timestamp (`clockMode=0`); `baseTime` is left unset.
- **The block.** A read is pinned to the chain's own block number. On Arbitrum One and Robinhood Chain a contract's
  `block.number` is the parent chain's, which `Multicall3` answers, so the number is `ArbSys`'s (`arbBlockNumber`),
  asked in the same multicall: either multicall serves, `Multicall3` or one that answers the chain's own number.
- **Refresh.** The packed desk logs `DeskPush` only where its record asks and never `LaneFill`, so a post it does not
  log is quoted at the listing's next scheduled refresh, a second after its state's block. A fill through the front's
  entries logs the front's `PoolFill` alone, which maps to the door.
- **Gas.** Fail-closed until measured on each chain's deployed front: quote listings via `listingGas` or
  `creditListings` (Execution and gas).
- **Tip cap.** A listing whose tip cap is 0 fills nothing on this build, so with no ladder it is idle.
- **Credit listings** are quoted where `creditListings` names them (Credit-mode listings).

## Config

Every address is a config field with no default. The landed Ethereum front (listing 1, `wstETH/WETH`, `creditMode: 2`,
read through `/state`; because listing 1 has a credit mode it requires `creditListings` rather than `listingGas`, which
is ignored on credit-mode listings):

```json
{
  "dexID": "efficient-prop",
  "chainID": 1,
  "inclusionAllowance": 1,
  "approvedDesks": ["0x7B5E145257eCb84Aa35c748b9941df564750a1d0"],
  "fronts": [
    {
      "address": "0x0000000000aA12e24c43369A03A4b916D3Cd7CED",
      "doorFactory": "0x96aff8335B2Ad024557885e76338A519DE788e95",
      "layout": "builder",
      "cellCodehash": "0x531dbe74be7f7326b30d9d2bf030853193a26aadf59185a30b26f4a3c17a9e07",
      "implementations": [
        "0xB375Cd472B8a13Ef11446F5b28D4fE7723C204a3",
        "0x846F1436b049bbA0631B8CE17F9FDb7d47468a26"
      ],
      "approvedSources": ["0xa9cf6aE895ADf960fc890cA6D1F6A61f339D9E5E"],
      "titan": {"urls": ["https://<api host>/v1/1/state"]},
      "creditListings": [
        {
          "listing": 1,
          "custodyBaseIn": "<measured custody sell-base gas>",
          "custodyQuoteIn": "<measured custody buy-base gas>",
          "routeBaseIn": 0,
          "routeQuoteIn": 0
        }
      ]
    }
  ]
}
```

Replace the two `<measured ...>` custody gas placeholders with positive integer receipts measured on the live listing (leaving `routeBaseIn` and `routeQuoteIn` at `0` keeps unmeasured credit-route sizes disabled per `config.go`) before
enabling live quoting (while `creditListings` is omitted or unmeasured, listing 1 stays idle; `listingGas` applies only
to non-credit listings with `creditMode == 0`). In `implementations`, `0xB375Cd472B8a13Ef11446F5b28D4fE7723C204a3` is
the live Ethereum implementation and `0x846F1436b049bbA0631B8CE17F9FDb7d47468a26` is scheduled, not yet executed
(runtime codehash `0xbc9a2a3b2eb0e4d085c64e29f336ad9d5efc26434400d23cbdba5c05077993cf`); listing both keeps the front
quoted across upgrade execution and any rollback. The sample leaves `approvedDesksURL` out: it is added when the api
serves the path, and until then `approvedDesks` rules. A desk's contract is the CREATE2 child of the front under its
desk code hash (`deskCellOf`), at salt `(1 << 252) | desk` under the front's `CELL_CODEHASH()`. Optional
`feeDoorFactory` (landed Ethereum factory `0x85eCC0d5747c76d928AB50AC7697D3B8d99120A4`; keep unset until a listing's fee
door is opened on chain) and `feeDoorGas` fields route fills through a fee door where configured.

A front on Base (`8453`), read at the head (storage front not yet deployed), names no `layout`, `cellCodehash` or
`titan` (its provisional packed-desk code hash is `0xade6bed4…aef0`, to be confirmed on-chain at deployment), and names
the chain's millisecond-time predeploy:

```json
{
  "dexID": "efficient-prop",
  "chainID": 8453,
  "approvedDesks": ["<desk 1's contract>"],
  "fronts": [
    {
      "address": "0x0000000000aA12e24c43369A03A4b916D3Cd7CED",
      "doorFactory": "<door factory>",
      "implementations": ["<the front's implementation>"],
      "approvedSources": ["<price lane>"],
      "baseTime": "0x4200000000000000000000000000000000000030",
      "listingGas": [{"listing": 1, "baseIn": "<measured>", "quoteIn": "<measured>"}]
    }
  ]
}
```

A front on Arbitrum One (`42161`) or Robinhood Chain (`4663`) uses the same storage-chain config (storage fronts not
yet deployed; provisional packed-desk code hash `0xade6bed4…aef0`, deterministic cross-chain proxy
`0x0000000000aA12e24c43369A03A4b916D3Cd7CED`), with `chainID` set to `42161` or `4663` and `baseTime` omitted (both
run `clockMode=0`, whole-second timestamp).

A front on BNB Chain is read as on Ethereum, with Ethereum's desk code hash, from 48club's stream
(`"stateMethod": "pamm_subscribe"`, `"titan": {"urls": ["wss://pamm.48.club"]}`).

**`approvedDesks` is empty by default, and empty means nothing is listed or quoted.** A listing's maker is its desk, and
a desk's contract is the front's `deskCellOf` of the listing's desk; a listing bound to no desk is never quoted.
`approvedDesksURL` (optional, https only) answers the chain's approved desks as
`{"chainId":1,"updatedAt":<unix s>,"version":<n>,"bundleSha256":"0x…","desks":["0x…"]}`: `chainId`, `updatedAt` and
`desks` are read, any other field is ignored, an address is taken in either case, and an empty `desks` is a list that
approves nobody. Any other status than 200 is a failed fetch. It is fetched in the background every 15 s at most (a
failure is logged once a minute at most, and no refresh waits for the fetch), and its list rules while its last fetch is
at most `approvedDesksMaxAge` old (seconds, 30 to 86,400, 600 by default), so a desk it drops is quoted no more within one fetch. Once
the list is older (the url failing, or answering a list that is refused), `approvedDesks` rules, less the desks that
list had left out: a failing url never brings a desk in. A list is refused whole where it names another chain, is above
64 KiB or 1,024 desks, names a bad address or no `updatedAt`, is stamped more than a minute ahead of the clock, or is
older than the one held.

| Field | Meaning |
|---|---|
| `fronts[].address`, `doorFactory` | Required. No door code hash is configured: the source reads `DOOR_CODEHASH()` from the factory |
| `feeDoorFactory`, `feeDoorGas` | Optional `PropAMMFeeDoors` factory for the fee-door route; unset routes every listing directly to the front. Uses measured `gasFeeDoor` by default, or an explicit positive `feeDoorGas` override, at most 3,000,000 (required while `gasFeeDoor` is unmeasured; added to `Gas` and non-zero `GasLimit`); the tracker derives each listing's door locally from CREATE2, verifies code and immutables, and quotes gross (the router writes `extraFeePpm` into data word 3 (0-indexed; 4th word, bytes 96..127) per swap) |
| `implementations` | Required. List a new one only after checking its storage layout, clock and pricing rules are the ones this source reads. List the one the front runs and the one an upgrade installs together, so the front is quoted across the upgrade and a rollback; drop the old one only when no rollback is possible |
| `approvedSources` | The price sources a listing may read and be quoted; none by default |
| `layout`, `cellCodehash`, `titan` | Required on Ethereum and BNB Chain, refused elsewhere. `layout` is `builder`; each of `titan.urls` is an http or https url with a host and no white space around it; `titan.timeout` is in nanoseconds (unset: 1 s on Ethereum, 400 ms on BNB Chain; at least 1 ms, at most 10 s on Ethereum and 450 ms on BNB Chain) |
| `bundleOnly` | BNB Chain alone, off by default: set, it states that every route through the front goes to the chain's builder as a bundle, and the front's listings are quoted; off, they are idle. Refused elsewhere |
| `creditListings` | Every chain: `listing`, `custodyBaseIn`, `custodyQuoteIn`, `routeBaseIn`, `routeQuoteIn`, optional `routeLimitBaseIn`, `routeLimitQuoteIn`. A route figure of 0 leaves that side's routed sizes unquoted |
| `listingGas` | A listing with no credit mode and its own `baseIn` and `quoteIn` figures, measured on its pool: no class gas figure is published yet, so a non-credit listing named nowhere is idle |
| `minTipCapWei` | The least nonzero tip cap listed. Unset, 2 gwei on Ethereum, 0.1 gwei on BNB Chain and none elsewhere; `1` lists every listing |
| `inclusionAllowance` | Seconds a routed fill takes to land, under 30: 1 on Ethereum and on Base, Arbitrum One and Robinhood Chain, 3 elsewhere. Refused on BNB Chain, whose block is under a second: `inclusionAllowanceMs` applies there |
| `inclusionAllowanceMs` | Builder chains alone, in place of `inclusionAllowance`: the same in milliseconds, under one block and at least 1,000 on Ethereum, 50 on BNB Chain. Unset, 1,000 on Ethereum and 100 on BNB Chain |
| `baseTime` | Head chains with a block-count clock (`clockMode=2`, Base): the chain's millisecond-time predeploy; omit on `clockMode=0` storage chains (Arbitrum One, Robinhood Chain) |

The 2 gwei default: over the day to block 26,486,699 the 90th-percentile priority fee of a block was at most 2.0 gwei
in 90% of blocks. The 0.1 gwei default on BNB Chain: BNB Chain, Tip cap.

## Tests

```sh
go test ./pkg/liquidity-source/efficient-prop
```

The tests run offline: the front's ladder rules against the front's own test vectors (`quote_high_test.go`: each side's
total and place, the tiers and step bases, the walk to the unit, a refused front), the lister and the tracker against
a fake chain whose doors walk concave levels and whose views are the front's 25 words, the simulator against the door
at random sizes, and the Ethereum and BNB Chain paths against fake `/state` servers and a fake node (`TestBNB*`: the
head's milliseconds, the late and carried blocks, the precompile's mode, a listing's own gas, the tip floor and a cap of
0, the 48club stream, the fetch's merge window and timeout, the whole-second end, the refresh schedule and the log of an
empty window). The `TestFork*` tests, skipped unless their variables name a fork of a chain holding the front (each
test's comment lists them), price the simulator against the door at every sampled size, between them and past them,
and on a builder chain fill each side's first size, paying the state's output to the wei. No class gas figure is
published yet: quote listings with `listingGas` (or `creditListings`).
