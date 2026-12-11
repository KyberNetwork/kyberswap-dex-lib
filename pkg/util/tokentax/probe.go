package tokentax

import (
	"context"
	_ "embed"
	"math/big"
	"slices"

	"github.com/KyberNetwork/logger"
	"github.com/ethereum/go-ethereum"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/ethereum/go-ethereum/ethclient"
	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/big256"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/bignumber"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/ephemeral"
)

//go:generate go run github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/ephemeral/contracts TokenTaxProbe abi/token_tax_probe.json
//go:embed abi/token_tax_probe.json
var tokenTaxProbeJSON []byte

// tokenTaxProbe is TokenTaxProbe, built from pkg/util/ephemeral/contracts/tokentax.
var tokenTaxProbe = ephemeral.MustLoad("TokenTaxProbe", tokenTaxProbeJSON)

// VenueKind is how a venue sends the probe a token, which is how a swap's tokens move with it.
type VenueKind uint8

const (
	// VenueV2Pair is a Uniswap V2 pair or a fork's, Solidly-style pools (Velodrome, Aerodrome)
	// included: a flash swap, whatever the callback is named.
	VenueV2Pair VenueKind = 0
	// VenueV4PoolManager is a Uniswap V4 PoolManager or a fork's (unlock, take).
	VenueV4PoolManager VenueKind = 1
)

const (
	// probeAmount is the raw amount the venue sends per token, as Uniswap's FeeOnTransferDetector
	// borrows: big enough for the rate's rounding, small enough to be held.
	probeAmount = 100_000
	// probeGas bounds the probe's eth_call by default (Config.ProbeGas): the prober's deployment and a
	// few transfers per token, some of which run a token's own swap-back logic.
	probeGas = 5_000_000

	statusMeasured     = 0
	statusSellReverted = 1
	statusFailed       = 2 // the venue's transfer of the token reverted, or no measurement: no answer
	statusVenueShort   = 3
	statusOutOfGas     = 4
	statusSellLocked   = 5 // the sell hit the venue's lock: not run (its rate reported is the buy rate)
)

// Request is one pool's tax tracking on a refresh.
type Request struct {
	// Pool keys the pool: its address or id, which spreads a rollout's first checks.
	Pool string
	// Stored is the TaxInfo in the pool's current Extra, nil if none.
	Stored *TaxInfo
	// Kind and Venue are what the pool's swaps transfer the tokens with: the pair or pool itself,
	// or the PoolManager.
	Kind  VenueKind
	Venue common.Address
	// Tokens are the pool's tokens that move as ERC-20s: never the native currency.
	Tokens []common.Address
	// Block pins the probe to the refresh's state read; nil reads the latest block.
	Block *big.Int
	// Now is the unix time of the refresh.
	Now int64
	// Overrides marks a refresh under eth_call state overrides: the stored tax is kept as is.
	Overrides bool
	// Seen is the newest block the caller read the pool's state at before (0: none), for a tracker
	// that keeps a read behind it (see Track).
	Seen   uint64
	Config Config
}

// Track returns the pool's TaxInfo for the Extra of this refresh, for a dex that tracks the tax (the
// caller owns the switch, see Config.On): the stored one when not due a check (plan) or under
// overrides; else the probe's outcome, scheduled (update, or missed without an answer). caller nil
// (or a nil *ethclient.Client) skips the probe. A failed probe never fails the refresh: what is
// known stays. A read behind the block the stored rates stand at, or behind r.Seen, keeps them as
// they are, unprobed, and raises their block to it: an older block never replaces what a newer one
// showed. So does a read at an unknown block once a block is known.
func Track(ctx context.Context, caller ephemeral.Caller, r Request) *TaxInfo {
	if r.Overrides { // a token's tax does not move with a pending tx's state
		return r.Stored
	}
	if r.Block != nil && r.Block.Sign() <= 0 {
		r.Block = nil // unknown: the probe reads the latest block
	}
	if cutoff := max(r.Stored.blockOrZero(), r.Seen); cutoff > 0 && (r.Block == nil || cutoff > r.Block.Uint64()) {
		return r.Stored.seenAt(cutoff)
	}
	if c, ok := caller.(*ethclient.Client); ok && c == nil {
		caller = nil // an ethrpc.Client built without a node: nothing to call
	}
	keep, probe := plan(r.Stored, r.Now, r.Pool, r.Config)
	if !probe || caller == nil {
		return keep
	}
	if len(r.Tokens) == 0 {
		return r.measuredAt(update(r.Stored, &TaxInfo{}, r.Now, r.Config))
	}

	var res probeResult
	miss := missTransient // the node failed, or answered something else
	var quoteSource common.Address
	if r.Kind == VenueV2Pair && common.IsHexAddress(r.Config.QuoteSource) {
		quoteSource = common.HexToAddress(r.Config.QuoteSource)
	}
	if common.IsHexAddress(r.Config.ProbeOrigin) {
		if from := common.HexToAddress(r.Config.ProbeOrigin); from != (common.Address{}) {
			caller = originCaller{caller, from}
		}
	}
	err := ephemeral.Call(ctx, caller, tokenTaxProbe, &res, r.Config.gas(), r.Block, uint8(r.Kind), r.Venue, r.Tokens,
		big.NewInt(probeAmount), quoteSource)
	if err == nil && len(res.Taxes) == len(r.Tokens) {
		answer, why, ok := resolve(r.Tokens, res, r.Stored, r.Kind == VenueV4PoolManager)
		if ok {
			return r.measuredAt(update(r.Stored, answer, r.Now, r.Config))
		}
		miss = why
	}
	l := logger.WithFields(logger.Fields{"pool": r.Pool, "miss": miss, "statuses": statuses(res)})
	if err != nil {
		l.WithFields(logger.Fields{"error": err}).Warn("token tax probe failed, keeping the stored one")
	} else {
		l.Debug("token tax not measured, keeping the stored one")
	}
	return missed(r.Stored, miss, r.Now, r.Config)
}

