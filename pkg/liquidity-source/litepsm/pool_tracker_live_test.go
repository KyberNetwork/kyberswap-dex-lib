package litepsm

import (
	"context"
	"math/big"
	"os"
	"strings"
	"testing"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/testutil"

	"github.com/KyberNetwork/ethrpc"
	"github.com/ethereum/go-ethereum"
	gethabi "github.com/ethereum/go-ethereum/accounts/abi"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"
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

const usddPsmSwapsABI = `[
{"name":"buyGem","type":"function","inputs":[{"name":"usr","type":"address"},{"name":"gemAmt","type":"uint256"}],"outputs":[]},
{"name":"sellGem","type":"function","inputs":[{"name":"usr","type":"address"},{"name":"gemAmt","type":"uint256"}],"outputs":[]}]`

var senderAddr = common.HexToAddress("0x000000000000000000000000000000000000dEaD")

// storageSlot is the key of the value for addr at slot n of a contract's storage (Solidity mapping key).
func storageSlot(addr common.Address, n uint64) common.Hash {
	addrWord := common.LeftPadBytes(addr.Bytes(), 32)
	return crypto.Keccak256Hash(append(addrWord, common.LeftPadBytes(new(big.Int).SetUint64(n).Bytes(), 32)...))
}

// bytes32Slot is the key of the value for key at slot n of a contract's storage (Solidity mapping key).
func bytes32Slot(key [32]byte, n uint64) common.Hash {
	return crypto.Keccak256Hash(append(append(make([]byte, 0, 64), key[:]...), common.LeftPadBytes(new(big.Int).SetUint64(n).Bytes(), 32)...))
}

// allowanceSlot is the key of the sender's allowance of spender in an ERC20 whose allowances are at slot n.
func allowanceSlot(n uint64, spender common.Address) common.Hash {
	spenderWord := common.LeftPadBytes(spender.Bytes(), 32)
	return crypto.Keccak256Hash(append(spenderWord, storageSlot(senderAddr, n).Bytes()...))
}

func callMsg(to common.Address, data []byte) ethereum.CallMsg {
	return ethereum.CallMsg{From: senderAddr, To: &to, Data: data, Gas: 5_000_000}
}

// TestPoolTracker_UsddPsmLive tracks the bsc UsddPsm as pool-service holds it (listed before the Vat was read, so
// no vat data in StaticExtra) and checks the result against the chain at the tracked block: the Vat state against
// direct reads, and the quotes against buyGem/sellGem called by a funded sender. Skipped unless BSC_RPC_ENDPOINT
// is set.
func TestPoolTracker_UsddPsmLive(t *testing.T) {
	rpc := os.Getenv("BSC_RPC_ENDPOINT")
	if rpc == "" {
		t.Skip("BSC_RPC_ENDPOINT not set")
	}
	ctx := context.Background()
	ec, err := ethclient.DialContext(ctx, rpc)
	require.NoError(t, err)
	t.Cleanup(ec.Close)
	gc := gethclient.New(ec.Client())

	tracker := NewPoolTracker(&Config{PSMs: map[string]PSMConfig{
		bscPsm.String(): {DaiSelector: 0x0c30bc02, IsMint: true, IsUsddPsm: true},
	}}, ethrpc.New(rpc).SetMulticallContract(common.HexToAddress("0xca11bde05977b3631167028862be2a173976ca11")))
	got, err := tracker.GetNewPoolState(ctx, entity.Pool{
		Address:     strings.ToLower(bscPsm.String()),
		Exchange:    DexTypeLitePSM,
		Type:        DexTypeLitePSM,
		Reserves:    entity.PoolReserves{"0", "0"},
		Tokens:      []*entity.PoolToken{{Address: usdd, Decimals: 18}, {Address: usdt, Decimals: 18}},
		StaticExtra: `{"mint":true,"gJ":"0xe229fda620b8a9b98ef184830ee3063f0f86b790"}`,
	}, sourcePool.GetNewPoolStateParams{})
	require.NoError(t, err)
	block := big.NewInt(int64(got.BlockNumber))
	var extra Extra
	require.NoError(t, json.Unmarshal([]byte(got.Extra), &extra))
	require.NotNil(t, extra.Vat)
	t.Logf("block %d extra %s", got.BlockNumber, got.Extra)
	vatState := extra.Vat

	// direct reads at the tracked block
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
	ilk := read(bscPsm, litePSMMethodIlk)[0].([32]byte)
	require.Equal(t, bscPsmIlk, common.BytesToHash(ilk[:]), "ilk")
	require.Equal(t, bscUsddJoin, read(bscPsm, litePSMMethodUsddJoin)[0].(common.Address), "usddJoin")
	require.Equal(t, bscVat, read(bscPsm, litePSMMethodVat)[0].(common.Address), "vat")
	assertSame := func(name string, got *uint256.Int, want *big.Int) {
		t.Helper()
		assert.Equal(t, 0, got.Cmp(big256.FromBig(want)), name)
	}
	urn := read(bscVat, litePSMMethodUrns, ilk, bscPsm)
	ilks := read(bscVat, litePSMMethodIlks, ilk)
	assertSame("JoinBal", vatState.JoinBal, read(bscVat, litePSMMethodUsdd, bscUsddJoin)[0].(*big.Int))
	assertSame("PsmBal", vatState.PsmBal, read(bscVat, litePSMMethodUsdd, bscPsm)[0].(*big.Int))
	assertSame("UrnInk", vatState.UrnInk, urn[0].(*big.Int))
	assertSame("UrnArt", vatState.UrnArt, urn[1].(*big.Int))
	assertSame("IlkArt", vatState.IlkArt, ilks[0].(*big.Int))
	assertSame("Rate", vatState.Rate, ilks[1].(*big.Int))
	require.NotZero(t, vatState.Rate.Sign(), "the ilk read is the psm's, not the zero ilk")
	assertSame("Spot", vatState.Spot, ilks[2].(*big.Int))
	assertSame("IlkLine", vatState.IlkLine, ilks[3].(*big.Int))
	assertSame("Dust", vatState.Dust, ilks[4].(*big.Int))
	assertSame("Debt", vatState.Debt, read(bscVat, litePSMMethodDebt)[0].(*big.Int))
	assertSame("VatLine", vatState.VatLine, read(bscVat, litePSMMethodLine)[0].(*big.Int))
	one := big.NewInt(1)
	assertSame("SellEnabled", boolWord(vatState.SellEnabled), read(bscPsm, litePSMMethodSellEnabled)[0].(*big.Int))
	assertSame("BuyEnabled", boolWord(vatState.BuyEnabled), read(bscPsm, litePSMMethodBuyEnabled)[0].(*big.Int))
	assertSame("UsddLive", boolWord(vatState.UsddLive), read(bscUsddJoin, litePSMMethodLive)[0].(*big.Int))
	assertSame("VatLive", boolWord(vatState.VatLive), read(bscVat, litePSMMethodLive)[0].(*big.Int))
	assertSame("GemLive", boolWord(vatState.GemLive), read(bscGemJoin, litePSMMethodLive)[0].(*big.Int))

	// quotes against the psm's swaps at the same block
	p, err := NewPoolSimulator(got)
	require.NoError(t, err)
	quote := func(tokenIn string, amount *big.Int) *sourcePool.CalcAmountOutResult {
		t.Helper()
		tokenOut := usdt
		if tokenIn == usdt {
			tokenOut = usdd
		}
		res, err := testutil.LegacySim{IPoolSim: p}.CalcAmountOut(sourcePool.CalcAmountOutParams{
			TokenAmountIn: sourcePool.TokenAmount{Token: tokenIn, Amount: amount},
			TokenOut:      tokenOut,
		})
		require.NoError(t, err)
		return res
	}
	swaps, err := gethabi.JSON(strings.NewReader(usddPsmSwapsABI))
	require.NoError(t, err)
	// swap calls the psm as a sender holding exactly usddBal USDD and usdtBal USDT, allowing the psm and the gemJoin;
	// vatSlots replace Vat slots. It tells whether the call went through.
	swap := func(method string, gemAmt *big.Int, usddBal, usdtBal *uint256.Int, vatSlots map[common.Hash]common.Hash) bool {
		t.Helper()
		data, err := swaps.Pack(method, senderAddr, gemAmt)
		require.NoError(t, err)
		max := common.BigToHash(big256.UMax.ToBig())
		// every slot is set in the contract that holds it
		state := map[common.Address]gethclient.OverrideAccount{
			common.HexToAddress(usdd): {StateDiff: map[common.Hash]common.Hash{ // balances: slot 2, allowances: slot 3
				storageSlot(senderAddr, 2): common.BigToHash(usddBal.ToBig()),
				allowanceSlot(3, bscPsm):   max,
			}},
			usdtAddr: {StateDiff: map[common.Hash]common.Hash{ // balances: slot 1, allowances: slot 2
				storageSlot(senderAddr, 1):   common.BigToHash(usdtBal.ToBig()),
				allowanceSlot(2, bscGemJoin): max,
			}},
			bscVat: {StateDiff: map[common.Hash]common.Hash{}},
		}
		for k, v := range vatSlots {
			state[bscVat].StateDiff[k] = v
		}
		_, err = gc.CallContract(ctx, callMsg(bscPsm, data), block, &state)
		t.Logf("%s(%s): %v", method, gemAmt, err)
		return err == nil
	}
	u256 := func(i int64) *uint256.Int { return uint256.NewInt(uint64(i)) }

	// (a) a buy and a sell that pass: the quote's output is what the chain pays out, one unit more does not fit
	// the quoted input, and a sell pays no more than its quote
	oneGem := big.NewInt(1e18)
	res := quote(usdd, oneGem)
	assert.Equal(t, oneGem.String(), res.TokenAmountOut.Amount.String(), "tout is 0: out = in")
	assert.True(t, swap("buyGem", res.TokenAmountOut.Amount, uint256.MustFromBig(oneGem), new(uint256.Int), nil))
	assert.False(t, swap("buyGem", new(big.Int).Add(res.TokenAmountOut.Amount, one), uint256.MustFromBig(oneGem),
		new(uint256.Int), nil))

	quote(usdt, oneGem)
	assert.True(t, swap("sellGem", oneGem, new(uint256.Int), u256(1e18), nil))
	assert.False(t, swap("sellGem", new(big.Int).Add(oneGem, one), new(uint256.Int), u256(1e18), nil))
	// a sell is paid from the psm's vat balance, not the join's: with the rate one rad below RAY, frob credits
	// gemAmt * rate and usddJoin.exit moves gemAmt * RAY out of the psm's balance, which has to make up gemAmt
	rayMinusOne := common.BigToHash(new(big.Int).Sub(big256.TenPow(27).ToBig(), one))
	vatSlots := map[common.Hash]common.Hash{
		common.BigToHash(new(big.Int).Add(bytes32Slot(bscPsmIlk, 2).Big(), one)): rayMinusOne, // vat.ilks(ilk).rate
		storageSlot(bscPsm, 5): common.BigToHash(new(big.Int).Sub(oneGem, one)), // vat.usdd(psm)
	}
	assert.False(t, swap("sellGem", oneGem, new(uint256.Int), u256(1e18), vatSlots), "psm balance one rad short")
	vatSlots[storageSlot(bscPsm, 5)] = common.BigToHash(oneGem)
	assert.True(t, swap("sellGem", oneGem, new(uint256.Int), u256(1e18), vatSlots), "psm balance makes up gemAmt")
	vatSlots[storageSlot(bscPsm, 5)] = common.BigToHash(new(big.Int)) // the join's balance cannot pay for the psm
	vatSlots[storageSlot(bscUsddJoin, 5)] = common.BigToHash(new(big.Int).Exp(big.NewInt(10), big.NewInt(60), nil))
	assert.False(t, swap("sellGem", oneGem, new(uint256.Int), u256(1e18), vatSlots), "join cannot pay for the psm")
	// the simulator draws the same line from the same state
	quoteSell := func(rate, psmBal *big.Int) error {
		t.Helper()
		var mod Extra
		require.NoError(t, json.Unmarshal([]byte(got.Extra), &mod))
		mod.Vat.Rate, mod.Vat.PsmBal = big256.FromBig(rate), big256.FromBig(psmBal)
		b, err := json.Marshal(mod)
		require.NoError(t, err)
		modified := got
		modified.Extra = string(b)
		p2, err := NewPoolSimulator(modified)
		require.NoError(t, err)
		_, err = testutil.LegacySim{IPoolSim: p2}.CalcAmountOut(sourcePool.CalcAmountOutParams{
			TokenAmountIn: sourcePool.TokenAmount{Token: usdt, Amount: oneGem}, TokenOut: usdd,
		})
		return err
	}
	rateMinusOne := new(big.Int).Sub(big256.TenPow(27).ToBig(), one)
	assert.ErrorIs(t, quoteSell(rateMinusOne, new(big.Int).Sub(oneGem, one)), ErrInsufficientDAIBalance)
	assert.NoError(t, quoteSell(rateMinusOne, oneGem))

	// (b) a buy above vat.usdd(usddJoin) / RAY fails on both sides, one less passes
	aboveCap := new(big.Int).Add(new(big.Int).Div(vatState.JoinBal.ToBig(), big256.TenPow(27).ToBig()), one)
	_, err = testutil.LegacySim{IPoolSim: p}.CalcAmountOut(sourcePool.CalcAmountOutParams{
		TokenAmountIn: sourcePool.TokenAmount{Token: usdd, Amount: aboveCap},
		TokenOut:      usdt,
	})
	require.ErrorIs(t, err, ErrInsufficientDAIBalance)
	assert.False(t, swap("buyGem", aboveCap, uint256.MustFromBig(aboveCap), new(uint256.Int), nil))
	assert.True(t, swap("buyGem", new(big.Int).Sub(aboveCap, one), uint256.MustFromBig(aboveCap), new(uint256.Int), nil))
}

func boolWord(b bool) *uint256.Int {
	if b {
		return uint256.NewInt(1)
	}
	return new(uint256.Int)
}
