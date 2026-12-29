package syntropiaprop

import (
	"testing"

	ethrpcabi "github.com/KyberNetwork/ethrpc/abi"
	"github.com/ethereum/go-ethereum/common"
	"github.com/holiman/uint256"
	"github.com/stretchr/testify/require"

	orderbook "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/order-book"
)

func TestLensABIDecode(t *testing.T) {
	t.Parallel()
	book := Book{
		Base:                common.HexToAddress(testWETH),
		Quote:               common.HexToAddress(testUSDC),
		AskCumulativeLevels: fixtureAsks,
		BidCumulativeLevels: fixtureBids,
		BalanceBase:         fixtureBalanceWETH,
		BalanceQuote:        fixtureBalanceUSDC,
	}
	encoded, err := ethrpcabi.PackArgs(lensABI.Methods["getOrderbook"].Outputs, book, uint256.NewInt(62603623),
		uint256.NewInt(1795711106))
	require.NoError(t, err)
	var decoded getOrderbookResult
	require.NoError(t, ethrpcabi.UnpackIntoInterface(&lensABI, &decoded, "getOrderbook", encoded))
	require.Equal(t, book, decoded.Book)
	require.Equal(t, uint64(62603623), decoded.BlockNumber.Uint64())
	require.Equal(t, uint64(1795711106), decoded.BlockTimestamp.Uint64())
}

func TestLevelsToOrderbook(t *testing.T) {
	t.Parallel()
	probes := []Level{
		{uint256.NewInt(10), uint256.NewInt(100)},
		{uint256.NewInt(10), uint256.NewInt(150)}, // no more input than the level before: dropped
		{uint256.NewInt(30), uint256.NewInt(200)},
	}
	levels, err := levelsToOrderbook(probes, 0, 0, 9_900)
	require.NoError(t, err)
	require.Equal(t, []orderbook.Level{{0, 0}, {10, 9.9}, {20, 4.95}}, levels)
	require.Equal(t, uint64(100), probes[0].AmountOut.Uint64(), "the lens's data must not be modified")

	// An inactive pair has no levels on either side, and must not quote.
	levels, err = levelsToOrderbook(nil, 18, 6, 9_990)
	require.NoError(t, err)
	require.Nil(t, levels)

	_, err = levelsToOrderbook([]Level{{AmountIn: uint256.NewInt(1)}}, 0, 0, 9_990)
	require.ErrorIs(t, err, ErrInvalidBook)
}

func TestConfigValidate(t *testing.T) {
	t.Parallel()
	cfg := Config{Pool: "0x05ca2d5786703B34fCa134bc64ae44392E753713", Lens: "0x5C60e442A1592e52bF96646B05c8279A50f2131a", Buffer: 9_990}
	require.NoError(t, cfg.validate())
	require.Equal(t, testPool, cfg.Pool)
	require.Equal(t, testLens, cfg.Lens)

	for _, bad := range []Config{
		{Lens: testLens, Buffer: 9_990},
		{Pool: testPool, Lens: "0x0000000000000000000000000000000000000000", Buffer: 9_990},
		{Pool: testPool, Lens: testLens, Buffer: 10_000},
		{Pool: testPool, Lens: testLens, Buffer: 10_001},
	} {
		require.ErrorIs(t, bad.validate(), ErrInvalidConfig)
	}
}

// The key of Pricing's mappings, as read live for WETH/USDC.
func TestPairKey(t *testing.T) {
	t.Parallel()
	want := common.HexToHash("0x8ae77f077e3a1f3ac57ea0d2b3cccf6f1a43bae0e4f06760f6b88c57a8195b80")
	weth, usdc := common.HexToAddress(testWETH), common.HexToAddress(testUSDC)
	require.Equal(t, [32]byte(want), pairKey(weth, usdc))
	require.Equal(t, pairKey(weth, usdc), pairKey(usdc, weth))
}

// No buffer in the config means the lens output is quoted as is.
func TestConfigValidate_NoBuffer(t *testing.T) {
	t.Parallel()
	cfg := Config{Pool: testPool, Lens: testLens}
	require.NoError(t, cfg.validate())
	require.Equal(t, int64(10_000), cfg.Buffer)
	require.ErrorIs(t, (&Config{Pool: testPool, Lens: testLens, Buffer: -1}).validate(), ErrInvalidConfig)
}
