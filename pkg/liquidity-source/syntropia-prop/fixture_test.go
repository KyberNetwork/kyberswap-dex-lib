package syntropiaprop

import (
	"math/big"
	"testing"
	"time"

	"github.com/goccy/go-json"
	"github.com/holiman/uint256"
	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	orderbook "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/order-book"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
)

const (
	testPool = "0x05ca2d5786703b34fca134bc64ae44392e753713"
	testLens = "0x5c60e442a1592e52bf96646b05c8279a50f2131a"
	testWETH = "0x4200000000000000000000000000000000000006"
	testUSDC = "0x833589fcd6edb6e08f4c7c32d4f71b54bda02913"
)

// The lens's WETH/USDC book on a Base fork at block 62,603,623.
var (
	fixtureBids = []Level{ // spend WETH, receive USDC
		{uint256.MustFromDecimal("1114009185377069829"), uint256.MustFromDecimal("1874174999")},
		{uint256.MustFromDecimal("2228018370754139658"), uint256.MustFromDecimal("3747828749")},
		{uint256.MustFromDecimal("4456036741508279316"), uint256.MustFromDecimal("7493564999")},
		{uint256.MustFromDecimal("8912073483016558632"), uint256.MustFromDecimal("14978774999")},
		{uint256.MustFromDecimal("17824146966033117265"), uint256.MustFromDecimal("29924129999")},
		{uint256.MustFromDecimal("35648293932066234530"), uint256.MustFromDecimal("59766119999")},
	}
	fixtureAsks = []Level{ // spend USDC, receive WETH
		{uint256.MustFromDecimal("1051967761"), uint256.MustFromDecimal("624778010460600910")},
		{uint256.MustFromDecimal("2103935522"), uint256.MustFromDecimal("1249457268667197033")},
		{uint256.MustFromDecimal("4207871044"), uint256.MustFromDecimal("2498524528432501737")},
		{uint256.MustFromDecimal("8415742089"), uint256.MustFromDecimal("4995489021851022808")},
		{uint256.MustFromDecimal("16831484178"), uint256.MustFromDecimal("9984727901042772010")},
		{uint256.MustFromDecimal("33662968357"), uint256.MustFromDecimal("19944455232040924240")},
	}
	fixtureBalanceWETH = uint256.MustFromDecimal("20000456510518448683")
	fixtureBalanceUSDC = uint256.MustFromDecimal("60000000000")
)

func bi(value string) *big.Int {
	n, ok := new(big.Int).SetString(value, 10)
	if !ok {
		panic(value)
	}
	return n
}

func fixturePool(t testing.TB, age, expiresIn time.Duration) entity.Pool {
	t.Helper()
	bids, err := levelsToOrderbook(fixtureBids, 18, 6, 10_000)
	require.NoError(t, err)
	asks, err := levelsToOrderbook(fixtureAsks, 6, 18, 10_000)
	require.NoError(t, err)
	snapshot := time.Now().Add(-age)
	extra, err := json.Marshal(Extra{
		Extra:  orderbook.Extra{LevelsFrom: [2][]orderbook.Level{bids, asks}},
		Expiry: snapshot.Add(expiresIn).Unix(),
	})
	require.NoError(t, err)
	return entity.Pool{
		Address:   testPool + "_" + testWETH + "_" + testUSDC,
		Exchange:  DexType,
		Type:      DexType,
		Timestamp: snapshot.Unix(),
		Reserves:  entity.PoolReserves{fixtureBalanceWETH.String(), fixtureBalanceUSDC.String()},
		Tokens: []*entity.PoolToken{
			{Address: testWETH, Decimals: 18, Swappable: true},
			{Address: testUSDC, Decimals: 6, Swappable: true},
		},
		Extra:       string(extra),
		StaticExtra: `{"pool":"` + testPool + `"}`,
		BlockNumber: 62603623,
	}
}

func fixtureSimulator(t testing.TB) *PoolSimulator {
	t.Helper()
	simulator, err := NewPoolSimulator(pool.FactoryParams{EntityPool: fixturePool(t, 0, 10*time.Second)})
	require.NoError(t, err)
	return simulator
}
