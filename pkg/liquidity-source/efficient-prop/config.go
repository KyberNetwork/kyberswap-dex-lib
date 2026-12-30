package efficientprop

import (
	"fmt"
	neturl "net/url"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/KyberNetwork/logger"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/titan"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/valueobject"
)

// Config names the PropAMM fronts listed on one chain. Each front holds any number of listings, and each listing is
// reached through its own door, which the front's door factory creates at the CREATE2 address of the listing id.
// On the five chains the protocol runs on, ChainID is all it needs: setDefaults fills what is left unset, and what is
// set stands.
type Config struct {
	DexID   string              `json:"dexID"`
	ChainID valueobject.ChainID `json:"chainID"`

	// Club48 is the key sent to 48club's stream (a front's stateMethod pamm_subscribe): without it the builder pushes
	// only some of the venues.
	Club48 struct {
		APIKey string `json:"apiKey,omitempty"`
	} `json:"club48"`

	// Fronts are the fronts listed, each with its listing-door factory. None: the protocol's (defaultFront).
	Fronts []Front `json:"fronts"`

	// ApprovedDesks are the desk contracts whose listings are listed and quoted, the maker gate. A listing's maker is
	// its desk, and anyone may open a desk and a listing on a front, so a listing is quoted only where its desk's
	// contract (the front's deskCellOf of its doorView's desk) is approved: by ApprovedDesksURL's list while it rules,
	// else by this set, empty by default. Where neither names a desk, nothing is listed or quoted.
	ApprovedDesks []string `json:"approvedDesks,omitempty"`
	// ApprovedDesksURL is an https url answering the approved desks of this chain as
	// {"chainId":1,"updatedAt":<unix s>,"desks":["0x…"]}. Unset, it is the protocol's own for the chain
	// (<defaultAPI>/<chain id>/approved-desks); "none" reads no list. Its list is fetched every 15 s at most and rules
	// while its last fetch taken is at most ApprovedDesksMaxAge old, so a desk it drops is quoted no more within one
	// fetch. Once it is older, ApprovedDesks rules, less the desks that list had left out: a failing url never brings a
	// desk in.
	ApprovedDesksURL string `json:"approvedDesksURL,omitempty"`
	// ApprovedDesksMaxAge is how long a fetched list rules, seconds, 30 to 86,400; zero: 86,400.
	ApprovedDesksMaxAge uint64 `json:"approvedDesksMaxAge,omitempty"`

	// MinTipCapWei is the least nonzero taker tip cap, wei per gas above the base fee, of a listing listed and quoted:
	// a fill sent at a higher tip than its listing's cap reverts, and nothing here sees the taker's tip. A listing whose
	// cap is 0 passes (on a storage build it fills nothing, and quotes no size; on any other it has no cap). Zero: the
	// chain's default (defaultMinTipCapWei: 2 gwei on Ethereum, 0.1 gwei on the protocol's other chains); 1 lists every
	// listing.
	MinTipCapWei uint64 `json:"minTipCapWei,omitempty"`

	// InclusionAllowance is the time a routed fill takes to land, seconds: route finding quotes a listing only where a
	// fill landing that much later still finds its word standing. Under 30, the longest a word stands. Zero: 1 s on a
	// chain read at the head whose blocks are under a second apart (Base, Arbitrum One, Robinhood Chain), 3 s on any
	// other (README, Config); on a front read through /state (Front.Titan), the chain's allowance
	// (InclusionAllowanceMs). Refused on BNB Chain, whose block is under a second.
	InclusionAllowance uint64 `json:"inclusionAllowance,omitempty"`
	// InclusionAllowanceMs is the same on a builder chain in milliseconds, which it takes in place of
	// InclusionAllowance: it is taken off the 10 s past its block that a state is quoted for. Zero: InclusionAllowance
	// where that is set, else the chain's (1,000 on Ethereum, 100 on BNB Chain). It must be under the chain's block
	// time and at least the chain's least (1,000 on Ethereum, 50 on BNB Chain); set on any other chain, it is refused.
	InclusionAllowanceMs uint64 `json:"inclusionAllowanceMs,omitempty"`

	// CallsAtOnce is how many eth_calls of one listing's read are at the node at a time, each in a request of its own.
	// 1: all go in one JSON-RPC batch. geth works the calls of a batch off one after the other, so several at a time
	// read a listing that borrows sooner, for more requests. Zero: 4 on BNB Chain, whose blocks are under half a second
	// apart, 1 on any other. At most maxCallsAtOnce.
	CallsAtOnce uint64 `json:"callsAtOnce,omitempty"`
}

