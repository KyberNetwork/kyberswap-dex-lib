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
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/ephemeral"
)

//go:generate go run github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/ephemeral/contracts TokenTaxProbe abi/token_tax_probe.json
//go:embed abi/token_tax_probe.json
var tokenTaxProbeJSON []byte

// balanceOfSelector is ERC-20 balanceOf(address).
var balanceOfSelector = common.FromHex("0x70a08231")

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
	// retryShare sizes the amount a token is probed again with (see retry): a 1/retryShare part of what
	// the venue holds of it, as a small trade moves.
	retryShare = 10_000
	// CurrentProbeVersion is the version of the probe's rules a TaxInfo it measures carries (ProbeVersion):
	// 2 since a pair is sold to only once bought for real, and a sell measured on a few wei is dropped
	// (coarse). A record without it drops its sell rate when read (TaxInfo.current, NewHandler).
	CurrentProbeVersion = 2
	// sellRounding is the probe contract's SELL_ROUNDING: it sells back a multiple of it of all but a
	// 1/sellKeep part of what it received, or all of that part when it is less (see coarse).
	sellRounding = 10_000
	// sellKeep is the probe contract's SELL_KEEP: a 1/sellKeep part of what it received is not sold
	// back, for a token refusing a sell of a seller's whole balance.
	sellKeep = 100

	statusMeasured     = 0
	statusSellReverted = 1
	statusFailed       = 2 // the venue's transfer of the token reverted, or no measurement: no answer
	statusVenueShort   = 3
	statusOutOfGas     = 4
	statusSellLocked   = 5 // the sell not run (a pair by flash swap) or it hit the venue's lock: its rate reported is the buy rate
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
//
// What the probe now would not record is dropped from the stored tax (TaxInfo.current), so that no
// caller takes it for one that stands: a rate of 10000 bps or more, as an older record holds for a
// sell that reverted in the probe, and an older probe's sell rate. Under overrides the record is kept
// as it is.
func Track(ctx context.Context, caller ephemeral.Caller, r Request) *TaxInfo {
	asStored := r.Stored
	r.Stored = r.Stored.current()
	if r.Overrides { // a token's tax does not move with a pending tx's state
		return asStored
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
	keep, probe := plan(asStored, r.Now, r.Pool, r.Config) // a detector's 100% is checked at once too
	if !probe || caller == nil {
		return keep.current()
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
	measure := func(res *probeResult, gas uint64, amount *uint256.Int, tokens ...common.Address) error {
		return ephemeral.Call(ctx, caller, tokenTaxProbe, res, gas, r.Block, uint8(r.Kind), r.Venue, tokens, amount,
			quoteSource)
	}
	amount := uint256.NewInt(probeAmount)
	err := measure(&res, r.Config.gas(), amount, r.Tokens...)
	if err == nil && len(res.Taxes) == len(r.Tokens) {
		for i, tax := range res.Taxes {
			if tax = coarse(tax, amount); doubtful(tax) {
				tax = r.retry(ctx, caller, measure, r.Tokens[i], tax)
			}
			res.Taxes[i] = tax
		}
		answer, why, ok := resolve(r.Tokens, res, r.Stored)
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

// doubtful reports a tax that says the token cannot be traded, or that ran out of gas: the probe's own
// limits read so too. A token that swaps its fees back inside its transfer may need more gas than the
// probe gives it, and fails on the few wei of tax that probeAmount leaves it to swap.
func doubtful(tax taxEntry) bool {
	return tax.Status == statusSellReverted || tax.Status == statusOutOfGas ||
		tax.Status == statusMeasured && (!belowFull(tax.BuyBps) || !belowFull(tax.SellBps))
}

// retry measures a doubtful token again, alone, with the gas the node allows and an amount of a small
// trade's size (probeAmount at least). Its answer replaces tax, but for a buy rate only the first run
// observed, which stands; and tax stands when the token was not answered. (A doubtful tax holds no
// sell rate to keep: its sell is none, or one on a few wei that coarse dropped.)
func (r Request) retry(ctx context.Context, caller ephemeral.Caller,
	measure func(*probeResult, uint64, *uint256.Int, ...common.Address) error, token common.Address, tax taxEntry) taxEntry {
	amount := uint256.NewInt(probeAmount)
	data := append(slices.Clone(balanceOfSelector), common.LeftPadBytes(r.Venue[:], 32)...)
	if ret, err := caller.CallContract(ctx, ethereum.CallMsg{To: &token, Data: data}, r.Block); err == nil && len(ret) >= 32 {
		held := new(uint256.Int).SetBytes(ret[:32])
		if share := held.Div(held, uint256.NewInt(retryShare)); share.Gt(amount) {
			amount = share
		}
	}
	var again probeResult
	if err := measure(&again, 0, amount, token); err != nil || len(again.Taxes) != 1 {
		return tax
	}
	got := coarse(again.Taxes[0], amount)
	if !answered(got) {
		return tax
	}
	if answered(tax) && !belowFull(got.BuyBps) {
		got.BuyBps = tax.BuyBps
	}
	return got
}

// coarse drops a sell rate the probe may have measured on fewer than sellRounding wei: all it sold
// back of what a buy of amount left it, under a buy tax near 100%. A token's own rounding on a few
// wei is not its rate (10 wei sold at 9999 bps keep 1: 9000 bps). The least the buy left is
// amount*(1-buy) less half a bps of amount, as the contract rounds the buy rate to the nearest; of
// that it sold back at least (sellKeep-1)/sellKeep. A dropped sell reads as one that delivered
// nothing: untaxed, and the token doubtful, measured again with a larger amount (see retry). A rate
// on sellRounding wei or more is within a bps of the token's.
func coarse(tax taxEntry, amount *uint256.Int) taxEntry {
	if !sold(tax) {
		return tax
	}
	drop := !belowFull(tax.BuyBps) // the buy left nothing to sell
	if !drop {
		var least uint256.Int // 2*amount*(1-buy) - amount, in bps
		least.Sub(big256.UBasisPoint, tax.BuyBps)
		least.SubUint64(least.Lsh(&least, 1), 1) // buy < 10000 bps, so no wrap
		_, overflow := least.MulOverflow(&least, amount)
		if !overflow {
			_, overflow = least.MulOverflow(&least, uint256.NewInt(sellKeep-1))
		}
		drop = !overflow && least.LtUint64(2*sellRounding*10_000*sellKeep)
	}
	if drop {
		tax.SellBps = big256.UBasisPoint.Clone()
	}
	return tax
}

// answered reports a token the venue sent: its buy rate is an answer, whatever its sell did.
func answered(tax taxEntry) bool {
	return tax.Status == statusMeasured || tax.Status == statusSellReverted || tax.Status == statusSellLocked
}

// sold reports a sell that was run and delivered something: its rate is an answer.
func sold(tax taxEntry) bool { return tax.Status == statusMeasured && belowFull(tax.SellBps) }

// belowFull reports a rate below 10000 bps, one that a swap can be priced with.
func belowFull(bps *uint256.Int) bool { return bps.Lt(big256.UBasisPoint) }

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

// measuredAt stamps an answer with the block it was measured at (the read's, else the stored one's)
// and the probe's version.
func (r Request) measuredAt(info *TaxInfo) *TaxInfo {
	info.ProbeVersion = CurrentProbeVersion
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
	BuyBps  *uint256.Int
	SellBps *uint256.Int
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
//   - A side the probe could not trade is untaxed, never a 100% tax, which would fail every quote of
//     it: a sell that reverted (SELL_REVERTED), also in the retry (see Request.retry), and a transfer
//     that delivered nothing. The probe is a contract that buys and sells in one transaction, which a
//     token may refuse while it trades for a wallet; a token that does refuse a wallet is quoted as
//     it was without tax tracking.
//   - A token the venue cannot send (FAILED) is not answered: what reverted is not a buy. A pair's
//     flash swap pays out before it is paid, which a token may refuse while a buy goes through (one
//     that prices the pair's input on a payout); a PoolManager's take runs no swap; and the probe is
//     a contract. A buy that reverts for a wallet is not seen.
//   - A sell not run: a pair's by flash swap, whose lock a user's sell never meets, one that hit the
//     lock of a PoolManager the probe unlocked (SELL_LOCKED: the contract reports the buy rate for
//     both), or after a buy that delivered nothing: untaxed.
func resolve(tokens []common.Address, res probeResult, stored *TaxInfo) (*TaxInfo, missReason, bool) {
	var worst *TaxInfo
	allMeasured, soon, storedMeasured := true, false, false
	storedTaxed := stored != nil && isNonzeroTax(*stored) && slices.ContainsFunc(tokens, func(t common.Address) bool {
		return hexutil.Encode(t[:]) == stored.Token
	}) // a stored token not probed here, as an older record's, never holds the answer back
	for i, tax := range res.Taxes {
		if !answered(tax) { // FAILED, out of gas, or the venue short of it: no answer for the token
			allMeasured, soon = false, soon || tax.Status == statusVenueShort
			continue
		}
		buy, sell := tax.BuyBps.Clone(), tax.SellBps.Clone()
		token := hexutil.Encode(tokens[i][:])
		isStored := storedTaxed && stored.Token == token
		if !sold(tax) {
			sell.Clear()
		}
		if !belowFull(tax.BuyBps) {
			buy.Clear()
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
