package efficientprop

import (
	"errors"
	"time"

	"github.com/ethereum/go-ethereum/common"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/titan"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/valueobject"
)

const (
	DexType = "efficient-prop"

	// A fill's gas, less the refund it earns, by its input (the pair's base or its quote token) and the listing's class:
	// the least first fill of that side in its block, through the adapter (executeEfficientProp) and the front's own
	// entries, measured with real transactions on a Base fork of the front's earlier storage build (its desk before the
	// packed desk; that deployment is retired) run on live Base's clock (the block count on its grid, so the front reads
	// no millisecond predeploy), the recipient holding the output token (README, Execution and gas). They are not yet
	// measured on the deployed build, whose desk is new code (the packed desk). The tokens' own transfer cost is in each
	// figure, as measured on WETH and USDC (the hook pair) and cbBTC and USDC (past it). The adapter pays the input
	// straight to the listing's pool and calls the front's paid entry. Each figure is what the fill adds to its
	// transaction's receipt: the adapter call frame's gas less the refund the fill earns through Kyber's executor, which
	// runs the adapter in its own frame and keeps one base unit of each token it has routed (read on Ethereum, Base and
	// BNB Chain, 28 Nov 2026). That is 2,800 for its input balance, returned to that unit. The fills were measured from a
	// caller that held none of the input, whose balance earns 19,900: so each figure is the measured frame less 19,900,
	// plus dustRefundGap. A gas limit is set from the gas before refunds, never from these (README, Gas limits).
	//
	// A WORD or NONE listing on its pool's hook pair (base index 0, quote index 1), measured on a WORD WETH/USDC listing.
	gasWordBaseIn  = 118_764
	gasWordQuoteIn = 110_670
	// The same on a pair past the hook pair, measured on a WORD cbBTC/USDC listing (cbBTC the base) of a three-token
	// pool.
	gasWordBaseInPast  = 146_438
	gasWordQuoteInPast = 146_107
	// A listing whose fill reads a price source (PRINT or SESSION) adds the print difference measured on a PRINT
	// WETH/USDC listing bound to the protocol's stored price lane, against the WORD listing: its source word, the
	// source's check and its slots. On the hook pair the sum is the PRINT listing's own measured figure; past it the sum
	// was not measured. A listing of an asset-module pair (the pair word's bit 15), whose fill runs its module's checks,
	// was not measured: it is quoted only with gas of its own (Front.ListingGas).
	gasPrintBaseIn  = 12_562
	gasPrintQuoteIn = 12_806
	// A listing bound to a guarded source, whose fill asks the source's lane for the side's worst held print: on the
	// hook pair, measured on a PRINT WETH/USDC listing bound to a guarded entry of the chain's hold lane, with no print
	// held at the fill (a fill inside a hold, in the post's block or the next, costs about 5,000 more); past the hook
	// pair, the WORD figure of the class plus the guarded difference measured against the WORD listing beside it (a
	// sum, not a measurement).
	gasGuardedBaseIn      = 137_305
	gasGuardedQuoteIn     = 129_208
	gasGuardedBaseInDiff  = 18_288
	gasGuardedQuoteInDiff = 18_285

	// Ethereum's figures, by whether the fill reads a price source (Print: PRINT or SESSION; WORD or NONE reads its word
	// alone), by the input token and by the pair's place: on its pool's hook pair (the base the pool's asset, token 0, in;
	// or the quote in); past it with the pool's asset its base (the asset in; or the quote in); or past it with neither
	// token the pool's asset (the base in; or the quote in). Each is the least fill of its side seen of its class through
	// the adapter and the front's paid entry, less its refund, the recipient holding the output token, the fill behind the
	// maker's update in its block, the front's clock the block's second: over the class's listings, two sizes each way, a
	// fill in a fresh block and one a block after an earlier fill of its side, and each listing's tokens as deployed and
	// with their code replaced by WETH's, the plainest transfer a standard token makes. So no listing of a class is
	// charged more than it spends, whatever its tokens; one whose tokens transfer dearer spends more (USDC's or USDT's
	// code, up to 15,631 more a fill than WETH's: README, Execution and gas). The two sizes each way, inside one rung of
	// the maker's ladder, cost within 20 gas of each other, and a fill a block after an earlier one of its side within 270
	// of a first; a size crossing rungs costs more, which is not charged. Measured on 4 Dec 2026 on forks of Ethereum near
	// the head (blocks 26557314 to 26557431) holding the deployed build (front 0x0000000000403aeB66691063CC2fD42E71d6AcD6)
	// and its pool of wstETH, WETH, USDC and USDT: the hook pair on its wstETH/WETH listing put in no credit mode on the
	// fork, past it on wstETH/USDC and wstETH/USDT, neither token the asset on USDT/USDC, and a listing that reads no
	// price source on the same listings moved to WORD on the fork by their operator's own call (bindListing, after the
	// pool's delay). A fill reading a price source costs 9,946 to 10,146 more than one reading its word alone, at every
	// place. A hook-pair listing with a credit mode is charged its configured figures instead (Front.CreditListings),
	// which are higher: its fill reads its pool's room.
	gasEthPrintBaseIn             = 122_358
	gasEthPrintQuoteIn            = 122_990
	gasEthPrintAssetInPast        = 138_370
	gasEthPrintOtherInPast        = 139_147
	gasEthPrintBaseInPastNoAsset  = 142_221
	gasEthPrintQuoteInPastNoAsset = 142_806
	gasEthWordBaseIn              = 112_412
	gasEthWordQuoteIn             = 112_844
	gasEthWordAssetInPast         = 128_424
	gasEthWordOtherInPast         = 129_001
	gasEthWordBaseInPastNoAsset   = 132_275
	gasEthWordQuoteInPastNoAsset  = 132_660
	// A pair past the hook pair whose quote is the pool's asset was not measured (no listing of the deployed build sits
	// there): that class has no figure, and such a listing is quoted only with figures of its own (Front.ListingGas).
	// Nothing was measured on BNB Chain's build in front mode: its figures are not yet measured, so every listing there is
	// quoted only with figures of its own (builderClock.classGas).

	// dustRefundGap is what each figure above adds to its measured receipt: the refund of an input balance cleared to
	// zero (19,900, as measured) less that of one returned to the one base unit Kyber's executor keeps (2,800). A token
	// the executor has never routed, and so holds none of, earns the larger refund on its first route alone.
	dustRefundGap = 17_100

	// gasFirstOfInput is what a fill costs more where its pool holds none of the input token before it: the pool's
	// balance of the token is then written from zero. The least difference measured, on the wstETH/WETH listing with
	// WETH in, the pool holding no WETH against the pool holding some, was 17,068 through the front; the EVM's own
	// difference between a slot set from zero and one changed is 17,100. Charged on any listing by that rule, for a
	// token whose balance is a plain storage word.
	gasFirstOfInput = 17_044

	// maxAge bounds quoting a sampled ladder, beside its word's end (Extra.ValidUntil). A listing's operator re-posts
	// its word every few seconds, and the front widens a word's levels with its age, so a ladder sampled longer ago
	// prices a book that has moved.
	maxAge = 10 * time.Second

	// refreshEvery is how often the tracker asks for a listing's refresh (NextUpdateAt), event or none.
	refreshEvery = time.Second
	// idleRefreshEvery is the same for a listing whose state holds no ladder (dark, retired, its desk silent or not
	// approved): nothing of it is quoted, so it is read less often until it is. It is no multiple of Ethereum's 12 s
	// slot, so an idle listing is not sampled at one moment of every slot, where a desk that publishes later in the
	// slot would never be seen. On BNB Chain both are several blocks: a refresh is asked for in whole seconds, and a
	// state whose block has passed asks for its next at once (NextUpdateAt).
	idleRefreshEvery = 5 * time.Second
	// stateShareWindow is how long one fetch of a front's /state answers serves the refreshes of its listings: they
	// come together, a listing each, and one fetch a url stands for all of them.
	stateShareWindow = 250 * time.Millisecond
	// defaultStateTimeout is the /state read's timeout where a front's titan.timeout is unset, and maxStateTimeout the
	// longest one a config may set. The fetch holds the front's lock, so a host that hangs holds every listing of the
	// front for as long as the timeout lets it.
	defaultStateTimeout = time.Second
	maxStateTimeout     = 10 * time.Second

	// defaultInclusionAllowance is the time a routed fill takes to land, s, where no allowance is configured
	// (Config.InclusionAllowance), and subSecondInclusionAllowance the same on a chain whose blocks are under a second
	// apart (headChain.subSecond), where a route sent lands within about a second. A shorter allowance quotes a state
	// for longer: a listing whose print or word ends a few seconds after its post stays quotable, and a fill landing
	// later than the allowance is covered by the lane's or the desk's next post (a refresh) and the route's own minimum
	// output, not by the state's window.
	defaultInclusionAllowance   = 3
	subSecondInclusionAllowance = 1
	// On a front read through /state (Front.Titan) a quote is good for its target block alone, and route finding stops
	// the chain's allowance before the block's time (builderClock.allowanceMs). A longer allowance drops more of each
	// block's quoting time, and a shorter one quotes routes that may reach the builder after it has built the block,
	// which then revert (README, Ethereum and BNB Chain).

	// scanBatch is how many listing ids the lister reads in one multicall, and defaultMaxListings how many it reads
	// from one front in one poll at most.
	scanBatch          = 64
	defaultMaxListings = 4096

	// maxLadderPoints bounds one direction's ladder, so a malformed state cannot make a quote walk far.
	maxLadderPoints = 64
	// maxPointBits bounds every sampled amount: the front takes no input or output above 2^128, and the chord's
	// products stay inside 256 bits.
	maxPointBits = 128

	// flagLive is doorView's status flag for a live listing (flags bit 0).
	flagLive = 1

	// defaultHoldMs is the hold a guarded source's lane is taken to have where its HOLD_MS cannot be read: the most a
	// stored price lane holds a replaced print.
	defaultHoldMs = 2_000
)

