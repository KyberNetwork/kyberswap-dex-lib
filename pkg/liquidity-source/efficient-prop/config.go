package efficientprop

import (
	"cmp"
	"fmt"
	"math"
	neturl "net/url"
	"slices"
	"strings"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/titan"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/valueobject"
)

// Config names the PropAMM fronts listed on one chain. Each front holds any number of listings, and each listing is
// reached through its own door, which the front's door factory creates at the CREATE2 address of the listing id.
// Nothing here is a default: every address comes from the consumer's per-dex properties.
type Config struct {
	DexID   string              `json:"dexID"`
	ChainID valueobject.ChainID `json:"chainID"`

	// Club48 is the key sent to 48club's stream (a front's stateMethod pamm_subscribe): without it the builder pushes
	// only some of the venues.
	Club48 struct {
		APIKey string `json:"apiKey,omitempty"`
	} `json:"club48"`

	// Fronts are the fronts listed, each with its listing-door factory.
	Fronts []Front `json:"fronts"`

	// ApprovedDesks are the desk contracts whose listings are listed and quoted, the maker gate. A listing's maker is
	// its desk, and anyone may open a desk and a listing on a front, so a listing is quoted only where its desk's
	// contract (the front's deskCellOf of its doorView's desk) is named here. EMPTY BY DEFAULT, AND EMPTY MEANS NOTHING
	// IS LISTED OR QUOTED (unless ApprovedDesksURL's list names a desk).
	ApprovedDesks []string `json:"approvedDesks,omitempty"`
	// ApprovedDesksURL, where set, is an https url answering the approved desks of this chain as
	// {"chainId":1,"updatedAt":<unix s>,"desks":["0x…"]}. Its list is fetched every 15 s at most and rules while its
	// last fetch taken is at most ApprovedDesksMaxAge old, so a desk it drops is quoted no more within one fetch. Once
	// it is older, ApprovedDesks rules, less the desks that list had left out: a failing url never brings a desk in.
	ApprovedDesksURL string `json:"approvedDesksURL,omitempty"`
	// ApprovedDesksMaxAge is how long a fetched list rules, seconds, 30 to 86,400; zero: 600.
	ApprovedDesksMaxAge uint64 `json:"approvedDesksMaxAge,omitempty"`

	// MinTipCapWei is the least nonzero taker tip cap, wei per gas above the base fee, of a listing listed and quoted:
	// a fill sent at a higher tip than its listing's cap reverts, and nothing here sees the taker's tip. A listing whose
	// cap is 0 passes (on a storage build it fills nothing, and quotes no size; on any other it has no cap). Zero: the
	// chain's default (defaultMinTipCapWei: 2 gwei on Ethereum, 0.1 gwei on BNB Chain, none on any other chain); 1
	// lists every listing.
	MinTipCapWei uint64 `json:"minTipCapWei,omitempty"`

	// InclusionAllowance is the time a routed fill takes to land, seconds: route finding quotes a listing only where a
	// fill landing that much later still finds its word standing. Under 30, the longest a word stands. Zero: 1 s on a
	// chain read at the head whose blocks are under a second apart (Base, Arbitrum One, Robinhood Chain), 3 s on any
	// other (README, Config); on a front read through /state (Front.Titan), the chain's allowance before its target
	// block's time (InclusionAllowanceMs). Refused on BNB Chain, whose block is under a second.
	InclusionAllowance uint64 `json:"inclusionAllowance,omitempty"`
	// InclusionAllowanceMs is the same on a builder chain in milliseconds, which it takes in place of
	// InclusionAllowance: how long before a state's target block a route quoted from it must reach the block's
	// builder. Zero: InclusionAllowance where that is set, else the chain's (1,000 on Ethereum, 100 on BNB Chain). It
	// must be under the chain's block time, or no state is ever quoted, and at least the chain's least (1,000 on
	// Ethereum, 50 on BNB Chain); set on any other chain, it is refused.
	InclusionAllowanceMs uint64 `json:"inclusionAllowanceMs,omitempty"`
}

