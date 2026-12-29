package everlongflamm_test

import (
	"math/big"
	"testing"
	"time"

	"github.com/holiman/uint256"
	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	everlongflamm "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/everlong/flamm"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/ladder"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/msgpack"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	pooltrack "github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool/tracker"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/swaplimit"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/testutil"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/valueobject"
)

// pool-service builds the tracker from the registry and refreshes on a state it overrides through
// GetNewPoolStateWithOverrides, which the registered tracker serves, its config's sampler keys read.
func TestTrackerFactoryServesOverridesAndASchedule(t *testing.T) {
	props := pooltrack.Properties{"sampleGas": 30_000_000, "disableSampler": true}
	var cfg everlongflamm.Config
	require.NoError(t, pool.PropertiesToStruct(props, &cfg))
	require.Equal(t, uint64(30_000_000), cfg.SampleGas)
	require.True(t, cfg.DisableSampler)

	factory := pooltrack.Factory(everlongflamm.DexType)
	require.NotNil(t, factory)
	tracker, err := factory(everlongflamm.DexType, pooltrack.FactoryParams{Properties: props})
	require.NoError(t, err)
	require.Implements(t, (*pool.IPoolTrackerWithOverrides)(nil), tracker)
	require.Implements(t, (*pool.IPoolTrackerWithSchedule)(nil), tracker)
}

