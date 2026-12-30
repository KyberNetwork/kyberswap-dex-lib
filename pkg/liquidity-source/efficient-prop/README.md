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

A fill is all or nothing. On the five chains below the source needs no setting but its chain: it then quotes the desks
the protocol's own list approves (Config).

## Chains

The front proxy and core protocol contracts hold deterministic addresses across the five production chains, each chain
running its own build behind the front proxy:

| Chain | Build / Lane | Clock | Read |
|---|---|---|---|
| Ethereum (`1`) | builder build (`laneKind=0`): a maker's update lands only in a block a builder builds with it | `clockMode=0` (12 s blocks) | `/state` (Ethereum) |
| Base (`8453`) | storage build with the packed desk (`laneKind=1`): a maker's word stands in storage | `clockMode=2` (200 ms blocks) | the head (Storage chains) |
| BNB Chain (`56`) | builder build (`laneKind=2`), Ethereum's desk code | `clockMode=3` (450 ms blocks) | `/state` (BNB Chain) |
| Arbitrum One (`42161`) | storage build with the packed desk (`laneKind=1`): a maker's word stands in storage | `clockMode=0`, sub-second blocks (varies with activity, whole-second timestamp) | the head (Storage chains) |
| Robinhood Chain (`4663`) | storage build with the packed desk (`laneKind=1`): a maker's word stands in storage | `clockMode=0`, sub-second blocks (varies with activity, whole-second timestamp) | the head (Storage chains) |

| Contract | Address | Live on |
|---|---|---|
| `PropAMMFront` (proxy) | `0x0000000000aA12e24c43369A03A4b916D3Cd7CED` | all five |
| `ListingDoors` (door factory) | `0x96aff8335B2Ad024557885e76338A519DE788e95` | all five |
| `PropAMMSwapDoor` | `0x2602b4eCe95f2c2Eb39b11012Bd9E90320280cb1` | all five |
| `PropAMMFeeDoors` (fee-door factory) | `0x85eCC0d5747c76d928AB50AC7697D3B8d99120A4` | Ethereum (keep `feeDoorFactory` unset until per-listing fee doors are opened) |
| `FLAMMFactory` | `0x3a3c16fc371CE630Dd4E672b7fDEC632DAD7Ea69` | all five |
| `PropAMMLauncher` | `0x2E95bEe8dC99C8d3B39960b18692F618de3becc9` | all five |
| `MMRouter` | `0x45B01A518de2742F21f7083ef6A8cd90622f249b` | all five |
| `PriceFeed` | `0x45f0A880759A4F8dc15e3d7840A44C07Afa82dC6` | all five |
| `PropAMMBlockDoor` (BAP-710 block door) | `0x5c763d9c322ab8E6e5EF550d4B9793aE67b9E93d` | BNB Chain |

The source reads one generation of the front: the one whose desks answer a 128-bit quote. A front creates every desk
contract itself, from code no upgrade of it may change, so the source reads the desk code hash from the front
(`CELL_CODEHASH()`) and no setting names one. The front must be of its chain's lane kind (`LANE_KIND()`: 0 on
Ethereum, 2 on BNB Chain, 1 on the storage chains), else it is refused (`ErrLaneKind`): the kind says how its makers'
updates land, which is what each chain's read path rests on. Of a front's `doorView` the first 25 words are read, the
listing's step base last: a shorter answer is refused by name (`ErrGeneration`), never read as a listing never reserved.

**An upgrade of a front or a pool asks for nothing here**, since every output quoted is the door's own answer. Words a
later front adds to `doorView` are passed over. Where a front stores its boards another way, each side's "left" is still
the front's own, and only the sizes at its level ends are no longer asked. Two changes do need a release or a setting: a
front that keeps its desks' quotes, its slot map or its listings' records in another layout, and a later pool version
(Pools with hooks).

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

A config that wants to check each build of a front before its listings are quoted names those it has checked in
`implementations`: check that the ids word (slot 11 of the front's storage namespace, the last desk id at bits 56 to 87
and bit 255 set once it is initialized), the slot map (slot 19, keyed `(desk << 8) | pair slot`), a listing's record and
the sources map are laid out as this source reads them (`abi.go`, `rungs.go`).

Anyone may open a desk, a listing and a price source on the front, so nothing is quoted for being there. A listing is
listed and quoted only where:

- **its maker is approved**: its desk's contract is on the protocol's list, or on yours (Config);
- its door is open and genuine: the CREATE2 child of the configured factory under the factory's own `DOOR_CODEHASH()`,
  with immutables naming the configured front, the listing and its pair. Anyone may open a listing's door
  (`open(listing)` on the factory). A listing without one is left out, and nothing is logged;
- where `approvedSources` names any, every price source it reads is one of them, read from the front's storage at each
  refresh, so a listing rebound to another source is dropped at the next refresh (on Ethereum and BNB Chain, the next
  one a `/state` answer covers);
- where `implementations` names any, the front's (its proxy's ERC-1967 slot, read at the same refreshes) is one of them;
- its tip cap is at least `minTipCapWei`, or 0, which on a builder build (Ethereum, BNB Chain) means no cap and on
  a storage build (Base, Arbitrum One, Robinhood Chain) fills nothing, so such a listing is idle there. A fill sent at
  a higher priority fee than its listing's cap reverts (`TipCapped`), and nothing in a route says what the taker will
  tip, so the cap is also in the pool meta (`tipCapWei`). A listing left out for its cap is logged once;
- it is not under its dark flags: its controls refuse every fill, it is frozen, or its maker paused it;
- its pool is of version 5, or a later one `poolCodeVersions` names, and has no compliance hook a swap can meet, as the
  pool itself answers at each refresh (Pools with hooks);
- on Ethereum and BNB Chain, its maker's update for the next block is in a `/state` answer (Ethereum, BNB Chain). A
  refresh with no such answer runs only the checks of the desk and the flags, and otherwise leaves the last quote until
  it ends (Validity).

Not quoted at all: a tied listing; a listing of credit mode 3 (Credit-mode listings); and a SESSION listing whose closed
phase may begin under two seconds after its open phase ends (its `closedAfter` less than two seconds past its max age).

**Pools with hooks.** A pool of version 5 (`poolCodeVersion()`) may name a compliance hook and up to four safety hooks.
Its operator can change them after a delay, or at once while only its curator's money is in the pool, and its guardian
can tighten a compliance hook at once. The door's `quote` asks the pool its room alone, under each safety hook's cap. A
fill also asks the compliance hook about its caller and its recipient, and each safety hook about the fill made
(`afterFill`), and reverts where one refuses. What the hooks may add to a fill's gas is in its limit (Execution and
gas). So every refresh asks the pool, in the head read's own multicall, at the block the refresh's other reads are
pinned to, and a listing the list above would quote is:

| The pool answers | The listing is |
|---|---|
| version 5, and a `complianceConfig()` no swap is asked under: no hook, a deposit list (`hookType` 0), or a mask with neither the swap caller's bit (`1 << 1`) nor the swap recipient's (`1 << 2`) | quoted |
| version 5, and a compliance hook of `hookType` 1 whose mask has either swap bit | not quoted, and read every 5 s |
| any other version | as version 5 where `poolCodeVersions` names it, else not quoted, and read every 5 s |
| a view that reverts, or answers anything but its own layout to the byte (short, long, an address or a number out of range) | left as the last refresh had it, to that state's end |

Each listing is held to its own pool's answers, so one pool's costs no other listing its quote.