// Front is one PropAMM front (its proxy) and the factory of its listing doors. The config names no door code hash: the
// source reads DOOR_CODEHASH() from the deployed factory, and derives no door from anything else. It names the front's
// CellCodehash, its CELL_CODEHASH() fixed when the front is created: the front must answer it, else it is refused, and
// the desk contracts are the CREATE2 children of the front under it. On a builder chain (Ethereum, BNB Chain) it is one
// of builderCellHashes, whose slots this source reads; on any other it is the deployment's own, of a build whose
// contracts this source was checked against, as Implementations are.
type Front struct {
	Address      string `json:"address"`
	DoorFactory  string `json:"doorFactory"`
	CellCodehash string `json:"cellCodehash"`
	// Layout names the layout of the front's quote contract, the one this source reads. Required on a builder chain
	// (Ethereum, BNB Chain), where the only layout is LayoutBuilder: a front with another value, or none, is refused at
	// load. Unset on any other chain.
	Layout string `json:"layout"`
	// ApprovedSources are the price sources a listing of this front may read and still be quoted: a PRINT or SESSION
	// listing is quoted only where every source it is bound to is one of them (a tied listing is never quoted). A
	// source is any contract anyone registers with the front, and its code runs in the quote and in the fill; approve
	// one only by the README's rule (How to approve a source). None by default: then only the listings that read no
	// source (WORD and NONE) are quoted, until an operator of this integration names the protocol's own sources (a
	// storage build's stored price lanes, each the address in its entry).
	ApprovedSources []string `json:"approvedSources,omitempty"`
	// ApprovedHooks are the safety hook contracts this integration was checked against, each with the most gas it adds
	// to a fill. A pool that names safety hooks is quoted only where every one is here, its listings charged the hooks'
	// gas beside their class's (hookGas). A compliance hook a swap asks refuses a pool whatever is named here. None by
	// default.
	ApprovedHooks map[string]int64 `json:"approvedHooks,omitempty"`
	// PoolCodeVersions are the pool versions (poolCodeVersion()) read as version 5 is, beside it: name one only where
	// its pool build keeps the views this source reads (poolHooks, lenderKinds) and the swap interface. None by default:
	// a pool of a version past 5 is then not quoted.
	PoolCodeVersions []uint32 `json:"poolCodeVersions,omitempty"`
	// Implementations are the front implementations its proxy may run while its listings are quoted, each read from
	// the proxy's ERC-1967 slot at the refresh block. The source reads the front's storage by its layout (a listing's
	// controls, sources and session words, the source entries) and mirrors its clock rule and the way its prices age,
	// so a front upgraded to an implementation not listed is quoted no more until an operator of this integration lists
	// it. Required: at least one, with no default.
	Implementations []string `json:"implementations"`
	// BaseTime is the chain's millisecond-time contract, whose timestampMs() the front's block-count clock (clock mode
	// 2) reads in a block its anchor does not place in that block's own second (the front's own constant, on Base the
	// OP Stack predeploy 0x4200000000000000000000000000000000000030). The refresh reads it beside the front's clock and
	// sets its stored sub-second by a state override to place a sample. Required where the front's clock is the
	// block-count mode: such a front's refresh fails while it is unset. A front on another clock does not read it.
	BaseTime string `json:"baseTime,omitempty"`
	// Titan is the /state read of a front on a builder chain (Ethereum, BNB Chain), where a maker's update lands only in
	// a block a builder built with it ahead of a fill, so the chain's head never holds a quotable word: the urls answering
	// titan_getPammStateOverrides (the api's /v1/<chain>/state and the builders' data hosts), in the order a listing's
	// answer is chosen by (of the head's next block's, the first holding its entries), and the read's timeout. Every
	// refresh samples the door under the overrides and the target block of that answer. Required on a builder chain,
	// refused on any other.
	Titan *titan.Config `json:"titan,omitempty"`
	// StateMethod is the JSON-RPC method Titan's urls are asked: "" or titan_getPammStateOverrides (the default), or
	// titan_getPammVenues, the method Titan's takers docs list. The answer's shape is read whichever method asked
	// (parseAnswers), so a url that answers the other shape is still read. pamm_subscribe (BNB Chain): the urls are
	// 48club's websocket, which only pushes (package club48). Read on a builder chain only.
	StateMethod string `json:"stateMethod,omitempty"`
	// CreditListings are listings with a credit mode charged their own measured gas in place of their pool's lenders'
	// (CreditGas). A listing with a credit mode fills inside its pool's custody where that fills it whole, and through
	// its pool's own swap past it (its credit route, which may borrow), so its fill's output and gas depend on the size.
	// Its ladder marks each size the front routes (README, Credit-mode listings). On every chain: on a front read at the
	// head (Base, Arbitrum One, Robinhood Chain) each size's class is asked of the front's plan at every moment the
	// window samples, as on a builder chain in its blocks. None by default.
	CreditListings []CreditListing `json:"creditListings,omitempty"`
	// CreditGas are the front's credit figures by lender where creditGasByChain has none (lenderGas), one entry a pool
	// version and kind of lender. None by default.
	CreditGas []CreditGas `json:"creditGas,omitempty"`
	// ListingGas are listings charged their own measured gas in place of their class's figure (README, Execution and
	// gas). A listing with no credit mode is quoted only where it is named here or its class has a figure, in the
	// built-in table (version 5's hook pair on Ethereum alone) or in ClassGas. A listing with a credit mode takes its
	// figures from CreditListings, never from here. None by default.
	ListingGas []ListingGas `json:"listingGas,omitempty"`
	// ClassGas are the front's class figures where classGasByChainVersion has none (classGas), one entry a pool
	// version. None by default.
	ClassGas []ClassGas `json:"classGas,omitempty"`
	// FeeDoorFactory, where set, is the PropAMMFeeDoors factory serving this front: empty until the factory is
	// deployed, when every listing routes directly to the front. When set, each listing's fee door is derived locally
	// from CREATE2, checked for deployed code and matching immutables by the tracker, and carried in Extra.
	FeeDoorFactory string `json:"feeDoorFactory,omitempty"`
	// FeeDoorGas is an optional per-front override for the extra gas of a fee-door route over the front route (the fee
	// door plus the adapter's forwarding transfer), added to Gas and to any non-zero GasLimit. When zero, the measured
	// class constant gasFeeDoor applies (required positive when FeeDoorFactory is set and gasFeeDoor is unmeasured).
	FeeDoorGas int64 `json:"feeDoorGas,omitempty"`
}

