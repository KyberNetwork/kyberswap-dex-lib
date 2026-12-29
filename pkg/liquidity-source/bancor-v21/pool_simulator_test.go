package bancorv21

import (
	"embed"
	"fmt"
	"math/big"
	"strings"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/goccy/go-json"
	"github.com/holiman/uint256"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	poolpkg "github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/valueobject"
)

//go:embed sample_pool_data.txt
var sampleFile embed.FS

func TestPoolSimulator_CalcAmountOut(t *testing.T) {
	t.Parallel()
	// Read the embedded file
	data, err := sampleFile.ReadFile("sample_pool_data.txt")
	if err != nil {
		fmt.Println("Error reading embedded file:", err)
		return
	}

	// Unmarshal the JSON data into the Pool struct
	var pool entity.Pool
	err = json.Unmarshal(data, &pool)
	if err != nil {
		fmt.Println("Error unmarshaling JSON:", err)
		return
	}
	poolSim, err := NewPoolSimulator(pool)
	assert.Nil(t, err)

	t.Run("Test rateByPath success calculate", func(t *testing.T) {
		eth := strings.ToLower("0xEeeeeEeeeEeEeeEeEeEeeEEEeeeeEeeeeeeeEEeE")
		bnt := strings.ToLower("0x1F573D6Fb3F13d689FF844B4cE37794d79a7FF1C")
		anchor1 := strings.ToLower("0xb1CD6e4153B2a390Cf00A6556b0fC1458C4A5533")
		samplePath := []string{eth, anchor1, bnt}
		result, err := poolSim.rateByPath(samplePath, uint256.NewInt(1000))
		assert.Nil(t, err)
		assert.Equal(t, "3899370", result[1].String())
	})

	t.Run("Test rateByPath can't calc with 0 reserves of pools", func(t *testing.T) {
		samplePath := []string{
			strings.ToLower("0x4Fabb145d64652a948d72533023f6E7A623C7C53"),
			strings.ToLower("0x7b86306D72103Ccd5405DF9dBFf4B794C46EBbC9"),
			strings.ToLower("0x1F573D6Fb3F13d689FF844B4cE37794d79a7FF1C"),
			strings.ToLower("0xE6b31fB3f29fbde1b92794B0867A315Ff605A324"),
			strings.ToLower("0xB8c77482e45F1F44dE1745F52C74426C631bDD52")}
		_, err := poolSim.rateByPath(samplePath, uint256.NewInt(1000))
		assert.Equal(t, err, ErrInvalidReserve)
	})

	t.Run("Should find path successfully", func(t *testing.T) {
		path := poolSim.findPath(
			strings.ToLower("0x4Fabb145d64652a948d72533023f6E7A623C7C53"),
			strings.ToLower("0xB8c77482e45F1F44dE1745F52C74426C631bDD52"))
		assert.Nil(t, err)
		assert.Equal(t, path, []string{
			"0x4fabb145d64652a948d72533023f6e7a623c7c53",
			"0x7b86306d72103ccd5405df9dbff4b794c46ebbc9",
			"0x1f573d6fb3f13d689ff844b4ce37794d79a7ff1c",
			"0xe6b31fb3f29fbde1b92794b0867a315ff605a324",
			"0xb8c77482e45f1f44de1745f52c74426c631bdd52"})
		t.Log(path, err)
	})
}

func TestUpdateUsesIntermediateAmount(t *testing.T) {
	pair := func(a, b string) *entity.Pool {
		return &entity.Pool{Tokens: []*entity.PoolToken{{Address: a}, {Address: b}}, Reserves: entity.PoolReserves{"1000", "1000"}}
	}
	s := PoolSimulator{innerPoolByAnchor: map[string]*entity.Pool{"x": pair("a", "b"), "y": pair("b", "c")}}
	path := []string{"a", "x", "b", "y", "c"}
	amounts, err := s.rateByPath(path, uint256.NewInt(100))
	if !assert.NoError(t, err) {
		return
	}
	s.UpdateState(poolpkg.UpdateStateParams{SwapInfo: SwapInfo{ConversionPath: path, amounts: amounts}})
	assert.Equal(t, entity.PoolReserves{"1100", "910"}, s.innerPoolByAnchor["x"].Reserves)
	assert.Equal(t, entity.PoolReserves{"1090", "918"}, s.innerPoolByAnchor["y"].Reserves)
}

