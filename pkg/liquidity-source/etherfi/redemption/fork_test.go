package redemption

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/KyberNetwork/ethrpc"
	"github.com/ethereum/go-ethereum/accounts/abi"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/ethereum/go-ethereum/rpc"
	"github.com/goccy/go-json"
	"github.com/holiman/uint256"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/testutil"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/valueobject"
)

const (
	mainnetManager = "0xdadef1ffbfeaab4f68a9fd181395f68b4e4e7ae0"
	// ks-dex-aggregator-sc v4.11.2 helper with quoteEtherFiRedemption.
	quoteHelper = "0x2fdc1dd3ac38b1be831cb2fbaea519bf9c339f7a"
	// manager.tokenToRedemptionInfo mapping slot
	infoSlot = 251
)

var forkABI = func() abi.ABI {
	parsed, err := abi.JSON(strings.NewReader(`[
{"type":"function","name":"deposit","stateMutability":"payable","inputs":[],"outputs":[{"type":"uint256"}]},
{"type":"function","name":"approve","inputs":[{"type":"address"},{"type":"uint256"}],"outputs":[{"type":"bool"}]},
{"type":"function","name":"submit","stateMutability":"payable","inputs":[{"type":"address"}],"outputs":[{"type":"uint256"}]},
{"type":"function","name":"transfer","inputs":[{"type":"address"},{"type":"uint256"}],"outputs":[{"type":"bool"}]},
{"type":"function","name":"wrap","inputs":[{"type":"uint256"}],"outputs":[{"type":"uint256"}]},
{"type":"function","name":"balanceOf","stateMutability":"view","inputs":[{"type":"address"}],"outputs":[{"type":"uint256"}]},
{"type":"function","name":"redeemEEth","inputs":[{"type":"uint256"},{"type":"address"},{"type":"address"}],"outputs":[]},
{"type":"function","name":"redeemWeEth","inputs":[{"type":"uint256"},{"type":"address"},{"type":"address"}],"outputs":[]},
{"type":"function","name":"quoteEtherFiRedemption","stateMutability":"view","inputs":[{"type":"bytes"},{"type":"bytes"},{"type":"uint256"},{"type":"address"},{"type":"address"},{"type":"address"}],"outputs":[{"type":"uint256"}]}
]`))
	if err != nil {
		panic(err)
	}
	return parsed
}()

type fork struct {
	ctx    context.Context
	t      *testing.T
	rpc    *rpc.Client
	ethrpc *ethrpc.Client
}

func (f *fork) do(out any, method string, args ...any) {
	require.NoError(f.t, f.rpc.CallContext(f.ctx, out, method, args...), method)
}

// send mines a transaction of an impersonated account and returns whether it succeeded and its gas.
func (f *fork) send(from common.Address, to string, value *uint256.Int, method string, args ...any) (bool, uint64) {
	data, err := forkABI.Pack(method, args...)
	require.NoError(f.t, err)
	tx := map[string]any{"from": from, "to": to, "data": hexutil.Bytes(data), "gas": "0x2dc6c0"}
	if value != nil {
		tx["value"] = value.Hex()
	}
	var hash common.Hash
	if err := f.rpc.CallContext(f.ctx, &hash, "eth_sendTransaction", tx); err != nil {
		f.t.Log(method, err)
		return false, 0
	}
	var receipt *struct {
		Status  hexutil.Uint64 `json:"status"`
		GasUsed hexutil.Uint64 `json:"gasUsed"`
	}
	// anvil returns the hash before the block is mined
	require.Eventually(f.t, func() bool {
		f.do(&receipt, "eth_getTransactionReceipt", hash)
		return receipt != nil
	}, 30*time.Second, 20*time.Millisecond)
	return receipt.Status == 1, uint64(receipt.GasUsed)
}

func (f *fork) call(to, method string, args ...any) *uint256.Int {
	data, err := forkABI.Pack(method, args...)
	require.NoError(f.t, err)
	var out hexutil.Bytes
	if err := f.rpc.CallContext(f.ctx, &out, "eth_call",
		map[string]any{"to": to, "data": hexutil.Bytes(data)}, "latest"); err != nil {
		return new(uint256.Int)
	}
	return new(uint256.Int).SetBytes(out)
}

func (f *fork) balance(token string, account common.Address) *uint256.Int {
	if token == valueobject.NativeAddress {
		var b hexutil.Big
		f.do(&b, "eth_getBalance", account, "latest")
		return uint256.MustFromBig(b.ToInt())
	}
	return f.call(token, "balanceOf", account)
}

