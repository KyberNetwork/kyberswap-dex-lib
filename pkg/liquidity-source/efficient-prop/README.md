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

The front proxy and core protocol contracts hold deterministic addresses across the five production chains, each chain
running its own build behind the front proxy:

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
| `PropAMMFront` (deterministic cross-chain proxy) | `0x0000000000aA12e24c43369A03A4b916D3Cd7CED` | Live on Ethereum (`1`) & BNB Chain (`56`); the same address on Base (`8453`), Arbitrum One (`42161`) and Robinhood Chain (`4663`) once deployed there |
| `ListingDoors` (door factory) | `0x96aff8335B2Ad024557885e76338A519DE788e95` | Live on Ethereum (`1`) & BNB Chain (`56`); the same address on Base (`8453`), Arbitrum One (`42161`) and Robinhood Chain (`4663`) once deployed there |
| `PropAMMSwapDoor` | `0x2602b4eCe95f2c2Eb39b11012Bd9E90320280cb1` | Live on Ethereum (`1`) & BNB Chain (`56`); the same address on Base (`8453`), Arbitrum One (`42161`) and Robinhood Chain (`4663`) once deployed there |
| `PropAMMFeeDoors` (fee-door factory) | `0x85eCC0d5747c76d928AB50AC7697D3B8d99120A4` | Live on Ethereum (`1`) (keep `feeDoorFactory` unset until per-listing fee doors are opened) |
| `FLAMMFactory` | `0x3a3c16fc371CE630Dd4E672b7fDEC632DAD7Ea69` | Live on all 5 chains (`1`, `8453`, `56`, `42161`, `4663`) |
| `PropAMMLauncher` | `0x2E95bEe8dC99C8d3B39960b18692F618de3becc9` | Live on all 5 chains (`1`, `8453`, `56`, `42161`, `4663`) |
| `MMRouter` | `0x45B01A518de2742F21f7083ef6A8cd90622f249b` | Live on all 5 chains (`1`, `8453`, `56`, `42161`, `4663`) |
| `PriceFeed` | `0x45f0A880759A4F8dc15e3d7840A44C07Afa82dC6` | Live on all 5 chains (`1`, `8453`, `56`, `42161`, `4663`) |
| `PropAMMBlockDoor` (BAP-710 block door) | `0x5c763d9c322ab8E6e5EF550d4B9793aE67b9E93d` | Live on BNB Chain (`56`) |

The source reads one generation of the front: the one whose desks answer a 128-bit quote. A front must answer the desk
code hash its config names (`cellCodehash`, against `CELL_CODEHASH()`, read once and kept, and which no upgrade of a
front may change), else it is refused (`ErrCellCodehash`). On Ethereum and BNB Chain that is `0x531dbe74…9e07`
(`0x531dbe74be7f7326b30d9d2bf030853193a26aadf59185a30b26f4a3c17a9e07`) and no other; on Base, Arbitrum One and
Robinhood Chain it is the deployed front's own. A desk that keeps its quotes in another storage layout needs a release
of this source, whatever its hash. A front's `doorView` answers 25 words, the listing's step base last: an answer of
any other length is refused by name (`ErrGeneration`), never read as a listing never reserved.

Everything below holds on every chain unless a chain's section says otherwise.

## What is listed and quoted