func TestFactoryAndSerialization(t *testing.T) {
	require.Equal(t, valueobject.ExchangeEverlongFlamm, everlongflamm.DexType)
	factory := pool.FactoryPoolSim(everlongflamm.DexType)
	require.NotNil(t, factory)
	p := entity.Pool{
		Address:  "0x1111111111111111111111111111111111111111",
		Exchange: everlongflamm.DexType, Type: everlongflamm.DexType,
		Timestamp: time.Now().Unix(), BlockNumber: 123,
		Tokens: []*entity.PoolToken{
			{Address: "0x2222222222222222222222222222222222222222", Swappable: true},
			{Address: "0x3333333333333333333333333333333333333333", Swappable: true},
		},
		Reserves: entity.PoolReserves{"1000", "1000"},
		// the sale's custody holds 100 of its output: a fill paying more is charged a venue's path, and a fill after
		// another on the pool its second-fill charge
		Extra: `{"l":[{"i":0,"j":1,"p":[["100","200"],["200","390"],["400","770"]],` +
			`"cs":[{"p":0,"g":500000},{"p":1,"g":700000}],"sc":300000,"ho":"100"},` +
			`{"i":1,"j":0,"p":[["200","100"],["400","195"]],"c":true,"cs":[{"p":0,"g":700000}],"sc":300000}],"h":1}`,
	}
	sim, err := factory(pool.FactoryParams{EntityPool: p, Opts: pool.FactoryOpts{StaleCheck: true}})
	require.NoError(t, err)
	q := testutil.CalcAmountOutParams{
		TokenAmountIn: pool.TokenAmount{Token: p.Tokens[0].Address, Amount: big.NewInt(125)},
		TokenOut:      p.Tokens[1].Address,
	}
	first, err := testutil.CalcAmountOutNative(sim, q.TokenAmountIn, q.TokenOut, nil)
	require.NoError(t, err)
	require.Equal(t, int64(700_000), first.Gas, "past custody: the venue's path")
	encoded, err := msgpack.EncodePoolSimsMap(map[string]pool.IPoolSim{p.Address: sim})
	require.NoError(t, err)
	restored, err := msgpack.DecodePoolSimsMap(encoded)
	require.NoError(t, err)
	fresh, err := testutil.CalcAmountOutNative(restored[p.Address], q.TokenAmountIn, q.TokenOut, nil)
	require.NoError(t, err)
	require.Equal(t, first, fresh, "the charge's reads survive the round trip")
	testutil.LegacySim{IPoolSim: sim}.UpdateBalance(testutil.UpdateBalanceParams{
		TokenAmountIn: q.TokenAmountIn, TokenAmountOut: *first.TokenAmountOut,
		SwapInfo: first.SwapInfo,
	})
	_, err = testutil.CalcAmountOutNative(sim, q.TokenAmountIn, q.TokenOut, nil)
	require.ErrorIs(t, err, ladder.ErrNoQuote, "a direction takes one fill per route")
	// the other direction is quoted, at its second-fill charge
	back := testutil.CalcAmountOutParams{
		TokenAmountIn: pool.TokenAmount{Token: p.Tokens[1].Address, Amount: big.NewInt(200)},
		TokenOut:      p.Tokens[0].Address,
	}
	expected, err := testutil.CalcAmountOutNative(sim, back.TokenAmountIn, back.TokenOut, nil)
	require.NoError(t, err)
	require.Equal(t, int64(300_000), expected.Gas, "after a fill on the pool: the second fill")
	encoded, err = msgpack.EncodePoolSimsMap(map[string]pool.IPoolSim{p.Address: sim})
	require.NoError(t, err)
	restored, err = msgpack.DecodePoolSimsMap(encoded)
	require.NoError(t, err)
	decoded := restored[p.Address]
	require.IsType(t, &everlongflamm.PoolSimulator{}, decoded)
	actual, err := testutil.CalcAmountOutNative(decoded, back.TokenAmountIn, back.TokenOut, nil)
	require.NoError(t, err)
	require.Equal(t, expected, actual)
	_, err = testutil.CalcAmountOutNative(decoded, q.TokenAmountIn, q.TokenOut, nil)
	require.ErrorIs(t, err, ladder.ErrNoQuote, "the one fill of the direction, after the round trip")
	require.Equal(t, testutil.LegacySim{IPoolSim: sim}.GetReserves(),
		testutil.LegacySim{IPoolSim: decoded}.GetReserves())
	require.Equal(t, everlongflamm.PoolMeta{ApprovalAddress: p.Address, BlockNumber: 123},
		decoded.GetMetaInfo(q.TokenAmountIn.Token, q.TokenOut))

	// a direction with a flat span takes one fill, and still does once its simulator has been round-tripped
	p.Extra = `{"l":[{"i":0,"j":1,"p":[["100","200"],["200","390"],["400","770"]],"f":4,"cs":[{"p":1,"g":700000}],"sc":300000}],"h":1}`
	sim, err = factory(pool.FactoryParams{EntityPool: p, Opts: pool.FactoryOpts{StaleCheck: true}})
	require.NoError(t, err)
	first, err = testutil.CalcAmountOutNative(sim, q.TokenAmountIn, q.TokenOut, nil)
	require.NoError(t, err)
	testutil.LegacySim{IPoolSim: sim}.UpdateBalance(testutil.UpdateBalanceParams{
		TokenAmountIn: q.TokenAmountIn, TokenAmountOut: *first.TokenAmountOut,
		SwapInfo: first.SwapInfo,
	})
	_, err = testutil.CalcAmountOutNative(sim, q.TokenAmountIn, q.TokenOut, nil)
	require.ErrorIs(t, err, ladder.ErrNoQuote)
	encoded, err = msgpack.EncodePoolSimsMap(map[string]pool.IPoolSim{p.Address: sim})
	require.NoError(t, err)
	restored, err = msgpack.DecodePoolSimsMap(encoded)
	require.NoError(t, err)
	_, err = testutil.CalcAmountOutNative(restored[p.Address], q.TokenAmountIn, q.TokenOut, nil)
	require.ErrorIs(t, err, ladder.ErrNoQuote, "the second fill, after the round trip")

	// and a fresh one round-trips its flat span: the first fill quotes the point below it
	sim, err = factory(pool.FactoryParams{EntityPool: p, Opts: pool.FactoryOpts{StaleCheck: true}})
	require.NoError(t, err)
	encoded, err = msgpack.EncodePoolSimsMap(map[string]pool.IPoolSim{p.Address: sim})
	require.NoError(t, err)
	restored, err = msgpack.DecodePoolSimsMap(encoded)
	require.NoError(t, err)
	q.TokenAmountIn.Amount = big.NewInt(300)
	res, err := testutil.CalcAmountOutNative(restored[p.Address], q.TokenAmountIn, q.TokenOut, nil)
	require.NoError(t, err)
	require.Equal(t, "390", res.TokenAmountOut.Amount.String())

	// a sale past what the pool frees, the output owing nothing and the input's collateral posted, is charged an
	// owing borrow, and still is once its simulator has been round-tripped
	p.Extra = `{"l":[{"i":0,"j":1,"p":[["100","200"],["200","390"],["400","770"]],` +
		`"cs":[{"p":3,"g":900000},{"p":5,"g":800000}],"sc":300000,"fr":"100","oo":1,"pi":true}],"h":1}`
	sim, err = factory(pool.FactoryParams{EntityPool: p, Opts: pool.FactoryOpts{StaleCheck: true}})
	require.NoError(t, err)
	q.TokenAmountIn.Amount = big.NewInt(125)
	first, err = testutil.CalcAmountOutNative(sim, q.TokenAmountIn, q.TokenOut, nil)
	require.NoError(t, err)
	require.Equal(t, int64(800_000), first.Gas, "collateral posted ahead: an owing borrow")
	encoded, err = msgpack.EncodePoolSimsMap(map[string]pool.IPoolSim{p.Address: sim})
	require.NoError(t, err)
	restored, err = msgpack.DecodePoolSimsMap(encoded)
	require.NoError(t, err)
	fresh, err = testutil.CalcAmountOutNative(restored[p.Address], q.TokenAmountIn, q.TokenOut, nil)
	require.NoError(t, err)
	require.Equal(t, first, fresh, "the posted read survives the round trip")

	// another pool's fill does not lower this pool's first fill below its path's cell, also with a swap limit
	// passed: nothing pools the two's gas, so the cell is charged and the charge never undercounts
	p.Extra = `{"l":[{"i":0,"j":1,"p":[["100","200"],["200","390"],["400","770"]],` +
		`"cs":[{"p":0,"g":500000},{"p":1,"g":700000}],"sc":300000,"ho":"100"}],"h":1}`
	sim, err = factory(pool.FactoryParams{EntityPool: p, Opts: pool.FactoryOpts{StaleCheck: true}})
	require.NoError(t, err)
	other := p
	other.Address = "0x4444444444444444444444444444444444444444"
	otherSim, err := factory(pool.FactoryParams{EntityPool: other, Opts: pool.FactoryOpts{StaleCheck: true}})
	require.NoError(t, err)
	limit := swaplimit.NewInventory(everlongflamm.DexType, map[string]*uint256.Int{})
	alone, err := testutil.CalcAmountOutNative(sim, q.TokenAmountIn, q.TokenOut, limit)
	require.NoError(t, err)
	require.Equal(t, int64(700_000), alone.Gas, "past custody: the venue's path")
	otherFill, err := testutil.CalcAmountOutNative(otherSim, q.TokenAmountIn, q.TokenOut, limit)
	require.NoError(t, err)
	otherSim.UpdateState(pool.UpdateStateParams{
		TokenAmountIn:  pool.TokenAmt{Token: q.TokenAmountIn.Token, Amount: *uint256.MustFromBig(q.TokenAmountIn.Amount)},
		TokenAmountOut: pool.TokenAmt{Token: q.TokenOut, Amount: *uint256.MustFromBig(otherFill.TokenAmountOut.Amount)},
		SwapInfo:       otherFill.SwapInfo, SwapLimit: limit,
	})
	after, err := testutil.CalcAmountOutNative(sim, q.TokenAmountIn, q.TokenOut, limit)
	require.NoError(t, err)
	require.Equal(t, alone, after, "after another pool's fill: the same cell")
}
