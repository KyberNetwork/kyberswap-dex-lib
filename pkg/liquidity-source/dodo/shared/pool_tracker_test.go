package shared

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
	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
)

const tryBlockAndAggregateABIJSON = `[{"name":"tryBlockAndAggregate","type":"function","stateMutability":"nonpayable",
"inputs":[{"name":"requireSuccess","type":"bool"},{"name":"calls","type":"tuple[]","components":[{"name":"target","type":"address"},{"name":"callData","type":"bytes"}]}],
"outputs":[{"name":"blockNumber","type":"uint256"},{"name":"blockHash","type":"bytes32"},{"name":"returnData","type":"tuple[]","components":[{"name":"success","type":"bool"},{"name":"returnData","type":"bytes"}]}]}]`

type dodoV2MockPool struct {
	blockNumber uint64
	poolAddr    common.Address
	baseToken   common.Address
	quoteToken  common.Address
	baseBal     *big.Int
	quoteBal    *big.Int
	mtFeeBase   *big.Int // nil => _MT_FEE_BASE_() reverts
	mtFeeQuote  *big.Int // nil => _MT_FEE_QUOTE_() reverts

	probedMtFeeBase  bool
	probedMtFeeQuote bool
	callCount        int
}

func newDodoV2MockServer(t *testing.T, m *dodoV2MockPool) *PoolTracker {
	t.Helper()
	mcABI, err := gethabi.JSON(strings.NewReader(tryBlockAndAggregateABIJSON))
	require.NoError(t, err)
	method := mcABI.Methods["tryBlockAndAggregate"]

	type mcCall struct {
		Target   common.Address
		CallData []byte
	}
	type mcResult struct {
		Success    bool
		ReturnData []byte
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		var req struct {
			ID     json.RawMessage   `json:"id"`
			Method string            `json:"method"`
			Params []json.RawMessage `json:"params"`
		}
		var result any
		err := json.Unmarshal(body, &req)
		if err == nil && req.Method == "eth_call" && len(req.Params) >= 1 {
			var call struct {
				Data  string `json:"data"`
				Input string `json:"input"`
			}
			err = json.Unmarshal(req.Params[0], &call)
			rawHex := call.Input
			if rawHex == "" {
				rawHex = call.Data
			}
			raw := common.FromHex(rawHex)
			if err == nil && len(raw) >= 4 && bytes.Equal(raw[:4], method.ID) {
				var unpacked []any
				unpacked, err = method.Inputs.Unpack(raw[4:])
				if err == nil {
					var calls []mcCall
					rawCalls, _ := json.Marshal(unpacked[1])
					_ = json.Unmarshal(rawCalls, &calls)
					m.callCount = len(calls)

					results := make([]mcResult, len(calls))
					for i, c := range calls {
						results[i] = m.answerCall(t, c.Target, c.CallData)
					}
					var packed []byte
					packed, err = method.Outputs.Pack(new(big.Int).SetUint64(m.blockNumber), [32]byte{}, results)
					if err == nil {
						result = hexutil.Encode(packed)
					}
				}
			} else if err == nil {
				err = errors.New("unexpected eth_call method")
			}
		} else if err == nil {
			err = fmt.Errorf("unexpected rpc method %q", req.Method)
		}

		resp := map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": result}
		if err != nil {
			resp["error"] = map[string]any{"code": -32000, "message": err.Error()}
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(resp)
	}))
	t.Cleanup(srv.Close)

	client := ethrpc.New(srv.URL).SetMulticallContract(common.HexToAddress("0xca11bde05977b3631167028862be2a173976ca11"))
	tracker, err := NewPoolTracker(&Config{DexID: "dodo-dsp"}, client)
	require.NoError(t, err)
	return tracker
}