// headChain is a chain whose fronts are read at the head: the storage build's, where a maker's word stands in its
// desk's storage until it ends. A chain this table and builderChains both leave out is refused (Config.validate): the
// source mirrors each chain's clock, block numbers and gas, and was checked on no other.
type headChain struct {
	// subSecond: its blocks are under a second apart, so the inclusion allowance defaults to
	// subSecondInclusionAllowance
	subSecond bool
	// classGas: the storage build's class figures (gasOf) were measured for its fills. Elsewhere a listing is quoted
	// only with figures of its own (Front.ListingGas, Front.CreditListings)
	classGas bool
	// arbNumber: an Arbitrum (Nitro) chain, whose block.number is its parent chain's block, as is a multicall's
	// (Multicall3's getBlockNumber and tryBlockAndAggregate answer it). Its own number, which every read after the head
	// read is pinned to and every window sample is checked against, is ArbSys's arbBlockNumber() (arbSys)
	arbNumber bool
}

// headChains are the chains read at the head. Base: 200 ms blocks, which its front's block-count clock counts (mode 2,
// blockMs), and the class figures above. Arbitrum One: 271.7 ms a block on average over the 1,000,000 blocks to
// 530,121,667, 261.8 ms over the last 30,000 of them; Robinhood: 102.8 ms over the 1,000,000 blocks to 129,868,646
// (both read from a public node, 4 Dec 2026). On both the front's clock is the seal time, mode 0 (read on chain at
// blocks 530,120,998 and 129,867,053; PropAMMBaseFront deploys the seal clock wherever BaseTime does not answer), so
// no block number enters a clock read there, and block.number is Ethereum's: Multicall3's getBlockNumber answered
// 26,557,182 at Arbitrum's block 530,121,286 and 26,557,168 at Robinhood's 129,867,676, where ArbSys answered the block
// itself. Neither has a class figure: no listing was reserved on either front on 4 Dec 2026, so no fill was measured,
// and Base's figures are no other build's (Arbitrum One's tip cap also reads ArbRetryableTx on an untipped fill).
var headChains = map[valueobject.ChainID]headChain{
	valueobject.ChainIDBase:        {subSecond: true, classGas: true},
	valueobject.ChainIDArbitrumOne: {subSecond: true, arbNumber: true},
	valueobject.ChainIDRobinhood:   {subSecond: true, arbNumber: true},
}

