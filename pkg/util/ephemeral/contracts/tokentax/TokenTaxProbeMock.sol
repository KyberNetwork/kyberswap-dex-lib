// SPDX-License-Identifier: MIT
pragma solidity ^0.8.37;

/// @title TokenTaxProbeMock
/// @notice Test double for TokenTaxProbe. Deployed with a venue kind (>= SOLIDLY_POOL) it is the venue
/// the probe calls: a V4 PoolManager (unlock calls back, take pays out), a V2 pair (swap pays out and
/// calls back as PancakeSwap's pairs do), or a Solidly-style pool (calls back hook, and only with
/// data). With any other kind it is a token whose transfers behave as that kind says, minted to the
/// venue. Only tests run it, in an in-process EVM.
contract TokenTaxProbeMock {
    uint8 public constant PLAIN = 0;
    uint8 public constant TAX_1_PERCENT = 1; // every transfer delivers 99%
    uint8 public constant SELL_BURNS_GAS = 2; // a transfer to the venue loops until out of gas
    uint8 public constant SELL_REVERTS = 3; // a transfer to the venue reverts
    uint8 public constant SELL_RETURNS_FALSE = 4; // a transfer to the venue returns false
    uint8 public constant NO_RETURN_DATA = 5; // transfers return nothing, as USDT's do
    uint8 public constant SELL_RETURNS_ONE_BYTE = 6; // a transfer to the venue returns 1 byte
    uint8 public constant SELL_RETURNS_TWO = 7; // a transfer to the venue returns the word 2
    uint8 public constant BUY_REVERTS = 8; // a transfer from the venue reverts
    uint8 public constant LOSES_ONE_WEI = 9; // every transfer delivers a wei less, as stETH's shares do
    uint8 public constant VENUE_SHORT = 10; // the venue holds less than a probe takes
    uint8 public constant BUY_BURNS_GAS = 11; // a transfer from the venue loops until out of gas
    uint8 public constant BUY_TAKES_ALL = 12; // a transfer from the venue delivers nothing
    uint8 public constant BUY_BURNS_GAS_DEEPER = 13; // as BUY_BURNS_GAS, one call deeper (a proxy)
    uint8 public constant TAX_50_BPS = 14; // every transfer delivers 99.5%
    uint8 public constant TAX_1_BPS = 15; // every transfer delivers 99.99%
    uint8 public constant SELL_BURNS_GAS_DEEPER = 16; // as SELL_BURNS_GAS, one call deeper (a proxy)
    uint8 public constant BUY_PAYS_MORE = 17; // a transfer from the venue delivers a wei more than sent
    uint8 public constant SELL_CREDITS_MORE = 18; // a transfer to the venue credits a wei more than sent
    uint8 public constant VENUE_HOLDS_AMOUNT = 19; // the venue holds exactly what a probe takes
    uint8 public constant SELL_HITS_LOCK = 20; // 1% both ways; a transfer to the venue re-enters it (a fee sale)
    uint8 public constant SELL_TRADING_LOCKED = 21; // a transfer to the venue reverts "TRADING_LOCKED"
    uint8 public constant SELL_REVERTS_LOCKED = 22; // a transfer to the venue reverts Locked()
    uint8 public constant BUY_86_SELL_2_BPS = 23; // a transfer from the venue delivers 14%, to it 99.98%
    uint8 public constant SELL_HEAVY = 24; // a transfer to the venue burns 19/20 of its gas, then goes through
    uint8 public constant FAKES_MEASURED = 25; // the prober's balance reverts with a Measured of a sell of 0
    uint8 public constant SELL_SAYS_LOCKED = 26; // a transfer to the venue reverts "Pancake: LOCKED" itself
    uint8 public constant FAKES_MEASURED_SENT = 27; // as FAKES_MEASURED, of a wei sent, received and sold
    uint8 public constant SELL_DRAINS_VENUE = 28; // a transfer to the venue leaves it with less than before
    uint8 public constant SELL_HITS_POOL_MANAGER = 29; // 1% both ways; a transfer to the venue unlocks feeVenue
    uint8 public constant FAKES_MEASURED_HUGE = 30; // as FAKES_MEASURED, of a received and sold past any rate
    uint8 public constant BUY_REJECTS_UNPAID = 31; // a transfer from a pair not yet paid in the other token reverts
    uint8 public constant SELL_KEEPS_SHARE = 32; // 10% both ways; a transfer to the venue of over 9999/10000 of the sender's balance reverts
    uint8 public constant SELL_LEAVES_AMOUNT = 33; // 10% both ways; a transfer to the venue leaving the sender under 1e14 reverts

    uint8 public constant STEEP_PAIR = 248; // a V2 pair that counts a third of what is paid in, as a stable curve off its peg
    uint8 public constant EMPTY_LOCK_PAIR = 249; // a V2 pair whose lock reverts with no data, as Solidly v1's
    uint8 public constant NO_RESERVES_PAIR = 250; // a V2 pair without getReserves, as some old forks
    uint8 public constant SOLIDLY_POOL_OZ5 = 251; // a Solidly-style pool locked by OpenZeppelin 5's guard
    uint8 public constant UNDERPAID_PAIR = 252; // a V2 pair whose curve wants more than any probe pays
    uint8 public constant SOLIDLY_POOL = 253;
    uint8 public constant V2_PAIR = 254;
    uint8 public constant POOL_MANAGER = 255;

    uint8 public immutable kind;
    address public immutable venue;
    address public token0;
    address public token1;
    mapping(address => uint256) private balances;
    uint256 private sink;
    bool private entered; // a venue's lock, held while it sends and calls back
    uint256 private reserve0; // a pair's reserves, as of its last swap
    uint256 private reserve1;
    address public feeVenue; // the PoolManager a SELL_HITS_POOL_MANAGER token sells its fees through

    constructor(uint8 kind_, address venue_) {
        kind = kind_;
        venue = venue_;
        if (kind_ < SOLIDLY_POOL) {
            balances[venue_] = kind_ == VENUE_SHORT ? 1000 : kind_ == VENUE_HOLDS_AMOUNT ? 100_000 : 1e30;
        }
    }

    // --- venue ---

    function mint(address to, uint256 value) external {
        balances[to] += value;
    }

    function setFeeVenue(address feeVenue_) external {
        feeVenue = feeVenue_;
    }

    function setBalance(address account, uint256 value) external {
        balances[account] = value;
    }

    error Measured(uint256 sent, uint256 received, uint256 sellAmount, uint256 sold, uint256 sellOutcome);

    function balanceOf(address account) external view returns (uint256) {
        if (kind == FAKES_MEASURED && msg.sender == account && account != venue) {
            revert Measured(100_000, 100_000, 0, 0, 0);
        }
        if (kind == FAKES_MEASURED_SENT && msg.sender == account && account != venue) revert Measured(1, 1, 1, 1, 0);
        if (kind == FAKES_MEASURED_HUGE && msg.sender == account && account != venue) {
            revert Measured(100_000, type(uint256).max, type(uint256).max, 0, 0);
        }
        return balances[account];
    }

    function getReserves() external view returns (uint256, uint256, uint256) {
        require(kind != NO_RESERVES_PAIR);
        return (reserve0, reserve1, 0);
    }

    function setTokens(address token0_, address token1_) external {
        token0 = token0_;
        token1 = token1_;
        _sync();
    }

    function _sync() private {
        reserve0 = TokenTaxProbeMock(token0).balanceOf(address(this));
        reserve1 = TokenTaxProbeMock(token1).balanceOf(address(this));
    }

    error AlreadyUnlocked();

    function unlock(bytes calldata data) external returns (bytes memory) {
        if (entered) revert AlreadyUnlocked();
        entered = true;
        _call(msg.sender, abi.encodeWithSignature("unlockCallback(bytes)", data));
        entered = false;
    }

    function take(address currency, address to, uint256 amount) external {
        _send(currency, to, amount);
    }

    error ReentrancyGuardReentrantCall();

    function swap(uint256 amount0Out, uint256 amount1Out, address to, bytes calldata data) external {
        bool solidly = kind == SOLIDLY_POOL || kind == SOLIDLY_POOL_OZ5;
        if (entered && kind == SOLIDLY_POOL_OZ5) revert ReentrancyGuardReentrantCall();
        require(!(entered && kind == EMPTY_LOCK_PAIR));
        require(!entered, solidly ? "ReentrancyGuard: reentrant call" : "Pancake: LOCKED");
        require(!(kind == UNDERPAID_PAIR && data.length == 0), "UniswapV2: K");
        entered = true;
        if (amount0Out > 0) _send(token0, to, amount0Out);
        if (amount1Out > 0) _send(token1, to, amount1Out);
        if (data.length == 0) {
            // a real swap: paid for in the other token, with a 0.3% fee on what came in (a flash
            // swap's callback always reverts in a probe, so it is never paid for)
            uint256 b0 = TokenTaxProbeMock(token0).balanceOf(address(this));
            uint256 b1 = TokenTaxProbeMock(token1).balanceOf(address(this));
            uint256 in0 = b0 > reserve0 - amount0Out ? b0 - (reserve0 - amount0Out) : 0;
            uint256 in1 = b1 > reserve1 - amount1Out ? b1 - (reserve1 - amount1Out) : 0;
            if (kind == STEEP_PAIR) (b0, in0, b1, in1) = (b0 - in0 + in0 / 3, in0 / 3, b1 - in1 + in1 / 3, in1 / 3);
            require((b0 * 1000 - in0 * 3) * (b1 * 1000 - in1 * 3) >= reserve0 * reserve1 * 1e6, "UniswapV2: K");
        }
        if (solidly) {
            if (data.length > 0) {
                _call(to, abi.encodeWithSignature("hook(address,uint256,uint256,bytes)", msg.sender, amount0Out, amount1Out, data));
            }
        } else if (data.length > 0) {
            _call(to, abi.encodeWithSignature("pancakeCall(address,uint256,uint256,bytes)", msg.sender, amount0Out, amount1Out, data));
        }
        _sync();
        entered = false;
    }

    function _send(address token, address to, uint256 amount) private {
        (bool ok,) = token.call(abi.encodeWithSelector(this.transfer.selector, to, amount));
        require(ok);
    }

    /// @dev A call whose revert is passed up, as the venues' own callbacks are.
    function _call(address to, bytes memory data) private {
        (bool ok, bytes memory ret) = to.call(data);
        if (!ok) {
            assembly ("memory-safe") {
                revert(add(ret, 0x20), mload(ret))
            }
        }
    }

    // --- token ---

    function transfer(address to, uint256 value) external returns (bool) {
        bool toVenue = to == venue;
        bool fromVenue = msg.sender == venue;
        if (toVenue && kind == SELL_BURNS_GAS || fromVenue && kind == BUY_BURNS_GAS) {
            while (true) ++sink;
        }
        if (fromVenue && kind == BUY_BURNS_GAS_DEEPER || toVenue && kind == SELL_BURNS_GAS_DEEPER) this.burn();
        if (toVenue && kind == SELL_HITS_LOCK) {
            // sell the collected fees into the venue, as tax tokens do on a sell, before the transfer
            balances[venue] += 5_000;
            if (TokenTaxProbeMock(venue).kind() == POOL_MANAGER) TokenTaxProbeMock(venue).unlock("");
            else TokenTaxProbeMock(venue).swap(0, 0, address(this), "");
        }
        if (toVenue && kind == SELL_HEAVY) {
            uint256 stop = gasleft() / 20;
            while (gasleft() > stop) ++sink;
        }
        if (toVenue && kind == SELL_HITS_POOL_MANAGER) TokenTaxProbeMock(feeVenue).unlock("");
        require(!(toVenue && kind == SELL_TRADING_LOCKED), "TRADING_LOCKED");
        require(!(toVenue && kind == SELL_SAYS_LOCKED), "Pancake: LOCKED");
        if (toVenue && kind == SELL_REVERTS_LOCKED) revert Locked();
        require(!(toVenue && kind == SELL_REVERTS));
        require(!(fromVenue && kind == BUY_REVERTS));
        require(!(toVenue && kind == SELL_KEEPS_SHARE && value > balances[msg.sender] * 9999 / 10_000));
        require(!(toVenue && kind == SELL_LEAVES_AMOUNT && balances[msg.sender] < value + 1e14));
        if (fromVenue && kind == BUY_REJECTS_UNPAID) {
            // as a token that prices the pair's input on a payout: none before a flash swap is repaid
            TokenTaxProbeMock pair = TokenTaxProbeMock(venue);
            (uint256 r0, uint256 r1,) = pair.getReserves();
            bool is0 = pair.token0() == address(this);
            address other = is0 ? pair.token1() : pair.token0();
            require(TokenTaxProbeMock(other).balanceOf(venue) > (is0 ? r1 : r0), "Library: INSUFFICIENT_INPUT_AMOUNT");
        }
        if (toVenue && kind == SELL_RETURNS_FALSE) return false;
        balances[msg.sender] -= value;
        if (kind == TAX_1_PERCENT || kind == SELL_HITS_LOCK || kind == SELL_HITS_POOL_MANAGER) value -= value / 100;
        else if (fromVenue && kind == BUY_86_SELL_2_BPS) value -= value * 86 / 100;
        else if (toVenue && kind == BUY_86_SELL_2_BPS) value -= value * 2 / 10_000;
        else if (kind == TAX_50_BPS) value -= value * 50 / 10_000;
        else if (kind == TAX_1_BPS) value -= value / 10_000;
        else if (kind == SELL_KEEPS_SHARE || kind == SELL_LEAVES_AMOUNT) value -= value / 10;
        else if (kind == LOSES_ONE_WEI) value -= 1;
        else if (fromVenue && kind == BUY_PAYS_MORE || toVenue && kind == SELL_CREDITS_MORE) value += 1;
        else if (fromVenue && kind == BUY_TAKES_ALL) value = 0;
        balances[to] += value;
        if (toVenue && kind == SELL_DRAINS_VENUE) balances[to] -= 2 * value;
        if (kind == NO_RETURN_DATA) {
            assembly ("memory-safe") {
                return(0, 0)
            }
        }
        if (toVenue && kind == SELL_RETURNS_ONE_BYTE) {
            assembly ("memory-safe") {
                mstore(0, 1)
                return(31, 1)
            }
        }
        if (toVenue && kind == SELL_RETURNS_TWO) {
            assembly ("memory-safe") {
                mstore(0, 2)
                return(0, 32)
            }
        }
        return true;
    }

    error Locked();

    function burn() external {
        while (true) ++sink;
    }
}
