package xtrahype

import (
	"context"
	"math/big"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	ethtypes "github.com/ethereum/go-ethereum/core/types"
	"github.com/holiman/uint256"
	"github.com/stretchr/testify/require"

	uniswapv4 "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/uniswap/v4"
)

var (
	livePoolID = common.HexToHash("0x079a6a5ec2aa0afd371fd5a4eaf55b7153d85c249be6f15087a804193087e1a1")
	liveFeed   = common.HexToAddress("0x6491DaB1f567438c137464b03FB1897F213870AE")
	// HYPE at 32.50 USDC: currency0 USDC (6), currency1 WHYPE (18)
	sqrtAt3250, _ = new(big.Int).SetString("13897539057619219886405627032210308", 10)
)

func liveHook(refOut string, expiry, quoteAt int64) *Hook {
	h := &Hook{BaseHook: uniswapv4.BaseHook{Exchange: DexType}, quoteAt: quoteAt, Extra: Extra{Live: true, Config: Config{
		BaseFee: 500, SizeFee: 3000, MaxFee: 30000, DriftTolerance: 1000, DriftMargin: 500,
		SizeThreshold0: uint256.NewInt(50_000e6), SizeThreshold1: uint256.MustFromDecimal("1500000000000000000000"),
		HasOracle: true, Probe0: uint256.NewInt(1_000e6)}, RefExpiry: expiry}}
	if refOut != "" {
		h.RefOut = uint256.MustFromDecimal(refOut)
	}
	return h
}

func fee(t *testing.T, h *Hook, calcOut, zeroForOne bool, amount *big.Int) uint32 {
	t.Helper()
	res, err := h.BeforeSwap(&uniswapv4.BeforeSwapParams{CalcOut: calcOut, ZeroForOne: zeroForOne,
		AmountSpecified: amount, SqrtPriceX96: uint256.MustFromBig(sqrtAt3250)})
	require.NoError(t, err)
	require.NoError(t, uniswapv4.ValidateBeforeSwapResult(res))
	require.NotZero(t, res.SwapFee&uniswapv4.OverrideFeeFlag)
	require.Equal(t, hookGas, res.Gas)
	return uint32(res.SwapFee &^ uniswapv4.OverrideFeeFlag)
}

// Not parallel: it pins NowFn.
func TestBeforeSwap_ReferenceExpiry(t *testing.T) {
	const ref = "30769230769230769230" // the pool's own price: base fee
	oneUSDC := big.NewInt(1e6)

	// indexing (quoteAt set): exact, up to and including the expiry
	require.Equal(t, uint32(500), fee(t, liveHook(ref, 1000, 1000), true, true, oneUSDC))
	require.Equal(t, uint32(30000), fee(t, liveHook(ref, 1000, 1001), true, true, oneUSDC))

	// route finding (wall clock): expired staleMarginSeconds early, so a route still holds when it lands
	wallClock := NowFn
	NowFn = func() int64 { return 1000 - staleMarginSeconds }
	t.Cleanup(func() { NowFn = wallClock })
	require.Equal(t, uint32(500), fee(t, liveHook(ref, 1000, 0), true, true, oneUSDC))
	require.Equal(t, uint32(30000), fee(t, liveHook(ref, 999, 0), true, false, oneUSDC))

	// no answer at all, or a reference without an expiry
	require.Equal(t, uint32(30000), fee(t, liveHook("", 0, 0), true, true, oneUSDC))
	require.Equal(t, uint32(500), fee(t, liveHook(ref, 0, 0), true, true, oneUSDC))
}

func TestBeforeSwap_SizeAndDrift(t *testing.T) {
	t.Parallel()
	h := liveHook("30769230769230769230", 0, 0)
	require.Equal(t, uint32(500), fee(t, h, true, true, big.NewInt(49_999e6)))
	require.Equal(t, uint32(3000), fee(t, h, true, true, big.NewInt(50_000e6)))
	require.Equal(t, uint32(3000), fee(t, h, true, false, bi(t, "1500000000000000000000")))

	// reference 33.20 USDC per HYPE: the pool gives more WHYPE per USDC than the reference (poolAbove), so selling
	// USDC (zeroForOne) closes the gap and pays it plus the margin; the other way pays the base fee
	h = liveHook("30120481927710843373", 0, 0)
	require.Equal(t, uint32(22038), fee(t, h, true, true, big.NewInt(1e6)))
	require.Equal(t, uint32(500), fee(t, h, true, false, big.NewInt(1e16)))
}

func TestBeforeSwap_CalcInChargesSizeFeeEarly(t *testing.T) {
	t.Parallel()
	h := liveHook("30769230769230769230", 0, 0)
	// 769 WHYPE out is about 25,000 USDC in at 32.50: half the USDC threshold, so the size fee applies
	require.Equal(t, uint32(3000), fee(t, h, false, true, bi(t, "770000000000000000000")))
	require.Equal(t, uint32(500), fee(t, h, false, true, bi(t, "700000000000000000000")))
	// 24,000 USDC out is about 738 WHYPE in: under half the WHYPE threshold
	require.Equal(t, uint32(500), fee(t, h, false, false, big.NewInt(24_000e6)))
	require.Equal(t, uint32(3000), fee(t, h, false, false, big.NewInt(25_000e6)))
}

func TestBeforeSwap_NotLive(t *testing.T) {
	t.Parallel()
	_, err := (&Hook{}).BeforeSwap(&uniswapv4.BeforeSwapParams{CalcOut: true, AmountSpecified: big.NewInt(1),
		SqrtPriceX96: uint256.MustFromBig(sqrtAt3250)})
	require.ErrorIs(t, err, ErrPoolNotLive)
}

func TestPoolFactory_Logs(t *testing.T) {
	t.Parallel()
	f := &PoolFactory{}
	id := hexutil.Encode(livePoolID[:])

	pools, err := f.DecodePoolAddressesFromFactoryLog(context.Background(),
		ethtypes.Log{Address: HookAddresses[0], Topics: []common.Hash{poolConfiguredTopic, livePoolID}})
	require.NoError(t, err)
	require.Equal(t, []string{id}, pools)

	pools, err = f.DecodePoolAddressesFromFactoryLog(context.Background(),
		ethtypes.Log{Address: liveFeed, Topics: []common.Hash{recordedTopic, common.BigToHash(big.NewInt(7))}})
	require.NoError(t, err)
	require.Equal(t, []string{id}, pools)

	pools, err = f.DecodePoolAddressesFromFactoryLog(context.Background(),
		ethtypes.Log{Address: liveFeed, Topics: []common.Hash{common.HexToHash("0x01")}})
	require.NoError(t, err)
	require.Empty(t, pools)
}

// The event ids are those of the deployed contracts' ABIs (forge inspect).
func TestTopics(t *testing.T) {
	t.Parallel()
	require.Equal(t, common.HexToHash(poolConfiguredTopicHex), poolConfiguredTopic)
	require.Equal(t, common.HexToHash(recordedTopicHex), recordedTopic)
}

const (
	poolConfiguredTopicHex = "0xb247649d10ce92a8b21609a044a1a342e7534ddd17040b4ac83c59d4569d5998"
	recordedTopicHex       = "0x392b3373004315ee92f1e093d84c6d9962b930c7995fd9be2dfba509892ab6f6"
)
