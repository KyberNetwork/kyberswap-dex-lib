package liquistatefun

import (
	"math/big"
	"testing"

	"github.com/KyberNetwork/ethrpc"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/goccy/go-json"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/testutil"
)

// TestLive_POCOnMainnet lists POC from factory.allCoins, tracks its curve, and checks the
// simulator against the chain at the tracker's block: buys against the curve's own quoteBuy, and
// sells against an eth_call of sell() itself from an address given POC and an allowance by state
// override (nothing is sent). Run with LIQUISTATE_RPC_URL=https://ethereum-rpc.publicnode.com.
func TestLive_POCOnMainnet(t *testing.T) {
	live := testutil.DialLive(t, testutil.LiveURL(t, "LIQUISTATE_RPC_URL"))
	client := live.Ethrpc

	lister, err := NewPoolsListUpdater(mainnetConfig(), client)
	require.NoError(t, err)
	pools, next, err := lister.GetNewPools(t.Context(), nil)
	require.NoError(t, err)
	assert.JSONEq(t, `{"offset":1}`, string(next))
	var p entity.Pool
	for _, c := range pools {
		if c.Address == pocCurve {
			p = c
		}
	}
	require.Equal(t, pocCurve, p.Address, "POC listed from allCoins")
	assert.Equal(t, weth, p.Tokens[0].Address)
	assert.Equal(t, poc, p.Tokens[1].Address)

	tracker, err := NewPoolTracker(mainnetConfig(), client)
	require.NoError(t, err)
	p, err = tracker.GetNewPoolState(t.Context(), p, pool.GetNewPoolStateParams{})
	require.NoError(t, err)
	var extra Extra
	require.NoError(t, json.Unmarshal([]byte(p.Extra), &extra))
	if extra.Graduated {
		t.Skip("POC has graduated; its curve no longer quotes")
	}
	require.Positive(t, extra.PriceUsd.Sign())
	sim, err := NewPoolSimulator(p)
	require.NoError(t, err)
	block := new(big.Int).SetUint64(p.BlockNumber)

	for _, in := range []string{"1000000000000000", "10000000000000000", "50000000000000000",
		"100000000000000000", "500000000000000000", "1000000000000000000"} {
		var out struct {
			TokenOut, RegularTax, SnipeTax *big.Int
			SnipeBps                       uint16
		}
		_, err := client.NewRequest().SetContext(t.Context()).SetBlockNumber(block).AddCall(&ethrpc.Call{
			ABI: CurveABI, Target: pocCurve, Method: "quoteBuy", Params: []any{bigStr(in)}},
			[]any{&out}).Call()
		require.NoError(t, err)
		res, err := swap(sim, weth, poc, in)
		require.NoError(t, err)
		assert.Equal(t, out.TokenOut.String(), res.TokenAmountOut.Amount.String(), "buy %s wei", in)
		assert.Equal(t, new(big.Int).Add(out.RegularTax, out.SnipeTax).String(), res.Fee.Amount.String())
		t.Logf("buy %s wei: chain %s, simulator %s", in, out.TokenOut, res.TokenAmountOut.Amount)
	}

	seller := common.HexToAddress("0x000000000000000000000000000000000000beef")
	for _, in := range []string{"1000000000000000000000", "1000000000000000000000000",
		"10000000000000000000000000"} {
		res, err := swap(sim, poc, weth, in)
		if err != nil {
			t.Logf("sell %s: simulator %v", in, err)
			continue
		}
		chainOut := ethCallSell(t, live, seller, bigStr(in), block)
		assert.Equal(t, chainOut.String(), res.TokenAmountOut.Amount.String(), "sell %s", in)
		t.Logf("sell %s coin-wei: chain %s, simulator %s", in, chainOut, res.TokenAmountOut.Amount)
	}
}

// ethCallSell runs BondingCurve.sell(amount, seller) as an eth_call from seller, with POC's
// OpenZeppelin ERC20 storage overridden so seller holds amount and has approved the curve.
func ethCallSell(t *testing.T, live *testutil.LiveClient, seller common.Address, amount, block *big.Int) *big.Int {
	t.Helper()
	balanceSlot := crypto.Keccak256Hash(common.LeftPadBytes(seller.Bytes(), 32), common.LeftPadBytes(nil, 32))
	inner := crypto.Keccak256Hash(common.LeftPadBytes(seller.Bytes(), 32), common.LeftPadBytes([]byte{1}, 32))
	allowanceSlot := crypto.Keccak256Hash(common.LeftPadBytes(common.HexToAddress(pocCurve).Bytes(), 32), inner.Bytes())
	value := common.BigToHash(amount)
	data, err := CurveABI.Pack("sell", amount, seller)
	require.NoError(t, err)

	var raw hexutil.Bytes
	err = live.RPC.CallContext(t.Context(), &raw, "eth_call", map[string]any{
		"from": seller, "to": common.HexToAddress(pocCurve), "data": hexutil.Bytes(data),
	}, hexutil.EncodeBig(block), map[common.Address]any{
		common.HexToAddress(poc): map[string]any{"stateDiff": map[common.Hash]common.Hash{
			balanceSlot: value, allowanceSlot: value}},
	})
	require.NoError(t, err)
	out, err := CurveABI.Unpack("sell", raw)
	require.NoError(t, err)
	return out[0].(*big.Int)
}
