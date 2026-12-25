package ekuboob

import (
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/holiman/uint256"
	"github.com/stretchr/testify/require"
)

const (
	mainnetCoreAddr        = "0x00000000000014aa86c5d3c41765bb24e11bd701"
	mainnetLimitOrdersAddr = "0x4595274bb18aaa81fefcf9e4dbcb018dd0d4b05a"
	mainnetManagerAddr     = "0xdd44796a7334fac01130da54eb436f840f40ec25"
	mainnetDataFetcherAddr = "0xbd22604f2714a24646a583aff3b2ffc88d15e6d6"
	mainnetRouterAddr      = "0xafd6ebc00c04c5162e86ab0a7ef3ca3e7cb08aa6"
	mainnetUSDCAddr        = "0xa0b86991c6218b36c1d19d4a2e9eb0ce3606eb48"
	mainnetWETHAddr        = "0xc02aaa39b223fe8d0a0e5c4f27ead9083c756cc2"

	// Real Ethereum mainnet LimitOrders LOG0 data:
	// 1. Order placement tx 0x6a10b588df5f1e83d23315077305b651562558e568c8d5ce5f66373dddadcdf3 (block 26673776)
	mainnetPlaceLogHex = "0xdd44796a7334fac01130da54eb436f840f40ec25" +
		"0000000000000000000000000000000000000000" +
		"a0b86991c6218b36c1d19d4a2e9eb0ce3606eb48" +
		"95bb8e549951c98b4273598104a53cee64a0fa2c20e5d9bf1491601d435253d1" +
		"000000000000000000000000000000fce1bd0000000000000005543df729c000" +
		"0100000000000000000000000000000000000000000000000000000000000000" +
		"00000000000000000005543df729c00000000000000000000000000000000000"

	// 2. Partial fill tx 0x80684180f00884fac86de93387bd8db00650bb3bbb63dc6622801146a1519b3d (block 26674533)
	mainnetPartialFillLogHex = "0x0000000000000000000000000000000000000000" +
		"a0b86991c6218b36c1d19d4a2e9eb0ce3606eb48" +
		"0000000000000000000000000017783200000000000000000003fce1bdfce1bd" +
		"fffffffffffffffffffbe6edfb11af8800000000000000000000000000177832"

	// 3. Withdrawal tx 0xd62e749d41697b69d57cdbd6bf020dd86d8aad28a900174f18735d74efbb353c (block 26674817)
	mainnetWithdrawLogHex = "0xdd44796a7334fac01130da54eb436f840f40ec25" +
		"0000000000000000000000000000000000000000" +
		"a0b86991c6218b36c1d19d4a2e9eb0ce3606eb48" +
		"95bb8e549951c98b4273598104a53cee64a0fa2c20e5d9bf1491601d435253d1" +
		"0000000000000000000000000000000000000000000000000000000000000000" +
		"00fce1bd00000000000000013b2bf23b6f880000000000000004191204ee5078" +
		"fffffffffffffffffffec4d40dc49078ffffffffffffffffffffffffffe887cf"

	// Exact 68-byte YulRouter v0.9.0 hop 3 (LimitOrdersHop) observed in mainnet tx 0x80684180... calldata.
	mainnetYulRouterHopHex = "0x034595274bb18aaa81fefcf9e4dbcb018dd0d4b05a" +
		"0000000000000000000000000000000000000000" +
		"a0b86991c6218b36c1d19d4a2e9eb0ce3606eb48" +
		"fce1bdfce1bd00"
)

