package hyperamm

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/KyberNetwork/ethrpc"
	gethabi "github.com/ethereum/go-ethereum/accounts/abi"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/goccy/go-json"
	"github.com/holiman/uint256"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	valantisstex "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/valantis-stex"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/big256"
)

const (
	mockAggregateABI = `[{"name":"aggregate","type":"function","stateMutability":"nonpayable",
"inputs":[{"name":"calls","type":"tuple[]","components":[{"name":"target","type":"address"},
{"name":"callData","type":"bytes"}]}],"outputs":[{"name":"blockNumber","type":"uint256"},
{"name":"returnData","type":"bytes[]"}]}]`
	mockTryAggregateABI = `[{"name":"tryAggregate","type":"function","stateMutability":"nonpayable",
"inputs":[{"name":"requireSuccess","type":"bool"},{"name":"calls","type":"tuple[]","components":[
{"name":"target","type":"address"},{"name":"callData","type":"bytes"}]}],
"outputs":[{"name":"returnData","type":"tuple[]","components":[{"name":"success","type":"bool"},
{"name":"returnData","type":"bytes"}]}]}]`
)

var (
	mockPool  = common.HexToAddress("0x52c3b1078e5709c9e20f09962d304b33c9c1afe7")
	mockFee   = common.HexToAddress("0x8c2b31ce1f1ae032dd7a8ef883d262bba9a00eae")
	mockLens  = common.HexToAddress("0xa099e8a1b9646e4b56b09644d0672d87ba3a0b60")
	mockTok0  = common.HexToAddress("0xb88339cb7199b77e23db6e890353e22632ba630f")
	mockTok1  = common.HexToAddress("0x5555555555555555555555555555555555555555")
	mockFP    = uint256.MustFromDecimal("60000000000000000000")
	mockR0    = uint256.MustFromDecimal("1000000000000000000000") // 1000 WHYPE
	mockR1    = uint256.MustFromDecimal("50000000000000")         // 50M USDC
	mockBlock = big.NewInt(53421290)
)

// mockFeeAt is the chain's fee curve: base 6 bps plus 1 bp per 1e6 wei of input,
// capped at 206 (base + max imbalance penalty).
func mockFeeAt(amt *big.Int) *big.Int {
	q := new(big.Int).Div(amt, big.NewInt(1e6))
	if q.Cmp(big.NewInt(200)) > 0 {
		q.SetInt64(200)
	}
	return q.Add(q, big.NewInt(6))
}

// hyperammChain answers eth_call for the pool, fee module and lens. failFee
// makes getSwapFeeInBips revert for matching (tokenIn, amount) samples, as a
// transient HyperCore precompile failure does on chain.
type hyperammChain struct {
	t       *testing.T
	failFee func(tokenIn common.Address, amt *big.Int) bool
	tracker *PoolTracker
}

func newHyperammChain(t *testing.T, failFee func(common.Address, *big.Int) bool) *hyperammChain {
	t.Helper()
	c := &hyperammChain{t: t, failFee: failFee}
	srv := httptest.NewServer(c)
	t.Cleanup(srv.Close)
	c.tracker = NewPoolTracker(
		&Config{DexId: DexType, Lens: mockLens.String()},
		ethrpc.New(srv.URL).SetMulticallContract(common.HexToAddress("0xca11bde05977b3631167028862be2a173976ca11")),
	)
	return c
}

var _ http.Handler = (*hyperammChain)(nil)

func (c *hyperammChain) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	var req struct {
		ID     json.RawMessage   `json:"id"`
		Method string            `json:"method"`
		Params []json.RawMessage `json:"params"`
	}
	var result any
	err := json.Unmarshal(body, &req)
	switch {
	case err != nil || req.Method != "eth_call" || len(req.Params) < 1:
		err = errors.New("only eth_call")
	default:
		var call struct {
			Input string `json:"input"`
		}
		if err = json.Unmarshal(req.Params[0], &call); err == nil {
			result, err = c.multicall(common.FromHex(call.Input))
		}
	}
	resp := map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": result}
	if err != nil {
		resp["error"] = map[string]any{"code": -32000, "message": err.Error()}
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(resp)
}

