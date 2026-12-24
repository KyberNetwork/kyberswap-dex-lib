package litepsm

import (
	"context"
	"math/big"
	"os"
	"strings"
	"testing"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/testutil"

	"github.com/KyberNetwork/ethrpc"
	gethabi "github.com/ethereum/go-ethereum/accounts/abi"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/ethclient"
	"github.com/ethereum/go-ethereum/ethclient/gethclient"
	"github.com/goccy/go-json"
	"github.com/holiman/uint256"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	sourcePool "github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	big256 "github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/big256"
)

// ethereum USDD psms: both vat-based, sharing usddJoin and vat. The gems (USDT, USDC) have 6 decimals, so the
// to18ConversionFactor is 1e12; the USDC psm also charges tin = 2e15 (0.2%) on a sell.
const (
	ethUsdd      = "0x4f8e5de400de08b164e7421b3ee387f461becd1a"
	ethUsddJoin  = "0x983dfef6d71862d809e239845da5a959492f63b8"
	ethVat       = "0xff77f6209239deb2c076179499f2346b0032097f"
	ethMulticall = "0xcA11bde05977b3631167028862bE2a173976CA11"
)

type ethPsm struct {
	name                     string
	psm, gemJoin, gem        string
	ilk                      string
	gemBalSlot, gemAllowSlot uint64
	tin                      int64 // sell fee [wad], read from the chain too
}

var ethPsms = []ethPsm{
	{
		name: "PSM-USDT-A", psm: "0xce355440c00014a229bbec030a2b8f8eb45a2897",
		gemJoin: "0x217e42ceb2eae9ecb788fdf0e31c806c531760a3", gem: "0xdac17f958d2ee523a2206206994597c13d831ec7",
		ilk: "0x50534d2d555344542d4100000000000000000000000000000000000000000000", gemBalSlot: 2, gemAllowSlot: 5,
	},
	{
		name: "PSM-USDC-A", psm: "0x12d0351f68035a41d13fc8324562e2d51b7a3b93",
		gemJoin: "0x9a7e1b324060db7342aea08c0dc56f55ced6f519", gem: "0xa0b86991c6218b36c1d19d4a2e9eb0ce3606eb48",
		ilk: "0x50534d2d555344432d4100000000000000000000000000000000000000000000", gemBalSlot: 9, gemAllowSlot: 10,
		tin: 2e15,
	},
}

