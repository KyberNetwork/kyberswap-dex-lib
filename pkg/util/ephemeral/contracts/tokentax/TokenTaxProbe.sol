// SPDX-License-Identifier: MIT
pragma solidity ^0.8.37;

// How the sell went, in TokenTaxProber.Measured: through, reverted, or not run: reverted on the lock
// of a PoolManager this run unlocked, or a pair still in its flash swap, not sold to.
uint256 constant SELL_OK_OUTCOME = 0;
uint256 constant SELL_REVERTED_OUTCOME = 1;
uint256 constant SELL_LOCKED_OUTCOME = 2;

/// @title TokenTaxProbe
/// @notice Deployless probe that measures each token's transfer tax against the venue a swap
/// transfers it with (a V2 pair, Solidly-style pools included, or a V4 PoolManager), in one `eth_call`.
///
/// @dev Never deployed. Call with `to == null` and
/// `data == creationCode ++ abi.encode(kind, venue, tokens, amount, quoteSource)`; the constructor reverts with
/// `abi.encode(probe's return value)`.
///
/// A token's tax depends on who sends and who receives it, and the venue is the other side of every
/// transfer a swap makes. So for each token the probe has the venue send it `amount` (a V2 flash
/// swap, a V4 take, or a real swap paid with quote from a PoolManager), measures what arrives (the
/// buy tax), sends a round amount of all but 1% of that back and measures what the venue gains of it
/// (the sell tax), then reverts, which undoes all of it: nothing is ever repaid or settled. Rates are basis
/// points rounded to the nearest: a whole-bps tax measures exactly on either side, while the few wei
/// a share-based token such as stETH loses to rounding on every transfer (under 0.5 bps of `amount`
/// when it is 10^5) is no tax.
///
/// The venue calls back into the probing account, by whatever name its family uses
/// (uniswapV2Call, pancakeCall, a Solidly pool's hook, unlockCallback, ...): every callback lands in
/// its fallback. That needs code at the probing address, which a
/// constructor's own address has none of until it returns, so the constructor creates a
/// TokenTaxProber and probes through it.
///
/// A transfer that burns all its gas (a loop, or INVALID as some honeypots use to block sells)
/// reads as out of gas, no answer, not as a sell that reverted. The probe receives and sends back
/// in one transaction from one address, so a token that blocks that (anti-bot rules on same-block
/// sells) reads as sell reverted, as with Uniswap's FeeOnTransferDetector.
///
/// A V2 pair is sold to only once bought from for real (with a quote source): unlocked, as a user's
/// sell finds it. A pair that only flash-swapped the token is still inside that swap's lock, which a
/// user's sell never meets: a token that sells its collected fees back through the pair would hit
/// the lock, or swallow it and read some other rate. So that sell is not run, and reads as
/// SELL_LOCKED with the sell rate taken equal to the buy rate, as Uniswap's FeeOnTransferDetector
/// reports a locked one. A PoolManager's sell runs inside the unlock, as a user's swap settles. A
/// sell that hits the lock of a PoolManager this run unlocked reads as SELL_LOCKED too; only a revert
/// identical to that lock counts (see TokenTaxProber._isLock), and a token's own revert naming a
/// lock is a ban.
contract TokenTaxProbe {
    /// @notice A token's measured tax.
    /// @param status 0: measured. 1: the sell transfer reverted (sellBps is 10000). The rest are not
    /// measured, the rates 0: 2, the venue's transfer reverted or the token misbehaved (also a
    /// launch token before trading opens); 3, the venue holds too little of the token (a pool just
    /// created); 4, the measurement ran out of its share of the gas. 5: the sell was not run, the pair
    /// still in its flash swap, or hit the lock of a PoolManager this run unlocked (sellBps is buyBps).
    struct TokenTax {
        uint8 status;
        uint256 buyBps;
        uint256 sellBps;
    }

    uint8 internal constant MEASURED = 0;
    uint8 internal constant SELL_REVERTED = 1;
    uint8 internal constant FAILED = 2;
    uint8 internal constant VENUE_SHORT = 3;
    uint8 internal constant OUT_OF_GAS = 4;
    uint8 internal constant SELL_LOCKED = 5;
    uint256 internal constant BPS = 10_000;
    /// @dev Gas kept back from the tokens' shares, for the constructor to encode and revert with.
    uint256 internal constant RESERVE_GAS = 50_000;

    constructor(uint8 kind, address venue, address[] memory tokens, uint256 amount, address quoteSource) payable {
        bytes memory result = abi.encode(_probe(kind, venue, tokens, amount, quoteSource));
        assembly ("memory-safe") {
            revert(add(result, 0x20), mload(result))
        }
    }

    /// @notice Measures the transfer tax of each of `tokens` against `venue`.
    /// @dev The same value the constructor reverts with, decoded from the same encoding. Never
    /// reached in a deployless call; it is here so the ABI names and describes the payload.
    /// @param kind How the venue sends a token: 0, a V2 pair or a Solidly-style pool (flash swap); 1, a
    /// V4 PoolManager (unlock and take).
    /// @param venue The pair, pool or PoolManager the tokens are traded through.
    /// @param tokens The tokens to probe; never the native currency.
    /// @param amount The raw amount the venue sends per token: large enough to keep the rounding of
    /// the rates small, small enough for the venue to hold.
    /// @param quoteSource For a V2 pair: a V4 PoolManager to take the pair's other token from, to buy the
    /// token for real so that the pair is unlocked when it is sold back; 0, or one holding too little
    /// of it, flash-swaps instead (see TokenTaxProber.run).
    /// @return taxes Each token's tax, in the order of `tokens`.
    function probe(uint8 kind, address venue, address[] memory tokens, uint256 amount, address quoteSource)
        external
        returns (TokenTax[] memory taxes)
    {
        return _probe(kind, venue, tokens, amount, quoteSource);
    }

    function _probe(uint8 kind, address venue, address[] memory tokens, uint256 amount, address quoteSource)
        internal
        returns (TokenTax[] memory taxes)
    {
        TokenTaxProber prober = new TokenTaxProber();
        taxes = new TokenTax[](tokens.length);
        for (uint256 i; i < tokens.length; ++i) {
            // Each token gets an equal share of what is left, so one that burns its gas cannot starve
            // the next; a call is given at most 63/64 of the gas, so the share is cut from that.
            uint256 usable = gasleft() * 63 / 64;
            uint256 share = usable > RESERVE_GAS ? (usable - RESERVE_GAS) / (tokens.length - i) : 0;
            taxes[i] = _measure(prober, kind, venue, tokens[i], amount, quoteSource, share);
        }
    }

    function _measure(
        TokenTaxProber prober,
        uint8 kind,
        address venue,
        address token,
        uint256 amount,
        address quoteSource,
        uint256 gasShare
    )
        internal
        returns (TokenTax memory tax)
    {
        tax.status = FAILED;
        if (amount == 0) return tax;
        // run always reverts: with Measured when it measured, with anything else when it could not.
        uint256 gasBefore = gasleft();
        (, bytes memory ret) =
            address(prober).call{gas: gasShare}(abi.encodeCall(TokenTaxProber.run, (kind, venue, token, amount, quoteSource)));
        if (ret.length == 4 && bytes4(ret) == TokenTaxProber.VenueShort.selector) {
            tax.status = VENUE_SHORT;
            return tax;
        }
        bool measured = ret.length == 164 && bytes4(ret) == TokenTaxProber.Measured.selector;
        uint256 sent;
        uint256 received;
        uint256 sellAmount;
        uint256 sold;
        uint256 sellOutcome;
        if (measured) {
            assembly ("memory-safe") {
                sent := mload(add(ret, 0x24))
                received := mload(add(ret, 0x44))
                sellAmount := mload(add(ret, 0x64))
                sold := mload(add(ret, 0x84))
                sellOutcome := mload(add(ret, 0xa4))
            }
        }
        bool sellReverted = sellOutcome == SELL_REVERTED_OUTCOME;
        // A measurement whose sell went through stands, however much gas it used. Otherwise: out of
        // gas k calls deep leaves 1/64 at each level on the way back, so the run still used
        // (63/64)^k of its share, over 7/8 down to 8 calls deep (a take is 4 to 5, a proxy token one
        // more), while a run or a sell that reverted on its own leaves most of it.
        if (!measured || sellReverted) {
            if (ret.length == 4 && bytes4(ret) == TokenTaxProber.OutOfGas.selector
                    || gasBefore - gasleft() >= gasShare - gasShare / 8) {
                tax.status = OUT_OF_GAS;
                return tax;
            }
            if (!measured) return tax;
        }
        // Not as run sends it (a token's own call can revert with anything): no answer. Checked
        // before any of it is taken, and it keeps every rate below within 0..BPS.
        if (sent != amount || received > type(uint128).max || sellOutcome > SELL_LOCKED_OUTCOME) return tax;
        bool sellOk = sellOutcome == SELL_OK_OUTCOME;
        if (sellOk && received > 0 && (sellAmount == 0 || sellAmount > received)) return tax;
        if (received > sent) received = sent; // a token paying out more than sent is not taxed
        tax.status = sellReverted ? SELL_REVERTED : MEASURED;
        tax.buyBps = _bps(sent - received, sent);
        if (sellOutcome == SELL_LOCKED_OUTCOME) {
            tax.status = SELL_LOCKED;
            tax.sellBps = tax.buyBps;
        } else if (sellReverted || received == 0) {
            tax.sellBps = BPS;
        } else {
            if (sold > sellAmount) sold = sellAmount;
            tax.sellBps = _bps(sellAmount - sold, sellAmount);
        }
    }

    /// @dev part * 10000 / whole rounded to the nearest; part <= whole, so no overflow for any amount
    /// a token holds.
    function _bps(uint256 part, uint256 whole) private pure returns (uint256) {
        return (part * BPS + whole / 2) / whole;
    }
}

