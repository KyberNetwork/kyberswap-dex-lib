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

	// poolCodeVersionCurrent is the on-chain poolCodeVersion() answered by the current pool build.
	poolCodeVersionCurrent uint32 = 5

	// gasFirstOfInput is what a fill costs more where its pool holds none of the input token before it: the pool's
	// balance of the token is then written from zero. The least difference measured, on the wstETH/WETH listing with
	// WETH in, the pool holding no WETH against the pool holding some, was 17,068 through the front; the EVM's own
	// difference between a slot set from zero and one changed is 17,100. Charged on any listing by that rule, for a
	// token whose balance is a plain storage word.
	gasFirstOfInput = 17_044

	// maxAge bounds quoting a sampled ladder, beside its word's end (Extra.ValidUntil). A listing's operator re-posts
	// its word every few seconds, so a ladder sampled longer ago prices a book that has moved.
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
	// minStateTimeout is the shortest: under it no url answers, and a figure meant in milliseconds is refused.
	minStateTimeout = time.Millisecond
	// maxStateBytes bounds a /state answer: a longer one is a failed read of its url.
	maxStateBytes = 4 << 20

	// defaultInclusionAllowance is the time a routed fill takes to land, s, where no allowance is configured
	// (Config.InclusionAllowance), and subSecondInclusionAllowance the same on a chain whose blocks are under a second
	// apart (subSecondChains), where a route sent lands within about a second. A shorter allowance quotes a state for
	// longer: a listing whose print or word ends a few seconds after its post stays quotable, and a fill landing later
	// than the allowance is covered by the lane's or the desk's next post (a refresh) and the route's own minimum
	// output, not by the state's window.
	defaultInclusionAllowance   = 3
	subSecondInclusionAllowance = 1
	// maxWordLife is the longest a front's word may stand, s (its maxTtlMs is at most 30,000): on a chain read at the
	// head an allowance of that or more quotes nothing, and is refused.
	maxWordLife = 30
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
	// flagsDark are the doorView flags under which no fill lands: bit 1, which the view sets where
	// the listing's controls refuse every fill (not version 2 of its key epoch, self-paused, or its maker's consent
	// lapsed), bit 2 frozen and bit 3 its maker's pause (PropAMMLandingCore._refused, PropAMMWords.F_DARK).
	flagsDark = 0x0e
	// consentMs is how long the controls fill after their nonce (PropAMMWords.CONSENT_MS, 14
	// days): no depth word expires, so this ends a listing nobody tends.
	consentMs = 1_209_600_000

	// defaultHoldMs is the hold a guarded source's lane is taken to have where its HOLD_MS cannot be read: the most a
	// stored price lane holds a replaced print.
	defaultHoldMs = 2_000
)

// classGasKey keys measured class gas figures on (chain, poolCodeVersion()).
type classGasKey struct {
	chainID         valueobject.ChainID
	poolCodeVersion uint32
}

// chainClassGas holds one (chain, poolCodeVersion())'s measured class gas figures: the gas a first fill adds to its
// transaction's receipt by the listing's place (on its pool's hook pair, or past it), with the base or the quote in.
// Zero is unmeasured: a class whose figure is zero is quoted only where Front.ListingGas (or Front.CreditListings)
// names the listing with figures of its own (gasOfClass). Measure each (README, Execution and gas) as the least first
// fill of the class through the adapter (executeEfficientProp) and the front's own entries on a fork holding the
// deployed front, the recipient holding the output token: the adapter call frame's gas less the refund the fill earns
// through Kyber's executor, which keeps one base unit of each token it has routed, plus dustRefundGap where the
// measuring caller held none of the input; the dearer of a PRINT and a WORD listing, since a figure under a fill's gas
// leaves its route's gas limit short. A gas limit is set from the gas before refunds, never from these (README, Gas
// limits). Each is filled from receipts of the deployed build, its release bytes on a fork holding the deployed front,
// never from a test or development build, whose code and gas differ.
type chainClassGas struct {
	hookBaseIn  int64
	hookQuoteIn int64
	pastBaseIn  int64
	pastQuoteIn int64
}