type mockCall = struct {
	Target   common.Address `json:"target"`
	CallData []byte         `json:"callData"`
}

type mockResult = struct {
	Success    bool   `json:"success"`
	ReturnData []byte `json:"returnData"`
}

func (c *hyperammChain) multicall(data []byte) (any, error) {
	if len(data) < 4 {
		return nil, fmt.Errorf("no selector")
	}
	agg, err := gethabi.JSON(strings.NewReader(mockAggregateABI))
	if err != nil {
		return nil, err
	}
	try, err := gethabi.JSON(strings.NewReader(mockTryAggregateABI))
	if err != nil {
		return nil, err
	}
	switch {
	case bytes.Equal(data[:4], agg.Methods["aggregate"].ID):
		args, err := agg.Methods["aggregate"].Inputs.Unpack(data[4:])
		if err != nil {
			return nil, err
		}
		calls := args[0].([]mockCall)
		returnData := make([][]byte, len(calls))
		for i, call := range calls {
			if returnData[i], err = c.view(call); err != nil {
				return nil, err
			}
		}
		out, err := agg.Methods["aggregate"].Outputs.Pack(mockBlock, returnData)
		if err != nil {
			return nil, err
		}
		return hexutil.Encode(out), nil
	case bytes.Equal(data[:4], try.Methods["tryAggregate"].ID):
		args, err := try.Methods["tryAggregate"].Inputs.Unpack(data[4:])
		if err != nil {
			return nil, err
		}
		calls := args[1].([]mockCall)
		results := make([]mockResult, len(calls))
		for i, call := range calls {
			out, err := c.view(call)
			results[i].Success, results[i].ReturnData = err == nil, out
		}
		packed, err := try.Methods["tryAggregate"].Outputs.Pack(results)
		if err != nil {
			return nil, err
		}
		return hexutil.Encode(packed), nil
	}
	return nil, fmt.Errorf("unknown multicall selector %x", data[:4])
}

func (c *hyperammChain) view(call mockCall) ([]byte, error) {
	if len(call.CallData) < 4 {
		return nil, fmt.Errorf("no selector")
	}
	var m gethabi.Method
	for _, abi := range []gethabi.ABI{hyperAMMABI, hyperAMMSwapFeeModuleABI, hyperAMMLensABI} {
		for _, candidate := range abi.Methods {
			if bytes.Equal(candidate.ID, call.CallData[:4]) {
				m = candidate
				break
			}
		}
	}
	if m.ID == nil {
		return nil, fmt.Errorf("unknown selector %x", call.CallData[:4])
	}
	args, err := m.Inputs.Unpack(call.CallData[4:])
	if err != nil {
		return nil, err
	}
	switch m.Name {
	case "paused":
		return m.Outputs.Pack(false)
	case "baseFeeBps":
		return m.Outputs.Pack(uint16(6))
	case "fairPriceInScale18":
		return m.Outputs.Pack(mockFP.ToBig())
	case "getAvailableLiquidity":
		return m.Outputs.Pack(mockR0.ToBig(), mockR1.ToBig())
	case "getSwapFeeInBips":
		tokenIn, amt := args[0].(common.Address), args[2].(*big.Int)
		if c.failFee != nil && c.failFee(tokenIn, amt) {
			return nil, fmt.Errorf("HyperCore read failed")
		}
		return m.Outputs.Pack(valantisstex.SwapFeeModuleData{FeeInBips: mockFeeAt(amt)})
	}
	return nil, fmt.Errorf("no answer for %s", m.Name)
}

