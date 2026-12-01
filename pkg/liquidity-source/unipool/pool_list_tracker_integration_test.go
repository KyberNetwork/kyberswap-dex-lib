package unipool

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"io"
	"math/big"
	"net/http"
	"strings"
	"testing"

	"github.com/KyberNetwork/ethrpc"
	"github.com/ethereum/go-ethereum"
	"github.com/ethereum/go-ethereum/accounts/abi"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/ethereum/go-ethereum/ethclient/gethclient"
	"github.com/ethereum/go-ethereum/rpc"
	"github.com/holiman/uint256"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/testutil"
)

// Live checks of the lister, the tracker and the simulator against the deployed arbitrum pairs, skipped on CI.
// They need ARBITRUM_RPC_URL (an archive node). The oracle is the pair itself: pair.swap run by eth_call at the
// block the tracker read, from a caller whose swap callback reverts with a marker once every check of the swap
// passed (UniPoolPairSwap.swap runs them all before it calls back for the input, UniPoolPairSwap.sol:110-230).
// The UniPoolQuoter is not one: it applies neither the spread check nor the borrowed cap.

const (
	// arbitrumMulticall2 is the multicall pool-service reads arbitrum with: its block.number is the L2 block.
	arbitrumMulticall2     = "0x7eCfBaa8742fDf5756DAC92fbc8b90a19b8815bF"
	uniPoolArbFactoryAddr  = "0xa88216E6Cf409a25c719234C4817628Ae406b6A7"
	uniPoolArbWETHUSDTPair = "0x6Ce2b09bB578137130E17A0476a6adcf0ac7b0da"
	uniPoolArbEVUSDTPair   = "0xfa896ef9659ea0dcf42c751e2b1f78f626fe8f56"
	arbWETHAddr            = "0x82af49447d8a07e3bd95bd0d56f35241523fbab1"
	arbUSDTAddr            = "0xfd086bc7cd5c481dcc9c85ebe478a1c0b69fcbb9"

	// swapCallerCode is the runtime of the caller of the swap probe: supportsInterface(id) is id != 0xffffffff,
	// so the pair calls it back (ERC165Checker), and every other call reverts with swapAccepted.
	swapCallerCode = "0x60003560e01c6301ffc9a714601f5763acce97ed60e01b60005260046000fd5b60043560e01c63ffffffff1415" +
		"60005260206000f3"
	swapAccepted = "0xacce97ed"
	// revertAll is the runtime of a vault upgraded to UniPoolPause for every call a swap or the tracker makes:
	// UniPoolPause has no other function than its upgrade and ownership, and no fallback.
	revertAll = "0x60006000fd"
)

var swapCaller = common.HexToAddress("0x00000000000000000000000000000000acce97ed")

const swapProbeABIJSON = `[{"type":"function","name":"swap","inputs":[{"name":"params","type":"tuple","components":[
 {"name":"amountIn","type":"uint128"},{"name":"amountOut","type":"uint128"},{"name":"isToken0Out","type":"bool"},
 {"name":"to","type":"address"},{"name":"callBackData","type":"bytes"}]}],"outputs":[],"stateMutability":"nonpayable"}]`

type swapParamsABI struct {
	AmountIn     *big.Int
	AmountOut    *big.Int
	IsToken0Out  bool
	To           common.Address
	CallBackData []byte
}

// pairRevert is the selector of a UniPoolPair custom error.
func pairRevert(name string) string {
	return hexutil.Encode(crypto.Keccak256([]byte(name + "()"))[:4])
}

// revertOf is the revert the pair answers a swap with when the simulator returns err.
func revertOf(err error) string {
	switch {
	case errors.Is(err, ErrExcessiveSpread):
		return pairRevert("UniPoolPairExcessiveSpread")
	case errors.Is(err, ErrInsufficientSwapLiquidity):
		return pairRevert("UniPoolPairInsufficientSwapLiquidity")
	case errors.Is(err, ErrInvalidK):
		return pairRevert("UniPoolPairInvalidK")
	case errors.Is(err, ErrInsufficientOutputAmount):
		return pairRevert("UniPoolPairInvalidAmount")
	case errors.Is(err, ErrVaultPaused):
		return "0x"
	}
	return ""
}