// ListingGas is one listing's own gas, with its base token in and with its quote token in: each the least first fill
// of that input seen on the listing through the adapter, the adapter call frame's
// gas less the refund the fill earns, as every figure of this source is stated (README, Execution and gas).
type ListingGas struct {
	Listing uint32 `json:"listing"`
	BaseIn  int64  `json:"baseIn"`
	QuoteIn int64  `json:"quoteIn"`
}

// listingGas is the front's configured gas of listing, nil where it names none.
func (f Front) listingGas(listing uint32) *ListingGas {
	for i := range f.ListingGas {
		if f.ListingGas[i].Listing == listing {
			return &f.ListingGas[i]
		}
	}
	return nil
}

// ClassGas is the gas of a front's listings on pools of one version the front reads, by the pair's place (on its pool's
// hook pair, or past it) and the input: the figures of chainClassGas, measured the same way. Zero is unmeasured.
type ClassGas struct {
	PoolCodeVersion uint32 `json:"poolCodeVersion"`
	HookBaseIn      int64  `json:"hookBaseIn"`
	HookQuoteIn     int64  `json:"hookQuoteIn"`
	PastBaseIn      int64  `json:"pastBaseIn"`
	PastQuoteIn     int64  `json:"pastQuoteIn"`
}

// classGas is a class's gas on the front, with the base in and with the quote in: each the built-in figure
// (gasOfClass), or where that is unmeasured ClassGas's. ok only where both inputs have one.
func (f Front) classGas(chainID valueobject.ChainID, version uint32, past bool) (gas [2]int64, ok bool) {
	gas[0], gas[1], _ = gasOfClass(chainID, version, f.builder(), past)
	for _, g := range f.ClassGas {
		if g.PoolCodeVersion != version {
			continue
		}
		named := [2]int64{g.HookBaseIn, g.HookQuoteIn}
		if past {
			named = [2]int64{g.PastBaseIn, g.PastQuoteIn}
		}
		gas = [2]int64{cmp.Or(gas[0], named[0]), cmp.Or(gas[1], named[1])}
	}
	return gas, gas[0] > 0 && gas[1] > 0
}

// CreditGas is the gas of a listing with a credit mode on pools of one version that borrow from one kind of lender: the
// kind is the pool's own number for it (venueInfo's kind; 0 is Morpho Blue, so it is named always). Custody is the least
// first fill the pool pays from its own tokens, Route the least one through the lender (a borrow or a repayment, either
// token in), each measured as every figure of this source (README, Execution and gas), on the pool's hook pair, with no
// safety hook. RouteLimit is the least gas limit that lets the lender's dearest route fill through, with its margin.
type CreditGas struct {
	PoolCodeVersion uint32 `json:"poolCodeVersion"`
	Lender          *uint8 `json:"lender"`
	Custody         int64  `json:"custody"`
	Route           int64  `json:"route"`
	RouteLimit      int64  `json:"routeLimit"`
}