func (c *hyperammChain) track(t *testing.T) (entity.Pool, error) {
	t.Helper()
	staticExtraB, err := json.Marshal(StaticExtra{SwapFeeModule: mockFee.String()})
	require.NoError(t, err)
	return c.tracker.GetNewPoolState(context.Background(), entity.Pool{
		Address:  mockPool.String(),
		Exchange: DexType,
		Type:     DexType,
		Reserves: entity.PoolReserves{"0", "0"},
		Tokens: []*entity.PoolToken{
			{Address: mockTok0.String(), Decimals: 6},
			{Address: mockTok1.String(), Decimals: 18},
		},
		StaticExtra: string(staticExtraB),
	}, pool.GetNewPoolStateParams{})
}

func mockGrid(t *testing.T) [2][]*uint256.Int {
	t.Helper()
	precision := big256.TenPow(30)
	return [2][]*uint256.Int{
		feeGridAmounts(big256.MulDivDown(new(uint256.Int), mockR1, mockFP, precision)),
		feeGridAmounts(big256.MulDivDown(new(uint256.Int), mockR0, precision, mockFP)),
	}
}

// One reverting fee sample (transient HyperCore precompile failure) must not sink
// the refresh: the surviving curve points are kept, the failed one is skipped.
func TestPoolTracker_FeeSamplePartialFailure(t *testing.T) {
	t.Parallel()
	grid := mockGrid(t)
	failed := grid[0][3]
	c := newHyperammChain(t, func(tokenIn common.Address, amt *big.Int) bool {
		return tokenIn == mockTok0 && amt.Cmp(failed.ToBig()) == 0
	})
	got, err := c.track(t)
	require.NoError(t, err)

	assert.Equal(t, mockBlock.Uint64(), got.BlockNumber)
	assert.Equal(t, entity.PoolReserves{mockR0.Dec(), mockR1.Dec()}, got.Reserves)

	var extra Extra
	require.NoError(t, json.Unmarshal([]byte(got.Extra), &extra))
	require.Len(t, extra.FeeSamples[0], len(grid[0])) // amount-0 ref + all but the failed sample
	for _, s := range extra.FeeSamples[0] {
		assert.False(t, s.Amount.Eq(failed), "failed sample must be skipped")
		assert.Equal(t, mockFeeAt(s.Amount.ToBig()).Uint64(), s.FeeBps)
	}
	require.Len(t, extra.FeeSamples[1], len(grid[1])+1)
}

// A direction whose whole fee grid reverts fails closed: no refresh, no pool
// quoted from a curve-less state.
func TestPoolTracker_FeeSampleDirectionFailure(t *testing.T) {
	t.Parallel()
	c := newHyperammChain(t, func(tokenIn common.Address, amt *big.Int) bool {
		return tokenIn == mockTok1 && amt.Sign() > 0
	})
	_, err := c.track(t)
	require.ErrorContains(t, err, "no fee sample survived for direction 1")
}

// With no failures both curves are tracked in full, seeded with the amount-0
// reference fee, and the pool quotes from them.
func TestPoolTracker_FeeSampleAllSucceed(t *testing.T) {
	t.Parallel()
	grid := mockGrid(t)
	c := newHyperammChain(t, nil)
	got, err := c.track(t)
	require.NoError(t, err)

	var extra Extra
	require.NoError(t, json.Unmarshal([]byte(got.Extra), &extra))
	assert.Equal(t, [2]uint64{6, 6}, extra.RefFeeFrom)
	for dir := 0; dir < 2; dir++ {
		require.Len(t, extra.FeeSamples[dir], len(grid[dir])+1)
		assert.True(t, extra.FeeSamples[dir][0].Amount.IsZero())
		assert.Equal(t, uint64(6), extra.FeeSamples[dir][0].FeeBps)
		for i, amt := range grid[dir] {
			s := extra.FeeSamples[dir][i+1]
			assert.True(t, s.Amount.Eq(amt))
			assert.Equal(t, mockFeeAt(amt.ToBig()).Uint64(), s.FeeBps)
		}
	}
}