**Safety hooks** ask for no setting. The pool asks each for its limit inside the view the quote rests on, so a pool that
is paused, or whose hook tripped or is used up, is quoted only the sizes that repay its lender; on a listing that reads
a price contract such a size can revert while that price and the pool's own feed differ. A fill can still revert after a
good quote: where a hook tripped, or its limit was used up, since the refresh's read; and where a hook refuses in
`afterFill` a size its own limit allows, for example a custody floor above the pool's idle floor, a drawdown stop in
strict mode, a losing fill above its hard limit. The second can last as long as the pool's state does, and the door goes
on quoting it. A hook of either kind set after a refresh's block is seen by the next refresh, so a route built in
between can meet it. Each costs the taker a reverted transaction, as a `NoWord` does (Ethereum), never funds: no token
moves.

**A later pool version.** The pool raises this number only when an integrator has to change something.
`poolCodeVersions` names later ones to read as version 5 is, by the table above. Name one only after checking that its
pool build keeps the views this source reads (`poolCodeVersion`, `complianceConfig`, `safetyHooks`, `venueCount`,
`venueInfo`, `swapSteps`) and the swap interface, and that it names four safety hooks at most.

**Price sources.** A source's code runs inside the quote and again inside the fill, and it can tell the two apart, so a
hostile one can fill a real transaction for less than the `eth_call` quoted, down to the route's minimum output. Which
sources a listing reads is its pool operator's choice, so approving a desk covers them (Config). `approvedSources`
narrows that to sources checked one by one: code that cannot change, and an answer that comes from its own stored prices
and the clock alone. A listing's two tokens are not screened here: route through one only where its tokens move exactly
the amounts asked and you trust whoever can change their code (a tokenized stock's issuer usually can).

**Tokenized stocks.** A stock's pair is quoted as any other. Each of its fills also runs the front's asset module. It
refuses while the listing is halted or latched, around a change of the token's multiplier (a split), and while a pause
it reads for that kind of token is on. A listing that reads a fresh print is also refused outside the market sessions it
allows, for a short time after one of them opens, and after a price jump its operator has not acknowledged. The door's
`quote` runs the same checks, so where one refuses at a sample, nothing is quoted. Where one begins to refuse after a
refresh's read, the fill reverts, at the cost of its gas. An issuer can also stop a token's transfers, or block an
account, where the module does not see it: the listing then stays quoted while its fills revert.

**Closed markets.** A SESSION listing can fill while its market is closed too, at its maker's price held to a band
around the last print that only widens as that print ages; the door refuses between the two phases. The first new print
ends the closed phase. A route priced before it then fills on that print, so it can revert, or be paid less than quoted,
down to its minimum output. On Ethereum and BNB Chain a listing that reads a print is quoted only from an answer that
also writes its price contract, so there it is not quoted in its closed phase while no answer writes that contract.

## Pricing

The source runs none of the front's pricing. Each refresh reads the listing, its pool's balances and hooks and the
front's clock at one block, then asks the door's own `quote` at a ladder of sizes in both directions, all pinned to
that block:

- Sizes come from the shared `ladder` grid, dense at the last ladder's knee, and each side's top (the door's
  `quoteFillable` of the most the front takes). A size the door refuses is no point. A direction's ladder is the run of
  passing sizes up to the first refusal or falling output, at most 64 points. No size is asked in the top 0.1% of the
  depth (`depth - depth/1024` is asked in its place): a fill is all or nothing, so one near the depth reverts once a
  price moves for the taker before it lands. Where a refresh takes the quotes asked ahead (**Node load** below), each
  size is up to 1/2048 off the one it draws, so the last can lie nearer to the depth. On Ethereum and BNB Chain a
  refresh no answer covers writes no ladder once the last state has ended, so the tracker keeps the listing's last
  ladder and draws the next quoted refresh's grid from it (sizes only, never a price).
- A side's quote states its size in its high half (`doorView`'s `depth[0]`): a hard total in board units of the token
  the side pays, net of everything the side has paid past the edge its maker's reference names (rounded up); a first
  tier at the side's quoted price; and up to 16 rungs, each a step further from the anchor, the step `(m + 1) x base x
  2^x` with the listing's step base. The source reads it to the unit (`quote_high.go`, ported from the front with the
  front's own test vectors), and only for sizes, where it leads to the "left" the front itself answers:
  - a side with nothing left (`depth[2]`, the bid's, or `depth[3]`, the ask's: sold, or off by its quote) is asked
    nothing, and a ladder whose top passes it is dropped;
  - the grid holds every level's end but the last's, and the middle of each level: between two sizes the walk is on one
    level, at one price. On a listing that reads no price the ends are exact, but for that 1/2048; on one that reads a
    print the fence can hold the first levels to its price, and a size then lies near its level's end. A listing with a
    credit mode gets the levels' ends without their middles, a few sizes about the end of its pool's own tokens (below),
    and once it has a ladder none past its side's last level. A listing without a credit mode is asked its levels' ends
    and middles, its least size and its depth in place of the grid, once it has a ladder and where the last level ends
    within 1/32 of that depth.
- The grid starts a little over the listing's minimum fill (credit mode or none), read from its settings word in the
  head read, so a route planned at a ladder's first point still fills where a little less arrives. With the quote in the
  minimum is an input, and the size is 1/1024 over it; with the base in it is an output, and the size is 1/256 over the
  input that pays it at the last ladder's first point.
- The ladder holds for its whole window: it is sampled again at the window's last block, and on a guarded source at each
  block of its hold, by an `eth_call` with a block override, and the least output of each size is kept. On a listing
  with a credit mode a sample asks the sizes at both ends of every run, neighbouring sizes that fill the same way, since a
  later moment of the same state refuses a size, or pays it another way, from an end of a run on. Where one of them answers
  differently there, every size is asked. Every size is asked at once where time alone can move the price (a guarded source,
  a tokenized stock), behind a safety hook, with a Lista lender or one that can't be read or isn't known on either side, and
  on a listing without a credit mode, whose quotes cost the node little.
  No level moves with age. Each sample reads its block's time and number beside its quotes, so a node that ignores the
  override is caught: a side whose window is not sampled is quoted no later than its block's own second. A node that
  refuses the read, as one behind the block does, or runs the first read of a `/state` answer outside the answer's
  block, fails the refresh, and the state held stands. One that refuses block overrides altogether fails every refresh
  on Base, Arbitrum One and Robinhood Chain.
- The simulator never pays more than the door at the refresh block. The front's output is a floored concave function of
  the input: at a sampled size the simulator pays the door's answer, between two sizes the floored chord (the point
  below, where the span bends the other way), and under the smallest or past the largest nothing. A fill is all or
  nothing: the front refuses an order its walk does not take whole.
- **Exact-out (`CalcAmountIn`).** Inverts `CalcAmountOut` through the public exact-in entry under the same gates,
  custody and shared swap limits, returning the least input whose quote reaches the requested output (or
  `RemainingTokenAmountOut` where capped); `CanSwapFrom`/`CanSwapTo` list only quotable directions.
- A size the pool pays from its own tokens is no more than it holds of the output token; a routed size draws the rest
  from the pool's lender. Listings of one pool share a swap limit keyed by pool and token.
- **One fill a direction in a route.** The front moves a side's board by each fill's output, rounded up to a board
  unit of the output token, so a later fill of the same side can start past a level's end, or find the side's total
  reached, where the route's own amounts would not. A listing with a credit mode takes one fill a route in all, since
  a fill moves the custody and the debt its route reads.
- **One swap a route on the source** (`valueobject.SingleSwapSourceSet`), so a route never fills two listings of one
  pool. The rule counts this source alone: a maker's other doors (its maker door, the pair door, the block door) fill
  the same listings, so a source that quotes one of them belongs in no route with this one.
- **Other takers.** A fill that lands behind another taker's on the same side starts further down the side's levels. It
  pays less than quoted, which the route's minimum output bounds, or reverts (`NotEnoughDepth`) at the taker's gas.
- `StaleCheck`: route finding refuses a ladder older than 10 s. On a front read at the head it also stops
  `inclusionAllowance` seconds before the ladder's `validUntil`, never past the word's end; on one read through `/state`
  it stops the allowance before the 10 s are over (Ethereum, Validity). It goes by its own host's clock: one that runs
  behind the chain by more than the allowance quotes past a word's end, and one that runs ahead quotes for less time.
  With `StaleCheck` off, no age gate applies.
- **Stale cut.** On a front read through `/state`, a quote is whole for 2 s past its state's target block (a refresh
  interval and a `/state` read), then cut linearly by 0.75 bps a second, at most 5.25 bps on Ethereum and 5.93 on
  BNB Chain. The age is taken as the simulator is built. With `StaleCheck` off nothing is cut.

## Refresh

- **Schedule.** The tracker implements `NextUpdateAt`: one second after the state's block time, or after its read
  (`readAt`) where that is later; on Ethereum a second after its read; on BNB Chain, whose second is two blocks and
  more, at once. It depends on the state alone, so it falls due whether it is asked once or many times. What that asks
  of the urls and the node is bounded by the router's scheduler tick and by the front's shared `/state` fetch and head
  probe (100 ms on BNB Chain). A listing not quoted for a standing reason (its desk not approved, its tip cap, its
  credit mode, tied, its pool's version or compliance hook, not live) is read every 5 s. A retired listing never fills
  again, and its `timestamp` stays its last live block's.
- **Logs.** The event parser (a `poolfactory` decoder) maps the logs that move a listing to its door, a batch at a time
  (`Decode`, which maps the last of a contract's logs of one event that name the same listing, desk or caller) or one
  log at a time (`DecodePoolAddressesFromFactoryLog`, which maps the first of them in each block where a log carries its
  block's hash and its index in it): the front's logs naming a listing, a desk or a pair; a desk contract's `DeskPush`
  and `LaneFill`; the `Posted` of a price lane its listings read; and a fill's `Swapped`, which on Ethereum and BNB
  Chain the listing's quote contract logs. On those two chains a `Swapped` from an address that is no approved desk's
  maps to nothing. A front's `PoolFill` maps to the other listings of the filled one's pool too, once the parser has
  learned them: they are quoted from the same tokens and loans. A desk's, a lane's or a front-wide log maps to the listings
  of approved desks alone. On the storage
  chains (Base, Arbitrum One, Robinhood Chain) the packed desk logs `DeskPush` only where its record asks and no
  `LaneFill`, so a post it does not log is quoted at the listing's next scheduled refresh. A refresh its logs ask for
  fails where the node is behind their block.
- **Node load.** The tracker keeps, a listing, what the chain's head fixes, under the head's hash (never its number, so
  a head replaced at the same height reads again), and the result priced under the listing's own words: another
  listing's new word on the same desk contract costs nothing. The head's hash is asked of the node once a front per 250
  ms, 100 ms on BNB Chain, whatever the number of its listings, and once more where a log names a block past it; the
  `/state` urls are asked at the same pace. The head read under an override asks, in its own multicall, the door's
  quotes at the sizes the last quoted refresh drew for the next, and beside it, at the same time, the window's samples
  at them. A refresh takes them where each is within 1/2048 of the size it draws itself; after a fill, or a larger move
  of the price, it asks again, one read more. A refresh of a quoted listing that reads a price source (a primary and
  a backup), on Ethereum, then makes these reads, each one `eth_call`, or one for every 48 calls where its sizes ask more
  than that (below):

  | At | reads | `eth_getStorageAt` |
  |---|---:|---:|
  | a new head | 2 | 3 |
  | a tracker's first refresh (6 calls where the listing and its word carry) | 5 | 7 |
  | a new head no answer covers yet | 1 | 3 |
  | the same head, a new word of the listing's | 1 | 0 |
  | the same head, the same word | 0 | 0 |

  On BNB Chain the window also samples the second after the target block's, and the millisecond precompile is one more
  call in each read.

  At the head a refresh takes two round trips, the head read and then the sizes with every sample of the window beside
  them, or four for a listing that reads a print, whose life is asked in between. It is one more where an end of a run
  answered differently in a sample, and one where the few sizes asked for their quote don't answer for the others
  (below). The `eth_call`s that go together are one JSON-RPC batch, but on BNB Chain requests of their own, four of a
  listing at a time: geth works the calls of a batch off one after the other, and a listing that borrows asks several
  (`callsAtOnce`, Config). On a guarded source the second round trip holds 3 to 8 `eth_call`s more for each block of its
  lane's hold, at most 2 s of them. A price source's entry, which the front writes once, is one more round trip, a read
  of storage, until two reads half an hour apart answer it alike.
- **Few quotes.** The door's `quote` runs the pool's lenders, so of a listing whose samples ask the ends of the runs
  (Pricing) it is asked at the ends of the last ladders' runs alone and at the next size past each ladder's first and
  last, as no word says what a lender holds. What the others pay is the front's plan of them, the maker's price without
  the pool, which is asked at every size. Every size is asked for its quote in the same block where the door names
  another amount than the plan or refuses all that it was asked, or where a run ends at another size than it did; at the
  latest after 10 s, at every refresh until one finds what the last one did; and on a listing that reads a print. With
  two lenders of a pair, a size that the second alone gives, past one that the pool refuses, can so be found up to 10 s
  late.
- **Fewer where nothing moved.** While a front read at the head answers what it did, to the byte, a refresh asks the ends
  of the last ladders' runs alone, and the next size over each ladder's top, for their quote, their plan and their
  steps. The ladders stand where each of those answers as it did and is paid by the same lender. Else the refresh begins
  anew, as where the head moved.
- **What a node must allow.** A listing's head read holds 13 calls of its own in one `eth_call`, and one for each lender
  of its pool and the next that it may add. The first one of a pool asks for all 64 that a pool can have, and one past
  the pool's own count reverts at once. The sizes of both directions go in `eth_call`s of at most 48 of their calls
  each, which name no gas limit, all pinned to one block and under the same overrides. Each opens with the block's own
  reads, and where one is refused or ran in another block the whole read fails, so no side is shown with sizes missing.
  A credit listing asked for every size's quote makes up to three calls a size: 45 sizes and 135 calls on the tests'
  listing of one level a side, some 75 and 225 with the most levels a side can have (17), and up to about 16 sizes more
  where it has gaps. That is 3 to 8 `eth_call`s for each block sampled, of about 40 to 70 kB of calldata together. On a
  copy of BNB Chain with new loans open at Venus on both sides, the dearest `eth_call` of 48 took 13.7 million gas. A
  node grants 50 million by default (geth's `--rpc.gascap`). Where one runs out all the same, that refresh fails and the
  tracker's next ones ask half as many calls in one, down to 12, for every listing and until the tracker starts again.

## Execution and gas

Two execution routes are supported, selected per listing at refresh time:

- **Front route** (default when `feeDoorFactory` is unset, or when a listing's fee door is not open or fails
  verification): each pool carries the front and the listing (`StaticExtra` and `PoolMeta`: `front`, `listing`), and
  the consumer builds two-word executor data, `abi.encode(front, listing)`. `PoolMeta.approvalAddress` is the front.
  The adapter asks the front which pool to pay, `payPoolOf(listing)`. Where the front names one, the adapter sends the
  input to it and calls the front's paid entry, `swapExactInPaid`. Where it names none, the adapter approves the front
  for exactly the input and calls `swapSender`, which pulls it whole. The front's build decides.
- **Fee door route** (when `feeDoorFactory` is set on the front in config and the listing's fee door is open and
  verified): the tracker reads `FRONT()` and `DOOR_CODEHASH()` once from `feeDoorFactory`, derives each listing's
  `PropAMMFeeDoor` address locally via CREATE2 (no `doorOf` call), verifies deployed contract bytecode (rejecting empty
  code and 23-byte EIP-7702 delegations) and matching immutables (`FRONT`, `LISTING`, `TOKEN0`, `TOKEN1`,
  `MAX_EXTRA_FEE_PPM == 50_000`), and carries the verified address in `Extra.FeeDoor` and `PoolMeta.feeDoor` (`Extra` is
  the sole source of truth, so emptying `feeDoorFactory` switches every pool back to the front on its next refresh). Of
  `CLAIMANT`, the account the door's fees go to, it checks only that it is set and is not the front: check it is yours
  before setting `feeDoorFactory`. Any factory or door lookup failure logs once, backs off (`backoff`), and routes that
  listing to the front without failing the refresh. On a door route, `PoolMeta.approvalAddress` is the fee door, and
  executor data is four words: `abi.encode(front, listing, feeDoor, extraFeePpm)` (or five words with `minAmountOut`).
  **Word 3 (0-indexed; 4th word, bytes 96..127: `extraFeePpm`) is written by the router's encoder per swap and is never
  carried in `PoolMeta`; this source always quotes GROSS output (identical to the front route's quote).** The adapter
  checks the door has contract code and that its `FRONT()` and `LISTING()` match words 0 and 1, and then pays as on the
  front route: the pool the front names, ahead of the door's `swapPaidWithExtraFees`, or, where it names none, through
  an approval of `feeDoor` for exactly the input and `swapWithExtraFees`.

Quotes come from the door's `quote`, which answers the gross output the front's fill pays.

**`Gas` is what the swap costs**, for ranking routes: the least a first fill of its kind was measured to use, after
refunds, or the average of two such fills. First means the first of its pool and lender in a block, not in the pool's life: a
lender's very first loan costs more than its figure, and a later fill at Aave V3 can cost about a fifth more. Except for
two steps over two kinds of lender, a later fill at a lender used before can also cost up to about a seventh less.
Venus's are the fills measured less 62,000 to 65,105 (105,198 for two steps), so they lie a little under today's cost.
It is the gas of the adapter's call: the transaction's own gas and your router's work come on top.

**`SwapInfo.GasLimit` is the gas to give the swap.** Read it with `GasLimit(swapInfo)`, which answers 0 for another
source's swap, and for the map a `SwapInfo` is once it went through JSON: read its `gasLimit` field there. A fill needs
more in hand than it costs, up to two and a half times as much where it was measured, and by what is reckoned up to
about four times where a pair has two lenders: some of it comes back as a refund, some is only held back, and a lender
can have more to do than at its cheapest. It is a floor for this swap alone, not for the whole route, and belongs in two
places:

- **the transaction's gas limit**, where this swap's share is at least that much;
- **the comparison**, where a contract tries pools on chain with a gas limit for each.

Ranking and `gasUsd` stay on `Gas`. Raise both places in one release: a call can hand on no more than 63/64 of its gas,
so a comparison can't give what the transaction doesn't hold. The limit does nothing until a router reads it, and this
source adds no headroom to `Gas`. One that your router adds has to stay until both places read the limit, but it is no
full cover: until then a swap that borrows, pays back or frees collateral can run short on any chain, and so can one
quoted from the pool's own tokens that comes to borrow as it lands.

`gas_test.go` holds the cost and the need of each class, and says which were measured and which are reckoned.

**Gas by size.** On a credit listing the tracker calls `swapSteps(tokenIn, tokenOut, 0)` in both directions. Each reply
with bit 255 set supplies its direction's step ceiling, crossing flag (bit 253) and multiple-lender flag (bit 254). A
size must match its own direction's reply. A missing or invalid reply leaves direct custody available in that direction.
The simulator uses the same charge for exact input and exact output. Between two samples of different charges, as about
the size of the loan, it pays the chord at the higher charge: the front plans the output before the pool picks its step.
Where the pool begins to read its lenders before it pays its own tokens, that stretch narrows as a gap does (below), so
within a few refreshes at most about 1/128 of the size is charged a read that its fill doesn't make. It quotes nothing
between two samples where a size between them was left out or its output fell, where the number of lender steps changes,
or, on a pair with a Lista lender or with two lenders that lend, where a step is another. Left out are also the sizes
that a later block of the window pays by another number of steps, at another charge or, on such a pair, by another step
or at another lender. Lista leaves no loan under about 15 dollars, so a pool can refuse a payback that would leave less:
of a small loan, where the collateral left over doesn't cover the 15 dollars, or of any loan while the pool is stopped.
With two lenders a pool can split a loan, refuse a larger one, and give one larger still from the second alone. On such
pairs the sizes past a refused one are quoted where they take another step; elsewhere a refused size ends the side. Nor
is anything quoted between the end of the pool's own part and the first size past it. Each refresh samples such a gap at
its two ends and at two sizes between them, three or four wide ones a side, so it narrows to about 1/128 of the size, or
to at most three times the stretch the pool itself refuses there: within 4 to 6 refreshes for one gap, and 8 to 14 for
four or five. Where a swap can take two steps, the head read also asks the pool where the first of them ends, and the
refresh samples 1/256 to either side of it. So that gap is narrow again in the refresh behind a fill that moved it,
unless the fill took more than half of the second step's part.

**What a swap costs from the pool's own tokens:**

| How the pool pays | `Gas` |
|---|---:|
| straight, on a listing without a credit mode | 111,500 (measured on Ethereum) |
| straight, on one with | 131,450 (Ethereum 138,167; Base 154,699, from a test pool on Base's state) |
| by its own swap: a size its balance covers, on a side the front routes whole, as where its cheap fill is off | 232,749 (Ethereum 276,288) |
| the same, reading its lenders first | 291,621 at Morpho Blue (Ethereum 276,288: the read wasn't measured there), 391,240 at Aave V3 or V4, 441,688 at Lista, 814,876 at Venus or a lender that isn't known |

The pool reads its lenders first where the output at the upper edge of its price band would pass its own tokens.
`swapSteps` says so for each size (path 2), so the tracker holds no width of the band. It doesn't say which lender. The
next larger size that takes a step does: where that one first pays back a loan or frees a pledge, it does so at the
lender that was read, and that lender's figure is charged. Where it first takes a loan, its lender's figure is charged
too, as soon as the two sizes are within 1/128, if no other lender of that pair lends. **Some sizes stay charged too low
there:** until the two are that near, where two lenders of a pair lend, and before a loan at a pool with safety hooks,
the least of the lenders' figures is charged (Venus's where one of them can't be read or isn't known). That can be up to
186,000 too little at a pool with Morpho Blue and Aave V3, and up to 539,000 with Venus beside Morpho Blue. Nor is a
second lender in the figure that the pool reads beside the first. Where the pool can use no lender on that side
(`maxPoolSteps` 0) it reads none. A pool with safety hooks is charged as one that reads its lender.

Behind Aave V3's read two kinds of fill were measured: 391,240 with a payback as the next larger size, and 461,928 with
a small rest of a pledge left and new loans shut. No answer of the pool tells them apart, so the lesser is charged.

**What one lender step costs**, by its operation and its lender:

| Operation | Morpho Blue, Ethereum | Morpho Blue, other chains | Aave V3 | Aave V4 | Lista | Venus |
|---|---:|---:|---:|---:|---:|---:|
| Repay part of a loan | 495,096 | 442,935 | 748,033 | 826,099 | 731,383 | 1,340,042 |
| Repay in full and release collateral | 498,372 | 441,874 | 712,921 | 809,437 | 693,472 | 1,274,309 |
| Release collateral with no debt | 443,173 | 411,359 | 717,111 | 757,136 | 675,801 | 1,283,895 |
| Take a first loan | 563,693 | 480,357 | 779,838 | 963,873 | 802,812 | 1,723,784 |
| Add to a loan | 574,501 | 479,362 | 698,560 | 887,794 | 752,596 | 1,498,078 |

A lender's kind is a number (in `venueInfo`), and a family's numbers share its figures. The forks of Aave V3 (7 to 15)
are charged as Aave V3 (1), Aave V4 (16 to 23) as the cheapest of four pairs there on Ethereum's state, and Morpho Blue
with price proofs (4) as Morpho Blue. A lender that isn't known counts as the dearest, Venus, and so does Euler (5, 6,
32 to 39), which wasn't measured. Releasing collateral at Venus can need 3,174,960 in hand, 2.47 times its `Gas`: that
row rests on the limit, so never round it down.

**What two steps cost**, in execution order. At Morpho Blue on Ethereum:

| First step | Second step | `Gas` |
|---|---|---:|
| Repay in full | Repay in part | 673,559 |
| Repay in full | Repay in full | 681,092 |
| Repay in full | Release collateral | 636,970 |
| Release collateral | Release collateral | 615,511 |
| First loan | First loan | 923,167 |
| Add to a loan | Add to a loan | 921,332 |
| First loan | Add to a loan | 944,915 |
| Add to a loan | First loan | 899,903 |
| Repay in full | First loan | 790,698 |
| Release collateral | First loan | 807,716 |
| Release collateral | Add to a loan | 817,680 |
| Repay in full | Add to a loan | 746,968 |

Elsewhere:

| First step | Second step | Morpho Blue | Aave V3 | Venus |
|---|---|---:|---:|---:|
| Repay in full | First loan | 795,631 | 1,199,092 | 2,435,470 |
| Release collateral | First loan | 840,251 | 1,341,941 | 2,577,008 |
| Release collateral | Add to a loan | | | 2,465,807 |
| Repay in full | Add to a loan | | | 2,121,266 |

On a pair with both Morpho Blue and Aave V3, on every chain:

| First step | Second step | Morpho Blue, then Aave V3 | Aave V3, then Morpho Blue |
|---|---|---:|---:|
| Repay in full | First loan | 1,025,321 | 949,513 |
| Release collateral | First loan | 1,115,268 | 955,414 |
| First loan | First loan | 1,156,735 | 1,218,318 |
| Repay in full | Repay in full | 875,210 | 882,028 |

Any other two are charged the dearer one alone and 115,000. Two steps at Aave V4 weren't measured: they are charged Aave
V3's figure, or the dearer one alone and 115,000 where that is more.

**The limit follows the lenders the pool really has.** It holds what the dearest fill needs with the lenders open on the
listing's two tokens, and more. The dearest of them sets it, by how many lender steps a swap of the pool can take
(`maxPoolSteps`, the larger of its two sides; a pool that doesn't say counts two). Every size carries it, those paid
from the pool's own tokens included: the front picks how it fills as the fill lands, and where another fill takes those
tokens first, this one comes to borrow.

| Dearest lender open to a swap | One step at most | Two steps |
|---|---:|---:|
| None, with the list read whole, or no credit mode | 550,000 | 550,000 |
| Morpho Blue | 1,615,492 | 2,500,000 |
| Aave V3 | 2,500,000 | 2,900,000 |
| Lista, Aave V4 | 2,500,000 | 4,500,000 |
| Venus, Morpho Blue read through proofs, a lender that isn't known, or a list that can't be read | 4,200,000 | 5,650,000 |

The needs behind the rows are reckoned from the dearest fills measured, with room for a loan whose size the pool looks
for twice, as it does under a lender's ceiling on its borrow rate, and at Morpho Blue, Aave V3 and Venus for what
reading a lender's account can take:

| Lender | Need, one step | Need, two steps | Measured |
|---|---:|---:|---|
| None | 380,041 | | the pool's own swap |
| Morpho Blue | 1,346,243 | 2,137,898 | a first loan, then more on another: 1,084,886 |
| Aave V3 | 2,021,795 | 2,431,687 | a pledge freed, then a first loan: 1,594,587 |
| Venus | 3,359,532 | 4,854,283 | a pledge freed: 3,174,960; then a first loan: 4,485,141 |

Two steps at Lista or Aave V4 weren't measured. At the adapter's call a tenth or more is left, and with Morpho Blue one
way, Aave V4 the other and two steps 8 %. Each call above it keeps a 64th of its gas. A token whose price is read over
another token's takes a second price source: about 28,000 measured, 34,200 reckoned. The rows hold that for both tokens
of a listing.

**On top come:**

| What the pool or the listing has | `Gas` | Limit | |
|---|---:|---:|---|
| A fee door | 50,260 | 60,000 | 50,124 to 50,396 measured |
| Each lender on a pair beside its cheapest to read, one fenced off or in bad debt too | | 165,000 at Morpho Blue, 600,000 at Aave V3, 850,000 at Lista or Aave V4, 1,370,000 at any other | reckoned: what reading its account can take |
| Such a second lender on any pair of the listing, once | | 600,000 | reckoned: a loan at each of two lenders |
| A safety hook | | 2,500,000, which covers the most tokens a pool can have, 64, at a plain price feed, and for each lender of the pool, whatever its pair, 70,000 at Morpho Blue, 165,000 at Aave V3, 850,000 at Lista or Aave V4, and 1,370,000 at any other or one that can't be read | a hook may read each token of the pool and what every lender holds. A first one took 211,309 on a fork, and about 32,000 more is reckoned for each token past the second. A lender with a loan took 57,500 more at Morpho Blue and 140,100 at Aave V3 on a copy of Base. The others are reckoned, as a lender that a step doesn't use |
| Each further safety hook | | 110,000 | 342,433 measured on a fork with three in all |
| A tokenized stock | | 500,000 | reckoned: its checks, asked twice, its price reads, and up to seven transfers dearer than a plain token's |

A loan reads every lender of its pair, since a pair's debt cap counts what is owed at each. So a lender that a step
reads beside its own is in the limit and not in the charge, and a swap on a pair with several lenders can cost more than
it is charged. One that didn't answer counts as one that isn't known, beside all the others. What the pool's other pairs
use changes neither the limit nor `Gas`, but for a safety hook's part. The hooks' and the stock's figures
(`Extra.limitOver`) stand on the high side, and what they cost isn't in `Gas`. **A pool with a hook, a stock or a Lista
lender isn't for a router whose comparison doesn't read the limit yet.**

One transaction may have at most 16,777,216 on Ethereum, Base and BNB Chain. With a safety hook the figure alone passes
that from about 7 lenders at Venus or not known where a swap can take two steps at one, 8 where it can take one, 9 where
the listing's own pair is at Aave V3 or Morpho Blue and 11 where it has none; from 9 to 17 at Lista or Aave V4, by the
pair's own lender; and sooner where several are the pair's own: from 4 at Venus, and from 15 at Aave V3 (24 without a
hook). If a limit is above what the chain lets one transaction use, leave that route out. Don't lower the limit: with
less gas the swap can fail.

The tracker reads the pool's `safetyHooks()` and lenders and the pair's asset-module bit at each refresh, so a new pool,
pair, price source, chain, lender, hook or stock asks for no setting and no change here. A lender that joins the pool,
or a second step it allows, between that read and the fill can take more than the limit holds: the swap then runs out of
gas and reverts, at the cost of that gas, until the next refresh has read it. A first lender at Morpho Blue still fits a
swap that the pool pays from its own tokens.

**Pools without `swapSteps`.** If both zero-input calls revert, the tracker skips per-size step reads and retains the
two-class ladder. A size the pool pays from its own tokens costs what the first table says, and one its lender pays the
least of that lender's steps: 411,359 at Morpho Blue (Ethereum 443,173), 698,560 at Aave V3, 757,136 at Aave V4, 675,801
at Lista, and 1,274,309 at Venus or a lender that isn't known. Where a route may draw on several lenders of the pair,
the front picks one at the fill, and the dearest of their figures is charged. The limit is the same as above.

The front answers alike, as routed, for a size the pool's own swap pays from its own tokens and for one it pays through
a lender. While the pool is neither paused nor stopped by a safety hook (tripped or used up), that swap neither borrows
nor repays for a size its own tokens cover, though near their end, within the pool's price band (1 % on the pools
measured), it reads its lender. So on a side the front routes whole, a size the pool's balance covers is charged the own
swap's figure and any larger one its lender's. On a side the pool pays straight in part, every routed size is charged
its lender's: where that part ends short of the balance, the same bucket or cap holds the pool's own swap, or the rest
is tokens it does not spend, and it borrows.

What can need more than its limit:

- **What is only reckoned**, as marked above and in `gas_test.go`: any two steps at Lista or Aave V4, or at lenders of
  two kinds but for Morpho Blue and Aave V3, a lender that isn't known, safety hooks and tokenized stocks among them.
- **An own rate limit with little room left.** A pool that limits its own borrowing by the hour can look for a loan's
  size in up to 70 steps where next to nothing of the limit is left. Two loans on one side at Morpho Blue are reckoned
  at 3,600,000 there.
- **Chains.** The fills were measured on Ethereum, on copies of BNB Chain and on Base's state. On Arbitrum One two fills
  from the pool's own tokens landed, which say what one costs and not what it needs, and on Robinhood Chain none.

## Ethereum

A maker's update on Ethereum (its quote contract's quote for one block and, where the listing reads one, its price
print) lands only in a block a builder built with it ahead of a fill, and stands for that block alone or, for a carried
quote, for the block after it too. At the head a door refuses every size, or answers at the price of a block that is
over. So on chain 1 the source reads the state the next block will hold:

- **The read path.** Each front has a `titan` block, the protocol's own url where the config names none. A builder's own
  url is nearer to its blocks: name those you have, and put them first. They answer `titan_getPammStateOverrides` (or
  `titan_getPammVenues`, set by the front's `stateMethod`; the old method stays the default, and either answer shape is
  read whichever method asked), dialled and awaited in parallel as Kyber's `titan` package does, until every url has
  answered or failed, or until the merge window expires after the first answer that holds an account, or the fetch
  timeout (`defaultStateTimeout`, 1 s on Ethereum; 400 ms on BNB Chain). Where no url answers, the refresh fails and the
  state held stands to its own end. An answer names its target block, its beacon slot and, per quote contract, the slots
  that block's update writes; a venues answer names them per venue, and its venues are grouped by block and slot, each
  read at the slot it names. An answer above 4 MiB (`maxStateBytes`), counted unpacked and whole, whatever stands behind
  its JSON, is a failed read of its url, and so is a redirect. A log names a url by its scheme, its host and its place
  in `titan.urls`. So a key in the host's name is shown, and one in the user name, the path or the query only where the
  host's own error page repeats it outside a url.
- **One answer per listing.** The answers are never merged: a listing is read from one answer of those for the head's
  next block that hold the listing's own update whole. Where several do it is the one whose word would stand on chain:
  the largest version, then the latest maker time, as the desk contract orders the words of one block, then the url
  order; a word carried from the block before gives way to any for the block itself. Another url's answer has no part in
  it. Another entry of the same answer has one only where it writes one of the listing's own two contracts: its
  desk contract or, for a listing that reads a print, its price contract. Where two entries write the listing's words
  there differently, or any entry writes a slot of the desk contract that is no quote or firm word, the listing is not
  read from that answer. It is not quoted where its source keeps the print at another address than its own. A
  url that writes the listing's own desk contract for a later block (the node is behind it) is not read for the listing
  in that refresh; where no other url covers the listing, the url is logged, once a minute at most.
  This assumes a builder never names two coming blocks of one desk in one reading. A slot two entries of one answer
  disagree on is left out. An account that cannot be read whole, and a price contract with more than 64 slots written
  (`maxAccountSlots`), leave out the listings that read them (the desk's, or the price contract's) and no others, and an
  entry whose `stateOverride` cannot be read is the account's it stands under: its key, or its `quoteAddress` in a
  venues answer. An answer that names either contract for the next block at two slots covers none of those listings.
- **The slot rule** (`slot_rule.go`). A maker has one desk contract, the CREATE2 child of the front under its
  `CELL_CODEHASH()`. An answer covers a listing only where it writes the listing's quote word with the target block's
  stamp, of the desk epoch the head holds, with the desk not stopped. An answer that writes any other kind of slot of
  the desk contract covers none of that desk's listings.
- **What is read.** A listing is read only from an answer whose block is the head's next and whose `slot` is the head's
  slot plus one: after a missed slot nothing new is read until the next block. Every sample runs pinned to the head with
  the target block's number and time as block overrides and, as state overrides, the listing's own words of its desk
  contract and its bound price contracts alone. Where both the listing and the quote carry, the next block is sampled
  too and the lower output of each size kept.
- **Validity.** The maker writes a new word for each block. A route is found on a state some seconds old and lands
  blocks later, where its fill reads that block's word. So a state is quoted until a newer one replaces it, for at most
  10 s past its own block (`validUntilMs`) less the allowance (`allowanceMs`: `inclusionAllowance`, 1 s by default
  here). A refresh that no answer covers, which each new head begins with, leaves the state it finds, unless the head
  itself stops the listing: its desk stopped or no longer approved, the listing retired, frozen, paused by its maker or
  refused for its controls, or one of the standing reasons (Refresh) as last read. A pause of the whole front shows in
  no such field: the door's quote refuses under it, so the state goes with the next covered refresh, or at its end.
  `validUntil`, in whole seconds, is for a reader that predates `validUntilMs`.
- **The `NoWord` exposure.** A fill that lands in a block without the maker's update reverts at the front (`NoWord`),
  and the taker pays the reverted transaction's gas. The route's minimum output does not prevent it. A maker that stops
  posting without a word on chain, or whose pool is paused while none of its updates comes, is quoted until its last
  state ends: up to 10 s past that state's block, which on Ethereum is up to 12 s after its read.
- **Simulating a route.** A plain `eth_call` or `eth_estimateGas` runs in the head block, where a maker's update stands
  only if that block holds one: a route through a listing reverts, or fills at the price of a block that is over. Run it
  as the tracker runs its samples: in the next block, with that block's state overrides from the `/state` answer.

### Credit-mode listings

A listing with a credit mode fills inside its pool's custody where that fills it whole and, past it, through the
pool's credit route, which may borrow the token it pays out. The door's `quote` answers what either fill pays and the
adapter fills both; the gas differs several times over, so each size is charged by how it fills (Execution and gas).

- The tracker reads `venueCount()` and the `venueInfo` of every lender of the pool. It matches the pair in either
  direction. Loans and repayments count only live, unfenced lenders without bad debt. Only their kinds set the gas
  limit.
- A loan size needs a readable count and an eligible lender at each original venue ID named by the plan. An unreadable
  slot rules out sizes that name it. Lista (Moolah, kind 3) gives no loan under a least size, about 15 dollars: a pool
  that answers `swapSteps` refuses such a size in its own quote, so it is left out and the larger ones stand, and on a
  pool that does not answer it a Lista lender rules out every routed size. So do two lenders offering new loans on the
  same pair ID there, and an entry that can't be read. A pool that answers it names each size's lender, so both are
  quoted, and a loan split between them where bit 254 is set in that direction. Sizes that only the second one gives can
  stay unquoted, where no size a refresh asks falls among them. Direct custody remains available.
- The tracker skips a size whose number of lender steps or charge changes across the quote window, and quotes nothing
  between the sizes beside it.
- **Credit mode 3** also routes what the custody holds, at a fraction of a route's gas, and is not quoted.

How a size is classed and quoted:

- Beside each `quote`, the refresh asks the front's plan for the size (`quoteFrom` with `PLAN_ONLY`), which says
  whether the size is routed: in each block a state is sampled in on a builder chain, and at each moment the window
  samples on the storage chains (Base, Arbitrum One, Robinhood Chain), whose fronts have the same credit route and
  entries. Of the pool's steps it asks the ends of the runs: two sizes of equal steps answer for those between them. A
  side's ladder is its custody points, then its routed points, and the simulator quotes nothing strictly between the two
  (`ErrCreditStep`). A routed size that pays less than the last custody point, its pool's fee taken, is
  no point, nor is a size of one class in one sample and of the other in another. Where the front routes a whole side,
  as where the pool's cheap fill is off, the custody points are those the pool's balance covers.
- No read says where the custody's part ends, so from its second refresh on a side is asked 1/256 under the input that
  pays the pool's balance and 1/256 over it. Where the front routes a size the balance would pay (a bucket, a cap or a
  fee owed ends the part sooner), the gap between the two points narrows like every other (Gas by size). A side that
  ends where its lender does is also asked its last top, and 7/8, 65/64, 17/16 and 5/4 of it: within a few refreshes at
  most 1/64 of what it fills stays out.
- The state's reserve of a token is what the pool holds of it, or the top of the ladder that pays it where that is more,
  so a pool that holds none of a token it may borrow still shows what it can pay. It is 0 where no ladder pays the
  token.
- A route borrows or repays, which moves what every listing of the pool fills: a route is quoted only on a pool no
  fill of the route has touched, and once taken no listing of that pool is quoted again in that route.
- The route reads state the sample cannot pin (the lending venue's rate, a feed update). A fill that meets a change
  reverts at the taker's gas, as a `NoWord` does.

## BNB Chain

**A fill on BNB Chain lands in its block builder's blocks.** The builder places a desk's update ahead of the
transactions that read it. A fill in another builder's block finds no update, unless a carried word stands, and reverts
(`NoWord`). The source is in `valueobject`'s fallback set, so the router embeds a candidate edge and a fallback route:
the swap then runs on another source instead.

The builder is 48club. With no setting the front is read from the protocol's own `/state` url. 48club's stream is
nearer: set `stateMethod` to `pamm_subscribe` and name its websocket in `titan.urls` (`wss://pamm.48.club`). It then
stands in place of the `/state` url: a front is read one way or the other, not both.
`club48.apiKey` is sent with the subscription: without a key 48club pushes only some of the venues. A frame's
`blockNumber` is the block its quotes are for, as an answer's is. The last frame of each of the last three blocks is
kept, so a node that shows its head up to about a second late still finds the frame for the block after it. Where no
frame came in the last 2 s, a refresh does not fail as it does where no url answers: it is one that no answer covers
(Ethereum, Validity).