func (m *dodoV2MockPool) answerCall(t *testing.T, target common.Address, callData []byte) struct {
	Success    bool
	ReturnData []byte
} {
	t.Helper()
	ret := func(ok bool, data []byte) struct {
		Success    bool
		ReturnData []byte
	} {
		return struct {
			Success    bool
			ReturnData []byte
		}{Success: ok, ReturnData: data}
	}
	if len(callData) < 4 {
		return ret(false, nil)
	}
	sel := callData[:4]
	pack := func(name string, vals ...any) []byte {
		out, err := V2PoolABI.Methods[name].Outputs.Pack(vals...)
		require.NoError(t, err)
		return out
	}

	switch {
	case target == m.poolAddr && bytes.Equal(sel, V2PoolABI.Methods[dodoV2MethodGetPMMStateForCall].ID):
		return ret(true, pack(dodoV2MethodGetPMMStateForCall,
			big.NewInt(1_000_000_000_000_000_000), // i
			big.NewInt(80_000_000_000_000),        // K
			big.NewInt(113_265_323),               // B
			big.NewInt(25_106_607),                // Q
			big.NewInt(69_192_665),                // B0
			big.NewInt(69_173_077),                // Q0
			big.NewInt(2),                         // R
		))
	case target == m.poolAddr && bytes.Equal(sel, V2PoolABI.Methods[dodoV1MethodLpFeeRate].ID):
		return ret(true, pack(dodoV1MethodLpFeeRate, big.NewInt(0)))
	case target == m.poolAddr && bytes.Equal(sel, V2PoolABI.Methods[dodoV2MethodGetUserFeeRate].ID):
		return ret(true, pack(dodoV2MethodGetUserFeeRate, big.NewInt(10_000_000_000_000), big.NewInt(0)))
	case target == m.poolAddr && bytes.Equal(sel, V2PoolABI.Methods[dodoV2MethodMinBaseSwapAmount].ID):
		return ret(false, nil)
	case target == m.poolAddr && bytes.Equal(sel, V2PoolABI.Methods[dodoV2MethodMinQuoteSwapAmount].ID):
		return ret(false, nil)
	case target == m.baseToken && bytes.Equal(sel, V2PoolABI.Methods[dodoV2MethodBalanceOf].ID):
		return ret(true, pack(dodoV2MethodBalanceOf, m.baseBal))
	case target == m.quoteToken && bytes.Equal(sel, V2PoolABI.Methods[dodoV2MethodBalanceOf].ID):
		return ret(true, pack(dodoV2MethodBalanceOf, m.quoteBal))
	case target == m.poolAddr && bytes.Equal(sel, V2PoolABI.Methods[dodoV2MethodMtFeeBase].ID):
		m.probedMtFeeBase = true
		if m.mtFeeBase == nil {
			return ret(false, nil)
		}
		return ret(true, pack(dodoV2MethodMtFeeBase, m.mtFeeBase))
	case target == m.poolAddr && bytes.Equal(sel, V2PoolABI.Methods[dodoV2MethodMtFeeQuote].ID):
		m.probedMtFeeQuote = true
		if m.mtFeeQuote == nil {
			return ret(false, nil)
		}
		return ret(true, pack(dodoV2MethodMtFeeQuote, m.mtFeeQuote))
	default:
		return ret(false, nil)
	}
}

func makeIncidentTestPool(staticType string) entity.Pool {
	return entity.Pool{
		Address:  "0x2e50e3e18c19c7d80b81888a961a13aee49b962e",
		Exchange: "dodo-dsp",
		Type:     "dodo-dsp",
		Tokens: []*entity.PoolToken{
			{Address: "0xfd086bc7cd5c481dcc9c85ebe478a1c0b69fcbb9", Decimals: 6, Swappable: true},
			{Address: "0xaf88d065e77c8cc2239327c5edb3a432268e5831", Decimals: 6, Swappable: true},
		},
		StaticExtra: fmt.Sprintf(`{"poolId":"0x2e50e3e18c19c7d80b81888a961a13aee49b962e","type":%q}`, staticType),
	}
}