One pool per door: the pool address is the door, the tokens are `TOKEN0` and `TOKEN1`, and `StaticExtra` holds the
front, the listing id and the listing's pool (`custody`). Anyone may reserve a listing id on a front, and an id is
held for good, so the lister finds the listings from the approved desks, whatever ids others hold. A front keeps, for
each desk and each of its 256 pair slots, the listing last bound there (its slot map), and its ids word names the last
desk id it has given. A desk's contract is the CREATE2 child of its front at a salt of its id, so the lister finds each
approved desk's id itself (16,384 further ids a poll, each kept from then on, the desks found being read meanwhile),
reads each approved desk's 256 slot-map words with `front.extSloads` (8 desks a multicall), and reads
`front.doorView(id)` and `factory.doorOf(id)` of the listings those name, in batches of 64. Every read of a poll is
pinned to one block. Only the front's state says a listing is live, so the slot maps are read on every poll, and a poll
returns the doors the last one did not list: the metadata names them, so a listing relisted is returned again. A slot
map, an ids word or a `doorView` the front does not answer fails that front's poll (`ErrSlotMap` for its storage), and
the doors listed before stay listed. An approved contract that is no desk of a configured front is logged once, by its
address. The event parser learns the same listings, and maps a desk approved later from its next learning on.

A listing bound to an approved desk is found from the front's slot map, which every binding on the front writes. A
front build that binds a listing another way needs a new release of this source, and `implementations` guards that: a
front running an implementation the config does not list is not quoted. Before listing an implementation, check that
its ids word (slot 11 of the front's storage namespace, the last desk id at bits 56 to 87 and bit 255 set once it is
initialized) and its slot map (slot 19, keyed `(desk << 8) | pair slot`) are laid out as this source reads them.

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
- it has gas figures: its own (`listingGas`, or `creditListings` where it has a credit mode), or its class's. With no
  credit mode that is its pair's place, built in for version 5's hook pair on Ethereum alone, else from `classGas`
  (Execution and gas). With one it is its pool's lenders, from the built-in rows or `creditGas` (Credit-mode listings);
