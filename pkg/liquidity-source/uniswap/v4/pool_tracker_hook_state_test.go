package uniswapv4

import (
	"context"
	"math/big"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/KyberNetwork/ethrpc"
	"github.com/KyberNetwork/int256"
	"github.com/goccy/go-json"
	"github.com/holiman/uint256"
	"github.com/samber/lo"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	uniswapv3 "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/uniswap/v3"
)

// extraSpyHook records the pool state that Track observes.
type extraSpyHook struct {
	*BaseHook
	trackedExtra Extra
}

func (h *extraSpyHook) Track(_ context.Context, param *HookParam) (json.RawMessage, error) {
	if err := json.Unmarshal([]byte(param.Pool.Extra), &h.trackedExtra); err != nil {
		return nil, err
	}
	return json.RawMessage(`{"new":true}`), nil
}

// Track's RPC calls observe the block just fetched, so the Pool.Extra it sees
// must describe that same block. A hook that simulates the pool inside Track
// (the auto-detect hook inverts its quoter probes against a simulator built
// from Pool.Extra) would otherwise read a price move since the previous round
// as a hook fee, and attribute it to the wrong swap side.
func TestResolveHookState_TrackSeesFreshPoolState(t *testing.T) {
	sqrtPriceOne, _ := new(big.Int).SetString("79228162514264337593543950336", 10)
	ticks := func(l int64) []Tick {
		return []Tick{
			{Index: -600, LiquidityGross: uint256.NewInt(uint64(l)), LiquidityNet: int256.NewInt(l)},
			{Index: 600, LiquidityGross: uint256.NewInt(uint64(l)), LiquidityNet: int256.NewInt(-l)},
		}
	}

	staleExtra, err := json.Marshal(Extra{
		Extra: &uniswapv3.Extra{
			Liquidity:    uint256.NewInt(1e18),
			SqrtPriceX96: uint256.MustFromBig(sqrtPriceOne),
			TickSpacing:  60,
			Tick:         new(int),
			Ticks:        ticks(1e18),
		},
	})
	require.NoError(t, err)
	p := &entity.Pool{Address: "0xpool", Extra: string(staleExtra)}

	freshSqrtPrice := uint256.MustFromDecimal("79267784519130042428790663799") // price +0.1%
	freshTicks := ticks(2e18)
	result := &FetchRPCResult{
		Liquidity:   uint256.NewInt(2e18),
		TickSpacing: 60,
		Slot0:       Slot0Data{SqrtPriceX96: freshSqrtPrice, Tick: lo.ToPtr(int32(9))},
	}

	hook := &extraSpyHook{BaseHook: &BaseHook{}}
	tracker := &PoolTracker{config: &Config{}}
	hookParam := &HookParam{Cfg: tracker.config, Pool: p}
	require.NoError(t, tracker.resolveHookState(context.Background(), hook, hookParam, result, freshTicks))

	got := hook.trackedExtra
	require.NotNil(t, got.Extra)
	assert.Equal(t, freshSqrtPrice.String(), got.SqrtPriceX96.Dec(), "Track saw the previous round's sqrtPriceX96")
	assert.Equal(t, 9, *got.Tick, "Track saw the previous round's tick")
	assert.Equal(t, big.NewInt(2e18).String(), got.Liquidity.Dec(), "Track saw the previous round's liquidity")
	require.Len(t, got.Ticks, len(freshTicks))
	for i := range freshTicks {
		assert.Equal(t, freshTicks[i].LiquidityNet.Dec(), got.Ticks[i].LiquidityNet.Dec(), "Track saw the previous round's ticks")
	}
	assert.JSONEq(t, `{"new":true}`, string(result.HookExtra))
}

// reservesFromExtraHook reports reserves it reads from HookExtra, which Track just wrote.
type reservesFromExtraHook struct{ *BaseHook }

func (h reservesFromExtraHook) Track(context.Context, *HookParam) (json.RawMessage, error) {
	return json.RawMessage(`{"r":["5","7"]}`), nil
}

func (h reservesFromExtraHook) GetReserves(_ context.Context, param *HookParam) (entity.PoolReserves, error) {
	var x struct{ R entity.PoolReserves }
	err := param.HookExtra.Unmarshal(&x)
	return x.R, err
}

// A hook's reserves must surface in the same refresh that discovers them.
func TestResolveHookState_GetReservesSeesTrackOutput(t *testing.T) {
	tracker := &PoolTracker{config: &Config{}}
	hookParam := &HookParam{Cfg: tracker.config, Pool: &entity.Pool{Address: "0xpool"}}
	result := &FetchRPCResult{Liquidity: uint256.NewInt(0), TickSpacing: 60,
		Slot0: Slot0Data{SqrtPriceX96: uint256.NewInt(1 << 62), Tick: new(int32)}}

	require.NoError(t, tracker.resolveHookState(context.Background(),
		reservesFromExtraHook{&BaseHook{}}, hookParam, result, nil))

	assert.Equal(t, entity.PoolReserves{"5", "7"}, result.Reserves)
}

// The tracker persists Track's output through ToExtra. If it dropped hX,
// every hook's carried state would silently reset on each refresh.
func TestFetchRPCResult_ToExtra_CarriesHookExtra(t *testing.T) {
	result := &FetchRPCResult{
		Liquidity:   uint256.NewInt(7),
		TickSpacing: 60,
		Slot0:       Slot0Data{SqrtPriceX96: uint256.NewInt(11), Tick: lo.ToPtr(int32(-3))},
		HookExtra:   json.RawMessage(`{"model":1}`),
	}
	ticks := []Tick{{Index: -60, LiquidityGross: uint256.NewInt(7), LiquidityNet: int256.NewInt(7)}}

	buf, err := json.Marshal(result.ToExtra(ticks))
	require.NoError(t, err)
	var got Extra
	require.NoError(t, json.Unmarshal(buf, &got))

	require.NotNil(t, got.Extra)
	assert.Equal(t, "7", got.Liquidity.Dec())
	assert.Equal(t, uint64(60), got.TickSpacing)
	assert.Equal(t, "11", got.SqrtPriceX96.Dec())
	assert.Equal(t, -3, *got.Tick)
	require.Len(t, got.Ticks, 1)
	assert.Equal(t, -60, got.Ticks[0].Index)
	assert.JSONEq(t, `{"model":1}`, string(got.HookExtra), "Track's output must be persisted")
}

// GetHook builds the hook from HookParam.HookExtra, not Pool.Extra, so
// fetchOnchainState must seed it from the pool's persisted hX.
func TestFetchOnchainState_SeedsHookExtraFromPersistedExtra(t *testing.T) {
	priorExtra, err := json.Marshal(Extra{
		Extra:     &uniswapv3.Extra{Liquidity: uint256.NewInt(1)},
		HookExtra: json.RawMessage(`{"b":384,"lg":[0,0]}`),
	})
	require.NoError(t, err)

	p := &entity.Pool{
		Address:     "0xpool",
		StaticExtra: `{"hooks":"0x0000000000000000000000000000000000000001"}`,
		Extra:       string(priorExtra),
	}

	stub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer stub.Close()

	tracker := &PoolTracker{
		config:       &Config{},
		ethrpcClient: ethrpc.New(stub.URL),
	}

	_, _, hookParam, _ := tracker.fetchOnchainState(context.Background(), p, 0, nil)
	require.NotNil(t, hookParam)
	assert.JSONEq(t, `{"b":384,"lg":[0,0]}`, string(hookParam.HookExtra),
		"fetchOnchainState must seed HookExtra from the pool's persisted hX")
}
