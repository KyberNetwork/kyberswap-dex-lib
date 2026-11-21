package balancerv1

import (
	"math/big"
	"testing"

	"github.com/goccy/go-json"
	"github.com/holiman/uint256"
	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/testutil"
)

const (
	cloneWeth = "0xc02aaa39b223fe8d0a0e5c4f27ead9083c756cc2"
	cloneWbtc = "0x2260fac5e5542a773aa44fbcfedf7c193bc2c599"
	cloneDai  = "0x6b175474e89094c44da98b954eedeac495271d0f"
)

func newCloneTestPool(t *testing.T) *PoolSimulator {
	t.Helper()
	extra, err := json.Marshal(PoolExtra{Records: map[string]Record{
		cloneWeth: {Bound: true, Balance: uint256.MustFromDecimal("181453339134494385762"),
			Denorm: uint256.MustFromDecimal("25000000000000000000")},
		cloneWbtc: {Bound: true, Balance: uint256.MustFromDecimal("982184296"),
			Denorm: uint256.MustFromDecimal("15000000000000000000")},
		cloneDai: {Bound: true, Balance: uint256.MustFromDecimal("500000000000000000000000"),
			Denorm: uint256.MustFromDecimal("10000000000000000000")},
	}, PublicSwap: true, SwapFee: uint256.MustFromDecimal("4000000000000000")})
	require.NoError(t, err)
	ep := entity.Pool{Address: "0x0000000000000000000000000000000000000b01", Exchange: DexType, Type: DexType,
		Extra: string(extra), Reserves: []string{"181453339134494385762", "982184296", "500000000000000000000000"}}
	for _, tok := range []string{cloneWeth, cloneWbtc, cloneDai} {
		ep.Tokens = append(ep.Tokens, &entity.PoolToken{Address: tok, Swappable: true})
	}
	sim, err := NewPoolSimulator(ep)
	require.NoError(t, err)
	return sim
}

func TestCloneStateIsolatedCopy(t *testing.T) {
	e := func(s string) *big.Int { v, _ := new(big.Int).SetString(s, 10); return v }
	testutil.TestCloneIsolation(t, newCloneTestPool(t), []testutil.CloneSwap{
		{TokenIn: cloneWeth, TokenOut: cloneWbtc, AmountIn: e("2000000000000000000")},
		{TokenIn: cloneDai, TokenOut: cloneWeth, AmountIn: e("10000000000000000000000")},
		{TokenIn: cloneWbtc, TokenOut: cloneDai, AmountIn: e("5000000")},
		{TokenIn: cloneWeth, TokenOut: cloneDai, AmountIn: e("8000000000000000000")},
	})
}