// statuses is the probe's status per token, for a log: ints, as bytes would log as base64.
func statuses(res probeResult) []int {
	out := make([]int, len(res.Taxes))
	for i, tax := range res.Taxes {
		out[i] = int(tax.Status)
	}
	return out
}

// originCaller sends every call from from (Config.ProbeOrigin). Comparable, as callers key the
// node's gas cap.
type originCaller struct {
	ephemeral.Caller
	from common.Address
}

func (c originCaller) CallContract(ctx context.Context, msg ethereum.CallMsg, block *big.Int) ([]byte, error) {
	msg.From = c.from
	return c.Caller.CallContract(ctx, msg, block)
}

// blockOrZero is the block info was measured at, 0 for none.
func (info *TaxInfo) blockOrZero() uint64 {
	if info == nil {
		return 0
	}
	return info.Block
}

// seenAt is info as kept on a read behind block: its rates and schedule, with Block raised to block,
// so that a later read behind it is behind it still, whatever the caller's own marks do meanwhile.
// info itself when already there; never modified.
func (info *TaxInfo) seenAt(block uint64) *TaxInfo {
	if info != nil && info.Block >= block {
		return info
	}
	var next TaxInfo
	if info != nil {
		next = *info
	}
	next.Block = block
	return &next
}

// measuredAt stamps an answer with the block it was measured at: the read's, else the stored one's.
func (r Request) measuredAt(info *TaxInfo) *TaxInfo {
	if r.Block != nil {
		info.Block = r.Block.Uint64()
	} else if r.Stored != nil {
		info.Block = r.Stored.Block
	}
	return info
}

// taxEntry is one token's entry of the probe's result.
type taxEntry = struct {
	Status  uint8
	BuyBps  *big.Int
	SellBps *big.Int
}

// probeResult is the probe's result, one entry per token probed.
type probeResult struct {
	Taxes []taxEntry
}

// resolve turns the probe's result into an answer: the taxed token (the more severe of two), else
// untaxed when every token was answered. Without one, miss says when to try again: soon when the
// venue held too little of a token, else after a backoff (a token that ran out of gas, or whose
// transfer from the venue reverted). A stored tax
// more severe than the answer, of a token probed but not answered this run, makes it no answer: the
// stored tax stands until its token is answered again.
//
// Only what the probe observed is recorded; a rate it did not observe is untaxed, as a pool without
// tax tracking is quoted: a tax missed is improved on later, a wrong one misquotes every swap.
//   - A sell that reverted (SELL_REVERTED), or that hit the lock a V4 swap runs in too (lockedInSwap:
//     the swap pays the PoolManager inside its unlock): a 100% sell tax.
//   - A token the venue cannot send (FAILED) is not answered: what reverted is not a buy. A pair's
//     flash swap pays out before it is paid, which a token may refuse while a buy goes through (one
//     that prices the pair's input on a payout); a PoolManager's take runs no swap; and the probe is
//     a contract. A buy that reverts for a wallet is not seen.
//   - A sell not run: one that hit a pair's lock (SELL_LOCKED: the contract reports the buy rate
//     for it), or after a 100% buy (nothing received to sell): untaxed.
func resolve(tokens []common.Address, res probeResult, stored *TaxInfo, lockedInSwap bool) (*TaxInfo, missReason,
	bool) {
	var worst *TaxInfo
	allMeasured, soon, storedMeasured := true, false, false
	storedTaxed := stored != nil && isNonzeroTax(*stored) && slices.ContainsFunc(tokens, func(t common.Address) bool {
		return hexutil.Encode(t[:]) == stored.Token
	}) // a stored token not probed here, as an older record's, never holds the answer back
	for i, tax := range res.Taxes {
		if tax.Status == statusSellLocked && lockedInSwap {
			tax.Status, tax.SellBps = statusSellReverted, bignumber.BasisPoint
		}
		switch tax.Status {
		case statusMeasured, statusSellReverted, statusSellLocked:
		case statusVenueShort:
			allMeasured, soon = false, true
			continue
		default: // FAILED or out of gas: no answer for the token
			allMeasured = false
			continue
		}
		buy, sell := uint256.MustFromBig(tax.BuyBps), uint256.MustFromBig(tax.SellBps) // ABI uint256
		token := hexutil.Encode(tokens[i][:])
		isStored := storedTaxed && stored.Token == token
		if tax.Status != statusSellReverted && (tax.Status != statusMeasured || !buy.Lt(big256.UBasisPoint)) {
			sell.Clear() // the sell was not run
		}
		storedMeasured = storedMeasured || isStored
		if buy.IsZero() && sell.IsZero() {
			continue
		}
		info := &TaxInfo{Token: token, BuyTaxBps: buy, SellTaxBps: sell}
		if worst == nil || moreSevere(info, worst) {
			worst = info
		}
	}
	keepStored := storedTaxed && !storedMeasured && (worst == nil || moreSevere(stored, worst))
	switch {
	case worst != nil && !keepStored:
		return worst, 0, true
	case allMeasured && !keepStored:
		return &TaxInfo{}, 0, true
	case soon:
		return nil, missSoon, false
	}
	return nil, missTransient, false
}

// ProbeContract is the probe as it is sent, for a test whose node answers it: UnpackArgs reads a
// call's arguments (kind, venue, tokens, amount, quoteSource), PackResult writes the answer.
var ProbeContract = tokenTaxProbe