func TestMainnetLogs_ParseAndApplyLifecycle(t *testing.T) {
	t.Parallel()

	eth := common.Address{}
	usdc := common.HexToAddress(mainnetUSDCAddr)
	manager := common.HexToAddress(mainnetManagerAddr)

	// 1. Parse order placement log (block 26673776).
	placeParsed, err := ParseLimitOrdersLog(hexutil.MustDecode(mainnetPlaceLogHex))
	require.NoError(t, err)
	require.Equal(t, LogKindSetBatch, placeParsed.Kind)
	require.Equal(t, manager, placeParsed.SetBatch.Owner)
	require.Equal(t, eth, placeParsed.Token0)
	require.Equal(t, usdc, placeParsed.Token1)
	require.True(t, placeParsed.SetBatch.HasPlaced)
	require.Len(t, placeParsed.SetBatch.Operations, 1)
	op0 := placeParsed.SetBatch.Operations[0]
	require.False(t, op0.IsToken1)
	require.Equal(t, int32(-204_355), op0.Level)
	require.Equal(t, "1500000000000000", op0.Size.Dec())
	require.True(t, op0.Placed)
	require.True(t, op0.Removed.IsZero())
	require.True(t, op0.Filled.IsZero())

	extra := Extra{Tracked: true}
	require.NoError(t, ApplyParsedLog(&extra, eth, usdc, placeParsed))
	require.Len(t, extra.Asks, 1)
	require.Equal(t, int32(-204_355), extra.Asks[0].Level)
	require.Equal(t, "1500000000000000", extra.Asks[0].Depth.Dec())
	require.Empty(t, extra.Bids)

	// 2. Parse partial fill Take log (block 26674533).
	takeParsed, err := ParseLimitOrdersLog(hexutil.MustDecode(mainnetPartialFillLogHex))
	require.NoError(t, err)
	require.Equal(t, LogKindTake, takeParsed.Kind)
	require.False(t, takeParsed.Take.IsExactOut)
	require.True(t, takeParsed.Take.ConsumeAll)
	require.True(t, takeParsed.Take.IsToken1)
	require.False(t, takeParsed.Take.BookSideIsToken1)
	require.Equal(t, int32(-204_355), takeParsed.Take.StartLevel)
	require.Equal(t, int32(-204_355), takeParsed.Take.LimitLevel)
	require.Equal(t, "1538098", takeParsed.Take.AmountMag.Dec())
	require.Equal(t, "1153465089675384", takeParsed.Take.FilledTotal.Dec())
	require.True(t, takeParsed.Take.Delta0Neg)
	require.Equal(t, "1153465089675384", takeParsed.Take.Delta0Mag.Dec())
	require.False(t, takeParsed.Take.Delta1Neg)
	require.Equal(t, "1538098", takeParsed.Take.Delta1Mag.Dec())

	require.NoError(t, ApplyParsedLog(&extra, eth, usdc, takeParsed))
	require.Len(t, extra.Asks, 1)
	require.Equal(t, int32(-204_355), extra.Asks[0].Level)
	require.Equal(t, "346534910324616", extra.Asks[0].Depth.Dec())

	// 3. Parse withdrawal SetBatch log (block 26674817).
	withdrawParsed, err := ParseLimitOrdersLog(hexutil.MustDecode(mainnetWithdrawLogHex))
	require.NoError(t, err)
	require.Equal(t, LogKindSetBatch, withdrawParsed.Kind)
	require.False(t, withdrawParsed.SetBatch.HasPlaced)
	require.Len(t, withdrawParsed.SetBatch.Operations, 1)
	wOp := withdrawParsed.SetBatch.Operations[0]
	require.False(t, wOp.Placed)
	require.Equal(t, int32(-204_355), wOp.PreviousLevel)
	require.Equal(t, "346534910324616", wOp.Removed.Dec())
	require.Equal(t, "1153465089675384", wOp.Filled.Dec())
	require.True(t, withdrawParsed.SetBatch.Delta0Neg)
	require.Equal(t, "346534910324616", withdrawParsed.SetBatch.Delta0Mag.Dec())
	require.True(t, withdrawParsed.SetBatch.Delta1Neg)
	require.Equal(t, "1538097", withdrawParsed.SetBatch.Delta1Mag.Dec())

	require.NoError(t, ApplyParsedLog(&extra, eth, usdc, withdrawParsed))
	require.Empty(t, extra.Asks)
	require.Empty(t, extra.Bids)
}