// stateOverride makes every eth_call it carries see code at the given addresses, as the node runs them.
type stateOverride map[common.Address]string

// RoundTrip adds the override to every eth_call of the request.
func (o stateOverride) RoundTrip(req *http.Request) (*http.Response, error) {
	body, err := io.ReadAll(req.Body)
	if err != nil {
		return nil, err
	}
	accounts := map[string]map[string]string{}
	for address, code := range o {
		accounts[hexutil.Encode(address[:])] = map[string]string{"code": code}
	}
	override, err := json.Marshal(accounts)
	if err != nil {
		return nil, err
	}
	// rewrite adds the override as the third parameter of an eth_call
	rewrite := func(raw json.RawMessage) (json.RawMessage, error) {
		var q map[string]json.RawMessage
		if err := json.Unmarshal(raw, &q); err != nil {
			return nil, err
		}
		var params []json.RawMessage
		if string(q["method"]) != `"eth_call"` || json.Unmarshal(q["params"], &params) != nil || len(params) != 2 {
			return raw, nil
		}
		if q["params"], err = json.Marshal(append(params, override)); err != nil {
			return nil, err
		}
		return json.Marshal(q)
	}
	if bytes.HasPrefix(bytes.TrimSpace(body), []byte("[")) {
		var reqs []json.RawMessage
		if err := json.Unmarshal(body, &reqs); err != nil {
			return nil, err
		}
		for i := range reqs {
			if reqs[i], err = rewrite(reqs[i]); err != nil {
				return nil, err
			}
		}
		body, err = json.Marshal(reqs)
	} else {
		body, err = rewrite(body)
	}
	if err != nil {
		return nil, err
	}
	req.Body, req.ContentLength = io.NopCloser(bytes.NewReader(body)), int64(len(body))
	return testutil.RetryOn429{}.RoundTrip(req)
}

// liveArbitrum is a connection to arbitrum through ArbMulticall2, every eth_call seeing override.
type liveArbitrum struct {
	t        *testing.T
	live     *testutil.LiveClient
	client   *ethrpc.Client
	override stateOverride
}

func dialArbitrum(t *testing.T, multicall string, override stateOverride) *liveArbitrum {
	t.Helper()
	url := testutil.LiveURL(t, "ARBITRUM_RPC_URL")
	var transport http.RoundTripper = testutil.RetryOn429{}
	if override != nil {
		transport = override
	}
	live := testutil.DialLiveVia(t, url, transport)
	return &liveArbitrum{t: t, live: live,
		client: ethrpc.NewWithClient(live.Eth).SetMulticallContract(common.HexToAddress(multicall)), override: override}
}

func (a *liveArbitrum) tracker() *PoolTracker {
	tracker, err := NewPoolTracker(&Config{DexID: DexType, FactoryAddress: uniPoolArbFactoryAddr}, a.client)
	require.NoError(a.t, err)
	return tracker
}

// listedPool is pair as the lister lists it.
func (a *liveArbitrum) listedPool(pair string) entity.Pool {
	lister, err := NewPoolsListUpdater(&Config{DexID: DexType, FactoryAddress: uniPoolArbFactoryAddr,
		NewPoolLimit: 1}, a.client)
	require.NoError(a.t, err)
	pools, err := lister.initPools(context.Background(), []common.Address{common.HexToAddress(pair)})
	require.NoError(a.t, err)
	return pools[0]
}

