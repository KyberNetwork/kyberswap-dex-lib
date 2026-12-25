package ekuboob

import (
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/holiman/uint256"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/big256"
)

func TestLevelToPriceX128_BoundariesAndMonotonicity(t *testing.T) {
	t.Parallel()

	_, err := LevelToPriceX128(MinLevel - 1)
	require.ErrorIs(t, err, ErrInvalidLevel)
	_, err = LevelToPriceX128(MaxLevel + 1)
	require.ErrorIs(t, err, ErrInvalidLevel)

	p0, err := LevelToPriceX128(0)
	require.NoError(t, err)
	require.True(t, p0.Eq(big256.U2Pow128), "level 0 priceX128 must equal 2^128, got %s", p0.Dec())

	sampleLevels := []int32{MinLevel, -500_000, -204_355, -100, -1, 0, 1, 100, 204_355, 500_000, MaxLevel}
	var prev uint256.Int
	for i, lvl := range sampleLevels {
		p, err := LevelToPriceX128(lvl)
		require.NoError(t, err, "level %d", lvl)
		require.False(t, p.IsZero(), "level %d produced zero price", lvl)
		if i > 0 {
			require.True(t, p.Gt(&prev), "level %d price %s not > level %d price %s",
				lvl, p.Dec(), sampleLevels[i-1], prev.Dec())
		}
		prev = p
	}
}

// Verifies exact wei parity against the real Ethereum mainnet ETH/USDC limit order at level -204355:
//   - Order tx 0x6a10b588df5f1e83d23315077305b651562558e568c8d5ce5f66373dddadcdf3 placed 1,500,000,000,000,000 wei ETH ask.
//   - Fill tx  0x80684180f00884fac86de93387bd8db00650bb3bbb63dc6622801146a1519b3d took 1,538,098 micro USDC -> 1,153,465,089,675,384 wei ETH.
//   - Cancel tx 0xd62e749d41697b69d57cdbd6bf020dd86d8aad28a900174f18735d74efbb353c refunded 346,534,910,324,616 wei ETH and paid 1,538,097 micro USDC.
func TestPriceMath_MainnetETHUSDCVector(t *testing.T) {
	t.Parallel()

	priceX128, err := LevelToPriceX128(-204_355)
	require.NoError(t, err)

	usdcIn := uint256.NewInt(1_538_098)
	filledETH := DivPriceX128Down(usdcIn, &priceX128)
	require.Equal(t, "1153465089675384", filledETH.Dec())

	takerCost := MulPriceX128Up(&filledETH, &priceX128)
	require.Equal(t, "1538098", takerCost.Dec())

	makerProceeds := MulPriceX128Down(&filledETH, &priceX128)
	require.Equal(t, "1538097", makerProceeds.Dec())

	resting := uint256.NewInt(1_500_000_000_000_000)
	var remainingETH uint256.Int
	remainingETH.Sub(resting, &filledETH)
	require.Equal(t, "346534910324616", remainingETH.Dec())

	minOne := MinCostForOne(&priceX128)
	require.Equal(t, "1", minOne.Dec())
}

func TestEstimateTakeGas_MatchesContractSnapshots(t *testing.T) {
	t.Parallel()

	baseline := BaseGasCost + ColdLimitOrdersAccessGas

	partial := EstimateTakeGas(1, 0, 0) - baseline
	assert.Equal(t, int64(22_547), partial)

	oneExhausted := EstimateTakeGas(1, 1, 0) - baseline
	assert.Equal(t, int64(25_368), oneExhausted)

	tenExhausted := EstimateTakeGas(10, 1, 0) - baseline
	assert.InDelta(t, 87_966, tenExhausted, 5)

	tenWords := EstimateTakeGas(1, 0, 10) - EstimateTakeGas(1, 0, 0)
	assert.Equal(t, int64(10*2_431), tenWords)

	// Measured on the compiled contract, as the snapshots have no take that ends part way through a second level.
	assert.InEpsilon(t, 32_405, EstimateTakeGas(2, 1, 0)-baseline, 0.03, "1 level and part of the next")
	assert.InEpsilon(t, 34_963, EstimateTakeGas(2, 1, 1)-baseline, 0.03, "the next in another word")
	assert.InEpsilon(t, 138_945, EstimateTakeGas(10, 9, 10)-baseline, 0.03, "9 levels and part of a 10th, 300 levels apart")

	assert.Equal(t, uint32(0), BitmapWordsSpanned(-204_355, -204_355))
	assert.Equal(t, BitmapWordsSpanned(-500, 500), BitmapWordsSpanned(500, -500))
}

func TestBookPoolAddress_DeterministicAndDistinct(t *testing.T) {
	t.Parallel()

	limitOrders := common.HexToAddress("0x4595274Bb18Aaa81FEFCF9e4dbCB018dd0D4b05A")
	otherBook := common.HexToAddress("0x1111111111111111111111111111111111111111")
	eth := common.Address{}
	usdc := common.HexToAddress("0xA0b86991c6218b36c1d19D4a2e9Eb0cE3606eB48")
	weth := common.HexToAddress("0xC02aaA39b223FE8D0A0e5C4F27eAD9083C756Cc2")

	addrETHUSDC := BookPoolAddress(limitOrders, eth, usdc)
	require.Len(t, addrETHUSDC, 66)
	require.Equal(t, addrETHUSDC, BookPoolAddress(limitOrders, eth, usdc))
	require.NotEqual(t, addrETHUSDC, BookPoolAddress(otherBook, eth, usdc))
	require.NotEqual(t, addrETHUSDC, BookPoolAddress(limitOrders, usdc, weth))
}