BNB Chain's front is the builder build with Ethereum's desk code, so it is read as on Ethereum, through `/state`, on BNB
Chain's own clock:

- **Blocks.** 450 ms apart (450.4 ms on average over the 30,000 blocks to 135,693,393). An answer's `slot` is its
  block's number, or absent, and gives no time. Its block must be the head's next. The target block is taken at the
  head's milliseconds (`0x70`'s reading where it answers, else `milliTimestamp` in the node's block, else the start of
  its second) plus 450 ms. The window samples that block's second and the second after, where a block comes late, and
  where the listing and its word carry, the block after, 450 ms on; each size keeps its least output. Where the node
  refuses the second after or runs it elsewhere, the refresh fails and the state held stands. So a word is
  quoted in every block only where it lives 2 s past that block: of the lives a desk can sign, 4 s or more.
- **Validity.** As on Ethereum: a state is quoted until a newer one replaces it, for at most 10 s past its block, by
  when the chain is some 22 blocks on. The allowance (`inclusionAllowanceMs`) is 100 ms by default; one of a block or
  more is refused, as is one under 50 ms. `validUntil`, in whole seconds, is the last second wholly before the time of
  the block (of the one it carries into, where the word carries) less the allowance.
- **The clock.** The front's clock is mode 3: it reads BNB Chain's millisecond precompile (BEP-706, address `0x70`) and,
  while that answers nothing, falls back to the block's second plus `ageSlackMs`. On live BSC geth, `0x70` answers the
  block's exact `milliTimestamp` at the head, and `eth_call` block overrides place the sub-second remainder (`0..999`)
  via `prevRandao` (`BEP-520`/`BEP-706`). Every refresh verifies `0x70` at the head (recovering `headMs` from `0x70`
  when `eth_getBlockByNumber` omits `milliTimestamp`, and refusing if `0x70` disagrees with `milliTimestamp`, even
  across seconds, or falls outside the head's second) and in each target, late (`(T+1).999`, covering the whole late
  second) and carried (`+450 ms`) block override, failing closed if the node ignores `prevRandao`.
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
storage until it ends, so every listing is read at the head and its window sampled by block overrides (Pricing). `titan`
and `inclusionAllowanceMs` are refused. All three have sub-second blocks (200 ms on Base; varying with activity, under a
whole-second timestamp, on Arbitrum One and Robinhood Chain), so `inclusionAllowance` defaults to `1` s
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
- **Tip cap.** A listing whose tip cap is 0 fills nothing on this build, so with no ladder it is idle.
- **Short words.** A word's end counts in whole seconds, one of them kept for the fill to land: one posted in second M
  that lives L seconds is quoted through second M + L - 2. A word of 2 s is hardly quoted at all: give it 5 s or more.

