package kuruob

import (
	"math/big"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/goccy/go-json"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	orderbook "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/order-book"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/testutil"
)

// A failed getVaultParams costs the vault's levels only: the manual orders stay quotable.
func TestGetNewPoolState_FailedVaultParams(t *testing.T) {
	words := []int64{7 /* block */, 200, 50, 0 /* end of bids */, 400, 30, 0 /* end of asks */}
	var book []byte
	for _, w := range words {
		book = append(book, common.BigToHash(big.NewInt(w)).Bytes()...)
	}
	responder := testutil.NewMethodResponder(t, orderBookABI).Set("getL2Book0", book)
	stub := testutil.NewMulticallStub(t, responder.Respond)

	tracker, err := NewPoolTracker(&Config{}, stub.Client())
	require.NoError(t, err)
	p, err := tracker.GetNewPoolState(t.Context(), entity.Pool{StaticExtra: `{"p":2,"s":1}`,
		Tokens: []*entity.PoolToken{{Decimals: 0}, {Decimals: 0}}}, pool.GetNewPoolStateParams{})
	require.NoError(t, err)

	var extra orderbook.Extra
	require.NoError(t, json.Unmarshal([]byte(p.Extra), &extra))
	assert.Equal(t, [2][]orderbook.Level{{{0, 0}, {5, 2}}, {{0, 0}, {12, 0.25}}}, extra.LevelsFrom)
}
