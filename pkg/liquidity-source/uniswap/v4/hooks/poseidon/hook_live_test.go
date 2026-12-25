package poseidon

import (
	"math/big"
	"strings"
	"testing"

	"github.com/KyberNetwork/int256"

	"github.com/KyberNetwork/ethrpc"
	"github.com/ethereum/go-ethereum/accounts/abi"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/goccy/go-json"
	"github.com/holiman/uint256"
	"github.com/samber/lo"
	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	uniswapv3 "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/uniswap/v3"
	uniswapv4 "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/uniswap/v4"
	poolpkg "github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/testutil"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/valueobject"
)

// Elysium's Poseidon pool: wNVDAx (currency0, 18) / USDC (currency1, 6), dynamic fee, tick spacing 60.
const (
	livePoolID      = "0xffde9037cd09f013b7430cbae51d3b7a90ca24aab45f3c2444bce780bd45528f"
	livePoolManager = "0xE2e105d3F7209A9DA11f83cCf3E7398a753823F1"
	liveNVDA        = "0x11265018bf2d5a99fb71efae73ad670203c1df44"
	liveUSDC        = "0xb47c4c8f73f009cc0c0d3f92b388d13e293f0b65"
)

type poolKeyRPC struct {
	Currency0   common.Address
	Currency1   common.Address
	Fee         *big.Int
	TickSpacing *big.Int
	Hooks       common.Address
}

var liveKey = poolKeyRPC{common.HexToAddress(liveNVDA), common.HexToAddress(liveUSDC), big.NewInt(0x800000),
	big.NewInt(60), HookAddresses[0]}