// TestPoolTracker_UsddPsmEthereumLive runs the real tracker on both ethereum USDD psms and checks the decoded VatState
// against direct reads at the tracked block, then the buy/sell boundaries against eth_call of buyGem/sellGem by a
// funded sender. The USDC psm's ~10M USDD ilk-line headroom is probed above and below. Skipped unless
// ETHEREUM_RPC_ENDPOINT is set.
func TestPoolTracker_UsddPsmEthereumLive(t *testing.T) {
	rpc := os.Getenv("ETHEREUM_RPC_ENDPOINT")
	if rpc == "" {
		t.Skip("ETHEREUM_RPC_ENDPOINT not set")
	}
	ctx := context.Background()
	ec, err := ethclient.DialContext(ctx, rpc)
	require.NoError(t, err)
	t.Cleanup(ec.Close)
	gc := gethclient.New(ec.Client())
	swaps, err := gethabi.JSON(strings.NewReader(usddPsmSwapsABI))
	require.NoError(t, err)

	usddAddr := common.HexToAddress(ethUsdd)
	usddJoinAddr := common.HexToAddress(ethUsddJoin)
	vatAddr := common.HexToAddress(ethVat)
	one := big.NewInt(1)
	ray := big256.TenPow(27).ToBig()
	wad := big256.TenPow(18).ToBig()
	to18 := big256.TenPow(12).ToBig() // 6-dec gem -> 18

	for _, tc := range ethPsms {
		t.Run(tc.name, func(t *testing.T) {
			psm := common.HexToAddress(tc.psm)
			gemJoin := common.HexToAddress(tc.gemJoin)
			gemAddr := common.HexToAddress(tc.gem)
			ilk := common.HexToHash(tc.ilk)

			tracker := NewPoolTracker(&Config{PSMs: map[string]PSMConfig{
				tc.psm: {DaiSelector: 0x0c30bc02, IsMint: true, IsUsddPsm: true},
			}}, ethrpc.New(rpc).SetMulticallContract(common.HexToAddress(ethMulticall)))
			got, err := tracker.GetNewPoolState(ctx, entity.Pool{
				Address:     tc.psm,
				Exchange:    DexTypeLitePSM,
				Type:        DexTypeLitePSM,
				Reserves:    entity.PoolReserves{"0", "0"},
				Tokens:      []*entity.PoolToken{{Address: ethUsdd, Decimals: 18}, {Address: tc.gem, Decimals: 6}},
				StaticExtra: `{"mint":true,"gJ":"` + tc.gemJoin + `"}`,
			}, sourcePool.GetNewPoolStateParams{})
			require.NoError(t, err)
			block := big.NewInt(int64(got.BlockNumber))
			var extra Extra
			require.NoError(t, json.Unmarshal([]byte(got.Extra), &extra))
			require.NotNil(t, extra.Vat)
			vatState := extra.Vat
			t.Logf("%s block %d extra %s", tc.name, got.BlockNumber, got.Extra)

			read := func(target common.Address, method string, args ...any) []any {
				t.Helper()
				data, err := LitePSMABI.Pack(method, args...)
				require.NoError(t, err)
				out, err := ec.CallContract(ctx, callMsg(target, data), block)
				require.NoError(t, err, method)
				values, err := LitePSMABI.Methods[method].Outputs.Unpack(out)
				require.NoError(t, err, method)
				return values
			}
			assertSame := func(name string, got *uint256.Int, want *big.Int) {
				t.Helper()
				assert.Equal(t, 0, got.Cmp(big256.FromBig(want)), name)
			}
			readIlk := read(psm, litePSMMethodIlk)[0].([32]byte)
			require.Equal(t, ilk, common.BytesToHash(readIlk[:]), "ilk")
			require.Equal(t, usddJoinAddr, read(psm, litePSMMethodUsddJoin)[0].(common.Address), "usddJoin")
			require.Equal(t, vatAddr, read(psm, litePSMMethodVat)[0].(common.Address), "vat")
			urn := read(vatAddr, litePSMMethodUrns, ilk, psm)
			ilks := read(vatAddr, litePSMMethodIlks, ilk)
			assertSame("JoinBal", vatState.JoinBal, read(vatAddr, litePSMMethodUsdd, usddJoinAddr)[0].(*big.Int))
			assertSame("PsmBal", vatState.PsmBal, read(vatAddr, litePSMMethodUsdd, psm)[0].(*big.Int))
			assertSame("UrnInk", vatState.UrnInk, urn[0].(*big.Int))
			assertSame("UrnArt", vatState.UrnArt, urn[1].(*big.Int))
			assertSame("IlkArt", vatState.IlkArt, ilks[0].(*big.Int))
			assertSame("Rate", vatState.Rate, ilks[1].(*big.Int))
			require.NotZero(t, vatState.Rate.Sign(), "the ilk read is the psm's, not the zero ilk")
			assertSame("Spot", vatState.Spot, ilks[2].(*big.Int))
			assertSame("IlkLine", vatState.IlkLine, ilks[3].(*big.Int))
			assertSame("Dust", vatState.Dust, ilks[4].(*big.Int))
			assertSame("Debt", vatState.Debt, read(vatAddr, litePSMMethodDebt)[0].(*big.Int))
			assertSame("VatLine", vatState.VatLine, read(vatAddr, litePSMMethodLine)[0].(*big.Int))
			assertSame("SellEnabled", boolWord(vatState.SellEnabled), read(psm, litePSMMethodSellEnabled)[0].(*big.Int))
			assertSame("BuyEnabled", boolWord(vatState.BuyEnabled), read(psm, litePSMMethodBuyEnabled)[0].(*big.Int))
			assertSame("UsddLive", boolWord(vatState.UsddLive), read(usddJoinAddr, litePSMMethodLive)[0].(*big.Int))
			assertSame("VatLive", boolWord(vatState.VatLive), read(vatAddr, litePSMMethodLive)[0].(*big.Int))
			assertSame("GemLive", boolWord(vatState.GemLive), read(gemJoin, litePSMMethodLive)[0].(*big.Int))
			// tin/tout: the USDC psm charges tin = 2e15, the USDT psm none
			tin := read(psm, litePSMMethodTIn)[0].(*big.Int)
			assert.Equal(t, tc.tin, tin.Int64(), "tin")
			if tin.Sign() > 0 {
				assertSame("TIn", extra.TIn, tin)
			}

			p, err := NewPoolSimulator(got)
			require.NoError(t, err)
			require.Equal(t, to18.String(), p.To18ConversionFactor.ToBig().String(), "to18ConversionFactor")

			// swap calls the psm as a sender holding usddBal USDD and gemBal gem, allowing the psm (USDD) and the
			// gemJoin (gem); vatSlots replace Vat slots. It tells whether the call went through.
			max := common.BigToHash(big256.UMax.ToBig())
			swap := func(method string, gemAmt *big.Int, usddBal, gemBal *big.Int, vatSlots map[common.Hash]common.Hash) bool {
				t.Helper()
				data, err := swaps.Pack(method, senderAddr, gemAmt)
				require.NoError(t, err)
				state := map[common.Address]gethclient.OverrideAccount{
					usddAddr: {StateDiff: map[common.Hash]common.Hash{ // USDD balances slot 2, allowances slot 3
						storageSlot(senderAddr, 2): common.BigToHash(usddBal),
						allowanceSlot(3, psm):      max,
					}},
					gemAddr: {StateDiff: map[common.Hash]common.Hash{
						storageSlot(senderAddr, tc.gemBalSlot):  common.BigToHash(gemBal),
						allowanceSlot(tc.gemAllowSlot, gemJoin): max,
					}},
					vatAddr: {StateDiff: map[common.Hash]common.Hash{}},
				}
				for k, v := range vatSlots {
					state[vatAddr].StateDiff[k] = v
				}
				_, err = gc.CallContract(ctx, callMsg(psm, data), block, &state)
				t.Logf("%s %s(%s): %v", tc.name, method, gemAmt, err)
				return err == nil
			}
			quote := func(tokenIn string, amount *big.Int) (*sourcePool.CalcAmountOutResult, error) {
				t.Helper()
				tokenOut := tc.gem
				if tokenIn == tc.gem {
					tokenOut = ethUsdd
				}
				return testutil.LegacySim{IPoolSim: p}.CalcAmountOut(sourcePool.CalcAmountOutParams{
					TokenAmountIn: sourcePool.TokenAmount{Token: tokenIn, Amount: amount},
					TokenOut:      tokenOut,
				})
			}

			// (a) a small buy of 1 gem unit (tout = 0): the quote's gem output is what the chain pays, one unit more
			// does not fit the 1e12 USDD the sender holds.
			smallGem := big.NewInt(1) // 1 gem unit, 6 dec
			smallUsdd := new(big.Int).Set(to18)
			res, err := quote(ethUsdd, smallUsdd)
			require.NoError(t, err)
			assert.Equal(t, smallGem.String(), res.TokenAmountOut.Amount.String(), "buy out = in / 1e12")
			assert.True(t, swap("buyGem", smallGem, smallUsdd, new(big.Int), nil))
			assert.False(t, swap("buyGem", new(big.Int).Add(smallGem, one), smallUsdd, new(big.Int), nil))

			// (b) sell 1 gem unit: the quote's USDD output is gemAmt18 minus the tin fee, and the chain pays it.
			oneGem := big.NewInt(1e6) // 1 whole gem unit, 6 dec
			res, err = quote(tc.gem, oneGem)
			require.NoError(t, err)
			wantOut := new(big.Int).Set(big.NewInt(1e18))
			if tc.tin > 0 {
				fee := new(big.Int).Div(new(big.Int).Mul(big.NewInt(1e18), big.NewInt(tc.tin)), wad)
				wantOut.Sub(wantOut, fee)
			}
			assert.Equal(t, wantOut.String(), res.TokenAmountOut.Amount.String(), "sell out = gemAmt18 - tin fee")
			assert.True(t, swap("sellGem", oneGem, new(big.Int), oneGem, nil))
			assert.False(t, swap("sellGem", new(big.Int).Add(oneGem, one), new(big.Int), oneGem, nil))

			// (c) a buy at the binding Vat limit: on ethereum the urn ink/art binds (the urns are small), one gem
			// unit more errors on both sides. The join's vat balance and the gemJoin's gem balance are looser here.
			joinWad := new(big.Int).Div(vatState.JoinBal.ToBig(), ray)
			maxBuy18 := new(big.Int).Set(vatState.UrnInk.ToBig())
			if v := vatState.UrnArt.ToBig(); v.Cmp(maxBuy18) < 0 {
				maxBuy18 = v
			}
			if joinWad.Cmp(maxBuy18) < 0 {
				maxBuy18 = joinWad
			}
			if g := new(big.Int).Mul(p.GemBal.ToBig(), to18); g.Cmp(maxBuy18) < 0 {
				maxBuy18 = g
			}
			maxBuyGem := new(big.Int).Div(maxBuy18, to18)
			maxBuyUsdd := new(big.Int).Mul(maxBuyGem, to18)
			t.Logf("%s buy limit: %s gem (%s USDD)", tc.name, maxBuyGem, maxBuyUsdd)
			res, err = quote(ethUsdd, maxBuyUsdd)
			require.NoError(t, err, "buy at the limit")
			assert.Equal(t, maxBuyGem.String(), res.TokenAmountOut.Amount.String())
			_, err = quote(ethUsdd, new(big.Int).Add(maxBuyUsdd, to18))
			require.ErrorIs(t, err, ErrInsufficientGemBalance, "buy above the urn limit")
			assert.True(t, swap("buyGem", maxBuyGem, maxBuyUsdd, new(big.Int), nil), "buy at the limit")
			assert.False(t, swap("buyGem", new(big.Int).Add(maxBuyGem, one), maxBuyUsdd, new(big.Int), nil), "buy above the limit")

			// (d) a sell above the debt-ceiling headroom errors; the USDC psm's ilk line binds at ~10M USDD.
			// headroom18 = min((ilk.line - Art*rate)/rate, (vat.Line - debt)/rate); gemAmt is 6-dec.
			ilkHead := new(big.Int).Div(new(big.Int).Sub(vatState.IlkLine.ToBig(), new(big.Int).Mul(vatState.IlkArt.ToBig(), vatState.Rate.ToBig())), vatState.Rate.ToBig())
			vatHead := new(big.Int).Div(new(big.Int).Sub(vatState.VatLine.ToBig(), vatState.Debt.ToBig()), vatState.Rate.ToBig())
			headroom18 := ilkHead
			if vatHead.Cmp(headroom18) < 0 {
				headroom18 = vatHead
			}
			maxGem := new(big.Int).Div(headroom18, to18)
			t.Logf("%s sell headroom: ilk %s gem, vat %s gem -> max %s gem", tc.name,
				new(big.Int).Div(ilkHead, to18), new(big.Int).Div(vatHead, to18), maxGem)
			_, err = quote(tc.gem, maxGem)
			require.NoError(t, err, "sell at the headroom")
			assert.True(t, swap("sellGem", maxGem, new(big.Int), maxGem, nil), "sell at the headroom")
			overGem := new(big.Int).Add(maxGem, one)
			_, err = quote(tc.gem, overGem)
			require.ErrorIs(t, err, ErrVatCeilingExceeded, "sell above the headroom")
			assert.False(t, swap("sellGem", overGem, new(big.Int), overGem, nil), "sell above the headroom")
		})
	}
}