// lenderGas is the figures of a listing with a credit mode on a pool of version whose lenders for the pair are of kinds
// (lenderKinds): each kind's from the built-in rows (creditGasByChain), or where those have none from CreditGas, the
// pool's approved hooks' gas (hookGas) on top. The front's plan does not say which lender a route draws on, so a route
// is charged the least of theirs and carries the most of their limits. The custody's is the least of the version's rows,
// whatever the lenders. The route's are 0, its sizes not quoted, where no lender is known or one has no row. nil where
// the version has no row at all.
func (f Front) lenderGas(chainID valueobject.ChainID, version uint32, kinds []uint8, hookGas int64) *CreditListing {
	rows, custody := make(map[uint8]CreditGas), int64(math.MaxInt64)
	for _, r := range slices.Concat(creditGasByChain[chainID], f.CreditGas) {
		if _, held := rows[*r.Lender]; r.PoolCodeVersion == version && !held {
			rows[*r.Lender], custody = r, min(custody, r.Custody)
		}
	}
	if len(rows) == 0 {
		return nil
	}
	gas := &CreditListing{CustodyBaseIn: custody + hookGas, CustodyQuoteIn: custody + hookGas}
	route, limit := int64(math.MaxInt64), int64(0)
	for _, kind := range kinds {
		r, measured := rows[kind]
		if !measured {
			return gas
		}
		route, limit = min(route, r.Route), max(limit, r.RouteLimit)
	}
	if len(kinds) > 0 {
		gas.RouteBaseIn, gas.RouteQuoteIn = route+hookGas, route+hookGas
		gas.RouteLimitBaseIn, gas.RouteLimitQuoteIn = limit+hookGas, limit+hookGas
	}
	return gas
}

// CreditListing is a listing with a credit mode its front quotes, and its fills' gas: each the least first fill of its
// class and input seen on the listing's own pool through the adapter, the adapter call frame's gas less the refund the
// fill earns, as every figure of this source (README, Execution and gas). A custody fill is one the front fills inside
// the pool's custody; a route fill one the front sends to the pool's own swap. The entry the adapter fills through is
// the front's to say (payPoolOf), so where Implementations names more than one build, measure on each and take the
// dearer. Base in and quote in are the pair's base and quote token as the input. A route figure of 0 says that side's
// route was never measured on the pool: its routed sizes are then not quoted, and its sizes inside the custody are (a
// pool whose credit mode routes one side alone, or whose route no fill has taken yet). The custody figures are
// required. A route figure is the gas a route is charged, so it is the least route fill of its side: where the pair may
// borrow at more than one lending venue, the cheaper venue's. The front's plan tells a route from a custody fill and
// nothing of the venue the pool will draw at, so this source cannot charge each venue its own. A route's gas limit is
// another matter, and must cover the dearest: RouteLimitBaseIn and RouteLimitQuoteIn, where set, are the least gas
// limit that let the dearest route fill of the side through (the dearer venue's, with its margin), which a routed quote
// carries beside its gas (SwapInfo.GasLimit). Each is 0 (none stated) or at least its side's route figure.
type CreditListing struct {
	Listing           uint32 `json:"listing"`
	CustodyBaseIn     int64  `json:"custodyBaseIn"`
	CustodyQuoteIn    int64  `json:"custodyQuoteIn"`
	RouteBaseIn       int64  `json:"routeBaseIn"`
	RouteQuoteIn      int64  `json:"routeQuoteIn"`
	RouteLimitBaseIn  int64  `json:"routeLimitBaseIn,omitempty"`
	RouteLimitQuoteIn int64  `json:"routeLimitQuoteIn,omitempty"`
}

// maxCreditGas bounds a configured gas figure, a credit listing's, a lender's, a listing's own, a class's, a safety
// hook's or the fee door's: the dearest route fill measured, through Venus on BNB Chain, is about 2,300,000 before
// refunds, and a figure far past that is a typo.
const maxCreditGas = 3_000_000

// maxCreditGasLimit bounds a configured route gas limit: a limit runs above the gas it covers.
const maxCreditGasLimit = 2 * maxCreditGas

// creditListing is the front's configured credit listing of id listing, nil where it names none.
func (f Front) creditListing(listing uint32) *CreditListing {
	for i := range f.CreditListings {
		if f.CreditListings[i].Listing == listing {
			return &f.CreditListings[i]
		}
	}
	return nil
}