// TestLiveFeeMatchesChain reads the pool at a pinned block (PoolManager storage and the hook's Track)
// and compares, at that block and its timestamp:
//   - the fee, gap and storm of both directions against the hook's quoteFee(key, sellsBase), and
//   - the simulator's swaps against the same pool simulated without the hook at the LP fee
//     beforeSwap overrides (fee - cut), less afterSwap's cut of the output.
//
// The pool is read here rather than through the v4 tracker: Elysium is an Arbitrum Orbit chain, where
// Multicall3 reports the parent chain's block.number, so a tracker pinning later reads to that number
// asks for a block the chain does not have. Run with:
//
//	ELYSIUM_RPC_URL=https://rpc.elysium.kinetiq.xyz go test ./pkg/liquidity-source/uniswap/v4/hooks/poseidon -run Live -v
func TestLiveFeeMatchesChain(t *testing.T) {
	live := testutil.DialLive(t, testutil.LiveURL(t, "ELYSIUM_RPC_URL"))
	ctx := t.Context()
	latest, err := live.Eth.BlockNumber(ctx)
	require.NoError(t, err)
	block := new(big.Int).SetUint64(latest - 2)
	header, err := live.Eth.HeaderByNumber(ctx, block)
	require.NoError(t, err)

	pm := common.HexToAddress(livePoolManager)
	staticExtra, _ := json.Marshal(uniswapv4.StaticExtra{Fee: 0x800000, TickSpacing: 60,
		HooksAddress: HookAddresses[0], PoolManager: &pm, Multicall3Address: testutil.Multicall3})
	p := entity.Pool{Address: livePoolID, Type: uniswapv4.DexType, Exchange: valueobject.ExchangeUniswapV4Poseidon,
		StaticExtra: string(staticExtra), BlockNumber: block.Uint64(),
		Timestamp: int64(header.Time), // the indexing clock (StaleCheck off) is the pool's timestamp
		Tokens: []*entity.PoolToken{{Address: liveNVDA, Decimals: 18, Swappable: true},
			{Address: liveUSDC, Decimals: 6, Swappable: true}}}
	param := &uniswapv4.HookParam{Cfg: &uniswapv4.Config{ChainID: valueobject.ChainIDElysium},
		RpcClient: live.Ethrpc, Pool: &p, HookAddress: HookAddresses[0], BlockNumber: block}
	base, ok := uniswapv4.GetHook(HookAddresses[0], param)
	require.True(t, ok)
	hookExtra, err := base.Track(ctx, param)
	require.NoError(t, err)
	v3Extra := readPool(t, live, block)
	p.Reserves = entity.PoolReserves{"1000000000000000000000000", "1000000000000"} // CL math reads ticks, not these
	extraBytes, _ := json.Marshal(uniswapv4.Extra{Extra: v3Extra, HookExtra: hookExtra})
	p.Extra = string(extraBytes)

	sim, err := uniswapv4.NewPoolSimulator(p, valueobject.ChainIDElysium)
	require.NoError(t, err)
	var extra uniswapv4.ExtraU256
	require.NoError(t, json.Unmarshal([]byte(p.Extra), &extra))
	var h Hook
	require.NoError(t, json.Unmarshal(extra.HookExtra, &h))
	sqrtP := extra.SqrtPriceX96
	t.Logf("block %d ts %d sqrtP %s cfg %+v sample %+v signals %+v cut %d", block, header.Time, sqrtP, h.Cfg,
		h.Sample, h.Signals, h.CutBps)

	for _, sellsBase := range []bool{true, false} {
		var out struct {
			Fee      *big.Int
			GapBps   *big.Int
			StormBps *big.Int
		}
		_, err := live.Ethrpc.NewRequest().SetContext(ctx).SetBlockNumber(block).AddCall(&ethrpc.Call{
			ABI: poseidonABI, Target: hexutil.Encode(HookAddresses[0][:]), Method: "quoteFee",
			Params: []any{liveKey, sellsBase}}, []any{&out}).Call()
		require.NoError(t, err)

		var gap, storm = "0", "0"
		if h.Signals.Mark != 0 {
			g, s := combine(&h.Cfg, &h.Signals, &h.Sample, sqrtP, header.Time)
			gap, storm = g.Dec(), s.Dec()
		}
		fee, cut := quoteFee(&h.Cfg, &h.Signals, &h.Sample, h.CutBps, h.HasTreasury, sqrtP, header.Time, sellsBase)
		t.Logf("sellsBase=%v chain fee %s gap %s storm %s | port fee %d gap %s storm %s cut %d", sellsBase,
			out.Fee, out.GapBps, out.StormBps, fee, gap, storm, cut)
		require.Equal(t, out.Fee.Uint64(), uint64(fee), "sellsBase=%v", sellsBase)
		require.Equal(t, out.GapBps.String(), gap)
		require.Equal(t, out.StormBps.String(), storm)

		// the simulator against plain CL math at fee - cut, less the cut of the output
		zeroForOne := sellsBase                                           // wNVDAx is currency0
		tokenIn, tokenOut, unit := liveNVDA, liveUSDC, "1000000000000000" // 0.001 wNVDAx
		if !zeroForOne {
			tokenIn, tokenOut, unit = liveUSDC, liveNVDA, "100000" // 0.1 USDC
		}
		bare := p
		bareStatic, _ := json.Marshal(uniswapv4.StaticExtra{Fee: fee - cut, TickSpacing: 60, PoolManager: &pm})
		bare.StaticExtra, bare.SwapFee = string(bareStatic), float64(fee-cut)
		bareExtraBytes, _ := json.Marshal(uniswapv4.Extra{Extra: v3Extra})
		bare.Extra = string(bareExtraBytes)
		plain, err := uniswapv4.NewPoolSimulator(bare, valueobject.ChainIDElysium)
		require.NoError(t, err)
		for _, mul := range []int64{1, 10, 100, 1000} {
			var amt uint256.Int
			amt.Mul(uint256.MustFromDecimal(unit), uint256.NewInt(uint64(mul)))
			res, err := sim.CalcAmtOut(poolpkg.CalcAmtOutParams{
				TokenAmountIn: poolpkg.TokenAmt{Token: tokenIn, Amount: amt}, TokenOut: tokenOut})
			if err != nil {
				t.Logf("  in %s: %v", &amt, err)
				continue
			}
			want, err := plain.CalcAmtOut(poolpkg.CalcAmtOutParams{
				TokenAmountIn: poolpkg.TokenAmt{Token: tokenIn, Amount: amt}, TokenOut: tokenOut})
			require.NoError(t, err)
			gross := &want.TokenAmountOut.Amount
			var take uint256.Int
			take.Div(take.Mul(gross, uint256.NewInt(uint64(cut))), uint256.NewInt(pips))
			require.Equal(t, new(uint256.Int).Sub(gross, &take).Dec(), res.TokenAmountOut.Amount.Dec())
			t.Logf("  in %s out %s (cut %s)", &amt, &res.TokenAmountOut.Amount, &take)
		}
	}
}