func TestPoolTrackerDodoV2_MtFeeProbeDecidesNotLabel(t *testing.T) {
	t.Parallel()

	poolAddr := common.HexToAddress("0x2e50e3e18c19c7d80b81888a961a13aee49b962e")
	baseToken := common.HexToAddress("0xfd086bc7cd5c481dcc9c85ebe478a1c0b69fcbb9")
	quoteToken := common.HexToAddress("0xaf88d065e77c8cc2239327c5edb3a432268e5831")

	t.Run("DSP label whose _MT_FEE_* calls succeed stores MtFeeBase and MtFeeQuote", func(t *testing.T) {
		t.Parallel()
		mock := &dodoV2MockPool{
			blockNumber: 531632801,
			poolAddr:    poolAddr,
			baseToken:   baseToken,
			quoteToken:  quoteToken,
			baseBal:     big.NewInt(1_140_087_013),
			quoteBal:    big.NewInt(1_059_817_243),
			mtFeeBase:   big.NewInt(1_026_821_690),
			mtFeeQuote:  big.NewInt(1_034_710_636),
		}
		tracker := newDodoV2MockServer(t, mock)

		updated, err := tracker.GetNewPoolState(context.Background(), makeIncidentTestPool(SubgraphPoolTypeDodoStable), pool.GetNewPoolStateParams{})
		require.NoError(t, err)
		require.Equal(t, uint64(531632801), updated.BlockNumber)

		var extra V2Extra
		require.NoError(t, json.Unmarshal([]byte(updated.Extra), &extra))
		require.Equal(t, uint256.NewInt(1_026_821_690), extra.MtFeeBase)
		require.Equal(t, uint256.NewInt(1_034_710_636), extra.MtFeeQuote)
		require.Equal(t, uint256.NewInt(1_140_087_013), extra.BaseBalance)
		require.Equal(t, uint256.NewInt(1_059_817_243), extra.QuoteBalance)
		require.Equal(t, V2Unsynced{}, extra.Unsynced(), "accrued mt fees must not become unsynced surplus")
		require.True(t, mock.probedMtFeeBase, "_MT_FEE_BASE_ must be probed even when staticExtra.type is DSP")
		require.True(t, mock.probedMtFeeQuote, "_MT_FEE_QUOTE_ must be probed even when staticExtra.type is DSP")
		require.Equal(t, 9, mock.callCount)
	})

	t.Run("DSP label whose _MT_FEE_* calls revert keeps balances with no fee", func(t *testing.T) {
		t.Parallel()
		mock := &dodoV2MockPool{
			blockNumber: 531632801,
			poolAddr:    poolAddr,
			baseToken:   baseToken,
			quoteToken:  quoteToken,
			baseBal:     big.NewInt(113_265_823), // 500 wei genuine surplus
			quoteBal:    big.NewInt(25_106_607),
			mtFeeBase:   nil, // reverts on non-GSP
			mtFeeQuote:  nil, // reverts on non-GSP
		}
		tracker := newDodoV2MockServer(t, mock)

		updated, err := tracker.GetNewPoolState(context.Background(), makeIncidentTestPool(SubgraphPoolTypeDodoStable), pool.GetNewPoolStateParams{})
		require.NoError(t, err)
		require.True(t, mock.probedMtFeeBase, "_MT_FEE_BASE_ must be probed for non-GSP labels")
		require.True(t, mock.probedMtFeeQuote, "_MT_FEE_QUOTE_ must be probed for non-GSP labels")
		require.Equal(t, 9, mock.callCount)

		var extra V2Extra
		require.NoError(t, json.Unmarshal([]byte(updated.Extra), &extra))
		require.Nil(t, extra.MtFeeBase)
		require.Nil(t, extra.MtFeeQuote)
		require.Equal(t, uint256.NewInt(113_265_823), extra.BaseBalance)
		require.Equal(t, uint256.NewInt(25_106_607), extra.QuoteBalance)
		require.Equal(t, [2]uint256.Int{*uint256.NewInt(500), {}}, extra.Unsynced().Surplus)
	})

	t.Run("DSP label with only one _MT_FEE_* call succeeding fails closed by dropping balances", func(t *testing.T) {
		t.Parallel()
		mock := &dodoV2MockPool{
			blockNumber: 531632801,
			poolAddr:    poolAddr,
			baseToken:   baseToken,
			quoteToken:  quoteToken,
			baseBal:     big.NewInt(1_140_087_013),
			quoteBal:    big.NewInt(1_059_817_243),
			mtFeeBase:   big.NewInt(1_026_821_690),
			mtFeeQuote:  nil, // partial failure
		}
		tracker := newDodoV2MockServer(t, mock)

		updated, err := tracker.GetNewPoolState(context.Background(), makeIncidentTestPool(SubgraphPoolTypeDodoStable), pool.GetNewPoolStateParams{})
		require.NoError(t, err)

		var extra V2Extra
		require.NoError(t, json.Unmarshal([]byte(updated.Extra), &extra))
		require.Nil(t, extra.MtFeeBase)
		require.Nil(t, extra.MtFeeQuote)
		require.Nil(t, extra.BaseBalance)
		require.Nil(t, extra.QuoteBalance)
		require.Equal(t, V2Unsynced{}, extra.Unsynced())
		require.True(t, mock.probedMtFeeBase)
		require.True(t, mock.probedMtFeeQuote)
	})

	t.Run("GSP label whose _MT_FEE_* calls revert fails closed by dropping balances", func(t *testing.T) {
		t.Parallel()
		mock := &dodoV2MockPool{
			blockNumber: 531632801,
			poolAddr:    poolAddr,
			baseToken:   baseToken,
			quoteToken:  quoteToken,
			baseBal:     big.NewInt(1_140_087_013),
			quoteBal:    big.NewInt(1_059_817_243),
			mtFeeBase:   nil,
			mtFeeQuote:  nil,
		}
		tracker := newDodoV2MockServer(t, mock)

		updated, err := tracker.GetNewPoolState(context.Background(), makeIncidentTestPool(SubgraphPoolTypeDodoGasSaving), pool.GetNewPoolStateParams{})
		require.NoError(t, err)
		var extra V2Extra
		require.NoError(t, json.Unmarshal([]byte(updated.Extra), &extra))
		require.Nil(t, extra.MtFeeBase)
		require.Nil(t, extra.MtFeeQuote)
		require.Nil(t, extra.BaseBalance)
		require.Nil(t, extra.QuoteBalance)
		require.Equal(t, V2Unsynced{}, extra.Unsynced())
	})
}
