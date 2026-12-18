package moonpot

import (
	"bytes"
	"context"
	"math/big"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/KyberNetwork/ethrpc"
	"github.com/ethereum/go-ethereum/accounts/abi"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/core/types"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/ethereum/go-ethereum/ethclient"
	"github.com/holiman/uint256"
	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	uniswapv4 "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/uniswap/v4"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/valueobject"
)

const (
	liveRPC         = "https://mainnet.base.org"
	livePoolID      = "0x5b0a271b12991ec5c9f27efffbb7edee5f2315942fd3805c845b87fad73c7043"
	livePoolInitTx  = "0xfae1f27b9f5081b9f93a62145a1806505b6ff03a123605b6c3e67372d5fdd8c5"
	liveStateView   = "0xa3c0c9b65bad0b08107aa264b0f3db444b867a71"
	liveMulticall3  = "0xcA11bde05977b3631167028862bE2a173976CA11"
	liveUSDC        = "0x833589fcd6edb6e08f4c7c32d4f71b54bda02913"
	liveMPOT        = "0xdfaa88657046e7f5555336ae6bfcee2e73ff952e"
	quoterABIJson   = `[{"inputs":[{"components":[{"components":[{"name":"currency0","type":"address"},{"name":"currency1","type":"address"},{"name":"fee","type":"uint24"},{"name":"tickSpacing","type":"int24"},{"name":"hooks","type":"address"}],"name":"poolKey","type":"tuple"},{"name":"zeroForOne","type":"bool"},{"name":"exactAmount","type":"uint128"},{"name":"hookData","type":"bytes"}],"name":"params","type":"tuple"}],"name":"quoteExactInputSingle","outputs":[{"name":"amountOut","type":"uint256"},{"name":"gasEstimate","type":"uint256"}],"stateMutability":"nonpayable","type":"function"}]`
	liveSwapsSkipCI = "Skipping testing in CI environment"
)

type quoteParams struct {
	PoolKey     uniswapv4.PoolKey
	ZeroForOne  bool
	ExactAmount *big.Int
	HookData    []byte
}

// TestParity_Live tracks the MPOT/USDC pool on Base as pool-service does and compares the simulator with
// Uniswap's V4 Quoter, which runs the hook, at the same block: buys and sales the pool fills, and a sale
// too large for the pool, which the simulator refuses (the hook would sell the rest at the floor).
func TestParity_Live(t *testing.T) {
	if os.Getenv("CI") != "" {
		t.Skip(liveSwapsSkipCI)
	}
	ctx := context.Background()
	eth, err := ethclient.Dial(liveRPC)
	require.NoError(t, err)
	rpc := ethrpc.New(liveRPC).SetMulticallContract(common.HexToAddress(liveMulticall3))

	// The Initialize log, read from its transaction's receipt (public endpoints refuse eth_getLogs).
	initialize := crypto.Keccak256Hash([]byte("Initialize(bytes32,address,address,uint24,int24,address,uint160,int24)"))
	receipt, err := eth.TransactionReceipt(ctx, common.HexToHash(livePoolInitTx))
	require.NoError(t, err)
	var logs []types.Log
	for _, l := range receipt.Logs {
		if l.Address == uniswapv4.PoolManager[valueobject.ChainIDBase] && len(l.Topics) > 1 &&
			l.Topics[0] == initialize && l.Topics[1] == common.HexToHash(livePoolID) {
			logs = append(logs, *l)
		}
	}
	require.Len(t, logs, 1)

	cfg := &uniswapv4.Config{
		ChainID: valueobject.ChainIDBase, DexID: uniswapv4.DexType, StateViewAddress: liveStateView,
		Multicall3Address: liveMulticall3,
	}
	cfg.UseLens = true
	p, err := uniswapv4.NewPoolFactory(cfg).DecodePoolCreated(logs[0])
	require.NoError(t, err)
	require.Equal(t, valueobject.ExchangeUniswapV4Moonpot, p.Exchange)
	for _, tok := range p.Tokens {
		tok.Decimals = 6
	}
	tracker, err := uniswapv4.NewPoolTracker(cfg, rpc, nil)
	require.NoError(t, err)
	var tracked entity.Pool
	for attempt := 0; ; attempt++ {
		tracked, err = tracker.BootstrapPoolState(ctx, *p, pool.GetNewPoolStateParams{})
		if err == nil || attempt == 5 || !strings.Contains(err.Error(), "header not found") {
			break
		}
		time.Sleep(2 * time.Second)
	}
	require.NoError(t, err)
	sim, err := uniswapv4.NewPoolSimulator(tracked, valueobject.ChainIDBase)
	require.NoError(t, err)

	quoterABI, err := abi.JSON(bytes.NewReader([]byte(quoterABIJson)))
	require.NoError(t, err)
	key := uniswapv4.PoolKey{
		Currency0: common.HexToAddress(liveUSDC), Currency1: common.HexToAddress(liveMPOT),
		Fee: big.NewInt(10000), TickSpacing: big.NewInt(200), Hooks: HookAddresses[0],
	}
	quote := func(zeroForOne bool, amountIn int64) *big.Int {
		var res struct{ AmountOut, GasEstimate *big.Int }
		_, err := rpc.NewRequest().SetContext(ctx).SetBlockNumber(new(big.Int).SetUint64(tracked.BlockNumber)).
			AddCall(&ethrpc.Call{
				ABI: quoterABI, Target: uniswapv4.Quoter[valueobject.ChainIDBase], Method: "quoteExactInputSingle",
				Params: []any{quoteParams{key, zeroForOne, big.NewInt(amountIn), []byte{}}},
			}, []any{&res}).Call()
		require.NoError(t, err)
		return res.AmountOut
	}
	simulate := func(tokenIn, tokenOut string, amountIn int64) (*big.Int, error) {
		res, err := sim.CalcAmtOut(pool.CalcAmtOutParams{
			TokenAmountIn: pool.TokenAmt{Token: tokenIn, Amount: *uint256.NewInt(uint64(amountIn))},
			TokenOut:      tokenOut,
		})
		if err != nil {
			return nil, err
		}
		return res.TokenAmountOut.Amount.ToBig(), nil
	}

	for _, amount := range []int64{100_000, 1_000_000, 5_000_000} {
		got, err := simulate(liveUSDC, liveMPOT, amount)
		require.NoError(t, err, "buy with %d USDC units", amount)
		require.Equal(t, quote(true, amount).String(), got.String(), "buy with %d USDC units", amount)

		got, err = simulate(liveMPOT, liveUSDC, amount)
		require.NoError(t, err, "sale of %d MPOT units", amount)
		require.Equal(t, quote(false, amount).String(), got.String(), "sale of %d MPOT units", amount)
	}

	_, err = simulate(liveMPOT, liveUSDC, 500_000_000)
	require.Error(t, err, "a sale past the sell limit is not quoted")
}