// swapRevert runs pair.swap(amountIn, amountOut) at block from swapCaller: swapAccepted when every check of the
// swap passed, else what the pair reverted with.
func (a *liveArbitrum) swapRevert(pair string, block uint64, isToken0Out bool, amountIn, amountOut *big.Int) string {
	probe, err := abi.JSON(strings.NewReader(swapProbeABIJSON))
	require.NoError(a.t, err)
	data, err := probe.Pack("swap", swapParamsABI{AmountIn: amountIn, AmountOut: amountOut,
		IsToken0Out: isToken0Out, To: swapCaller, CallBackData: []byte{}})
	require.NoError(a.t, err)
	to := common.HexToAddress(pair)
	overrides := map[common.Address]gethclient.OverrideAccount{swapCaller: {Code: common.FromHex(swapCallerCode)}}
	for address, code := range a.override {
		overrides[address] = gethclient.OverrideAccount{Code: common.FromHex(code)}
	}
	_, err = gethclient.New(a.live.RPC).CallContract(context.Background(),
		ethereum.CallMsg{From: swapCaller, To: &to, Data: data}, new(big.Int).SetUint64(block), &overrides)
	require.Error(a.t, err, "the probe's callback always reverts")
	var dataErr rpc.DataError
	require.True(a.t, errors.As(err, &dataErr), "%v", err)
	revert, _ := dataErr.ErrorData().(string)
	return cmp.Or(revert, "0x")
}

// executorAmountOut is what Kyber's executor sends pair.swap: getAmountOut on pair.getReservesAndFees at block.
func (a *liveArbitrum) executorAmountOut(pair string, block uint64, isToken0Out bool, amountIn *big.Int) *big.Int {
	var rf reservesAndFeesABI
	_, err := a.client.NewRequest().SetBlockNumber(new(big.Int).SetUint64(block)).AddCall(&ethrpc.Call{
		ABI: liveCheckABI(a.t), Target: pair, Method: "getReservesAndFees"}, []any{&rf}).Call()
	require.NoError(a.t, err)
	vr, u := rf.VirtualReserves, uint256.MustFromBig
	// UniPoolPairSwap.getSwapInfo: effIn = max(VR in, reserve in), effOut = min(VR out, reserve out)
	effIn, effOut := max256(u(vr.VirtualReserve0In), u(rf.Reserve0)), min256(u(vr.VirtualReserve1Out), u(rf.Reserve1))
	if isToken0Out {
		effIn, effOut = max256(u(vr.VirtualReserve1In), u(rf.Reserve1)), min256(u(vr.VirtualReserve0Out), u(rf.Reserve0))
	}
	return getAmountOut(u(amountIn), effIn, effOut, uint256.NewInt(uint64(rf.FeeLpBps)+uint64(rf.FeePoolBps))).ToBig()
}

// trackAt tracks pool and pins the simulator's clock to the timestamp of the block it read.
func (a *liveArbitrum) trackAt(p entity.Pool) (entity.Pool, *PoolSimulator) {
	p, err := a.tracker().GetNewPoolState(context.Background(), p, pool.GetNewPoolStateParams{})
	require.NoError(a.t, err)
	header, err := a.live.Eth.HeaderByNumber(context.Background(), new(big.Int).SetUint64(p.BlockNumber))
	require.NoError(a.t, err)
	pinNow(a.t, int64(header.Time))
	sim, err := NewPoolSimulator(p)
	require.NoError(a.t, err)
	return p, sim
}

// The lister lists both arbitrum pairs, page by page.
func TestLive_ListsTheFactoryPairs(t *testing.T) {
	a := dialArbitrum(t, arbitrumMulticall2, nil)
	lister, err := NewPoolsListUpdater(&Config{DexID: DexType, FactoryAddress: uniPoolArbFactoryAddr,
		NewPoolLimit: 1}, a.client)
	require.NoError(t, err)
	var listed []string
	var meta []byte
	for range 3 {
		pools, next, err := lister.GetNewPools(context.Background(), meta)
		require.NoError(t, err)
		for _, p := range pools {
			listed = append(listed, p.Address)
			assert.Equal(t, `{"factoryAddress":"`+strings.ToLower(uniPoolArbFactoryAddr)+`"}`, p.StaticExtra)
		}
		meta = next
	}
	assert.Equal(t, []string{uniPoolArbEVUSDTPair, strings.ToLower(uniPoolArbWETHUSDTPair)}, listed)
}