// classGasByChainVersion keys class gas figures on each chain and listing pool's on-chain poolCodeVersion() (5 on the
// current pool build) across all five production chains (Ethereum, Base, BNB Chain, Arbitrum One, Robinhood Chain).
// No class figure is published yet until standalone whole-transaction executor measurements exist on each deployed
// front; every chain and class remains 0 and fails closed (gasOfClass returns ok=false), so listings quote only where
// Front.ListingGas (for non-credit listings) or Front.CreditListings (for credit-mode listings) names them explicitly.
// Any chain or poolCodeVersion() absent from this map, or any build-kind mismatch, also fails closed.
var classGasByChainVersion = map[classGasKey]chainClassGas{
	{chainID: valueobject.ChainIDEthereum, poolCodeVersion: poolCodeVersionCurrent}: {
		hookBaseIn:  0, // MEASURE: builder build (Ethereum), the pool's hook pair, the base in
		hookQuoteIn: 0, // MEASURE: builder build (Ethereum), the pool's hook pair, the quote in
		pastBaseIn:  0, // MEASURE: builder build (Ethereum), past the hook pair, the base in
		pastQuoteIn: 0, // MEASURE: builder build (Ethereum), past the hook pair, the quote in
	},
	{chainID: valueobject.ChainIDBase, poolCodeVersion: poolCodeVersionCurrent}: {
		hookBaseIn:  0, // MEASURE: storage build (Base), the pool's hook pair, the base in
		hookQuoteIn: 0, // MEASURE: storage build (Base), the pool's hook pair, the quote in
		pastBaseIn:  0, // MEASURE: storage build (Base), past the hook pair, the base in
		pastQuoteIn: 0, // MEASURE: storage build (Base), past the hook pair, the quote in
	},
	{chainID: valueobject.ChainIDBSC, poolCodeVersion: poolCodeVersionCurrent}: {
		hookBaseIn:  0, // MEASURE: builder build (BNB Chain), the pool's hook pair, the base in
		hookQuoteIn: 0, // MEASURE: builder build (BNB Chain), the pool's hook pair, the quote in
		pastBaseIn:  0, // MEASURE: builder build (BNB Chain), past the hook pair, the base in
		pastQuoteIn: 0, // MEASURE: builder build (BNB Chain), past the hook pair, the quote in
	},
	{chainID: valueobject.ChainIDArbitrumOne, poolCodeVersion: poolCodeVersionCurrent}: {
		hookBaseIn:  0, // MEASURE: storage build (Arbitrum One), the pool's hook pair, the base in
		hookQuoteIn: 0, // MEASURE: storage build (Arbitrum One), the pool's hook pair, the quote in
		pastBaseIn:  0, // MEASURE: storage build (Arbitrum One), past the hook pair, the base in
		pastQuoteIn: 0, // MEASURE: storage build (Arbitrum One), past the hook pair, the quote in
	},
	{chainID: valueobject.ChainIDRobinhood, poolCodeVersion: poolCodeVersionCurrent}: {
		hookBaseIn:  0, // MEASURE: storage build (Robinhood Chain), the pool's hook pair, the base in
		hookQuoteIn: 0, // MEASURE: storage build (Robinhood Chain), the pool's hook pair, the quote in
		pastBaseIn:  0, // MEASURE: storage build (Robinhood Chain), past the hook pair, the base in
		pastQuoteIn: 0, // MEASURE: storage build (Robinhood Chain), past the hook pair, the quote in
	},
}

// gasFeeDoor is the single default for the extra gas of a fee-door route (PropAMMFeeDoor + adapter forwarding
// transfer) over the front route: NOT YET MEASURED on the deployed build (0 = unmeasured; resolved through
// resolveFeeDoorGas, where an explicit Front.FeeDoorGas overrides it while zero).
var gasFeeDoor int64 = 0 // MEASURE: extra gas of a fee-door route (PropAMMFeeDoor + adapter forwarding transfer) over the front route

// subSecondChains are the chains whose blocks are under a second apart, where the whole-second inclusion allowance
// defaults to subSecondInclusionAllowance (Base 200 ms, BNB Chain 450 ms, Arbitrum One and Robinhood Chain sub-second
// blocks (varies with activity, whole-second timestamp); BNB Chain is a builder chain and uses
// builderClock.allowanceMs on /state refreshes).
var subSecondChains = map[valueobject.ChainID]bool{
	valueobject.ChainIDBase:        true,
	valueobject.ChainIDBSC:         true,
	valueobject.ChainIDArbitrumOne: true,
	valueobject.ChainIDRobinhood:   true,
}

// arbitrumChains are the chains on Arbitrum's stack, where a contract reads the parent chain's block as block.number:
// Multicall3 answers that one, and the chain's own, by which a node names blocks, is ArbSys's to answer.
var arbitrumChains = map[valueobject.ChainID]bool{
	valueobject.ChainIDArbitrumOne: true,
	valueobject.ChainIDRobinhood:   true,
}

// arbSys is Arbitrum's system precompile.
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
	// block's time is no field of the answer: it is the head's milliseconds (BNB Chain's 0x70 reading, else its
	// milliTimestamp, else the start of the head's second) plus one block, and the block may be late, so the second
	// after it is sampled too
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
	// msPrecompile: the chain's millisecond precompile (BEP-706, msPrecompile) is read at the head and in each
	// overridden block, with the sample's sub-second remainder (0..999) placed through the eth_call block override's
	// prevRandao; a mode-3 front is quoted both when 0x70 answers that exact millisecond and before BEP-706 when 0x70
	// answers nothing (falling back to the block's second), and refused if the node ignores prevRandao or disagrees
	// with milliTimestamp at the head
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
// milliTimestamp, fills only through its block builder's bundles, an allowance of 100 ms and none under 50, and a
// /state timeout of at most one block. The 100 ms is not measured: how long before a block the builder must hold a
// route's bundle to place the desk's update ahead of it is unknown; the builder's stated 100 ms is its cut-off for a
// desk's update, not for a bundle. Where the /state answer comes later than that, the window is empty and nothing is
// quoted (the tracker logs it, warnEmptyWindow).
var builderClocks = map[valueobject.ChainID]builderClock{
	valueobject.ChainIDEthereum: {blockMs: 12_000, beacon: true, allowanceMs: 1_000, minAllowanceMs: 1_000,
		shareWindow: stateShareWindow, mergeWindow: titan.DefaultMergeWindow, timeout: defaultStateTimeout,
		maxTimeout: maxStateTimeout},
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
	// ErrGeneration: the front is not of the generation or build kind this source reads. Its desk code hash is not one
	// of builderCellHashes/storageCellHashes for its chain, or its doorView answered other than 25 words naming a
	// listing's step base.
	ErrGeneration = errors.New("efficient-prop: front is not of the generation this source reads")
)