func TestPoolSimulator_WETHMapsToNativeETH(t *testing.T) {
	t.Parallel()
	data, err := sampleFile.ReadFile("sample_pool_data.txt")
	require.NoError(t, err)

	var p entity.Pool
	require.NoError(t, json.Unmarshal(data, &p))
	// Stale pre-filter snapshots with empty outer Tokens must not advertise tokens prematurely.
	require.Empty(t, p.Tokens)

	sim, err := NewPoolSimulator(p)
	require.NoError(t, err)
	require.Empty(t, sim.GetTokens())

	weth := strings.ToLower(valueobject.WrappedNativeMap[valueobject.ChainIDEthereum])
	bnt := BancorTokenAddress
	native := strings.ToLower(valueobject.NativeAddress)

	// WETH -> BNT must map WETH to 0xEeee... in ConversionPath and match direct 0xEeee... quote.
	resWeth, err := sim.CalcAmtOut(poolpkg.CalcAmtOutParams{
		TokenAmountIn: poolpkg.TokenAmt{Token: weth, Amount: *uint256.NewInt(1000)},
		TokenOut:      bnt,
	})
	require.NoError(t, err)
	assert.Equal(t, "3899370", resWeth.TokenAmountOut.Amount.String())
	info := resWeth.SwapInfo.(SwapInfo)
	assert.Equal(t, native, info.ConversionPath[0])
	assert.True(t, sim.SwapReceiveNativeIn(weth, bnt, valueobject.ChainIDEthereum))
	assert.False(t, sim.SwapReturnNativeOut(weth, bnt, valueobject.ChainIDEthereum))

	// BNT -> WETH must return native ETH at end of ConversionPath.
	resRev, err := sim.CalcAmtOut(poolpkg.CalcAmtOutParams{
		TokenAmountIn: poolpkg.TokenAmt{Token: bnt, Amount: *uint256.NewInt(1_000_000)},
		TokenOut:      weth,
	})
	require.NoError(t, err)
	assert.False(t, resRev.TokenAmountOut.Amount.IsZero())
	infoRev := resRev.SwapInfo.(SwapInfo)
	assert.Equal(t, native, infoRev.ConversionPath[len(infoRev.ConversionPath)-1])
	assert.False(t, sim.SwapReceiveNativeIn(bnt, weth, valueobject.ChainIDEthereum))
	assert.True(t, sim.SwapReturnNativeOut(bnt, weth, valueobject.ChainIDEthereum))
}

