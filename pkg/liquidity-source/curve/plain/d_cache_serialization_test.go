package plain_test

import (
	"bytes"
	"testing"

	"github.com/goccy/go-json"
	"github.com/holiman/uint256"
	"github.com/klauspost/compress/snappy"
	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/curve/plain"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/msgpack"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
)

func encodeIPoolSims(t *testing.T, sims map[string]pool.IPoolSim) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := snappy.NewBufferedWriter(&buf)
	en := msgpack.NewEncoder(zw)
	require.NoError(t, en.Encode(sims))
	require.NoError(t, zw.Close())
	return buf.Bytes()
}

func decodeIPoolSims(t *testing.T, encoded []byte) map[string]pool.IPoolSim {
	t.Helper()
	out := make(map[string]pool.IPoolSim)
	de := msgpack.NewDecoder(snappy.NewReader(bytes.NewReader(encoded)))
	require.NoError(t, de.Decode(&out))
	return out
}

// The D cache is not serialized: the bytes equal those of a simulator whose cache was never filled, and a decoded
// simulator solves for D per quote and must quote the same.
func TestDCacheAfterMsgpackRoundTrip(t *testing.T) {
	const poolJSON = `{"address":"0xbebc44782c7db0a1a60cb6fe97d0b483032ff1c7","exchange":"curve-stable-plain","type":"curve-stable-plain","timestamp":1710405854,"reserves":["74882317978601283428112533","76066551886323","32115318520985","177637651221630809031052488"],"tokens":[{"address":"0x6b175474e89094c44da98b954eedeac495271d0f","decimals":18,"swappable":true},{"address":"0xa0b86991c6218b36c1d19d4a2e9eb0ce3606eb48","decimals":6,"swappable":true},{"address":"0xdac17f958d2ee523a2206206994597c13d831ec7","decimals":6,"swappable":true}],"extra":"{\"InitialA\":\"5000\",\"FutureA\":\"2000\",\"InitialATime\":1653559305,\"FutureATime\":1654158027,\"SwapFee\":\"1000000\",\"AdminFee\":\"5000000000\"}","staticExtra":"{\"APrecision\":\"1\",\"LpToken\":\"0x6c3F90f043a72FA612cbac8115EE7e52BDe6E490\",\"IsNativeCoin\":[false,false,false]}","blockNumber":19432140}`
	var p entity.Pool
	require.NoError(t, json.Unmarshal([]byte(poolJSON), &p))
	sim, err := plain.NewPoolSimulator(p)
	require.NoError(t, err)
	encoded := encodeIPoolSims(t, map[string]pool.IPoolSim{p.Address: sim})
	decoded := decodeIPoolSims(t, encoded)[p.Address].(*plain.PoolSimulator)
	reEncoded := encodeIPoolSims(t, map[string]pool.IPoolSim{p.Address: decoded})
	require.Equal(t, encoded, reEncoded, "a filled cache must not reach the encoding")

	for _, amount := range []uint64{1e15, 1e17, 1e18, 9e18} {
		in := pool.CalcAmtOutParams{
			TokenAmountIn: pool.TokenAmt{Token: sim.Info.Tokens[0], Amount: *uint256.NewInt(amount)},
			TokenOut:      sim.Info.Tokens[1],
		}
		want, err := sim.CalcAmtOut(in)
		require.NoError(t, err)
		got, err := decoded.CalcAmtOut(in)
		require.NoError(t, err)
		require.Equal(t, want.TokenAmountOut.Amount, got.TokenAmountOut.Amount)
		require.Equal(t, want.Gas, got.Gas)
	}
	wantVP, wantD, err := sim.GetVirtualPrice()
	require.NoError(t, err)
	gotVP, gotD, err := decoded.GetVirtualPrice()
	require.NoError(t, err)
	require.Equal(t, wantVP, gotVP)
	require.Equal(t, wantD, gotD)
	lp := uint256.NewInt(1e18)
	wantDy, wantFee, err := sim.CalculateWithdrawOneCoin(lp, 1)
	require.NoError(t, err)
	gotDy, gotFee, err := decoded.CalculateWithdrawOneCoin(lp, 1)
	require.NoError(t, err)
	require.Equal(t, wantDy, gotDy)
	require.Equal(t, wantFee, gotFee)
}

// A pool whose D fails caches the error. The error must stay out of the encoding too (an error value does not
// encode), and the decoded simulator must fail its quotes the same way.
func TestDCacheErrorAfterMsgpackRoundTrip(t *testing.T) {
	const poolJSON = `{"address":"0xedce214e7a52c77914342b072230ac971149eb00","exchange":"curve-stable-plain","type":"curve-stable-plain","timestamp":1709178100,"reserves":["0","1000000","1000000000000000000"],"tokens":[{"address":"0x730d5ab5a375c3a6cdc22a9d3bec1573fdea97d6","decimals":18,"swappable":true},{"address":"0xaf88d065e77c8cc2239327c5edb3a432268e5831","decimals":6,"swappable":true}],"extra":"{\"InitialA\":\"10000\",\"FutureA\":\"10000\",\"InitialATime\":0,\"FutureATime\":0,\"SwapFee\":\"4000000\",\"AdminFee\":\"5000000000\"}","staticExtra":"{\"APrecision\":\"100\",\"LpToken\":\"0xedCe214e7a52c77914342B072230ac971149Eb00\"}","blockNumber":185550266}`
	var p entity.Pool
	require.NoError(t, json.Unmarshal([]byte(poolJSON), &p))
	sim, err := plain.NewPoolSimulator(p)
	require.NoError(t, err)
	_, _, wantErr := sim.GetVirtualPrice()
	require.ErrorIs(t, wantErr, plain.ErrZero)
	encoded := encodeIPoolSims(t, map[string]pool.IPoolSim{p.Address: sim})
	decoded := decodeIPoolSims(t, encoded)[p.Address].(*plain.PoolSimulator)
	_, _, gotErr := decoded.GetVirtualPrice()
	require.ErrorIs(t, gotErr, plain.ErrZero)
}