// builder is whether the chain is read through /state: a builder chain's fronts keep their quote contract by the
// per-desk rule, which needs their layout and desk code hash.
func (c *Config) builder() bool { return builderChains[c.ChainID] }

// builder is whether the front is read through /state, as a front on a builder chain is.
func (f Front) builder() bool {
	return f.Titan != nil
}

// approves is whether src is one of the front's approved price sources.
func (f Front) approves(src common.Address) bool {
	if src == (common.Address{}) {
		return false
	}
	for _, a := range f.ApprovedSources {
		if common.HexToAddress(a) == src {
			return true
		}
	}
	return false
}

// hookGas is the most gas the safety hooks a pool names add to a fill together, and ok whether the front approves every
// one of them. A pool names a hook once.
func (f Front) hookGas(hooks []common.Address) (gas int64, ok bool) {
	for _, hook := range hooks {
		g, approved := f.ApprovedHooks[hexutil.Encode(hook[:])]
		if !approved {
			return 0, false
		}
		gas += g
	}
	return gas, true
}

// versions are the pool versions read as version 5 is: 5, and those the front names beside it.
func (f Front) versions() []uint32 {
	return append([]uint32{poolVersionHooks}, f.PoolCodeVersions...)
}

// implements is whether impl is one of the front's listed implementations.
func (f Front) implements(impl common.Address) bool {
	if impl == (common.Address{}) {
		return false
	}
	for _, a := range f.Implementations {
		if common.HexToAddress(a) == impl {
			return true
		}
	}
	return false
}

// LayoutBuilder is the quote contract layout of the builder code, a desk contract with a pair slot for each listing
// (Ethereum and BNB Chain run the same desk code): the only layout this source reads.
const LayoutBuilder = "builder"

// setAddress holds a configured address as the chain's own are written, lowercase and with its 0x, and is false, s as
// it was, where it is none or the zero address.
func setAddress(s *string) bool {
	a := common.HexToAddress(*s)
	if !common.IsHexAddress(*s) || a == (common.Address{}) {
		return false
	}
	*s = hexutil.Encode(a[:])
	return true
}