// Front is one PropAMM front (its proxy) and the factory of its listing doors. The config names no code hash: the
// source reads DOOR_CODEHASH() from the factory and CELL_CODEHASH() from the front, and derives every door and every
// desk contract from those. The front itself creates each desk contract from its own frozen code, and no upgrade
// changes it.
type Front struct {
	// Address and DoorFactory, unset, are the protocol's (defaultFront, defaultDoorFactory).
	Address     string `json:"address,omitempty"`
	DoorFactory string `json:"doorFactory,omitempty"`
	// ApprovedSources, where any is named, are the only price sources a listing of this front may read and still be
	// quoted (README, Price sources). None by default: an approved desk's listing is quoted on any source it reads.
	ApprovedSources []string `json:"approvedSources,omitempty"`
	// PoolCodeVersions are later pool versions (poolCodeVersion()) read as version 5 is, beside it: name one only where
	// its pool build keeps the views this source reads (README, A later pool version) and the swap interface. None by
	// default: a pool of a version past 5 is then not quoted.
	PoolCodeVersions []uint32 `json:"poolCodeVersions,omitempty"`
	// Implementations, where any is named, are the only front implementations the proxy may run while its listings are
	// quoted, read from the proxy's ERC-1967 slot at the refresh block: a front upgraded to another is then quoted no
	// more until it is named here. None by default: a front's upgrade, which waits its timelock, changes nothing here.
	Implementations []string `json:"implementations,omitempty"`
	// BaseTime is the chain's millisecond-time contract, whose timestampMs() the front's block-count clock (clock mode
	// 2) reads in a block its anchor does not place in that block's own second (the front's own constant, on Base the
	// OP Stack predeploy 0x4200000000000000000000000000000000000030). The refresh reads it beside the front's clock and
	// sets its stored sub-second by a state override to place a sample. Required where the front's clock is the
	// block-count mode: such a front's refresh fails while it is unset. A front on another clock does not read it. On
	// Base it is the predeploy's where unset.
	BaseTime string `json:"baseTime,omitempty"`
	// Titan is the /state read of a front on a builder chain (Ethereum, BNB Chain), where a maker's update lands only in
	// a block a builder built with it ahead of a fill, so the chain's head never holds a quotable word: the urls answering
	// titan_getPammStateOverrides (the api's /v1/<chain>/state and the builders' data hosts), and the read's timeout. Of
	// the answers for the head's next block that hold a listing's entries, it is read from the one whose word would stand
	// on chain: the largest version, then the latest maker time, then the first in this order. Every refresh samples the
	// door under the overrides and the target block of that answer. Where no url is named it is the
	// protocol's own (<defaultAPI>/<chain id>/state); a builder's own url is nearer to its blocks, so name those you
	// have. Refused on a chain that is no builder chain.
	Titan *titan.Config `json:"titan,omitempty"`
	// StateMethod is the JSON-RPC method Titan's urls are asked: "" or titan_getPammStateOverrides (the default), or
	// titan_getPammVenues, the method Titan's takers docs list. The answer's shape is read whichever method asked
	// (parseAnswers), so a url that answers the other shape is still read. pamm_subscribe (BNB Chain): the urls are
	// 48club's websocket, which only pushes (package club48). Read on a builder chain only.
	StateMethod string `json:"stateMethod,omitempty"`
	// FeeDoorFactory, where set, is the PropAMMFeeDoors factory serving this front: empty until the factory is
	// deployed, when every listing routes directly to the front. When set, each listing's fee door is derived locally
	// from CREATE2, checked for deployed code and matching immutables by the tracker, and carried in Extra.
	FeeDoorFactory string `json:"feeDoorFactory,omitempty"`
}

