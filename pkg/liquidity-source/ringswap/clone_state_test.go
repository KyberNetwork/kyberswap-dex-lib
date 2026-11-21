package ringswap

import (
	"math/big"
	"testing"

	"github.com/goccy/go-json"
	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	uniswapv2 "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/uniswap/v2"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/swaplimit"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/bignumber"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/testutil"
)

const (
	cloneTok0  = "0x25f233c3e3676f9e900a89644a3fe5404d643c84" // original token 0
	cloneTok1  = "0x4300000000000000000000000000000000000004" // original token 1
	cloneWTok0 = "0x18755d2cec785ab87680edb8e117615e4b005430" // wrapped token 0
	cloneWTok1 = "0x66714db8f3397c767d0a602458b5b4e3c0fe7dd1" // wrapped token 1
)

func newCloneTestPool(t *testing.T) *PoolSimulator {
	t.Helper()
	extra, err := json.Marshal(uniswapv2.ReserveData{Reserve0: bignumber.NewBig("10089138480746"),
		Reserve1: bignumber.NewBig("10066716097576")})
	require.NoError(t, err)
	ep := entity.Pool{Address: "0x3041cbd36888becc7bbcbc0045e3b1f144466f5f", Exchange: DexType, Type: DexType,
		Extra: string(extra), StaticExtra: `{"fee":3,"feePrecision":1000}`,
		Reserves: []string{"10089138480746", "10066716097576", "1", "1"}}
	for _, tok := range []string{cloneTok0, cloneTok1, cloneWTok0, cloneWTok1} {
		ep.Tokens = append(ep.Tokens, &entity.PoolToken{Address: tok, Swappable: true})
	}
	sim, err := NewPoolSimulator(ep)
	require.NoError(t, err)
	return sim
}

func TestCloneStateIsolatedCopy(t *testing.T) {
	newLimit := func() pool.SwapLimit {
		return swaplimit.NewInventory(DexType, map[string]*big.Int{cloneWTok0: bignumber.NewBig("10089138480746"),
			cloneWTok1: bignumber.NewBig("10066716097576")})
	}
	testutil.TestCloneIsolationLimit(t, newCloneTestPool(t), []testutil.CloneSwap{
		{TokenIn: cloneTok0, TokenOut: cloneTok1, AmountIn: big.NewInt(125224746)},      // wrap in, unwrap out
		{TokenIn: cloneTok1, TokenOut: cloneWTok0, AmountIn: big.NewInt(3_000_000_000)}, // wrap in
		{TokenIn: cloneWTok0, TokenOut: cloneWTok1, AmountIn: big.NewInt(2_000_000_000)},
		{TokenIn: cloneWTok1, TokenOut: cloneTok0, AmountIn: big.NewInt(900_000_000)}, // unwrap out
	}, newLimit)
}