// validate checks that the chain and every address are set and well formed, and holds the addresses in one form
// (setAddress).
func (c *Config) validate() error {
	if c.ChainID == 0 {
		return fmt.Errorf("%w: chainID is not set", ErrInvalidConfig)
	}
	if clk, ok := builderClocks[c.ChainID]; ok {
		if c.InclusionAllowance != 0 && c.InclusionAllowanceMs != 0 {
			return fmt.Errorf("%w: inclusionAllowance and inclusionAllowanceMs are both set", ErrInvalidConfig)
		}
		if a := c.builderAllowanceMs(); a >= clk.blockMs {
			return fmt.Errorf("%w: an inclusion allowance of %d ms is not under chain %d's %d ms block: no state "+
				"would ever be quoted", ErrInvalidConfig, a, c.ChainID, clk.blockMs)
		} else if a < clk.minAllowanceMs {
			return fmt.Errorf("%w: an inclusion allowance of %d ms is under chain %d's least, %d ms",
				ErrInvalidConfig, a, c.ChainID, clk.minAllowanceMs)
		}
	} else if c.InclusionAllowanceMs != 0 {
		return fmt.Errorf("%w: inclusionAllowanceMs on chain %d, which is read at the head: inclusionAllowance "+
			"applies", ErrInvalidConfig, c.ChainID)
	} else if c.InclusionAllowance >= maxWordLife {
		return fmt.Errorf("%w: an inclusion allowance of %d s, want under %d: no word stands longer, so none would "+
			"ever be quoted", ErrInvalidConfig, c.InclusionAllowance, maxWordLife)
	}
	if len(c.Fronts) == 0 {
		return fmt.Errorf("%w: no fronts", ErrInvalidConfig)
	}
	for k := range c.ApprovedDesks {
		if !setAddress(&c.ApprovedDesks[k]) {
			return fmt.Errorf("%w: approvedDesks[%d]=%q", ErrInvalidConfig, k, c.ApprovedDesks[k])
		}
	}
	if a, least, most := c.ApprovedDesksMaxAge, uint64(minDeskListMaxAge/time.Second),
		uint64(maxDeskListMaxAge/time.Second); a != 0 && (a < least || a > most) {
		return fmt.Errorf("%w: approvedDesksMaxAge=%d, want 0 or %d to %d seconds", ErrInvalidConfig, a, least, most)
	}
	if c.ApprovedDesksURL != "" {
		if u, err := neturl.Parse(c.ApprovedDesksURL); err != nil || u.Scheme != "https" || u.Host == "" {
			return fmt.Errorf("%w: approvedDesksURL is not an https url", ErrInvalidConfig)
		}
	}
	seen := make(map[string]struct{}, len(c.Fronts))
	for i := range c.Fronts {
		f := &c.Fronts[i]
		for name, addr := range map[string]*string{"address": &f.Address, "doorFactory": &f.DoorFactory} {
			if !setAddress(addr) {
				return fmt.Errorf("%w: fronts[%d].%s=%q", ErrInvalidConfig, i, name, *addr)
			}
		}
		if builderChains[c.ChainID] {
			// the next-block path reads a desk contract by the per-desk rule: its layout is named
			if f.Layout != LayoutBuilder {
				return fmt.Errorf("%w: fronts[%d].layout=%q, want %q: no other quote contract layout is read",
					ErrInvalidConfig, i, f.Layout, LayoutBuilder)
			}
		} else if f.Layout != "" {
			return fmt.Errorf("%w: fronts[%d].layout=%q is set on chain %d, which is read at the head: no quote "+
				"contract is read there", ErrInvalidConfig, i, f.Layout, c.ChainID)
		}
		h, err := hexutil.Decode(f.CellCodehash)
		if cell := common.BytesToHash(h); err != nil || len(h) != common.HashLength || cell == (common.Hash{}) ||
			builderCellHashes[cell] != builderChains[c.ChainID] {
			return fmt.Errorf("%w: fronts[%d].cellCodehash=%q", ErrInvalidConfig, i, f.CellCodehash)
		}
		f.CellCodehash = strings.ToLower(f.CellCodehash)
		for k := range f.ApprovedSources {
			if !setAddress(&f.ApprovedSources[k]) {
				return fmt.Errorf("%w: fronts[%d].approvedSources[%d]=%q", ErrInvalidConfig, i, k, f.ApprovedSources[k])
			}
		}
		hooks := make(map[string]int64, len(f.ApprovedHooks))
		for name, gas := range f.ApprovedHooks {
			hook := name
			if ok := setAddress(&hook); !ok || hooks[hook] != 0 || gas <= 0 || gas > maxCreditGas {
				return fmt.Errorf("%w: fronts[%d].approvedHooks[%q]=%d, want an address named once and a measured "+
					"figure in (0, %d]", ErrInvalidConfig, i, name, gas, maxCreditGas)
			}
			hooks[hook] = gas
		}
		f.ApprovedHooks = hooks
		for k, ver := range f.PoolCodeVersions {
			if ver <= poolVersionNoHooks || ver == poolVersionHooks || slices.Contains(f.PoolCodeVersions[:k], ver) {
				return fmt.Errorf("%w: fronts[%d].poolCodeVersions[%d]=%d: 0, a version read already, or one named twice",
					ErrInvalidConfig, i, k, ver)
			}
		}
		if len(f.Implementations) == 0 {
			return fmt.Errorf("%w: fronts[%d].implementations is empty", ErrInvalidConfig, i)
		}
		for k := range f.Implementations {
			if !setAddress(&f.Implementations[k]) {
				return fmt.Errorf("%w: fronts[%d].implementations[%d]=%q", ErrInvalidConfig, i, k, f.Implementations[k])
			}
		}
		if f.BaseTime != "" && !setAddress(&f.BaseTime) {
			return fmt.Errorf("%w: fronts[%d].baseTime=%q", ErrInvalidConfig, i, f.BaseTime)
		}
		if err := validateFeeDoorConfig(i, f); err != nil {
			return err
		}
		if err := c.validateBuilder(i); err != nil {
			return err
		}
		if _, ok := seen[f.Address]; ok {
			return fmt.Errorf("%w: front %s listed twice", ErrInvalidConfig, f.Address)
		}
		seen[f.Address] = struct{}{}
	}
	return nil
}