// builder is whether the chain is read through /state.
func (c *Config) builder() bool { return builderChains[c.ChainID] }

// laneKind is the LANE_KIND() the chain's fronts answer: 0 on Ethereum, 2 on BNB Chain, and 1, the storage build's, on
// a chain read at the head.
func (c *Config) laneKind() int64 {
	switch c.ChainID {
	case valueobject.ChainIDEthereum:
		return 0
	case valueobject.ChainIDBSC:
		return 2
	}
	return 1
}

// builder is whether the front is read through /state, as a front on a builder chain is.
func (f Front) builder() bool {
	return f.Titan != nil
}

// approves is whether a listing may read price source src: any, or one of those the front names.
func (f Front) approves(src common.Address) bool { return allowed(f.ApprovedSources, src) }

// allowed is whether a is in the list, or the list is empty; the zero address never is.
func allowed(list []string, a common.Address) bool {
	return a != (common.Address{}) && (len(list) == 0 || slices.Contains(list, hexutil.Encode(a[:])))
}

// reads is whether the source reads pools of version: 5, and those the front names beside it.
func (f Front) reads(version uint32) bool {
	return version == poolCodeVersionCurrent || slices.Contains(f.PoolCodeVersions, version)
}

// implements is whether the front's listings are quoted while its proxy runs impl: any, or one of those it names.
func (f Front) implements(impl common.Address) bool { return allowed(f.Implementations, impl) }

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

// apiURL is the url of answer for the config's chain at the protocol's API.
func (c *Config) apiURL(answer string) string {
	return fmt.Sprintf("%s/%d/%s", defaultAPI, c.ChainID, answer)
}

// setDefaults fills what the config leaves unset, on a chain the protocol runs on. The titan block may be shared with
// another source's config, so it is replaced and never written.
func (c *Config) setDefaults() {
	if !protocolChains[c.ChainID] {
		return
	}
	if c.ApprovedDesksURL == "" {
		c.ApprovedDesksURL = c.apiURL("approved-desks")
	}
	if len(c.Fronts) == 0 {
		c.Fronts = []Front{{}}
	}
	for i := range c.Fronts {
		f := &c.Fronts[i]
		if f.Address == "" {
			f.Address = defaultFront
		}
		if f.DoorFactory == "" && strings.EqualFold(f.Address, defaultFront) {
			f.DoorFactory = defaultDoorFactory
		}
		if f.BaseTime == "" && c.ChainID == valueobject.ChainIDBase {
			f.BaseTime = defaultBaseTime
		}
		if c.builder() && f.StateMethod != methodStream && (f.Titan == nil || len(f.Titan.URLs) == 0) {
			state := titan.Config{URLs: []string{c.apiURL("state")}}
			if f.Titan != nil {
				state.Timeout = f.Titan.Timeout
			}
			f.Titan = &state
		}
	}
}

// deskListURL is the url the approved desks' list is fetched from, empty where the config reads none.
func (c *Config) deskListURL() string {
	if c.ApprovedDesksURL == noDeskList {
		return ""
	}
	return c.ApprovedDesksURL
}