## Config

On Ethereum, BNB Chain, Base, Arbitrum One and Robinhood Chain the chain is all a config needs:

```json
{"dexID": "efficient-prop", "chainID": 8453}
```

What is left unset is then the protocol's own: the front and its door factory, Base's millisecond-time contract, the
approved desks' list (`https://api.efficientdex.com/v1/<chain id>/approved-desks`) and, on Ethereum and BNB Chain, the
`/state` url (`https://api.efficientdex.com/v1/<chain id>/state`). Whatever is set stands. Any other chain needs its
fronts, their factories and its desks named. A `dexID` other than `efficient-prop` (or none) is refused: route finding
knows the source by that id.

That API takes 20 requests a second from one address for each chain. One process asks for the state about twelve times
a second on BNB Chain, where a log of a newer block starts one more, and four times on Ethereum. From the second process
on one address, name a builder's own url first in `titan.urls`.

**Enabling the source means the protocol's list decides whose desks are quoted.** A new maker, pool, pair, lender, price
source or safety hook then asks for no change here. To choose the desks yourself, set `approvedDesksURL` to `"none"` and
name them in `approvedDesks`: only those are quoted.

Ethereum with a builder's own url first, and BNB Chain on 48club's stream:

```json
{
  "dexID": "efficient-prop",
  "chainID": 1,
  "fronts": [{"titan": {"urls": ["https://<builder's data host>", "https://api.efficientdex.com/v1/1/state"]}}]
}
```