// validateBuilder checks front i's /state read against its chain: on a builder chain a titan block with at least one
// url (the fill's Swapped, which a builder matches to place the desk's update, is the quote contract's); on any other
// chain none, since no builder there places a desk's update. On every chain, the front's listing gas, each a listing
// id named once and by no credit listing, both figures measured, its class gas, each a version the front reads named
// once with a figure measured, its credit gas, each such a version and a lender named once with every figure measured,
// and its credit listings, each named once with both custody figures measured.
func (c *Config) validateBuilder(i int) error {
	f := &c.Fronts[i]
	named := make(map[uint32]bool, len(f.ListingGas))
	for k, g := range f.ListingGas {
		if g.Listing == 0 || g.Listing >= 1<<24 || named[g.Listing] || f.creditListing(g.Listing) != nil {
			return fmt.Errorf("%w: fronts[%d].listingGas[%d].listing=%d: not a listing id, named twice, or a credit "+
				"listing, whose figures are its creditListings entry's", ErrInvalidConfig, i, k, g.Listing)
		}
		named[g.Listing] = true
		for name, v := range map[string]int64{"baseIn": g.BaseIn, "quoteIn": g.QuoteIn} {
			if v <= 0 || v > maxCreditGas {
				return fmt.Errorf("%w: fronts[%d].listingGas[%d].%s=%d, want a measured figure in (0, %d]",
					ErrInvalidConfig, i, k, name, v, maxCreditGas)
			}
		}
	}
	for k, g := range f.ClassGas {
		if !slices.Contains(f.versions(), g.PoolCodeVersion) || slices.ContainsFunc(f.ClassGas[:k],
			func(o ClassGas) bool { return o.PoolCodeVersion == g.PoolCodeVersion }) {
			return fmt.Errorf("%w: fronts[%d].classGas[%d].poolCodeVersion=%d: not a version the front reads, or "+
				"named twice", ErrInvalidConfig, i, k, g.PoolCodeVersion)
		}
		figures := []int64{g.HookBaseIn, g.HookQuoteIn, g.PastBaseIn, g.PastQuoteIn}
		if most := slices.Max(figures); slices.Min(figures) < 0 || most == 0 || most > maxCreditGas {
			return fmt.Errorf("%w: fronts[%d].classGas[%d]=%v, want measured figures in (0, %d], or 0 for one never "+
				"measured", ErrInvalidConfig, i, k, figures, maxCreditGas)
		}
	}
	for k, g := range f.CreditGas {
		if g.Lender == nil || !slices.Contains(f.versions(), g.PoolCodeVersion) || slices.ContainsFunc(f.CreditGas[:k],
			func(o CreditGas) bool { return o.PoolCodeVersion == g.PoolCodeVersion && *o.Lender == *g.Lender }) {
			return fmt.Errorf("%w: fronts[%d].creditGas[%d]: poolCodeVersion=%d is not a version the front reads, or it "+
				"names no lender, or one named twice", ErrInvalidConfig, i, k, g.PoolCodeVersion)
		}
		if min(g.Custody, g.Route) <= 0 || max(g.Custody, g.Route) > maxCreditGas || g.RouteLimit < g.Route ||
			g.RouteLimit > maxCreditGasLimit {
			return fmt.Errorf("%w: fronts[%d].creditGas[%d]: custody=%d, route=%d and routeLimit=%d, want measured "+
				"figures in (0, %d] and a limit from the route to %d", ErrInvalidConfig, i, k, g.Custody, g.Route,
				g.RouteLimit, maxCreditGas, maxCreditGasLimit)
		}
	}
	seen := make(map[uint32]bool, len(f.CreditListings))
	for k, cl := range f.CreditListings {
		if cl.Listing == 0 || cl.Listing >= 1<<24 || seen[cl.Listing] {
			return fmt.Errorf("%w: fronts[%d].creditListings[%d].listing=%d: not a listing id, or named twice",
				ErrInvalidConfig, i, k, cl.Listing)
		}
		seen[cl.Listing] = true
		for name, g := range map[string]int64{"custodyBaseIn": cl.CustodyBaseIn, "custodyQuoteIn": cl.CustodyQuoteIn} {
			if g <= 0 || g > maxCreditGas {
				return fmt.Errorf("%w: fronts[%d].creditListings[%d].%s=%d, want a measured figure in (0, %d]",
					ErrInvalidConfig, i, k, name, g, maxCreditGas)
			}
		}
		// a route figure of 0 is a side whose route was never measured: its routed sizes are not quoted
		for name, g := range map[string]int64{"routeBaseIn": cl.RouteBaseIn, "routeQuoteIn": cl.RouteQuoteIn} {
			if g < 0 || g > maxCreditGas {
				return fmt.Errorf("%w: fronts[%d].creditListings[%d].%s=%d, want a measured figure in (0, %d], or 0 "+
					"for a route never measured", ErrInvalidConfig, i, k, name, g, maxCreditGas)
			}
		}
		// a route's gas limit covers its dearest fill: never under the side's charged figure, none without one
		for name, g := range map[string][2]int64{"routeLimitBaseIn": {cl.RouteLimitBaseIn, cl.RouteBaseIn},
			"routeLimitQuoteIn": {cl.RouteLimitQuoteIn, cl.RouteQuoteIn}} {
			if g[0] != 0 && (g[1] == 0 || g[0] < g[1] || g[0] > maxCreditGasLimit) {
				return fmt.Errorf("%w: fronts[%d].creditListings[%d].%s=%d, want 0 or a limit in [its route figure %d, "+
					"%d] on a side with a route figure", ErrInvalidConfig, i, k, name, g[0], g[1], maxCreditGasLimit)
			}
		}
	}
	clk := c.clock()
	if !builderChains[c.ChainID] {
		if f.Titan != nil {
			return fmt.Errorf("%w: fronts[%d].titan on chain %d, which no builder orders", ErrInvalidConfig, i,
				c.ChainID)
		}
		return nil
	}
	if f.StateMethod != "" && f.StateMethod != stateMethod && f.StateMethod != methodVenues &&
		(f.StateMethod != methodStream || !clk.stream) {
		return fmt.Errorf("%w: fronts[%d].stateMethod=%q on chain %d, want %q, %q or, on BNB Chain, %q",
			ErrInvalidConfig, i, f.StateMethod, c.ChainID, stateMethod, methodVenues, methodStream)
	}
	if f.Titan == nil || len(f.Titan.URLs) == 0 {
		return fmt.Errorf("%w: fronts[%d].titan.urls is empty on chain %d", ErrInvalidConfig, i, c.ChainID)
	}
	if d := f.Titan.Timeout; d != 0 && (d < minStateTimeout || d > clk.maxTimeout) {
		return fmt.Errorf("%w: fronts[%d].titan.timeout=%s, want 0 (%s) or %s to %s on chain %d, in nanoseconds",
			ErrInvalidConfig, i, d, clk.timeout, minStateTimeout, clk.maxTimeout, c.ChainID)
	}
	// a stream front dials a websocket, any other is read over http
	schemes := []string{"http", "https"}
	if f.StateMethod == methodStream {
		schemes = []string{"ws", "wss"}
	}
	for k, u := range f.Titan.URLs {
		// the read's bounds are its http client's (stateHTTP); the error leaves the url out, as it may hold a key
		if p, err := neturl.Parse(u); err != nil || !slices.Contains(schemes, p.Scheme) || p.Host == "" ||
			strings.TrimSpace(u) != u {
			return fmt.Errorf("%w: fronts[%d].titan.urls[%d] is not a %v url with a host and no white "+
				"space around it", ErrInvalidConfig, i, k, schemes)
		}
	}
	return nil
}