func TestParseLimitOrdersLog_RejectsMalformedPayloads(t *testing.T) {
	t.Parallel()

	// Bad byte length.
	_, err := ParseLimitOrdersLog(make([]byte, 100))
	require.ErrorIs(t, err, ErrInvalidLog)

	// Dirty reserved bit in TakeParameters.
	badTake := hexutil.MustDecode(mainnetPartialFillLogHex)
	badTake[40+20] = 0x01
	_, err = ParseLimitOrdersLog(badTake)
	require.ErrorIs(t, err, ErrInvalidLog)

	// Unsorted tokens in SetBatch.
	badSet := hexutil.MustDecode(mainnetPlaceLogHex)
	copy(badSet[20:40], common.HexToAddress(mainnetUSDCAddr).Bytes())
	copy(badSet[40:60], (common.Address{}).Bytes())
	_, err = ParseLimitOrdersLog(badSet)
	require.ErrorIs(t, err, ErrInvalidLog)

	// Drift detection: applying withdrawal again on an empty book must fail.
	withdrawParsed, err := ParseLimitOrdersLog(hexutil.MustDecode(mainnetWithdrawLogHex))
	require.NoError(t, err)
	empty := Extra{Tracked: true}
	err = ApplyParsedLog(&empty, common.Address{}, common.HexToAddress(mainnetUSDCAddr), withdrawParsed)
	require.ErrorIs(t, err, ErrBookStateDrift)
}

func TestExecutionEncoding_MatchesMainnetCalldataAndTakeParameters(t *testing.T) {
	t.Parallel()

	limitOrders := common.HexToAddress(mainnetLimitOrdersAddr)
	eth := common.Address{}
	usdc := common.HexToAddress(mainnetUSDCAddr)

	info := SwapInfo{
		Forwardee:      limitOrders,
		Token0:         eth,
		Token1:         usdc,
		IsToken1:       true,
		IsExactOut:     false,
		StartLevel:     -204_355,
		LimitLevel:     -204_355,
		AllowPartial:   false,
		ConsumeAll:     true,
		ConsumedAmount: uint256.NewInt(1_538_098),
		NetCostAmount:  uint256.NewInt(1_538_098),
	}

	hopBytes, err := EncodeYulRouterHop(info)
	require.NoError(t, err)
	require.Equal(t, mainnetYulRouterHopHex, hexutil.Encode(hopBytes[:]))

	takeParams, err := PackTakeParameters(
		*uint256.NewInt(1_538_098),
		false,
		true,
		-204_355,
		-204_355,
		true,
	)
	require.NoError(t, err)
	require.Equal(t, "0x0000000000000000000000000017783200000000000000000003fce1bdfce1bd", hexutil.Encode(takeParams[:]))

	calldata, err := EncodeCoreForwardCalldata(limitOrders, eth, usdc, takeParams)
	require.NoError(t, err)
	require.Len(t, calldata, 132)
	require.Equal(t, "0x101e8952", hexutil.Encode(calldata[:4]))
	require.Equal(t, limitOrders, common.BytesToAddress(calldata[4:36]))
	require.Equal(t, eth, common.BytesToAddress(calldata[36:68]))
	require.Equal(t, usdc, common.BytesToAddress(calldata[68:100]))
	require.Equal(t, takeParams[:], calldata[100:132])

	// Exact-out negative int128 packing round-trips through parseTakeLog.
	exactOutParams, err := PackTakeParameters(
		*uint256.NewInt(1_153_465_089_675_384),
		true,
		false,
		-204_355,
		-204_355,
		false,
	)
	require.NoError(t, err)
	neg, mag := decodeInt128(exactOutParams[0:16])
	require.True(t, neg)
	require.Equal(t, "1153465089675384", mag.Dec())
}