```json
{
  "dexID": "efficient-prop",
  "chainID": 56,
  "club48": {"apiKey": "<your 48club key>"},
  "fronts": [{"stateMethod": "pamm_subscribe", "titan": {"urls": ["wss://pamm.48.club"]}}]
}
```

**The approved desks.** A listing's maker is its desk, and a desk's contract is the front's `deskCellOf` of the
listing's desk: the CREATE2 child of the front under its `CELL_CODEHASH()`, at salt `(1 << 252) | desk`. A listing bound
to no desk is never quoted. The list's url (https only) answers `{"chainId":1,"updatedAt":<seconds>,"desks":["0x…"]}`:
any other field is ignored, an address is taken in either case, and an empty `desks` (`[]`) is a list that approves
nobody. Any other status than 200 is a failed fetch. It is fetched in the background every 15 s at most (a failure is
logged once a minute at most, and no refresh waits for the fetch; a poll for new pools does, 3 s at most, where no list
it holds rules), and its list rules while its last fetch is at most `approvedDesksMaxAge` old, so a desk it drops is
quoted no more within one fetch. Once the list is older (the url failing, or answering a list that is refused),
`approvedDesks` rules, less the desks that list had left out: a failing url never brings a desk in.

A process that has read no list since it started judges no desk that `approvedDesks` does not name: a refresh of such a
desk's listing fails (`ErrNoDeskList`), as a poll does where `approvedDesks` is empty, the states held stand to their
own end, and the list is asked again every 2 s. A list is refused whole where it names another chain, is above 64 KiB or
1,024 desks, names a bad address, no `desks` (absent or `null`) or no `updatedAt`, or is stamped more than a minute
ahead of the clock. One stamped before the one held is taken: that is how a mistaken list is taken back.