// front is the configured front at address, nil where none is.
func (c *Config) front(address string) *Front {
	for i := range c.Fronts {
		if strings.EqualFold(c.Fronts[i].Address, address) {
			return &c.Fronts[i]
		}
	}
	return nil
}

// minTipCapWei is the tip cap floor: the configured one, else the chain's default.
func (c *Config) minTipCapWei() uint64 {
	if c.MinTipCapWei != 0 {
		return c.MinTipCapWei
	}
	return defaultMinTipCapWei[c.ChainID]
}

// tipCapOK reports whether a listing's taker tip cap (wei) is 0 or at the floor or above it.
func (c *Config) tipCapOK(capWei uint64) bool {
	return capWei == 0 || capWei >= c.minTipCapWei()
}

func (c *Config) inclusionAllowance() uint64 {
	switch {
	case c.InclusionAllowance != 0:
		return c.InclusionAllowance
	case subSecondChains[c.ChainID]:
		return subSecondInclusionAllowance
	}
	return defaultInclusionAllowance
}

// builderAllowanceMs is the inclusion allowance of a front read through /state, ms: the configured one, else the
// chain's (builderClock.allowanceMs).
func (c *Config) builderAllowanceMs() uint64 {
	switch {
	case c.InclusionAllowanceMs != 0:
		return c.InclusionAllowanceMs
	case c.InclusionAllowance != 0:
		return c.InclusionAllowance * 1000
	}
	return builderClocks[c.ChainID].allowanceMs
}

// clock is the chain's block clock where it is a builder chain (builderClocks); the zero clock elsewhere.
func (c *Config) clock() builderClock { return builderClocks[c.ChainID] }

func (c *Config) dexID() string {
	if c.DexID == "" {
		return DexType
	}
	return c.DexID
}
