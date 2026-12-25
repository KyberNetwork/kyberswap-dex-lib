package fxdx

import (
	"context"
	"math/big"
	"os"
	"strings"
	"testing"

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
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/testutil"
)

// optimismVault is the fxDX vault whose FeeUtilsV2 whitelist has mixed relativePnlLists lengths [6,6,0,0,6,6].
const optimismVault = "0x10235996C4DAbCE8430a71Cbc06571bd475A1d0C"

const vaultSwapABI = `[{"name":"swap","type":"function","stateMutability":"nonpayable",
"inputs":[{"name":"_tokenIn","type":"address"},{"name":"_tokenOut","type":"address"},{"name":"_receiver","type":"address"}],
"outputs":[{"name":"","type":"uint256"}]}]`

// TestFeeUtilsV2ReaderLive runs the real tracker on the optimism vault and checks the fixed fee reader against the
// chain at the tracked block: per-token tax/swap bps against the FeeUtilsV2 getters, GetSwapFeeBasisPoints for two
// pairs against getSwapFeeBasisPoints, and one 100-USDT->WETH quote against vault.swap. Skipped unless
// OPTIMISM_RPC_ENDPOINT is set.
func TestFeeUtilsV2ReaderLive(t *testing.T) {
	rpc := os.Getenv("OPTIMISM_RPC_ENDPOINT")
	if rpc == "" {
		t.Skip("OPTIMISM_RPC_ENDPOINT not set")
	}
	ctx := context.Background()
	ec, err := ethclient.DialContext(ctx, rpc)
	require.NoError(t, err)
	t.Cleanup(ec.Close)
	gc := gethclient.New(ec.Client())

	client := ethrpc.New(rpc).SetMulticallContract(common.HexToAddress("0xcA11bde05977b3631167028862bE2a173976CA11"))
	tracker, err := NewPoolTracker(&Config{DexID: DexTypeFxdx, VaultAddress: optimismVault}, client)
	require.NoError(t, err)
	got, err := tracker.GetNewPoolState(ctx, entity.Pool{Address: strings.ToLower(optimismVault)}, pool.GetNewPoolStateParams{})
	require.NoError(t, err)
	block := new(big.Int).SetUint64(got.BlockNumber)
	t.Logf("tracked block %d", got.BlockNumber)

	var extra Extra
	require.NoError(t, json.Unmarshal([]byte(got.Extra), &extra))
	feeUtils := extra.FeeUtils
	feeUtils.Vault = extra.Vault

	// direct reads at the tracked block
	read := func(target common.Address, method string, args ...any) []any {
		t.Helper()
		data, err := feeUtilsABI.Pack(method, args...)
		require.NoError(t, err)
		out, err := ec.CallContract(ctx, ethereum.CallMsg{To: &target, Data: data}, block)
		require.NoError(t, err, method)
		values, err := feeUtilsABI.Methods[method].Outputs.Unpack(out)
		require.NoError(t, err, method)
		return values
	}
	feeUtilsAddr := common.HexToAddress(optimismFeeUtils)

	// per-token tax/swap bps: the fix walks 5 + 3*n ints per token, so USDT/USDC (0 tiers) read 1/5, not WBTC's 25/25
	for _, token := range optimismWhitelist {
		addr := common.HexToAddress(token)
		wantSwap := read(feeUtilsAddr, "swapFeeBasisPoints", addr)[0].(*big.Int)
		wantTax := read(feeUtilsAddr, "taxBasisPoints", addr)[0].(*big.Int)
		assert.Equal(t, wantSwap.String(), feeUtils.SwapFeeBasisPoints[token].String(), "swap %s", token)
		assert.Equal(t, wantTax.String(), feeUtils.TaxBasisPoints[token].String(), "tax %s", token)
	}

	// GetSwapFeeBasisPoints for two pairs at a sample usdfAmount, against the contract
	usdfAmount := new(big.Int).Exp(big.NewInt(10), big.NewInt(32), nil) // 100 USDF (18 dec) * 1e14, a mid-size swap
	for _, pair := range [][2]string{
		{"0x94b008aa00579c1307b0ef2c499ad98a8ce58e58", "0xd158b0f013230659098e58b66b602dff8f7ff120"}, // USDT -> WETH
		{"0x68f180fcce6836688e9084f035309e29bf0a2095", "0x7f5c764cbc14f9669b88837ca1490cca17c31607"}, // WBTC -> USDC
	} {
		want := read(feeUtilsAddr, "getSwapFeeBasisPoints", common.HexToAddress(pair[0]), common.HexToAddress(pair[1]), usdfAmount)[0].(*big.Int)
		gotFee, err := feeUtils.GetSwapFeeBasisPoints(pair[0], pair[1], uint256.MustFromBig(usdfAmount))
		require.NoError(t, err)
		assert.Equal(t, want.String(), gotFee.String(), "getSwapFeeBasisPoints %s->%s", pair[0], pair[1])
	}

	// one quote vs vault.swap: the vault credits the growth of its real tokenIn balance over tokenBalances, so the
	// sender is modelled by lifting the vault's USDT balance by the input (no transferFrom in this vault's _transferIn).
	p, err := NewPoolSimulator(got)
	require.NoError(t, err)
	usdt := common.HexToAddress("0x94b008aa00579c1307b0ef2c499ad98a8ce58e58")
	weth := common.HexToAddress("0xd158b0f013230659098e58b66b602dff8f7ff120")
	amountIn := big.NewInt(100_000_000) // 100 USDT (6 dec)
	res, err := testutil.LegacySim{IPoolSim: p}.CalcAmountOut(testutil.CalcAmountOutParams{
		TokenAmountIn: pool.TokenAmount{Token: strings.ToLower(usdt.String()), Amount: amountIn},
		TokenOut:      strings.ToLower(weth.String()),
	})
	require.NoError(t, err)
	t.Logf("simulator 100 USDT -> %s WETH (wei)", res.TokenAmountOut.Amount)

	swaps, err := gethabi.JSON(strings.NewReader(vaultSwapABI))
	require.NoError(t, err)
	data, err := swaps.Pack("swap", usdt, weth, common.HexToAddress("0x000000000000000000000000000000000000dEaD"))
	require.NoError(t, err)
	vaultAddr := common.HexToAddress(optimismVault)
	nextBalance := new(big.Int).Add(extra.Vault.Balances[strings.ToLower(usdt.String())].ToBig(), amountIn)
	// optimism USDT is an OZ ERC20: _balances at slot 0
	balanceSlot := storageSlotOpt(vaultAddr, 0)
	state := map[common.Address]gethclient.OverrideAccount{
		usdt: {StateDiff: map[common.Hash]common.Hash{balanceSlot: common.BigToHash(nextBalance)}},
	}
	out, err := gc.CallContract(ctx, ethereum.CallMsg{To: &vaultAddr, Data: data, Gas: 5_000_000}, block, &state)
	require.NoError(t, err)
	chainOut, err := swaps.Methods["swap"].Outputs.Unpack(out)
	require.NoError(t, err)
	t.Logf("vault.swap    100 USDT -> %s WETH (wei)", chainOut[0].(*big.Int))
	assert.Equal(t, chainOut[0].(*big.Int).String(), res.TokenAmountOut.Amount.String(), "quote vs vault.swap")
}

// storageSlotOpt is the key of addr's value at slot n of a Solidity mapping (keccak(addr . n)).
func storageSlotOpt(addr common.Address, n uint64) common.Hash {
	return crypto.Keccak256Hash(append(
		common.LeftPadBytes(addr.Bytes(), 32),
		common.LeftPadBytes(new(big.Int).SetUint64(n).Bytes(), 32)...,
	))
}