func TestPoolTracker_BuildUpdatedPoolPrunesAndExposesReachableTokens(t *testing.T) {
	t.Parallel()
	tracker := &PoolTracker{config: &Config{DexID: DexType}}
	native := strings.ToLower(valueobject.NativeAddress)
	weth := strings.ToLower(valueobject.WrappedNativeMap[valueobject.ChainIDEthereum])
	bnt := BancorTokenAddress
	usdc := "0xa0b86991c6218b36c1d19d4a2e9eb0ce3606eb48"
	orphanA := "0x000000000000000000000000000000000000aaaa"
	orphanB := "0x000000000000000000000000000000000000bbbb"

	ancEth := common.HexToAddress("0x0000000000000000000000000000000000000001")
	ancWethDust := common.HexToAddress("0x0000000000000000000000000000000000000002")
	ancUsdc := common.HexToAddress("0x0000000000000000000000000000000000000003")
	ancZero := common.HexToAddress("0x0000000000000000000000000000000000000004")
	ancFeeFail := common.HexToAddress("0x0000000000000000000000000000000000000005")
	ancOrphan := common.HexToAddress("0x0000000000000000000000000000000000000006")
	ancDroppedLegacy := "0x0000000000000000000000000000000000000099"

	mkInner := func(addr string, t0, t1 string) entity.Pool {
		return entity.Pool{
			Address: addr,
			Tokens:  []*entity.PoolToken{{Address: t0, Swappable: true}, {Address: t1, Swappable: true}},
			Extra:   `{"AnchorAddress":"` + addr + `"}`,
		}
	}

	innerPools := []entity.Pool{
		mkInner("0x111", bnt, native),
		mkInner("0x222", bnt, weth),
		mkInner("0x333", bnt, usdc),
		mkInner("0x444", bnt, "0x00000000000000000000000000000000000000cc"),
		mkInner("0x555", bnt, "0x00000000000000000000000000000000000000dd"),
		mkInner("0x666", orphanA, orphanB),
	}
	anchors := []common.Address{ancEth, ancWethDust, ancUsdc, ancZero, ancFeeFail, ancOrphan}
	reserves := [][]*uint256.Int{
		{uint256.NewInt(1_000_000), uint256.NewInt(500_000)}, // ETH/BNT (large)
		{uint256.NewInt(100), uint256.NewInt(50)},            // WETH/BNT (dust)
		{uint256.NewInt(2_000_000), uint256.NewInt(800_000)}, // USDC/BNT
		{uint256.NewInt(0), uint256.NewInt(100)},             // zero reserve -> dropped
		{uint256.NewInt(100), uint256.NewInt(100)},           // feeOk=false -> dropped
		{uint256.NewInt(1000), uint256.NewInt(1000)},         // unreachable from BNT -> not advertised in outer Tokens
	}
	fees := []uint64{1000, 1000, 2000, 1000, 0, 1000}
	feeOk := []bool{true, true, true, true, false, true}
	tokensByAnchor := map[string][]string{
		strings.ToLower(ancEth.Hex()):      {bnt, native},
		strings.ToLower(ancWethDust.Hex()): {bnt, weth},
		strings.ToLower(ancUsdc.Hex()):     {bnt, usdc},
		strings.ToLower(ancZero.Hex()):     {bnt, "0x00000000000000000000000000000000000000cc"},
		strings.ToLower(ancFeeFail.Hex()):  {bnt, "0x00000000000000000000000000000000000000dd"},
		strings.ToLower(ancOrphan.Hex()):   {orphanA, orphanB},
	}
	rawAnchorsByToken := map[string][]string{
		bnt:     {strings.ToLower(ancEth.Hex()), strings.ToLower(ancWethDust.Hex()), strings.ToLower(ancUsdc.Hex()), strings.ToLower(ancZero.Hex()), strings.ToLower(ancFeeFail.Hex()), ancDroppedLegacy},
		native:  {strings.ToLower(ancEth.Hex())},
		weth:    {strings.ToLower(ancWethDust.Hex())},
		usdc:    {strings.ToLower(ancUsdc.Hex()), ancDroppedLegacy},
		orphanA: {strings.ToLower(ancOrphan.Hex())},
		orphanB: {strings.ToLower(ancOrphan.Hex())},
	}

	base := entity.Pool{Address: "0x2f9ec37d6ccfff1cab21733bdadede11c823ccb0", Exchange: DexType, Type: DexType}
	updated, err := tracker.buildUpdatedPool(base, innerPools, anchors, reserves, fees, feeOk, big.NewInt(12345), tokensByAnchor, rawAnchorsByToken)
	require.NoError(t, err)
	assert.Equal(t, uint64(12345), updated.BlockNumber)
	assert.Positive(t, updated.Timestamp)

	sim, err := NewPoolSimulator(updated)
	require.NoError(t, err)

	// Only BNT, USDC, and WETH (from native ETH/WETH) should be advertised; orphans/zero/feeFail excluded.
	assert.ElementsMatch(t, []string{bnt, usdc, weth}, sim.GetTokens())
	assert.Contains(t, sim.CanSwapTo(weth), usdc)
	assert.Contains(t, sim.CanSwapFrom(usdc), weth)

	// Higher-reserve native ETH pool (500_000) must win over dust WETH pool (50) for both outer reserve and routing.
	wethIdx := sim.GetTokenIndex(weth)
	require.GreaterOrEqual(t, wethIdx, 0)
	assert.Equal(t, "500000", updated.Reserves[wethIdx])
	assert.True(t, sim.SwapReceiveNativeIn(weth, usdc, valueobject.ChainIDEthereum))
	res, err := sim.CalcAmtOut(poolpkg.CalcAmtOutParams{
		TokenAmountIn: poolpkg.TokenAmt{Token: weth, Amount: *uint256.NewInt(1000)},
		TokenOut:      usdc,
	})
	require.NoError(t, err)
	assert.Equal(t, native, res.SwapInfo.(SwapInfo).ConversionPath[0])
	assert.False(t, res.TokenAmountOut.Amount.IsZero())
}

