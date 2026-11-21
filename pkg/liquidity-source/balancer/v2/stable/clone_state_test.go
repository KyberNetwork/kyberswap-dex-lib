package stable

import (
	"fmt"
	"math/big"
	"strings"
	"testing"

	"github.com/goccy/go-json"
	"github.com/holiman/uint256"
	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/balancer/v2/shared"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/testutil"
)

const (
	cloneTokA = "0x000000000000000000000000000000000000000a"
	cloneTokB = "0x000000000000000000000000000000000000000b"
	cloneTokC = "0x000000000000000000000000000000000000000c"
	cloneBase = "0x00000000000000000000000000000000000000ba"
)

func cloneE18(n int64) *big.Int { return new(big.Int).Mul(big.NewInt(n), big.NewInt(1e18)) }

// newCloneTestPool builds a stable pool (amp 200) through the factory path (entity.Pool JSON -> NewPoolSimulator).
func newCloneTestPool(t *testing.T, addr, poolType string, ver int, tokens []string, reserves []*big.Int,
	basePools map[string][]string, basePoolMap map[string]pool.IPoolSimulator) *PoolSimulator {
	t.Helper()
	ep := entity.Pool{Address: addr, Exchange: DexType, Type: DexType}
	sf := make([]string, len(tokens))
	for i, tok := range tokens {
		ep.Tokens = append(ep.Tokens, &entity.PoolToken{Address: tok, Swappable: true})
		ep.Reserves = append(ep.Reserves, reserves[i].String())
		sf[i] = `"0xde0b6b3a7640000"`
	}
	ep.Extra = `{"amp":"0x30d40","swapFeePercentage":"0x5af3107a4000","protocolSwapFeePercentage":"0x0",` +
		`"scalingFactors":[` + strings.Join(sf, ",") + `],"paused":false}`
	bp, err := json.Marshal(basePools)
	require.NoError(t, err)
	ep.StaticExtra = fmt.Sprintf(`{"poolId":"%s0001","poolType":"%s","poolTypeVersion":%d,"poolSpecialization":0,`+
		`"vault":"0xba12222222228d8ba445958a75a0704d566bf2c8","batchSwapEnabled":true,"basePools":%s}`,
		addr, poolType, ver, bp)
	sim, err := NewPoolSimulator(ep, basePoolMap)
	require.NoError(t, err)
	return sim
}

func TestCloneStateIsolatedCopy(t *testing.T) {
	for _, tc := range []struct {
		poolType string
		ver      int
	}{{"Stable", 1}, {"Stable", 2}, {poolTypeMetaStable, 1}} {
		t.Run(fmt.Sprintf("%s-v%d", tc.poolType, tc.ver), func(t *testing.T) {
			sim := newCloneTestPool(t, "0x00000000000000000000000000000000000000f1", tc.poolType, tc.ver,
				[]string{cloneTokA, cloneTokB, cloneTokC},
				[]*big.Int{cloneE18(1_000_000), cloneE18(1_200_000), cloneE18(900_000)}, nil, nil)
			testutil.TestCloneIsolation(t, sim, []testutil.CloneSwap{
				{TokenIn: cloneTokA, TokenOut: cloneTokB, AmountIn: cloneE18(1_000)},
				{TokenIn: cloneTokB, TokenOut: cloneTokC, AmountIn: cloneE18(50_000)},
				{TokenIn: cloneTokC, TokenOut: cloneTokA, AmountIn: cloneE18(20_000)},
			})
		})
	}
}

// The main pool's swaps through a base pool update the base pool: a clone must carry its own base pools.
func TestCloneStateIsolatedCopyNested(t *testing.T) {
	base := newCloneTestPool(t, cloneBase, "Stable", 2, []string{cloneTokA, cloneTokB},
		[]*big.Int{cloneE18(1_000_000), cloneE18(1_000_000)}, nil, nil)
	base.totalSupply = uint256.MustFromBig(cloneE18(2_000_000)) // the tracker leaves it to the vault; a base pool needs it
	main := newCloneTestPool(t, "0x00000000000000000000000000000000000000f2", "Stable", 2,
		[]string{cloneBase, cloneTokC}, []*big.Int{cloneE18(1_000_000), cloneE18(1_000_000)},
		map[string][]string{cloneBase: {cloneTokA, cloneTokB}}, map[string]pool.IPoolSimulator{cloneBase: base})
	require.Len(t, main.basePools, 1)
	testutil.TestCloneIsolation(t, main, []testutil.CloneSwap{
		{TokenIn: cloneTokA, TokenOut: cloneTokC, AmountIn: cloneE18(1_000)},
		{TokenIn: cloneTokC, TokenOut: cloneTokB, AmountIn: cloneE18(2_000)},
		{TokenIn: cloneTokC, TokenOut: cloneTokA, AmountIn: cloneE18(3_000)},
	})
}

// A base pool without a CloneState of its own makes the main pool's CloneState nil (the caller's deep copy).
func TestCloneStateNilWhenBasePoolHasNone(t *testing.T) {
	main := newCloneTestPool(t, "0x00000000000000000000000000000000000000f3", "Stable", 2,
		[]string{cloneBase, cloneTokC}, []*big.Int{cloneE18(1_000_000), cloneE18(1_000_000)}, nil, nil)
	main.basePools = map[string]shared.IBasePool{cloneBase: noCloneBasePool{&PoolSimulator{}}}
	require.Nil(t, main.CloneState())
	main.basePools = map[string]shared.IBasePool{}
	require.NotNil(t, main.CloneState())
}

type noCloneBasePool struct{ *PoolSimulator }

func (noCloneBasePool) CloneState() pool.IPoolSimulator { return nil }