interface ITokenTaxVenue {
    // V2 pair, Solidly-style pool
    function token0() external view returns (address);
    function token1() external view returns (address);
    function getReserves() external view returns (uint256 reserve0, uint256 reserve1, uint256 blockTimestampLast);
    function swap(uint256 amount0Out, uint256 amount1Out, address to, bytes calldata data) external;
    // V4 PoolManager
    function unlock(bytes calldata data) external returns (bytes memory);
    function take(address currency, address to, uint256 amount) external;
}

interface ITokenTaxToken {
    function balanceOf(address account) external view returns (uint256);
}

/// @notice The account a TokenTaxProbe probes through: the venue calls back into it.
contract TokenTaxProber {
    /// @notice What `run` measured: sent by the venue, received of it, the round amount sold back of
    /// that, what the venue gained of it, and how the sell went (SELL_*_OUTCOME).
    error Measured(uint256 sent, uint256 received, uint256 sellAmount, uint256 sold, uint256 sellOutcome);

    /// @notice The venue holds less of the token than `run` would have it send.
    error VenueShort();
    /// @notice The sell transfer ran out of gas: no answer, which a larger share may give.
    error OutOfGas();

    uint8 internal constant V2_PAIR = 0;
    uint8 internal constant V4_POOL_MANAGER = 1;

    uint8 private kind;
    address private venue;
    address private token;
    uint256 private amount;
    uint256 private startBalance;
    address private quoteSource; // set while a V2 pair is bought for real (see run)
    address private quote;
    uint256 private quoteIn;
    /// @dev A round amount is sold back: a tax of n/d of it, d any of 100, 1000, 10000, floors
    /// exactly, where the bare amount received would leave a remainder that reads a bps short.
    uint256 internal constant SELL_ROUNDING = 10_000;
    /// @dev A 1/SELL_KEEP part of what was received is kept, not sold back: a token may refuse a sell
    /// of the seller's whole balance (at most 9999/10000 of it), or one leaving it less than some
    /// amount, which a user selling part of a balance never meets.
    uint256 internal constant SELL_KEEP = 100;

    /// @notice Measures `token_` against `venue_`, and always reverts: with Measured, or with whatever
    /// stopped it.
    function run(uint8 kind_, address venue_, address token_, uint256 amount_, address quoteSource_) external {
        kind = kind_;
        venue = venue_;
        token = token_;
        amount = amount_;
        startBalance = ITokenTaxToken(token_).balanceOf(address(this));
        uint256 held = ITokenTaxToken(token_).balanceOf(venue_);
        // a V2 pair sends strictly less than its reserve
        if (held < amount_ || kind_ == V2_PAIR && held == amount_) revert VenueShort();

        bytes memory ret;
        if (kind_ == V2_PAIR) {
            // the data has the pair call back (a Solidly-style pool only does when there is some)
            bool is0 = ITokenTaxVenue(venue_).token0() == token_;
            require(is0 || ITokenTaxVenue(venue_).token1() == token_); // not the pair's: no answer
            // Buying for real, with the pair's other token taken from the PoolManager, leaves the pair
            // unlocked once its swap returns, so a token that sells its fees back through the pair on a
            // sell does so as on a user's sell. Otherwise the flash swap measures the buy alone: the
            // pair, still locked, is not sold to (see fallback). If that buy fails (the pair wants more
            // than it is paid, the quote source is no PoolManager, the quote token will not move), the
            // flash swap is the answer still.
            if (quoteSource_ != address(0)) {
                address q = is0 ? ITokenTaxVenue(venue_).token1() : ITokenTaxVenue(venue_).token0();
                uint256 qIn = _quoteIn(venue_, is0, amount_);
                if (qIn > 0 && _holds(q, quoteSource_, qIn)) {
                    (quoteSource, quote, quoteIn) = (quoteSource_, q, qIn);
                    (, ret) = quoteSource_.call(abi.encodeCall(ITokenTaxVenue.unlock, ("")));
                    if (_answered(ret)) {
                        assembly ("memory-safe") {
                            revert(add(ret, 0x20), mload(ret))
                        }
                    }
                    quoteSource = address(0);
                }
            }
            (, ret) = venue_.call(
                abi.encodeCall(ITokenTaxVenue.swap, (is0 ? amount_ : 0, is0 ? 0 : amount_, address(this), hex"01"))
            );
        } else if (kind_ == V4_POOL_MANAGER) {
            (, ret) = venue_.call(abi.encodeCall(ITokenTaxVenue.unlock, ("")));
        }
        assembly ("memory-safe") {
            revert(add(ret, 0x20), mload(ret))
        }
    }

    /// @dev Four times the pair's other token a constant-product swap of `amount_` out would take,
    /// and 10 wei: enough for any fee, a stable curve up to 3 times its peg's slope, and a share token
    /// that delivers a wei short; the rest is the pair's to keep, and reverted. 0 when the pair holds
    /// too little, or when the reserve paid into would not fit a pair's uint112.
    function _quoteIn(address pair, bool is0, uint256 amount_) private view returns (uint256) {
        (bool ok, bytes memory ret) = pair.staticcall(abi.encodeCall(ITokenTaxVenue.getReserves, ()));
        if (!ok || ret.length < 64) return 0; // no getReserves as a V2 pair's: flash swap
        (uint256 r0, uint256 r1) = abi.decode(ret, (uint256, uint256));
        (uint256 rToken, uint256 rQuote) = is0 ? (r0, r1) : (r1, r0);
        if (rToken <= amount_ || rQuote == 0 || rQuote > type(uint112).max || amount_ > type(uint112).max) {
            return 0;
        }
        uint256 qIn = rQuote * amount_ * 4 / (rToken - amount_) + 10;
        return qIn > type(uint112).max - rQuote ? 0 : qIn;
    }

    /// @dev Whether `account` holds at least `amount_` of `token_`; false when it cannot be told.
    function _holds(address token_, address account, uint256 amount_) private view returns (bool) {
        (bool ok, bytes memory ret) = token_.staticcall(abi.encodeCall(ITokenTaxToken.balanceOf, (account)));
        return ok && ret.length >= 32 && abi.decode(ret, (uint256)) >= amount_;
    }

    /// @dev Whether a funded run gave an answer: a measurement, or a sell out of gas (no gas is
    /// left for a flash swap after it).
    function _answered(bytes memory ret) private pure returns (bool) {
        return ret.length == 164 && bytes4(ret) == Measured.selector
            || ret.length == 4 && bytes4(ret) == OutOfGas.selector;
    }

    /// @dev Every venue callback. The pair has sent the token (V2 flash swap), the PoolManager is
    /// unlocked for the token to be taken (V4), or for the quote to be taken and the pair bought from
    /// (V2 with a quote source).
    fallback() external {
        if (quoteSource != address(0)) {
            require(msg.sender == quoteSource);
            ITokenTaxVenue(quoteSource).take(quote, venue, quoteIn); // pays the pair
            bool is0 = ITokenTaxVenue(venue).token0() == token;
            // no data: a real swap, no callback; the pair is unlocked again when it returns
            ITokenTaxVenue(venue).swap(is0 ? amount : 0, is0 ? 0 : amount, address(this), "");
        }
        address v = venue;
        require(msg.sender == v || msg.sender == quoteSource);
        ITokenTaxToken t = ITokenTaxToken(token);
        uint256 sent = amount;
        if (kind == V4_POOL_MANAGER) ITokenTaxVenue(v).take(address(t), address(this), sent);
        uint256 received = t.balanceOf(address(this)) - startBalance;
        if (received == 0) revert Measured(sent, 0, 0, 0, SELL_OK_OUTCOME); // nothing to sell back: a 100% sell tax
        // a pair that only flash-swapped the token is still locked: no user's sell (see TokenTaxProbe)
        if (kind == V2_PAIR && quoteSource == address(0)) revert Measured(sent, received, 0, 0, SELL_LOCKED_OUTCOME);
        uint256 sellable = received - received / SELL_KEEP; // > 0: received > 0
        uint256 sellAmount = sellable < SELL_ROUNDING ? sellable : sellable - sellable % SELL_ROUNDING;

        uint256 venueBefore = t.balanceOf(v);
        uint256 sold;
        uint256 outcome;
        uint256 gasBefore = gasleft();
        (bool ok, bytes memory ret) = address(t).call(abi.encodeWithSelector(0xa9059cbb, v, sellAmount));
        // A call that ran out of gas leaves at most 1/64 of what was there: that is no answer, not a
        // ban on selling.
        if (!ok && gasleft() <= gasBefore / 63) revert OutOfGas();
        if (ok && (ret.length == 0 || ret.length >= 32 && uint256(bytes32(ret)) == 1)) {
            if (quoteSource != address(0)) {
                // What the executor swaps is balanceOf(pair) - reserve, the reserve as of the pair's
                // last swap: a token that sold its fees into the pair on this transfer moved both
                // balance and reserve, which a balance delta would count as the seller's.
                (uint256 r0, uint256 r1,) = ITokenTaxVenue(v).getReserves();
                uint256 reserve = ITokenTaxVenue(v).token0() == address(t) ? r0 : r1;
                uint256 balance = t.balanceOf(v);
                sold = balance > reserve ? balance - reserve : 0;
            } else {
                uint256 venueAfter = t.balanceOf(v);
                sold = venueAfter > venueBefore ? venueAfter - venueBefore : 0;
            }
        } else if (!ok && _isLock(ret)) {
            outcome = SELL_LOCKED_OUTCOME; // the token sold its fees back through the locked venue
        } else {
            outcome = SELL_REVERTED_OUTCOME; // reverted, or returned other than true
        }
        revert Measured(sent, received, sellAmount, sold, outcome);
    }

    /// @dev Whether the sell reverted on a lock this run holds: its revert is, byte for byte, what
    /// the PoolManager this run unlocked (the venue, or the quote source a pair was bought with)
    /// reverts with when unlocked once more now (AlreadyUnlocked()). A pair is sold to only once
    /// bought for real, unlocked. A token's own revert (TRADING_LOCKED, Locked()) is a ban, as is a
    /// lock that reverts with nothing.
    function _isLock(bytes memory ret) private returns (bool) {
        if (ret.length == 0) return false;
        address manager = kind == V4_POOL_MANAGER ? venue : quoteSource;
        (bool entered, bytes memory lockRet) = manager.call(abi.encodeCall(ITokenTaxVenue.unlock, ("")));
        return !entered && keccak256(ret) == keccak256(lockRet);
    }
}