func (f *fork) track(tracker *PoolTracker, p entity.Pool) (*PoolSimulator, entity.Pool) {
	p, err := tracker.GetNewPoolState(f.ctx, p, pool.GetNewPoolStateParams{})
	require.NoError(f.t, err)
	sim, err := NewPoolSimulator(pool.FactoryParams{EntityPool: p, Opts: pool.FactoryOpts{StaleCheck: true}})
	require.NoError(f.t, err)
	return sim, p
}

// TestForkExactness redeems on a local fork of Ethereum mainnet and checks every size three ways,
// to the wei: the simulator, the executor helper's quote and what the recipient receives. A size the
// simulator refuses must revert on chain. It zeroes the ETH low watermark, which closes ETH out on
// mainnet, so both outputs run. Run against a fork nothing else uses:
//
//	anvil --fork-url <mainnet rpc>
//	ETHERFI_REDEMPTION_FORK_RPC=http://127.0.0.1:8545 go test -run TestForkExactness -v ./pkg/liquidity-source/etherfi/redemption/
func TestForkExactness(t *testing.T) {
	url := testutil.LiveURL(t, "ETHERFI_REDEMPTION_FORK_RPC")
	client, err := rpc.DialContext(t.Context(), url)
	require.NoError(t, err)
	t.Cleanup(client.Close)
	f := &fork{ctx: t.Context(), t: t, rpc: client,
		ethrpc: ethrpc.New(url).SetMulticallContract(testutil.Multicall3)}
	var snapshot string
	f.do(&snapshot, "evm_snapshot")
	t.Cleanup(func() { _ = client.Call(nil, "evm_revert", snapshot) })
	f.do(nil, "anvil_autoImpersonateAccount", true)

	cfg := &Config{DexID: DexType, ChainID: valueobject.ChainIDEthereum, RedemptionManager: mainnetManager}
	lister, err := NewPoolsListUpdater(cfg, f.ethrpc)
	require.NoError(t, err)
	pools, _, err := lister.GetNewPools(f.ctx, nil)
	require.NoError(t, err)
	require.Len(t, pools, 1)
	p := pools[0]
	tracker, err := NewPoolTracker(cfg, f.ethrpc)
	require.NoError(t, err)
	eeth, weeth, steth := p.Tokens[idxEETH].Address, p.Tokens[idxWeETH].Address, p.Tokens[idxStETH].Address

	sim, _ := f.track(tracker, p)
	live, _ := json.Marshal(&sim.Extra)
	t.Logf("live state %s, reserves %v", live, sim.GetReserves())

	funder := common.HexToAddress("0x1100000000000000000000000000000000000011")
	f.do(nil, "anvil_setBalance", funder, "0x52b7d2dcc80cd2e4000000") // 1e8 ether
	var liquidityPool common.Address
	_, err = f.ethrpc.NewRequest().SetContext(f.ctx).AddCall(&ethrpc.Call{ABI: managerABI, Target: mainnetManager,
		Method: "liquidityPool"}, []any{&liquidityPool}).Call()
	require.NoError(t, err)
	ether := uint256.NewInt(1e18)
	deposit := new(uint256.Int).Mul(uint256.NewInt(12_000), ether)
	ok, _ := f.send(funder, liquidityPool.String(), deposit, "deposit")
	require.True(t, ok, "deposit")
	half := new(uint256.Int).Mul(uint256.NewInt(6_000), ether)
	ok, _ = f.send(funder, eeth, nil, "approve", common.HexToAddress(weeth), half.ToBig())
	require.True(t, ok)
	ok, _ = f.send(funder, weeth, nil, "wrap", half.ToBig())
	require.True(t, ok)
	for _, token := range []string{eeth, weeth} {
		ok, _ = f.send(funder, token, nil, "approve", common.HexToAddress(mainnetManager),
			new(uint256.Int).SetAllOne().ToBig())
		require.True(t, ok)
	}

	// zero the ETH low watermark: the upper half of the struct's second slot
	key := make([]byte, 64)
	copy(key[12:32], common.HexToAddress(valueobject.NativeAddress).Bytes())
	key[63] = infoSlot
	slot := new(uint256.Int).SetBytes(crypto.Keccak256(key))
	slot.AddUint64(slot, 1)
	slotHash := common.Hash(slot.Bytes32())
	var word common.Hash
	f.do(&word, "eth_getStorageAt", mainnetManager, slotHash, "latest")
	word[26], word[27] = 0, 0 // bytes of the third uint16 from the low end
	f.do(nil, "anvil_setStorageAt", mainnetManager, slotHash, word)
	sim, _ = f.track(tracker, p)
	require.Zero(t, sim.Outputs[outETH].WatermarkBps)
	require.NotZero(t, sim.Outputs[outETH].FeeBps)

	var fills, refusals int
	sizes := []string{"1", "1000", "1000000007", "1000000000000000000", "12345678901234567890",
		"250000000000000000007", "600000000000000000000", "1500000000000000000000", "5000000000000000000000"}
	recipientN := uint64(0)
	for _, in := range []string{eeth, weeth} {
		for _, out := range []string{valueobject.NativeAddress, steth} {
			outToken := out
			if out == valueobject.NativeAddress {
				outToken = p.Tokens[idxWETH].Address
			}
			for _, size := range sizes {
				var snap string
				f.do(&snap, "evm_snapshot")
				sim, _ := f.track(tracker, p)
				amountIn := uint256.MustFromDecimal(size)
				recipientN++
				recipient := common.BigToAddress(uint256.NewInt(0x5500000000 + recipientN).ToBig())
				res, simErr := sim.CalcAmtOut(pool.CalcAmtOutParams{
					TokenAmountIn: pool.TokenAmt{Token: in, Amount: *amountIn}, TokenOut: outToken})
				data := common.LeftPadBytes(common.HexToAddress(mainnetManager).Bytes(), 32)
				quoted := f.call(quoteHelper, "quoteEtherFiRedemption", data, []byte{}, amountIn.ToBig(),
					common.HexToAddress(in), common.HexToAddress(out), recipient)
				method := "redeemEEth"
				if in == weeth {
					method = "redeemWeEth"
				}
				ok, _ = f.send(funder, mainnetManager, nil, method, amountIn.ToBig(), recipient,
					common.HexToAddress(out))
				got := f.balance(out, recipient)
				name := method + "->" + out[:6] + " " + size
				if simErr != nil {
					refusals++
					assert.False(t, ok, "%s: simulator refused (%v) but chain paid %s", name, simErr, got.Dec())
				} else {
					fills++
					amountOut := res.TokenAmountOut.Amount
					assert.True(t, ok, "%s: redemption reverted", name)
					assert.Equal(t, amountOut.Dec(), got.Dec(), "%s: paid", name)
					assert.Equal(t, amountOut.Dec(), quoted.Dec(), "%s: helper quote", name)
					sim.UpdateState(pool.UpdateStateParams{SwapInfo: res.SwapInfo})
					fresh, _ := f.track(tracker, p)
					want, have := fresh.Extra, sim.Extra
					for i := range want.Outputs { // rate limits refill between blocks
						assert.InDelta(t, want.Outputs[i].Bucket, have.Outputs[i].Bucket, 1e6, "%s: bucket", name)
						want.Outputs[i].Bucket, have.Outputs[i].Bucket = 0, 0
					}
					assert.InDelta(t, want.BurnLimit, have.BurnLimit, 1e11, "%s: burn limit", name)
					want.BurnLimit, have.BurnLimit = 0, 0
					assert.Equal(t, want, have, "%s: state", name)
				}
				f.do(nil, "evm_revert", snap)
			}
		}
	}
	// Gas of a redemption as the executor makes it: a recipient that already holds dust of the output.
	recipient := common.HexToAddress("0x6600000000000000000000000000000000000066")
	f.do(nil, "anvil_setBalance", recipient, "0x1")
	ok, _ = f.send(funder, steth, uint256.NewInt(1000), "submit", common.Address{})
	require.True(t, ok)
	ok, _ = f.send(funder, steth, nil, "transfer", recipient, uint256.NewInt(500).ToBig())
	require.True(t, ok)
	for _, method := range []string{"redeemEEth", "redeemWeEth"} {
		var sum, n uint64
		for _, out := range []string{valueobject.NativeAddress, steth} {
			for _, size := range sizes[3:7] {
				var snap string
				f.do(&snap, "evm_snapshot")
				ok, used := f.send(funder, mainnetManager, nil, method, uint256.MustFromDecimal(size).ToBig(),
					recipient, common.HexToAddress(out))
				if ok {
					sum, n = sum+used-21000, n+1
					t.Logf("gas %s %s %s: %d", method, out[:6], size, used-21000)
				}
				f.do(nil, "evm_revert", snap)
			}
		}
		t.Logf("gas %s average over %d: %d", method, n, sum/n)
	}
	t.Logf("%d fills equal to the wei, %d refusals", fills, refusals)
}
