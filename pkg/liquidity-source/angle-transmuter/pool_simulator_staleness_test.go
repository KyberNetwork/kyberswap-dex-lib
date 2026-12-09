package angletransmuter

import (
	"testing"

	"github.com/goccy/go-json"
	"github.com/holiman/uint256"
	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
)

const (
	staleScUSD = "0xd3DCe716f3eF535C5Ff8d041c1A41C3bd89b97aE"
	staleUSDp  = "0x08417cdb7F52a5021bB4eb6E0deAf3f295c3f182"
)

func staleQuoteParams() (mint, burn pool.CalcAmountOutParams) {
	return pool.CalcAmountOutParams{
			TokenAmountIn: pool.TokenAmount{Token: staleScUSD, Amount: uint256.NewInt(1e6).ToBig()},
			TokenOut:      staleUSDp,
		}, pool.CalcAmountOutParams{
			TokenAmountIn: pool.TokenAmount{Token: staleUSDp, Amount: uint256.NewInt(1e18).ToBig()},
			TokenOut:      staleScUSD,
		}
}

// LibOracle.readChainlinkFeed reverts when block.timestamp - updatedAt > stalePeriod (strictly
// greater). Both mint and burn must reject exactly there; burn reads every collateral's feed.
func TestChainlinkStalenessBoundary(t *testing.T) {
	t.Parallel()
	base := getParallelPool()
	feed := base.Transmuter.Collaterals[staleScUSD].Config.OracleFeed.Chainlink
	updatedAt, stalePeriod := feed.UpdatedAt[0], uint64(feed.StalePeriods[0])
	mint, burn := staleQuoteParams()

	for _, tc := range []struct {
		name    string
		quoteAt int64
		stale   bool
	}{
		{"exactly at stalePeriod succeeds", int64(updatedAt + stalePeriod), false},
		{"one second past stalePeriod rejects", int64(updatedAt + stalePeriod + 1), true},
		{"updatedAt in the future rejects", int64(updatedAt - 1), true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			sim := base
			sim.quoteAt = tc.quoteAt
			for _, params := range []pool.CalcAmountOutParams{mint, burn} {
				out, err := sim.CalcAmountOut(params)
				if tc.stale {
					require.ErrorIs(t, err, ErrInvalidChainlinkRate)
				} else {
					require.NoError(t, err)
					require.Positive(t, out.TokenAmountOut.Amount.Sign())
				}
			}
		})
	}
}

// Same revert line also covers ratio <= 0.
func TestChainlinkNonPositiveAnswer(t *testing.T) {
	t.Parallel()
	sim := getParallelPool()
	collat := sim.Transmuter.Collaterals[staleScUSD]
	collat.Config.OracleFeed.Chainlink.Answers[0] = uint256.NewInt(0)
	sim.Transmuter.Collaterals[staleScUSD] = collat
	sim.quoteAt = int64(collat.Config.OracleFeed.Chainlink.UpdatedAt[0])

	mint, burn := staleQuoteParams()
	for _, params := range []pool.CalcAmountOutParams{mint, burn} {
		_, err := sim.CalcAmountOut(params)
		require.ErrorIs(t, err, ErrInvalidChainlinkRate)
	}
}

// The factory wires pool.QuoteTime: indexing (StaleCheck=false) quotes at the snapshot time even
// when the feed is stale against the wall clock; route finding keeps the wall clock and rejects.
func TestFactoryQuoteTimeStaleness(t *testing.T) {
	t.Parallel()
	state := getParallelPool()
	collat := state.Transmuter.Collaterals[staleScUSD]
	collat.Config.OracleFeed.Chainlink.UpdatedAt[0] = 1700000000
	state.Transmuter.Collaterals[staleScUSD] = collat
	extra, err := json.Marshal(Extra{Transmuter: state.Transmuter})
	require.NoError(t, err)
	ep := entity.Pool{
		Address: "0x6efeddf9269c3683ba516cb0e2124fe335f262a2",
		Type:    DexType,
		Tokens: []*entity.PoolToken{
			{Address: staleScUSD, Decimals: 6},
			{Address: "0xA19ebd8f9114519bF947671021c01d152c3777E4", Decimals: 6},
			{Address: staleUSDp, Decimals: 18},
		},
		Reserves:  []string{"0", "0", defaultReserve},
		Extra:     string(extra),
		Timestamp: 1700000100,
	}
	mint, _ := staleQuoteParams()

	indexed, err := pool.Factory(DexType)(pool.FactoryParams{EntityPool: ep})
	require.NoError(t, err)
	out, err := indexed.CalcAmountOut(mint)
	require.NoError(t, err)
	require.Positive(t, out.TokenAmountOut.Amount.Sign())

	routing, err := pool.Factory(DexType)(pool.FactoryParams{
		EntityPool: ep, Opts: pool.FactoryOpts{StaleCheck: true},
	})
	require.NoError(t, err)
	_, err = routing.CalcAmountOut(mint)
	require.ErrorIs(t, err, ErrInvalidChainlinkRate)

	ep.Timestamp = 0
	noSnapshot, err := pool.Factory(DexType)(pool.FactoryParams{EntityPool: ep})
	require.NoError(t, err)
	_, err = noSnapshot.CalcAmountOut(mint)
	require.ErrorIs(t, err, ErrInvalidChainlinkRate)
}