// arbSys is ArbOS's ArbSys precompile, whose arbBlockNumber() answers an Arbitrum chain's own block number, a block
// override's number included.
var arbSys = common.HexToAddress("0x0000000000000000000000000000000000000064")

// defaultMinTipCapWei is each chain's tip cap floor where the config names none (Config.MinTipCapWei): a listing
// whose cap is under it reverts fills an ordinary transaction would send, at the taker's gas, so it is not quoted.
// Ethereum's is 2 gwei, from eth_feeHistory over the 7,168 blocks to 26,486,699 (one day to 24 Nov 2026, a public
// node): the 90th-percentile priority fee of a block, by gas, was 1.0 gwei at the median block, at most 2.0 gwei in
// 90% of blocks and at most 2.1 gwei in 99% (the median transaction's: 0.011 gwei at the median block). So a cap of 2
// gwei takes nine transactions in ten in nine blocks in ten, and a cap under it turns ordinary wallet tips away. BNB
// Chain's is 0.1 gwei: its base fee is 0, its validators' floor 0.05 gwei, and its tips read on 25 Nov 2026 were 0.05
// gwei at the 10th percentile, about 0.05 at the median and 0.1 at the 90th. No other chain has a default: a chain
// read at the head sets its own.
var defaultMinTipCapWei = map[valueobject.ChainID]uint64{valueobject.ChainIDEthereum: 2_000_000_000,
	valueobject.ChainIDBSC: 100_000_000}

// builderChains are the chains whose builders sell a block's placement, where a desk's update lands only in a block a
// builder built with it ahead of a fill: a front there is read through /state (Front.Titan) and filled through its
// doors. Each is read on its own block clock (builderClocks).
var builderChains = map[valueobject.ChainID]bool{valueobject.ChainIDEthereum: true, valueobject.ChainIDBSC: true}

