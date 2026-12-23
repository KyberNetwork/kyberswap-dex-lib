package cl

import (
	"encoding/json"
	"fmt"
	"math/rand"
	"reflect"
	"sort"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/holiman/uint256"
	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	uniswapv3 "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/uniswap/v3"
	uniswapv4 "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/uniswap/v4"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/valueobject"
)

// oqTestHook takes a cut of the input before the swap and of the output after it, both depending on the amount,
// and in mode fee sets the swap's fee itself.
type oqTestHook struct {
	*BaseHook
	fee uint32
}

func (h *oqTestHook) BeforeSwap(p *BeforeSwapParams) (*BeforeSwapResult, error) {
	cut := new(uint256.Int).Div(p.AmountSpecified, uint256.NewInt(997))
	return &BeforeSwapResult{DeltaSpecified: cut, DeltaUnspecified: new(uint256.Int), SwapFee: uniswapv4.FeeAmount(h.fee),
		Gas: 1234}, nil
}

func (h *oqTestHook) AfterSwap(p *AfterSwapParams) (*AfterSwapResult, error) {
	return &AfterSwapResult{HookFee: new(uint256.Int).Div(p.AmountOut, uint256.NewInt(211)), Gas: 77}, nil
}

var (
	oqHookCut = common.HexToAddress("0x00000000000000000000000000000000000e0a01")
	oqHookFee = common.HexToAddress("0x00000000000000000000000000000000000e0a02")
	_         = RegisterHooksFactory(func(p *HookParam) Hook {
		return &oqTestHook{BaseHook: NewBaseHook(valueobject.ExchangePancakeInfinityCL, p)}
	}, oqHookCut)
	_ = RegisterHooksFactory(func(p *HookParam) Hook {
		return &oqTestHook{BaseHook: NewBaseHook(valueobject.ExchangePancakeInfinityCL, p), fee: 12345}
	}, oqHookFee)
)

// randomAmtOutQuoterPool is the sample pool at a random tick among its own, its liquidity summed from the ticks
// below, with a random hook (none, a cut, a cut and its own fee), native flags and chain.
func randomAmtOutQuoterPool(t testing.TB, rng *rand.Rand) *PoolSimulator {
	t.Helper()
	var ent entity.Pool
	require.NoError(t, json.Unmarshal([]byte(poolData), &ent))
	var extra ExtraU256
	require.NoError(t, json.Unmarshal([]byte(ent.Extra), &extra))
	ticks := extra.Ticks
	sort.Slice(ticks, func(i, j int) bool { return ticks[i].Index < ticks[j].Index })
	if n := rng.Intn(len(ticks)); rng.Intn(3) > 0 { // move the price to a tick of the pool
		cur := ticks[n].Index + rng.Intn(int(extra.TickSpacing))
		liq := new(uint256.Int)
		for _, tk := range ticks {
			if tk.Index <= cur {
				if tk.LiquidityNet.IsNegative() {
					liq.Sub(liq, new(uint256.Int).Neg((*uint256.Int)(tk.LiquidityNet)))
				} else {
					liq.Add(liq, (*uint256.Int)(tk.LiquidityNet))
				}
			}
		}
		var sp uint256.Int
		require.NoError(t, uniswapv3.GetSqrtRatioAtTick(cur, &sp))
		extra.Tick, extra.Liquidity, extra.SqrtPriceX96 = &cur, liq, &sp
	}
	extraBytes, err := json.Marshal(extra)
	require.NoError(t, err)
	ent.Extra = string(extraBytes)
	var static StaticExtra
	require.NoError(t, json.Unmarshal([]byte(ent.StaticExtra), &static))
	static.IsNative = [2]bool{rng.Intn(3) == 0, rng.Intn(3) == 0}
	switch rng.Intn(3) {
	case 1:
		static.HooksAddress, static.HasSwapPermissions = oqHookCut, true
	case 2:
		static.HooksAddress, static.HasSwapPermissions = oqHookFee, true
	}
	staticBytes, err := json.Marshal(static)
	require.NoError(t, err)
	ent.StaticExtra = string(staticBytes)
	p, err := NewPoolSimulator(ent, []valueobject.ChainID{56, valueobject.ChainIDArc}[rng.Intn(2)])
	require.NoError(t, err)
	return p
}

func calcOutRecovered(q pool.IAmtOutQuoter, p pool.CalcAmtOutParams) (r *pool.CalcAmtOutResult, err error) {
	defer func() {
		if x := recover(); x != nil {
			r, err = nil, fmt.Errorf("panic: %v", x)
		}
	}()
	return q.CalcAmtOut(p)
}

// TestAmtOutQuoterMatchesCalcAmtOut quotes random states of the sample pool, with and without hooks, through the
// amount-out quoter and through CalcAmtOut, in a random order and both ways on one quoter: every result, swap info and
// error must be the same.
func TestAmtOutQuoterMatchesCalcAmtOut(t *testing.T) {
	t.Parallel()
	rng := rand.New(rand.NewSource(5))
	var quotes, failed int
	for range 150 {
		p := randomAmtOutQuoterPool(t, rng)
		a, b := p.Info.Tokens[0], p.Info.Tokens[1]
		for _, dir := range [][2]string{{a, b}, {b, a}} {
			q := pool.NewAmtOutQuoter(p, dir[0], dir[1])
			require.NotNil(t, q)
			for range 80 {
				in, out := dir[0], dir[1]
				if rng.Intn(8) == 0 {
					in, out = out, in
				}
				amt := uint256.Int{rng.Uint64(), rng.Uint64(), rng.Uint64(), rng.Uint64()}
				amt.Rsh(&amt, uint(256-rng.Intn(110)))
				param := pool.CalcAmtOutParams{TokenAmountIn: pool.TokenAmt{Token: in, Amount: amt}, TokenOut: out}
				want, wantErr := calcOutRecovered(p, param)
				got, gotErr := calcOutRecovered(q, param)
				quotes++
				if wantErr != nil {
					failed++
				}
				if fmt.Sprint(wantErr) != fmt.Sprint(gotErr) || !reflect.DeepEqual(want, got) {
					t.Fatalf("%s %s->%s: CalcAmtOut %+v, %v; amount-out quoter %+v, %v", amt.Dec(), in, out, want, wantErr,
						got, gotErr)
				}
			}
		}
	}
	t.Logf("%d quotes, %d errors", quotes, failed)
	require.Greater(t, quotes-failed, quotes/3)
}

func TestAmtOutQuoterIsRegistered(t *testing.T) {
	t.Parallel()
	var ent entity.Pool
	require.NoError(t, json.Unmarshal([]byte(poolData), &ent))
	p, err := NewPoolSimulator(ent, 56)
	require.NoError(t, err)
	_, ok := pool.NewAmtOutQuoter(p, ent.Tokens[0].Address, ent.Tokens[1].Address).(*AmtOutQuoter)
	require.True(t, ok)
}