- each side's "left", as the source reads it from the quote's high half and the side's board, is the chain's own
  answer in `doorView`, and the listing is not under its dark flags (its controls refuse every fill, frozen, or its
  maker's pause);
- its pool has no hook of its own that a swap can meet, but safety hooks `approvedHooks` names, as the pool itself
  answers at each refresh (Pools with hooks);
- on Ethereum and BNB Chain, its maker's update for the next block is in a `/state` answer (Ethereum, BNB Chain).

Not quoted at all: a SESSION listing that has a closed phase (a nonzero `closedAfter`), in either phase, and a tied
listing.

**Pools with hooks.** A pool of version 5 (`poolCodeVersion()`) may name a compliance hook and up to four safety
hooks. The door's `quote` asks the pool its room alone, under each safety hook's cap. A fill also asks the compliance
hook about its caller and its recipient, and each safety hook about the fill made (`afterFill`), and reverts where one
refuses. So every refresh asks the pool, in the head read's own multicall, at the block the refresh's other reads are
pinned to, and a listing the list above would quote is:

| The pool answers | The listing is |
|---|---|
| version 1, 2 or 3 | quoted: such a pool has no hook of this kind, and neither view |
| version 5, an empty `safetyHooks()`, and a `complianceConfig()` no swap is asked under: no hook, a deposit list (`hookType` 0), or a mask with neither the swap caller's bit (`1 << 1`) nor the swap recipient's (`1 << 2`) | quoted |
| the same, but safety hooks, every one named in `approvedHooks` | quoted, the hooks' gas added to its class's |
| version 5 and any other safety hook, or a compliance hook of `hookType` 1 whose mask has either swap bit | not quoted, and read every 5 s |
| any other version | as version 5 where `poolCodeVersions` names it, else not quoted, and read every 5 s |
| a view that reverts, or answers anything but its own layout to the byte (short, long, an address or a number out of range) | not quoted for that refresh |

Each listing is held to its own pool's answers, so one pool's costs no other listing its quote. A pool's owner can set
a hook at any time, and one set later that is not approved takes the listing off at its next refresh. **The exposure
that stays:** a hook set after a refresh's block is seen only by the next refresh, so a route built on the state in
between can meet it, and that fill reverts at the taker's gas, as a `NoWord` does (Ethereum).

**An approved safety hook.** `approvedHooks` names the safety hook contracts this integration was checked against, each
with the most gas it adds to a fill. A hook's settings are per pool, and its owner can change them. The pool asks each
hook for its limit inside the view the quote rests on, so a tripped hook makes the door quote nothing by itself. Two
kinds of fill can still revert after a good quote: one made after a hook tripped, or after its limit was used up, since
the refresh's read; and one losing fill above a hook's own hard limit, which its view does not show. Either costs the
taker a reverted transaction, never funds: no token moves.

**A later pool version.** `poolCodeVersions` names pool versions to read as version 5 is, by the table above, hooks
and exact answers included. Name one only after checking that its pool build keeps the views this source reads
(`poolCodeVersion`, `complianceConfig`, `safetyHooks`, `venueCount`, `venueInfo`) and the swap interface. Its gas is its
own: `listingGas`, `creditListings`, or a `classGas` or `creditGas` entry of that version.

**How to approve a source.** A source's code runs inside the quote and again inside the fill, and it can tell the two
apart, so it can fill a real transaction for less than the `eth_call` quoted, down to the route's minimum output.
Approve a source only where its code cannot change and its answer comes from its own stored prices and the clock
alone. Approval is by address. The same holds for a listing's two tokens, which this source does not screen: route
through a listing only where its tokens' code cannot change and moves exactly the amounts asked.

## Pricing

The source runs none of the front's pricing. Each refresh reads the listing, its pool's balances and hooks and the
front's clock at one block, then asks the door's own `quote` at a ladder of sizes in both directions in one multicall
pinned to that block:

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
  quoted for a standing reason (its desk not approved, its tip cap, no gas figure, a hook of its pool's, not live) is
  read every 5 s.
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
  The adapter asks the front which pool to pay, `payPoolOf(listing)`. Where the front names one, the adapter sends the
  input to it and calls the front's paid entry, `swapExactInPaid`. Where it names none, the adapter approves the front
  for exactly the input and calls `swapSender`, which pulls it whole. The front's build decides: the one live on
  Ethereum names the pool of every listing, and the one before it names none for a listing with a credit mode. So a
  credit listing's figures (`creditListings`) are measured on each build `implementations` names, the dearer taken.
- **Fee door route** (when `feeDoorFactory` is set on the front in config and the listing's fee door is open and
  verified): the tracker reads `FRONT()` and `DOOR_CODEHASH()` once from `feeDoorFactory`, derives each listing's
  `PropAMMFeeDoor` address locally via CREATE2 (no `doorOf` call), verifies deployed contract bytecode (rejecting
  empty code and 23-byte EIP-7702 delegations) and matching immutables (`FRONT`, `LISTING`, `TOKEN0`, `TOKEN1`,
  `MAX_EXTRA_FEE_PPM == 50_000`), and carries the verified address in `Extra.FeeDoor` and
  `PoolMeta.feeDoor` (`Extra` is the sole source of truth, so emptying `feeDoorFactory` switches every pool back to
  the front on its next refresh). Of `CLAIMANT`, the account the door's fees go to, it checks only that it is set and is
  not the front: check it is yours before setting `feeDoorFactory`. Any factory or door lookup failure logs once, backs
  off (`backoff`), and routes that
  listing to the front without failing the refresh. On a door route, `PoolMeta.approvalAddress` is the fee door, and
  executor data is four words: `abi.encode(front, listing, feeDoor, extraFeePpm)` (or five words with `minAmountOut`).
  **Word 3 (0-indexed; 4th word, bytes 96..127: `extraFeePpm`) is written by the router's encoder per swap and is
  never carried in `PoolMeta`; this source always quotes GROSS output (identical to the front route's quote).** The
  adapter checks the door has contract code and that its `FRONT()` and `LISTING()` match words 0 and 1, and then pays
  as on the front route: the pool the front names, ahead of the door's `swapPaidWithExtraFees`, or, where it names
  none, through an approval of `feeDoor` for exactly the input and `swapWithExtraFees`.

Quotes come from the door's `quote`, which answers the gross output the front's fill pays.

Gas is one figure an input token and a listing: what the fill adds to its transaction's receipt, the adapter call
frame's gas less the refund the fill earns through Kyber's executor (Refunds). Class figures are keyed on the chain and
the listing pool's on-chain `poolCodeVersion()` (`constant.go`, unknown versions and unmeasured chains fail closed).
One class is measured: version 5 on Ethereum, the pool's hook pair, 130,175 with the base in and 127,976 with the quote
in (a fork of block 26685860, the front at `0x846F1436b049bbA0631B8CE17F9FDb7d47468a26`, a pool with no safety hook,
each fill one transaction). Every other class and chain, and `gasFeeDoor`, stay `0` until they are measured the same way
on each deployed front. Their listings are quoted only via the front's `classGas` or their own `listingGas`. A listing
with a credit mode is charged by its pool's lenders instead (Credit-mode listings). A front with `feeDoorFactory`
configured requires either a measured `gasFeeDoor` or an explicit positive `feeDoorGas` override (resolved in one place,
added to `Gas` and to any non-zero `SwapInfo.GasLimit` whenever a pool routes through its fee door). Measure each on a
fork holding the front, through the adapter and the front's (or fee door's) own entries, from a caller that held none of
the input, the recipient holding the output token; take the dearer of the listing's PRINT and WORD binding where it may
move between them.

- **A class's gas from the config.** `classGas` gives a front its own class figures, so a listing on a class it names
  needs no entry of its own. An entry is keyed as the built-in table is, by pool version, and holds the four figures of
  the table's rows: a pair on its pool's hook pair or past it, the base in or the quote in. The built-in figure wins
  wherever there is one. A 0 is unmeasured, as in the table: a class with either input's figure in neither place is not
  quoted. It is config alone, read at start. It does not serve a listing with a credit mode, which `creditGas` does, nor
  one of an asset-module pair, whose module's checks no class figure holds.
- **A safety hook's gas.** A listing charged its class's figure, or its pool's lenders', on a pool of approved safety
  hooks is charged the figure `approvedHooks` gives each of them besides (a credit route's gas limit too), so the next
  pool on the same hooks needs no new entry. A listing's
  own figures (`listingGas`, `creditListings`) stand as given, nothing added: measure them on the pool, hooks and all.
  A class with no figure is not quoted, whatever its hooks' are.
- **A pool holding none of the input.** Such a fill writes the pool's balance from zero and costs 17,044 more. The
  state marks it (`noneHeld`), and the simulator charges it until a fill of the route, through any listing of the
  pool, pays the pool some. A credit route's fill is not charged it: as a rule the input goes on to the lender,
  and most of the write is refunded.
- **Refunds.** Kyber's executor runs the adapter in its own frame and keeps one base unit of each token it has routed.
  A fill returns the executor's input balance to that unit, which earns 2,800. A figure measured from a caller that
  held none of the input earns 19,900: add 17,100. A refund is paid up to one fifth of its
  transaction's gas.
- **Gas limits.** Every figure is what a fill adds to a receipt, never a limit: each call forwards at most 63/64 of the
  gas left. Set a route's limit at 1.3 times its expected gas or more. The figure a quote carries holds its pool's
  hooks' gas already. The one limit this source states is a credit route's: its pool's lenders', or the listing's own
  (`routeLimitBaseIn`, `routeLimitQuoteIn`), given for its pool, which must cover that pool's hooks too. Every size of the
  listing carries it, one quoted inside the custody too: the front classes a fill as it lands, and sends it through the
  route where another fill has taken the custody since. A listing whose route is not known or not measured carries none.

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
  venues are grouped by block and slot, each read at the slot it names. An answer above 4 MiB (`maxStateBytes`),
  counted unpacked and whole, whatever stands behind its JSON, is a failed read of its url, and so is a redirect. A
  log names a url by its scheme, its host and its place in `titan.urls`: a key is shown only where the host's own
  error page repeats it outside a url.
- **One answer per listing.** The answers are never merged: a listing is read from the first answer, in the configured
  url order, of those for the head's next block, that holds the listing's own update whole. What another maker's entry
  names or writes has no part in it, nor has another url's answer. A url that writes the listing's own desk contract for a
  later block (the node is behind it) is not read for the listing in that refresh; where no other url covers the listing
  it is unquoted, and the url is logged, once a minute at most. This assumes a builder never names two coming blocks of
  one desk in one reading. A slot two entries of one answer disagree on is left out. An account that cannot be read
  whole, and a price contract with more than 64 slots written (`maxAccountSlots`), leave out the listings that read them
  (the desk's, or the price contract's) and no others, and an entry whose `stateOverride` cannot be read is the account's
  it stands under: its key, or its `quoteAddress` in a venues answer. An answer that names either contract for the next
  block at two slots covers none of those listings.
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
adapter fills both; the gas differs several times over, so each size is charged by how it fills. A listing that
`creditListings` names is charged its own figures, measured on its pool. Any other is charged by its pool's lenders, so a
new pool on a lender already measured needs no entry:

| Chain, pools of version 5 | Lender | Custody | Route | Route's gas limit |
|---|---|---|---|---|
| Ethereum | Morpho Blue (kind 0) | 140,958 | 498,340 | 1,050,000 |
| BNB Chain | Venus (kind 2) | 131,418 | 1,405,115 | 3,500,000 |

- **The lenders** are the pool's own answer in each refresh's head read: `venueCount()`, then `venueInfo` of up to 8. Those
  whose collateral and debt are the pair's two tokens count, where they are live, not fenced and not in bad debt (bits 0,
  1 and 6 of their flags), since a route draws on no other. The kind is the pool's number for the lender: 1 is Aave V3, 3
  Moolah, 16 to 23 Aave V4, one a hub.
- **A row** holds a kind's least custody fill, its least route fill in a block where no one has touched the lender yet
  (either token in, a borrow or a repayment: the least is a repayment, of the whole debt on Ethereum and of a part of it
  on BNB Chain), and a gas limit: the dearest route fill before refunds and half of it. `creditGas` adds rows, for
  another kind or pool version; the built-in row wins. The front's plan does not say which of a pool's lenders a route
  draws on, so it is charged the least of theirs and carries the most of their limits. The custody figure is the least
  of the version's rows.
- **Not known, or not measured.** A lender of a kind with no row, more than 8 lenders, none for the pair, or an answer that
  is not its layout to the byte leaves the listing quoted inside its pool's custody alone.
- **What needs an entry of its own** in `creditListings`, and is idle without one: a pool version with no row, a pair past
  its pool's hook pair, an asset-module pair, and credit mode 3, which also routes what the custody holds, at a fraction
  of a route's gas.
- **What the rows leave out.** They were measured on one pool each, of wstETH/WETH on Ethereum and of USDT/USDC on BNB
  Chain: another pool's tokens, and the price contracts its lender reads, may cost more or less. A route costs less than
  its row where the pool pays it from its own tokens, which the front routes only where the pool's cheap fill is shut
  or capped for it.

How a size is classed and quoted:

- Beside each `quote`, the refresh asks the front's plan for the size (`quoteFrom` with `PLAN_ONLY`), which says
  whether the size is routed: in each block a state is sampled in on a builder chain, and at each moment the window
  samples on the storage chains (Base, Arbitrum One, Robinhood Chain), whose fronts have the same credit route and
  entries. A side's ladder is its custody points, then its routed points, and the simulator quotes nothing strictly
  between the two (`ErrCreditStep`).
- A route borrows or repays, which moves what every listing of the pool fills: a route is quoted only on a pool no
  fill of the route has touched, and once taken no listing of that pool is quoted again in that route.
- The route reads state the sample cannot pin (the lending venue's rate, a feed update). A fill that meets a change
  reverts at the taker's gas, as a `NoWord` does.
- **One figure a route.** It stands for every state and path the route may take, and is the least, so a dearer fill is
  under-charged; the gas limit beside it is what the dearest needs. Measure a listing's own figures on its live pool, and
  again after any change of its settings.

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
- **The clock.** The front's clock is mode 3: it reads BNB Chain's millisecond precompile (BEP-706, address `0x70`) and,
  while that answers nothing, falls back to the block's second plus `ageSlackMs`. On live BSC geth, `0x70` answers the
  block's exact `milliTimestamp` at the head, and `eth_call` block overrides place the sub-second remainder (`0..999`)
  via `prevRandao` (`BEP-520`/`BEP-706`). Every refresh verifies `0x70` at the head (recovering `headMs` from `0x70`
  when `eth_getBlockByNumber` omits `milliTimestamp`, and refusing if `0x70` disagrees with `milliTimestamp` — even
  across seconds — or falls outside the head's second) and in each target, late (`(T+1).999`, covering the whole late
  second) and carried (`+450 ms`) block override, failing closed if the node ignores `prevRandao`.
- **Gas.** A listing with a credit mode is charged by its pool's lenders (Credit-mode listings), and the one with a
  built-in row here is Venus. A listing without a credit mode is quoted only where `listingGas` names it with figures
  measured on its own pool, or `classGas` its class, and is idle otherwise.
- **Tip cap.** `minTipCapWei` defaults to 0.1 gwei. BNB Chain's base fee is 0; on 25 Nov 2026 a block's tips were 0.05
  gwei at the 10th percentile and 0.1 gwei at the 90th. A cap of 0 is no cap, as on Ethereum.
- **Timings.** One `/state` fetch and one head probe serve a front's listings for 100 ms; a fetch waits 100 ms for the
  other urls once one answer holds an account, and times out at 400 ms unless `titan.timeout` says otherwise, at most
  450 ms, one block. A state that is not idle is asked for again at once (Refresh).
- **Logs.** A fill's `Swapped` is the desk contract's, as on Ethereum. The builder's own door, which
  settles the bundles it places, logs none.

## Storage chains (Base, Arbitrum One, Robinhood Chain)

Base (`8453`), Arbitrum One (`42161`), and Robinhood Chain (`4663`) take the storage build with the packed desk
(`laneKind=1`; a chain where the front's address holds no code has no front yet): a maker's word stands in the desk's
storage until it ends, so every listing is read at the head and its window sampled by block overrides (Pricing).
`cellCodehash` is required, the hash the deployed front answers. `layout`, `titan`, and `inclusionAllowanceMs` are
refused. All three have sub-second blocks (200 ms on Base; varying with activity, under a whole-second timestamp, on
Arbitrum One and Robinhood Chain), so `inclusionAllowance` defaults to `1` s (`subSecondChains`).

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
- **Gas.** Fail-closed until measured on each chain's deployed front: quote listings via `listingGas` or `classGas`
  (Execution and gas), or with a credit mode `creditGas` or `creditListings`.
- **Tip cap.** A listing whose tip cap is 0 fills nothing on this build, so with no ladder it is idle.
- **Credit listings** are quoted where `creditGas` holds their pool's version or `creditListings` names them
  (Credit-mode listings).

## Config

Every address is a config field with no default. The landed Ethereum front (listing 1, `wstETH/WETH`, `creditMode: 2`,
read through `/state`; listing 1 has a credit mode and its pool is of version 3, which has no row by lender, so it
requires `creditListings`; `listingGas` is ignored on credit-mode listings):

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

Replace the two `<measured ...>` custody gas placeholders with positive integers measured on the listing: without them
listing 1 stays idle (`listingGas` is for listings with no credit mode), and `routeBaseIn` and `routeQuoteIn` at `0`
leave the credit-route sizes unquoted until they are measured. In `implementations`,
`0x846F1436b049bbA0631B8CE17F9FDb7d47468a26` is what Ethereum's front runs since block 26685609 (runtime codehash
`0xbc9a2a3b2eb0e4d085c64e29f336ad9d5efc26434400d23cbdba5c05077993cf`) and `0xB375Cd472B8a13Ef11446F5b28D4fE7723C204a3`
what it ran before: naming both keeps the front quoted across a rollback. The sample leaves `approvedDesksURL` out: it
is added when the api serves the path, and until then `approvedDesks` rules. A desk's contract is the CREATE2 child of
the front under its desk code hash (`deskCellOf`), at salt `(1 << 252) | desk` under the front's `CELL_CODEHASH()`.
Optional `feeDoorFactory` (landed Ethereum factory `0x85eCC0d5747c76d928AB50AC7697D3B8d99120A4`; keep unset until a
listing's fee door is opened on chain) and `feeDoorGas` fields route fills through a fee door where configured.

A front on Base (`8453`) is read at the head. It names no `layout` or `titan`, but the front's
`CELL_CODEHASH()` and the chain's millisecond-time predeploy:

```json
{
  "dexID": "efficient-prop",
  "chainID": 8453,
  "approvedDesks": ["<desk 1's contract>"],
  "fronts": [
    {
      "address": "0x0000000000aA12e24c43369A03A4b916D3Cd7CED",
      "doorFactory": "<door factory>",
      "cellCodehash": "<the front's CELL_CODEHASH()>",
      "implementations": ["<the front's implementation>"],
      "approvedSources": ["<price lane>"],
      "baseTime": "0x4200000000000000000000000000000000000030",
      "listingGas": [{"listing": 1, "baseIn": "<measured>", "quoteIn": "<measured>"}]
    }
  ]
}
```

A front on Arbitrum One (`42161`) or Robinhood Chain (`4663`) takes the same config with `chainID` set to `42161` or
`4663` and `baseTime` omitted (both run `clockMode=0`, whole-second timestamp). The proxy is
`0x0000000000aA12e24c43369A03A4b916D3Cd7CED` on every chain.

A front on BNB Chain is read as on Ethereum, with Ethereum's desk code hash, from 48club's stream
(`"stateMethod": "pamm_subscribe"`, `"titan": {"urls": ["wss://pamm.48.club"]}`). Its `implementations`
are `0xB375Cd472B8a13Ef11446F5b28D4fE7723C204a3` and the build that replaces it,
`0xb7F96016603788C16ed05E580B7c32B98a9e0ae5` (runtime codehash
`0x5e13aa46e522ffd99d61110f3a98a0543b7220308cd1e4a47059c3dad0d76c98`): naming both keeps the front quoted when it
changes from one to the other.

**`approvedDesks` is empty by default, and empty means nothing is listed or quoted.** A listing's maker is its desk,
and a desk's contract is the front's `deskCellOf` of the listing's desk; a listing bound to no desk is never quoted.
`approvedDesksURL` (optional, https only) answers the chain's approved desks as `{"chainId":1,"updatedAt":<unix
s>,"version":<n>,"bundleSha256":"0x…","desks":["0x…"]}`: `chainId`, `updatedAt` and `desks` are read, any other field
is ignored, an address is taken in either case, and an empty `desks` is a list that approves nobody. Any other status
than 200 is a failed fetch. It is fetched in the background every 15 s at most (a failure is logged once a minute at
most, and no refresh waits for the fetch; a poll for new pools does, 3 s at most, where no list it holds rules), and
its list rules while its last fetch is at most `approvedDesksMaxAge` old (seconds, 30 to 86,400, 600 by default), so a
desk it drops is quoted no more within one fetch. Once the list is older (the url failing, or answering a list that is
refused), `approvedDesks` rules, less the desks that list had left out: a failing url never brings a desk in. A list
is refused whole where it names another chain, is above 64 KiB or 1,024 desks, names a bad address or no `updatedAt`,
is stamped more than a minute ahead of the clock, or is older than the one held.

Approving a desk means trusting the pools it binds to. A pool's creator chooses its price feed, and a feed that fails
can make a fill revert after a good quote: the taker loses gas, never funds.

| Field | Meaning |
|---|---|
| `fronts[].address`, `doorFactory` | Required. No door code hash is configured: the source reads `DOOR_CODEHASH()` from the factory |
| `feeDoorFactory`, `feeDoorGas` | Optional `PropAMMFeeDoors` factory for the fee-door route; unset routes every listing directly to the front. Uses measured `gasFeeDoor` by default, or an explicit positive `feeDoorGas` override, at most 3,000,000 (required while `gasFeeDoor` is unmeasured; added to `Gas` and non-zero `GasLimit`); the tracker derives each listing's door locally from CREATE2, verifies code and immutables, and quotes gross (the router writes `extraFeePpm` into data word 3 (0-indexed; 4th word, bytes 96..127) per swap) |
| `implementations` | Required. List a new one only after checking its storage layout, clock and pricing rules are the ones this source reads. List the one the front runs and the one an upgrade installs together, so the front is quoted across the upgrade and a rollback; drop the old one only when no rollback is possible |
| `approvedSources` | The price sources a listing may read and be quoted; none by default |
| `approvedHooks` | `{"0x…": gas}`: each safety hook checked, and the most gas it adds to a fill; none by default |
| `poolCodeVersions` | Pool versions read as 5 is, beside it; none by default. Refused: 0 to 3, 5, or one named twice |
| `cellCodehash` | Required on every chain: the front's `CELL_CODEHASH()`. On Ethereum and BNB Chain only the hash above is taken; elsewhere name it only after checking the deployed desk contracts, as with `implementations` |
| `layout`, `titan` | Required on Ethereum and BNB Chain, refused elsewhere. `layout` is `builder`; each of `titan.urls` is an http or https url (`stateMethod` `pamm_subscribe`: ws or wss) with a host and no white space around it; `titan.timeout` is in nanoseconds (unset: 1 s on Ethereum, 400 ms on BNB Chain; at least 1 ms, at most 10 s on Ethereum and 450 ms on BNB Chain) |
| `stateMethod` | Builder chains alone: what `titan.urls` are asked, `titan_getPammStateOverrides` where unset, or `titan_getPammVenues`. On BNB Chain also `pamm_subscribe`: the urls are 48club's websocket, `ws` or `wss` |
| `club48.apiKey` | BNB Chain's stream: the key sent to 48club with the subscription |
| `creditListings` | Every chain: `listing`, `custodyBaseIn`, `custodyQuoteIn`, `routeBaseIn`, `routeQuoteIn`, optional `routeLimitBaseIn`, `routeLimitQuoteIn`: a listing's own figures, in place of its pool's lenders'. A route figure of 0 leaves that side's routed sizes unquoted |
| `creditGas` | `poolCodeVersion`, `lender` (the kind), `custody`, `route`, `routeLimit`, all required: a lender's figures, where the built-in table has no row of it |
| `listingGas` | A listing with no credit mode and its own `baseIn` and `quoteIn` figures, measured on its pool. A non-credit listing not named here is charged its class's figure, and is idle where its class has none |
| `classGas` | `poolCodeVersion`, `hookBaseIn`, `hookQuoteIn`, `pastBaseIn`, `pastQuoteIn`; 0 is unmeasured |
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
and on a builder chain fill each side's first size, paying the state's output to the wei. The built-in table has a
class figure for version 5's hook pair on Ethereum alone: quote any other listing with `listingGas` or `classGas`, or one
with a credit mode on a lender with no row with `creditGas` or `creditListings`.
