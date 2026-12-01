package msgpack

import (
	"math/big"
	"testing"

	"github.com/goccy/go-json"
	"github.com/holiman/uint256"
	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/curve/plain"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
)

const curvePlainPool = `{"address":"0xbebc44782c7db0a1a60cb6fe97d0b483032ff1c7","exchange":"curve-stable-plain","type":"curve-stable-plain","timestamp":1710405854,"reserves":["74882317978601283428112533","76066551886323","32115318520985","177637651221630809031052488"],"tokens":[{"address":"0x6b175474e89094c44da98b954eedeac495271d0f","decimals":18,"swappable":true},{"address":"0xa0b86991c6218b36c1d19d4a2e9eb0ce3606eb48","decimals":6,"swappable":true},{"address":"0xdac17f958d2ee523a2206206994597c13d831ec7","decimals":6,"swappable":true}],"extra":"{\"InitialA\":\"5000\",\"FutureA\":\"2000\",\"InitialATime\":1653559305,\"FutureATime\":1654158027,\"SwapFee\":\"1000000\",\"AdminFee\":\"5000000000\"}","staticExtra":"{\"APrecision\":\"1\",\"LpToken\":\"0x6c3F90f043a72FA612cbac8115EE7e52BDe6E490\",\"IsNativeCoin\":[false,false,false]}","blockNumber":19432140}`

// The curve plain D memo stays out of the encoding: a simulator with a filled memo encodes, the bytes equal those of
// a fresh simulator, and the decoded simulator quotes the same values.
func TestCurvePlainDMemoStaysOutOfMsgpack(t *testing.T) {
	var ep entity.Pool
	require.NoError(t, json.Unmarshal([]byte(curvePlainPool), &ep))
	fresh, err := plain.NewPoolSimulator(ep)
	require.NoError(t, err)
	used, err := plain.NewPoolSimulator(ep)
	require.NoError(t, err)
	var vp, d uint256.Int
	require.NoError(t, used.GetVirtualPriceU256(&vp, &d)) // fills the memo

	encFresh, err := EncodePoolSimulatorsMap(map[string]pool.IPoolSimulator{"p": fresh})
	require.NoError(t, err)
	encUsed, err := EncodePoolSimulatorsMap(map[string]pool.IPoolSimulator{"p": used})
	require.NoError(t, err)
	require.Equal(t, encFresh, encUsed)

	dec, err := DecodePoolSimulatorsMap(encUsed)
	require.NoError(t, err)
	got := dec["p"].(*plain.PoolSimulator)
	var vp2, d2 uint256.Int
	require.NoError(t, got.GetVirtualPriceU256(&vp2, &d2))
	require.Equal(t, vp, vp2)
	require.Equal(t, d, d2)
	lp := big.NewInt(1_000_000_000_000_000_000)
	dy1, fee1, err := used.CalculateWithdrawOneCoin(lp, 1)
	require.NoError(t, err)
	dy2, fee2, err := got.CalculateWithdrawOneCoin(lp, 1)
	require.NoError(t, err)
	require.Equal(t, dy1, dy2)
	require.Equal(t, fee1, fee2)
}
