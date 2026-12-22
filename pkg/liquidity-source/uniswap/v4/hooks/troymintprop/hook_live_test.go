package troymintprop

import (
	"errors"
	"math/big"
	"testing"
	"time"

	"github.com/KyberNetwork/ethrpc"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/goccy/go-json"
	"github.com/holiman/uint256"
	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	uniswapv4 "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/uniswap/v4"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/testutil"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/valueobject"
)

// Elysium's Troy Mint market: USDC (currency0, 6) / eNVDA (currency1, 18), fee 0, tick spacing 60.
const (
	livePoolID      = "0x1c37d19f4304ea5289ab3bfa555acebef91d17595289273ca06ce6aa301f3020"
	livePoolManager = "0xE2e105d3F7209A9DA11f83cCf3E7398a753823F1"
	liveUSDC        = "0xb47c4c8f73f009cc0c0d3f92b388d13e293f0b65"
	liveENVDA       = "0xe4953c5802ed0a29d55ceec6cfa0721d00c024ef"
)

type poolKeyRPC struct {
	Currency0   common.Address
	Currency1   common.Address
	Fee         *big.Int
	TickSpacing *big.Int
	Hooks       common.Address
}

func livePool() *entity.Pool {
	pm := common.HexToAddress(livePoolManager)
	staticExtra, _ := json.Marshal(uniswapv4.StaticExtra{Fee: 0, TickSpacing: 60, HooksAddress: HookAddresses[0],
		PoolManager: &pm, Multicall3Address: testutil.Multicall3})
	return &entity.Pool{Address: livePoolID, Exchange: valueobject.ExchangeUniswapV4TroyMintProp,
		Type: uniswapv4.DexType, StaticExtra: string(staticExtra),
		Tokens: []*entity.PoolToken{{Address: liveUSDC, Decimals: 6, Swappable: true},
			{Address: liveENVDA, Decimals: 18, Swappable: true}}}
}

// TestLiveQuoteMatchesChain tracks the market at a pinned block and compares the port's exact-in output
// against the hook's own quote(key, buy, true, amount) at that block, both directions, across sizes;
// sizes the swap path refuses must hit one of its caps, which quote() does not check. Run with:
//
//	ELYSIUM_RPC_URL=https://rpc.elysium.kinetiq.xyz go test ./pkg/liquidity-source/uniswap/v4/hooks/troymintprop -run Live -v
func TestLiveQuoteMatchesChain(t *testing.T) {
	live := testutil.DialLive(t, testutil.LiveURL(t, "ELYSIUM_RPC_URL"))
	ctx := t.Context()
	latest, err := live.Eth.BlockNumber(ctx)
	require.NoError(t, err)
	block := new(big.Int).SetUint64(latest - 2)
	header, err := live.Eth.HeaderByNumber(ctx, block)
	require.NoError(t, err)

	pool := livePool()
	param := &uniswapv4.HookParam{Cfg: &uniswapv4.Config{ChainID: valueobject.ChainIDElysium},
		RpcClient: live.Ethrpc, Pool: pool, HookAddress: HookAddresses[0], BlockNumber: block,
		QuoteAt: int64(header.Time)}
	base, ok := uniswapv4.GetHook(HookAddresses[0], param)
	require.True(t, ok)
	raw, err := base.Track(ctx, param)
	require.NoError(t, err)
	param.HookExtra = uniswapv4.HookExtra(raw)
	hk, _ := uniswapv4.GetHook(HookAddresses[0], param)
	h := hk.(*Hook)
	t.Logf("block %d ts %d open %v mark %d expiry %d float %s outstanding %s used %s market %+v", block, header.Time,
		isOpen(header.Time, h.State.OpenMin, h.State.CloseMin), h.State.Mark, h.State.MarkExpiry,
		h.State.Float.Dec(), h.State.Outstanding.Dec(), h.State.BlockUsed.Dec(), h.Market)
	require.True(t, h.Market.Set)
	require.NotZero(t, h.State.Mark)

	key := poolKeyRPC{common.HexToAddress(liveUSDC), common.HexToAddress(liveENVDA), big.NewInt(0), big.NewInt(60),
		HookAddresses[0]}
	sizes := map[bool][]string{ // buy: USDC in; sell: eNVDA in
		true:  {"1", "37", "1000", "999999", "1000000", "12345678", "99000000", "100000001", "400000000"},
		false: {"1", "1000000000", "12345678901234", "1000000000000000", "123456789012345678", "700000000000000000"},
	}
	compared := 0
	for _, buy := range []bool{true, false} {
		for _, s := range sizes[buy] {
			amount := uint256.MustFromDecimal(s)
			var out struct {
				Out       *big.Int
				SpreadBps uint16
				Mark      uint64
			}
			_, err := live.Ethrpc.NewRequest().SetContext(ctx).SetBlockNumber(block).AddCall(&ethrpc.Call{
				ABI: troyMintABI, Target: hexutil.Encode(HookAddresses[0][:]), Method: "quote",
				Params: []any{key, buy, true, amount.ToBig()}}, []any{&out}).Call()
			require.NoError(t, err)
			zeroForOne := buy // USDC is currency0: paying USDC is zeroForOne
			got, simErr := h.quote(zeroForOne, amount, header.Time)
			if out.Out.Sign() == 0 { // quote() returns 0 where the swap reverts ZeroAmount
				require.ErrorIs(t, simErr, ErrZeroAmount, "buy=%v amount=%s", buy, s)
				t.Logf("buy=%v amount=%s: chain quote 0, swap refused: %v", buy, s, simErr)
				continue
			}
			require.Equal(t, h.State.Mark, out.Mark)
			require.Equal(t, uint64(spreadAt(&h.Market, &h.State, header.Time)), uint64(out.SpreadBps))
			if simErr != nil {
				require.True(t, errors.Is(simErr, ErrSwapTooLarge) || errors.Is(simErr, ErrBlockCapHit) ||
					errors.Is(simErr, ErrSupplyCapHit) || errors.Is(simErr, ErrNoLiquidity),
					"buy=%v amount=%s: %v", buy, s, simErr)
				t.Logf("buy=%v amount=%s: chain quote %s, swap refused: %v", buy, s, out.Out, simErr)
				continue
			}
			want := got.tokens
			if !buy {
				want = got.quoteAmt
			}
			require.Equal(t, out.Out.String(), want.Dec(), "buy=%v amount=%s", buy, s)
			t.Logf("buy=%v amount=%s out=%s (match)", buy, s, want.Dec())
			compared++
			time.Sleep(100 * time.Millisecond)
		}
	}
	require.Greater(t, compared, 4)
}