// builderClock is how a builder chain's blocks fall in time, as its /state read follows them, and the read's own
// timings there.
type builderClock struct {
	// blockMs is the time from one block to the next, ms
	blockMs uint64
	// beacon: an answer's slot is the beacon chain's, whose second is its target block's (Ethereum). Else its target
	// block's time is no field of the answer: it is the head's milliseconds (BNB Chain's milliTimestamp, else the start
	// of the head's second) plus one block, and the block may be late, so the second after it is sampled too
	beacon bool
	// allowanceMs is the default inclusion allowance (Config.InclusionAllowanceMs): how long before its target block
	// a route quoted from a state must reach the block's builder; minAllowanceMs the least one configured
	allowanceMs, minAllowanceMs uint64
	// shareWindow is how long one /state fetch and one head probe serve the refreshes of a front's listings
	// (stateShareWindow on Ethereum), mergeWindow how long a fetch waits for the other urls after the first answer that
	// holds an account (titan.DefaultMergeWindow on Ethereum), and timeout the fetch's default timeout
	// (defaultStateTimeout on Ethereum), maxTimeout the longest one configured: on BNB Chain each is a fraction of its
	// 450 ms block, past which a state is for a block already built
	shareWindow, mergeWindow, timeout, maxTimeout time.Duration
	// classGas: the chain's builder build was measured, so a listing of a measured class is charged its class's
	// figure (gasOfBuilder). Elsewhere a listing is quoted only with figures of its own (Front.ListingGas,
	// Front.CreditListings)
	classGas bool
	// msPrecompile: the chain's millisecond precompile (BEP-706, msPrecompile) is read beside the head read, and a
	// front whose clock reads it (mode 3) is quoted only while it answers nothing, when the front reads the block's
	// second (its seal time); once it answers, the clock reads the block's own milliseconds, which no block override
	// sets, so nothing is quoted
	msPrecompile bool
	// bundleOnly: the chain's builder places a desk's update ahead of the bundles sent to it alone, so a fill sent any
	// other way lands with no update and reverts (NoWord) at the taker's gas. A front there is quoted only where its
	// config states that every route through it goes to the builder as a bundle (Front.BundleOnly)
	bundleOnly bool
}

// msPrecompile is BNB Chain's millisecond timestamp precompile (BEP-706), which a mode-3 front clock reads.
var msPrecompile = common.HexToAddress("0x0000000000000000000000000000000000000070")

// builderClocks are the builder chains' clocks. Ethereum: 12 s slots, each block at its beacon slot's second, a 1 s
// allowance and no shorter one (a whole second, as before the allowance took milliseconds). BNB Chain: 450 ms blocks
// (450.4 ms on average over the 30,000 blocks to 135,693,393, 25 Nov 2026), each header's milliseconds in its
// milliTimestamp, fills only through its builder's bundles (48 Club), an allowance of 100 ms and none under 50, and a
// /state timeout of at most one block. The 100 ms is not measured: how long before a block the builder must hold a
// route's bundle to place the desk's update ahead of it is unknown; the builder's stated 100 ms is its cut-off for a
// desk's update, not for a bundle. Where the /state answer comes later than that, the window is empty and nothing is
// quoted (the tracker logs it, warnEmptyWindow).
var builderClocks = map[valueobject.ChainID]builderClock{
	valueobject.ChainIDEthereum: {blockMs: 12_000, beacon: true, allowanceMs: 1_000, minAllowanceMs: 1_000,
		shareWindow: stateShareWindow, mergeWindow: titan.DefaultMergeWindow, timeout: defaultStateTimeout,
		maxTimeout: maxStateTimeout, classGas: true},
	valueobject.ChainIDBSC: {blockMs: 450, allowanceMs: 100, minAllowanceMs: 50, shareWindow: 100 * time.Millisecond,
		mergeWindow: 100 * time.Millisecond, timeout: 400 * time.Millisecond, maxTimeout: 450 * time.Millisecond,
		msPrecompile: true, bundleOnly: true},
}

var (
	ErrInvalidConfig = errors.New("efficient-prop: invalid config")
	ErrInvalidState  = errors.New("efficient-prop: invalid pool state")
	ErrFrontMismatch = errors.New("efficient-prop: door factory serves another front")
	ErrDoorCodehash  = errors.New("efficient-prop: door factory does not answer its door code hash")
	ErrCellCodehash  = errors.New("efficient-prop: front does not answer the desk code hash the config names")
	ErrNoBlockNumber = errors.New("efficient-prop: multicall returned no block number")
	ErrSecondFill    = errors.New("efficient-prop: direction already filled in this route, no further fill is proven")
)