// validate sets the config's defaults (setDefaults), checks that the chain and every address are set and well formed
// and the dex id is the source's own, and holds the addresses in one form (setAddress).
func (c *Config) validate() error {
	if c.ChainID == 0 {
		return fmt.Errorf("%w: chainID is not set", ErrInvalidConfig)
	}
	c.setDefaults()
	if c.dexID() != DexType {
		return fmt.Errorf("%w: dexID=%q, want %q or empty: route finding keys its one-swap, fallback and PropAMM "+
			"sets by it", ErrInvalidConfig, c.DexID, DexType)
	}
	if clk, ok := builderClocks[c.ChainID]; ok {
		if c.InclusionAllowance != 0 && c.InclusionAllowanceMs != 0 {
			return fmt.Errorf("%w: inclusionAllowance and inclusionAllowanceMs are both set", ErrInvalidConfig)
		}
		if a := c.builderAllowanceMs(); a >= clk.blockMs {
			return fmt.Errorf("%w: an inclusion allowance of %d ms is not under chain %d's %d ms block",
				ErrInvalidConfig, a, c.ChainID, clk.blockMs)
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
	if c.CallsAtOnce > maxCallsAtOnce {
		return fmt.Errorf("%w: callsAtOnce=%d, want at most %d", ErrInvalidConfig, c.CallsAtOnce, maxCallsAtOnce)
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
	if list := c.deskListURL(); list != "" {
		if u, err := neturl.Parse(list); err != nil || u.Scheme != "https" || u.Host == "" {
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
		for k := range f.ApprovedSources {
			if !setAddress(&f.ApprovedSources[k]) {
				return fmt.Errorf("%w: fronts[%d].approvedSources[%d]=%q", ErrInvalidConfig, i, k, f.ApprovedSources[k])
			}
		}
		for k, ver := range f.PoolCodeVersions {
			if ver <= poolCodeVersionCurrent || slices.Contains(f.PoolCodeVersions[:k], ver) {
				return fmt.Errorf("%w: fronts[%d].poolCodeVersions[%d]=%d: not past %d, or named twice", ErrInvalidConfig,
					i, k, ver, poolCodeVersionCurrent)
			}
		}
		for k := range f.Implementations {
			if !setAddress(&f.Implementations[k]) {
				return fmt.Errorf("%w: fronts[%d].implementations[%d]=%q", ErrInvalidConfig, i, k, f.Implementations[k])
			}
		}
		if f.BaseTime != "" && !setAddress(&f.BaseTime) {
			return fmt.Errorf("%w: fronts[%d].baseTime=%q", ErrInvalidConfig, i, f.BaseTime)
		}
		if f.FeeDoorFactory != "" && !setAddress(&f.FeeDoorFactory) {
			return fmt.Errorf("%w: fronts[%d].feeDoorFactory=%q", ErrInvalidConfig, i, f.FeeDoorFactory)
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
// chain none, since no builder there places a desk's update.
func (c *Config) validateBuilder(i int) error {
	f := &c.Fronts[i]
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

// capsLogged are the listings whose cap was logged as under the floor, each once a process.
var capsLogged sync.Map

// listingCapOK is tipCapOK for front's listing, logged once where it is not: nothing else says why it is missing.
func (c *Config) listingCapOK(front string, listing uint32, capWei uint64) bool {
	if c.tipCapOK(capWei) {
		return true
	}
	if _, logged := capsLogged.LoadOrStore(doorKey(c.ChainID, front, listing), true); !logged {
		logger.WithFields(logger.Fields{"dexId": c.dexID()}).Warnf("efficient-prop: listing %d of front %s is not quoted: "+
			"its tip cap, %d wei, is under minTipCapWei, %d", listing, front, capWei, c.minTipCapWei())
	}
	return false
}

// doorKey names a listing across chains and fronts.
func doorKey(chain valueobject.ChainID, front string, listing uint32) string {
	return fmt.Sprintf("%d:%s:%d", chain, strings.ToLower(front), listing)
}

func (c *Config) callsAtOnce() int {
	switch {
	case c.CallsAtOnce != 0:
		return int(c.CallsAtOnce)
	case c.ChainID == valueobject.ChainIDBSC:
		return bnbCallsAtOnce
	}
	return 1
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