// A pool decoded from its PairCreated log holds the L2 block of the log. The tracker reads at eth_blockNumber,
// whatever block.number the multicall reports: with Multicall3, whose block.number is the L1 block on arbitrum,
// the pool is tracked as with ArbMulticall2.
func TestLive_EventPathTracksAtTheChainHead(t *testing.T) {
	for _, multicall := range []string{arbitrumMulticall2, testutil.Multicall3.Hex()} {
		t.Run(multicall, func(t *testing.T) {
			a := dialArbitrum(t, multicall, nil)
			logs, err := a.live.Eth.FilterLogs(context.Background(), ethereum.FilterQuery{
				FromBlock: big.NewInt(446846201), ToBlock: big.NewInt(446846201),
				Addresses: []common.Address{common.HexToAddress(uniPoolArbFactoryAddr)},
				Topics:    [][]common.Hash{{uniPoolFactoryABI.Events[factoryEventPairCreated].ID}},
			})
			require.NoError(t, err)
			require.Len(t, logs, 1)
			f, err := NewPoolFactory(&Config{DexID: DexType, FactoryAddress: uniPoolArbFactoryAddr})
			require.NoError(t, err)
			created, err := f.DecodePoolCreated(logs[0])
			require.NoError(t, err)
			require.Equal(t, uint64(446846201), created.BlockNumber)

			head, err := a.live.Eth.BlockNumber(context.Background())
			require.NoError(t, err)
			p, err := a.tracker().GetNewPoolState(context.Background(), *created, pool.GetNewPoolStateParams{})
			require.NoError(t, err)
			assert.GreaterOrEqual(t, p.BlockNumber, head)
			assert.True(t, p.HasReserves())
		})
	}
}