func TestUpdateStateAtomicOnSecondHopFailure(t *testing.T) {
	t.Parallel()
	pair := func(a, b, r0, r1 string) *entity.Pool {
		return &entity.Pool{Tokens: []*entity.PoolToken{{Address: a}, {Address: b}}, Reserves: entity.PoolReserves{r0, r1}}
	}
	s := PoolSimulator{innerPoolByAnchor: map[string]*entity.Pool{
		"x": pair("a", "b", "1000", "1000"),
		"y": pair("b", "c", "1000", "50"),
	}}
	// Hop 2 requires output 100 > reserve 50 -> UpdateState must leave BOTH hop 1 and hop 2 untouched.
	s.UpdateState(poolpkg.UpdateStateParams{
		SwapInfo: SwapInfo{
			ConversionPath: []string{"a", "x", "b", "y", "c"},
			amounts:        []*uint256.Int{uint256.NewInt(100), uint256.NewInt(90), uint256.NewInt(100)},
		},
	})
	assert.Equal(t, entity.PoolReserves{"1000", "1000"}, s.innerPoolByAnchor["x"].Reserves)
	assert.Equal(t, entity.PoolReserves{"1000", "50"}, s.innerPoolByAnchor["y"].Reserves)
}

func TestPoolSimulator_CloneStateIsolatesUpdateState(t *testing.T) {
	t.Parallel()
	data, err := sampleFile.ReadFile("sample_pool_data.txt")
	require.NoError(t, err)

	var p entity.Pool
	require.NoError(t, json.Unmarshal(data, &p))
	orig, err := NewPoolSimulator(p)
	require.NoError(t, err)

	weth := strings.ToLower(valueobject.WrappedNativeMap[valueobject.ChainIDEthereum])
	bnt := BancorTokenAddress
	amt := uint256.MustFromDecimal("10000000000000000000") // 10 ETH

	beforeOrig, err := orig.CalcAmtOut(poolpkg.CalcAmtOutParams{
		TokenAmountIn: poolpkg.TokenAmt{Token: weth, Amount: *amt},
		TokenOut:      bnt,
	})
	require.NoError(t, err)

	cloned := orig.CloneState().(*PoolSimulator)
	resClone, err := cloned.CalcAmtOut(poolpkg.CalcAmtOutParams{
		TokenAmountIn: poolpkg.TokenAmt{Token: weth, Amount: *amt},
		TokenOut:      bnt,
	})
	require.NoError(t, err)
	cloned.UpdateState(poolpkg.UpdateStateParams{SwapInfo: resClone.SwapInfo})

	// Original must remain untouched.
	afterOrig, err := orig.CalcAmtOut(poolpkg.CalcAmtOutParams{
		TokenAmountIn: poolpkg.TokenAmt{Token: weth, Amount: *amt},
		TokenOut:      bnt,
	})
	require.NoError(t, err)
	assert.Equal(t, beforeOrig.TokenAmountOut.Amount, afterOrig.TokenAmountOut.Amount)

	// Cloned simulator must quote strictly less after reserve depletion.
	afterClone, err := cloned.CalcAmtOut(poolpkg.CalcAmtOutParams{
		TokenAmountIn: poolpkg.TokenAmt{Token: weth, Amount: *amt},
		TokenOut:      bnt,
	})
	require.NoError(t, err)
	assert.True(t, afterClone.TokenAmountOut.Amount.Cmp(&beforeOrig.TokenAmountOut.Amount) < 0)
}

func TestPoolSimulator_GetPathHandlesCyclesAndInvalidInputs(t *testing.T) {
	t.Parallel()
	s := &PoolSimulator{
		anchorTokenPathFinder: BancorTokenAddress,
		anchorsByConvertibleToken: map[string][]string{
			"0xaaaa": {"0xanc1"},
			"0xbbbb": {"0xanc1"},
		},
		tokensByLpAddress: map[string][]string{
			"0xanc1": {"0xaaaa", "0xbbbb"},
		},
	}
	// Disconnected 2-node cycle without BNT must terminate cleanly instead of stack overflowing.
	assert.Empty(t, s.findPath("0xaaaa", "0xbbbb"))

	_, err := s.CalcAmtOut(poolpkg.CalcAmtOutParams{
		TokenAmountIn: poolpkg.TokenAmt{Token: "0xaaaa", Amount: *uint256.NewInt(0)},
		TokenOut:      "0xbbbb",
	})
	assert.ErrorIs(t, err, ErrInvalidAmount)

	_, err = s.CalcAmtOut(poolpkg.CalcAmtOutParams{
		TokenAmountIn: poolpkg.TokenAmt{Token: "0xaaaa", Amount: *uint256.NewInt(100)},
		TokenOut:      "0xaaaa",
	})
	assert.ErrorIs(t, err, ErrInvalidToken)
}