var extsloadABI = lo.Must(abi.JSON(strings.NewReader(`[{"inputs":[{"name":"slots","type":"bytes32[]"}],
	"name":"extsload","outputs":[{"name":"","type":"bytes32[]"}],"stateMutability":"view","type":"function"}]`)))

// readPool reads the pool's slot0, liquidity and every initialized tick from PoolManager storage at block.
func readPool(t *testing.T, live *testutil.LiveClient, block *big.Int) *uniswapv3.Extra {
	ctx := t.Context()
	id := common.HexToHash(livePoolID)
	var six [32]byte
	six[31] = 6
	base := new(big.Int).SetBytes(crypto.Keccak256(id[:], six[:]))
	slotAt := func(off int64) common.Hash { return common.BigToHash(new(big.Int).Add(base, big.NewInt(off))) }
	mapSlot := func(off, key int64) common.Hash {
		k := new(big.Int).SetInt64(key)
		if key < 0 {
			k.Add(k, new(big.Int).Lsh(big.NewInt(1), 256))
		}
		m := slotAt(off)
		return crypto.Keccak256Hash(common.BigToHash(k).Bytes(), m[:])
	}
	read := func(slots []common.Hash) [][]byte { // PoolManager.extsload(bytes32[]), one eth_call
		var words [][32]byte
		_, err := live.Ethrpc.NewRequest().SetContext(ctx).SetBlockNumber(block).AddCall(&ethrpc.Call{
			ABI: extsloadABI, Target: livePoolManager, Method: "extsload", Params: []any{slots}},
			[]any{&words}).Call()
		require.NoError(t, err)
		out := make([][]byte, len(words))
		for i := range words {
			out[i] = words[i][:]
		}
		return out
	}

	const spacing, maxTick = 60, 887272
	minWord, maxWord := int64(-maxTick/spacing-1)>>8, int64(maxTick/spacing)>>8
	slots := []common.Hash{slotAt(0), slotAt(3)}
	for w := minWord; w <= maxWord; w++ {
		slots = append(slots, mapSlot(5, w)) // tickBitmap
	}
	words := read(slots)
	slot0 := new(big.Int).SetBytes(words[0])
	sqrtP := new(big.Int).And(slot0, new(big.Int).Sub(new(big.Int).Lsh(big.NewInt(1), 160), big.NewInt(1)))
	tick := new(big.Int).Rsh(slot0, 160).Int64() & 0xffffff
	if tick >= 1<<23 {
		tick -= 1 << 24
	}
	var tickIdx []int64
	for i, w := range words[2:] {
		bitmap := new(big.Int).SetBytes(w)
		for bit := range 256 {
			if bitmap.Bit(bit) == 1 {
				tickIdx = append(tickIdx, ((minWord+int64(i))<<8+int64(bit))*spacing)
			}
		}
	}
	infoSlots := make([]common.Hash, len(tickIdx))
	for i, tk := range tickIdx {
		infoSlots[i] = mapSlot(4, tk) // ticks
	}
	extra := &uniswapv3.Extra{Liquidity: new(uint256.Int).SetBytes(words[1][16:]), SqrtPriceX96: uint256.MustFromBig(sqrtP),
		TickSpacing: spacing, Tick: lo.ToPtr(int(tick))}
	for i, info := range read(infoSlots) {
		net := new(big.Int).SetBytes(info[:16])
		if net.Bit(127) == 1 {
			net.Sub(net, new(big.Int).Lsh(big.NewInt(1), 128))
		}
		extra.Ticks = append(extra.Ticks, uniswapv3.Tick{Index: int(tickIdx[i]),
			LiquidityGross: new(uint256.Int).SetBytes(info[16:]), LiquidityNet: int256.MustFromBig(net)})
	}
	t.Logf("pool: sqrtP %s tick %d liquidity %s ticks %d", sqrtP, tick, extra.Liquidity, len(extra.Ticks))
	return extra
}