// The simulator against pair.swap at the block the tracker read, on both pairs and in both directions: an amount
// it quotes is what Kyber's executor sends (getAmountOut on getReservesAndFees), the pair accepts it and refuses
// one more; an amount it refuses, the pair refuses with the matching error. The largest input it accepts is the
// pair's. Its exact-out input buys at least the amount out, one less does not.
func TestLive_SimulatorAgreesWithPairSwap(t *testing.T) {
	for _, pair := range []string{uniPoolArbWETHUSDTPair, uniPoolArbEVUSDTPair} {
		t.Run(pair, func(t *testing.T) {
			a := dialArbitrum(t, arbitrumMulticall2, nil)
			p, sim := a.trackAt(a.listedPool(pair))
			block := p.BlockNumber
			for in := range 2 {
				tokenIn, tokenOut, isToken0Out := sim.Info.Tokens[in], sim.Info.Tokens[1-in], in == 1
				reserveIn := []*uint256.Int{sim.reserve0, sim.reserve1}[in].ToBig()
				accepts := func(amountIn *big.Int) bool {
					_, err := quoteOut(sim, tokenIn, tokenOut, amountIn)
					return err == nil
				}
				// the largest input the simulator accepts, below reserveIn
				lo, hi := big.NewInt(0), new(big.Int).Set(reserveIn)
				for new(big.Int).Sub(hi, lo).Cmp(big.NewInt(1)) > 0 {
					mid := new(big.Int).Rsh(new(big.Int).Add(lo, hi), 1)
					if accepts(mid) {
						lo = mid
					} else {
						hi = mid
					}
				}
				limit := lo
				require.Positive(t, limit.Sign(), "%s accepts no input", tokenIn)
				sizes := []*big.Int{limit, new(big.Int).Add(limit, big.NewInt(1)), new(big.Int).Lsh(limit, 1),
					new(big.Int).Rsh(reserveIn, 1), big.NewInt(1)}
				for _, d := range []int64{1_000_000, 10_000, 1_000, 100, 30} {
					sizes = append(sizes, new(big.Int).Div(reserveIn, big.NewInt(d)))
				}
				var outs []*big.Int
				for _, amountIn := range sizes {
					executor := a.executorAmountOut(pair, block, isToken0Out, amountIn)
					verdict := a.swapRevert(pair, block, isToken0Out, amountIn, executor)
					out, err := quoteOut(sim, tokenIn, tokenOut, amountIn)
					if err != nil {
						assert.Equal(t, revertOf(err), verdict, "%s in %s: simulator %v", tokenIn, amountIn, err)
						continue
					}
					assert.Equal(t, swapAccepted, verdict, "%s in %s", tokenIn, amountIn)
					assert.Equal(t, executor.String(), out.String(), "%s in %s", tokenIn, amountIn)
					more := new(big.Int).Add(out, big.NewInt(1))
					assert.NotEqual(t, swapAccepted, a.swapRevert(pair, block, isToken0Out, amountIn, more),
						"%s in %s: the pair accepts %s out", tokenIn, amountIn, more)
					outs = append(outs, out)
				}
				t.Logf("block %d %s in: largest accepted %s, %d sizes, %d accepted", block, tokenIn, limit,
					len(sizes), len(outs))

				for _, amountOut := range outs {
					amountIn, err := quoteIn(sim, tokenIn, tokenOut, amountOut)
					require.NoError(t, err, "%s out", amountOut)
					executor := a.executorAmountOut(pair, block, isToken0Out, amountIn)
					assert.GreaterOrEqual(t, executor.Cmp(amountOut), 0, "%s in buys %s < %s", amountIn, executor,
						amountOut)
					assert.Equal(t, swapAccepted, a.swapRevert(pair, block, isToken0Out, amountIn, executor))
					less := new(big.Int).Sub(amountIn, big.NewInt(1))
					assert.Negative(t, a.executorAmountOut(pair, block, isToken0Out, less).Cmp(amountOut),
						"%s in already buys %s", less, amountOut)
				}
			}
		})
	}
}

// A pause upgrades the vault proxy to UniPoolPause, after which every vault call reverts: pair.swap reverts in
// updateState. The tracker flags the pool, Kyber reads no reserves, and the simulator refuses it. The vault answers
// here as it would once upgraded (its code overridden in every eth_call).
func TestLive_VaultPauseRefusesEverySwap(t *testing.T) {
	plain := dialArbitrum(t, arbitrumMulticall2, nil)
	tracked, unpausedSim := plain.trackAt(plain.listedPool(uniPoolArbWETHUSDTPair))
	var static StaticExtra
	require.NoError(t, json.Unmarshal([]byte(tracked.StaticExtra), &static))
	amountIn := big.NewInt(1e12)
	_, err := quoteOut(unpausedSim, arbWETHAddr, arbUSDTAddr, amountIn)
	require.NoError(t, err)

	a := dialArbitrum(t, arbitrumMulticall2, stateOverride{common.HexToAddress(static.Vault): revertAll})
	p, sim := a.trackAt(tracked)
	var extra Extra
	require.NoError(t, json.Unmarshal([]byte(p.Extra), &extra))
	assert.True(t, extra.Lending.VaultPaused)
	assert.Equal(t, entity.PoolReserves{"0", "0"}, p.Reserves)
	_, err = quoteOut(sim, arbWETHAddr, arbUSDTAddr, amountIn)
	require.ErrorIs(t, err, ErrVaultPaused)
	executor := plain.executorAmountOut(uniPoolArbWETHUSDTPair, p.BlockNumber, false, amountIn)
	assert.Equal(t, "0x", a.swapRevert(uniPoolArbWETHUSDTPair, p.BlockNumber, false, amountIn, executor))
	assert.Equal(t, swapAccepted, plain.swapRevert(uniPoolArbWETHUSDTPair, p.BlockNumber, false, amountIn,
		executor))
}
