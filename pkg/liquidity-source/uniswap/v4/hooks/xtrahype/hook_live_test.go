package xtrahype

import (
	"math/big"
	"testing"

	"github.com/ethereum/go-ethereum"
	"github.com/ethereum/go-ethereum/common"
	"github.com/holiman/uint256"
	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	uniswapv4 "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/uniswap/v4"
	abiutil "github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/abi"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/testutil"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/valueobject"
)

// Live tests read Kinetiq Elysium (99901); they are skipped in CI and without the endpoint. Run with:
//
//	ELYSIUM_RPC_URL=https://rpc.elysium.kinetiq.xyz go test ./pkg/liquidity-source/uniswap/v4/hooks/xtrahype/ -run Live -v
const elysiumRPCEnv = "ELYSIUM_RPC_URL"

var (
	liveStateView = common.HexToAddress("0x27eD73aE0652fdCf71d6793412A7525f32bE9dfE")
	liveUSDC      = common.HexToAddress("0xb47c4C8F73F009CC0C0d3f92B388d13E293F0B65")
	liveWHYPE     = common.HexToAddress("0xbA876237B0F021A6c6D852d6c26E107997cC5E81")
	liveExecutor  = common.HexToAddress("0x6131B5fae19EA4f9D964eAc0408E4408b66337b5") // any non-exempt caller
)

var liveABI = abiutil.MustParseABI([]byte(`[
{"type":"function","name":"getSlot0","stateMutability":"view","inputs":[{"name":"poolId","type":"bytes32"}],"outputs":[{"name":"sqrtPriceX96","type":"uint160"},{"name":"tick","type":"int24"},{"name":"protocolFee","type":"uint24"},{"name":"lpFee","type":"uint24"}]},
{"type":"function","name":"getCurrentFee","stateMutability":"view","inputs":[{"name":"key","type":"tuple","components":[{"name":"currency0","type":"address"},{"name":"currency1","type":"address"},{"name":"fee","type":"uint24"},{"name":"tickSpacing","type":"int24"},{"name":"hooks","type":"address"}]},{"name":"params","type":"tuple","components":[{"name":"zeroForOne","type":"bool"},{"name":"amountSpecified","type":"int256"},{"name":"sqrtPriceLimitX96","type":"uint160"}]},{"name":"sender","type":"address"}],"outputs":[{"name":"fee","type":"uint24"}]}
]`))

type liveKey struct {
	Currency0   common.Address
	Currency1   common.Address
	Fee         *big.Int
	TickSpacing *big.Int
	Hooks       common.Address
}

type liveSwapParams struct {
	ZeroForOne        bool
	AmountSpecified   *big.Int
	SqrtPriceLimitX96 *big.Int
}

// The tracked state prices every swap at the fee the hook's own getCurrentFee gives at the same block.
func TestLiveFeeMatchesGetCurrentFee(t *testing.T) {
	live := testutil.DialLive(t, testutil.LiveURL(t, elysiumRPCEnv))
	ctx := t.Context()
	header, err := live.Eth.HeaderByNumber(ctx, nil)
	require.NoError(t, err)
	block := header.Number

	call := func(to common.Address, method string, args ...any) []any {
		data, err := liveABI.Pack(method, args...)
		require.NoError(t, err)
		res, err := live.Eth.CallContract(ctx, ethereum.CallMsg{To: &to, Data: data}, block)
		require.NoError(t, err)
		out, err := liveABI.Unpack(method, res)
		require.NoError(t, err)
		return out
	}

	p := entity.Pool{Address: livePoolID.Hex(), Tokens: []*entity.PoolToken{
		{Address: liveUSDC.Hex(), Decimals: 6}, {Address: liveWHYPE.Hex(), Decimals: 18}}}
	h := &Hook{BaseHook: uniswapv4.BaseHook{Exchange: DexType}}
	_, err = h.Track(ctx, &uniswapv4.HookParam{Cfg: &uniswapv4.Config{ChainID: valueobject.ChainIDElysium},
		RpcClient: live.Ethrpc, Pool: &p, HookAddress: HookAddresses[0], BlockNumber: block})
	require.NoError(t, err)
	require.True(t, h.Live)
	h.quoteAt = int64(header.Time)
	t.Logf("tracked at block %v: %+v refOut=%v expiry=%d (block time %d)", block, h.Config, h.RefOut, h.RefExpiry,
		header.Time)

	sqrtP := call(liveStateView, "getSlot0", livePoolID)[0].(*big.Int)
	key := liveKey{liveUSDC, liveWHYPE, big.NewInt(0x800000), big.NewInt(10), HookAddresses[0]}
	for _, zeroForOne := range []bool{true, false} {
		// Each side of the live size thresholds (10k USDC, 150 WHYPE), in either token's units.
		for _, amount := range []string{"1000000", "9999000000", "10000000000", "1000000000000000000",
			"149000000000000000000", "150000000000000000000"} {
			in, _ := new(big.Int).SetString(amount, 10)
			chain := call(HookAddresses[0], "getCurrentFee", key,
				liveSwapParams{zeroForOne, new(big.Int).Neg(in), big.NewInt(0)}, liveExecutor)[0].(*big.Int)
			res, err := h.BeforeSwap(&uniswapv4.BeforeSwapParams{CalcOut: true, ZeroForOne: zeroForOne,
				AmountSpecified: in, SqrtPriceX96: uint256.MustFromBig(sqrtP)})
			require.NoError(t, err)
			require.Equal(t, chain.Uint64(), uint64(res.SwapFee&^uniswapv4.OverrideFeeFlag), "zfo=%v in=%s",
				zeroForOne, amount)
		}
	}
}