Approve a desk per chain: the same address can be another party's desk on another chain. Approving a desk means
trusting the pools it binds to. A pool's operator can change its hook or price source after a delay. A fill may then
revert, at the cost of its gas, or pay less than quoted, never less than the taker's minimum. Your node carries those
pools too, up to 256 a desk: a refresh calls the pool, its hooks, its tokens and a guarded price source's contract, in
calls that name no gas limit.

`address`, `doorFactory`, `feeDoorFactory`, `implementations`, `approvedSources`, `poolCodeVersions`, `titan`,
`stateMethod` and `baseTime` belong to a front and stand in its entry of `fronts`. Every other field stands at the top.
One that is misspelled or stands elsewhere is ignored, and nothing says so unless the field is required.

| Field | Meaning |
|---|---|
| `fronts[].address`, `doorFactory` | The protocol's where unset. No code hash is configured: the source reads the doors' from the factory (`DOOR_CODEHASH()`) and the desks' from the front (`CELL_CODEHASH()`) |
| `approvedDesksURL` | The approved desks' list, https. Unset: the protocol's. `"none"`: no list |
| `approvedDesks` | Desk contracts approved where no list rules. Empty by default |
| `approvedDesksMaxAge` | How long a fetched list rules, seconds, 30 to 86,400. Unset: 86,400 |
| `feeDoorFactory` | Optional `PropAMMFeeDoors` factory for the fee-door route; unset routes every listing directly to the front. The tracker derives each listing's door locally from CREATE2, verifies code and immutables, and quotes gross (the router writes `extraFeePpm` into data word 3 (0-indexed; 4th word, bytes 96..127) per swap) |
| `implementations` | Optional. Where it names any, the front is quoted only while it runs one of them: name the one it runs and the one an upgrade installs together, so it is quoted across the upgrade and a rollback |
| `approvedSources` | Optional. Where it names any, a listing that reads a price source is quoted only on those |
| `poolCodeVersions` | Pool versions read as 5 is, beside it; none by default. Refused: any up to 5, or one named twice |
| `titan` | Ethereum and BNB Chain alone, refused elsewhere. No urls: the protocol's `/state`. Each of `titan.urls` is an http or https url (`stateMethod` `pamm_subscribe`: ws or wss) with a host and no white space around it; `titan.timeout` is in nanoseconds (unset: 1 s on Ethereum, 400 ms on BNB Chain; at least 1 ms, at most 10 s on Ethereum and 450 ms on BNB Chain) |
| `stateMethod` | Builder chains alone: what `titan.urls` are asked, `titan_getPammStateOverrides` where unset, or `titan_getPammVenues`. On BNB Chain also `pamm_subscribe`: the urls, which must then be named, are 48club's websocket, `ws` or `wss` |
| `club48.apiKey` | BNB Chain's stream: the key sent to 48club with the subscription |
| `minTipCapWei` | The least nonzero tip cap listed. Unset, 2 gwei on Ethereum and 0.1 gwei on the other four chains; `1` lists every listing |
| `inclusionAllowance` | Seconds a routed fill takes to land, under 12 on Ethereum and under 30 elsewhere. Unset: 1 on Ethereum and on Base, Arbitrum One and Robinhood Chain, 3 elsewhere. Refused on BNB Chain, whose block is under a second: `inclusionAllowanceMs` applies there |
| `inclusionAllowanceMs` | Builder chains alone, in place of `inclusionAllowance`: the same in milliseconds, under one block and at least 1,000 on Ethereum, 50 on BNB Chain. Unset, 1,000 on Ethereum and 100 on BNB Chain |
| `callsAtOnce` | How many `eth_call`s of one listing's read are at the node at a time, each a request of its own, at most 16. `1`: all in one JSON-RPC batch. Unset: 4 on BNB Chain, 1 elsewhere. More at a time read a listing that borrows sooner where the node works a batch off call by call, for 2 to 7 requests a refresh in place of 2. Set `1` where your node charges by the request, or where the url stands for several nodes: a refresh fails where one of its requests meets a node that doesn't have its block yet |
| `baseTime` | Head chains with a block-count clock (`clockMode=2`, Base): the chain's millisecond-time predeploy, Base's where unset; omit on `clockMode=0` storage chains (Arbitrum One, Robinhood Chain) |

The 2 gwei default: over the day to block 26,486,699 the 90th-percentile priority fee of a block was at most 2.0 gwei
in 90% of blocks. The 0.1 gwei default on BNB Chain: BNB Chain, Tip cap.

## Tests

```sh
go test ./pkg/liquidity-source/efficient-prop
```

The tests run offline: the front's ladder rules against the front's own test vectors (`quote_high_test.go`), the lister
and the tracker against a fake chain whose doors walk concave levels, the simulator against the door at random sizes,
and the Ethereum and BNB Chain paths against fake `/state` servers, a fake stream and a fake node. The `TestFork*`
tests, skipped unless their variables name one of a chain holding the front (each test's comment lists them), price the
simulator against the door at every sampled size, between them and past them, and on a builder chain fill each side's
first size, paying the state's output to the wei.
