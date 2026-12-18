package quartzbackstop

import (
	"slices"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/goccy/go-json"
	"github.com/holiman/uint256"
	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/testutil"
)

func TestConfigValidate(t *testing.T) {
	t.Parallel()
	cfg := Config{Registry: mainnetRegistry}
	require.NoError(t, cfg.validate())
	require.Equal(t, "0x00dc5825642dad361416fdfac87a9c54674d5860", cfg.Registry)
	for _, registry := range []string{"", "0x00", "0x0000000000000000000000000000000000000000", "registry"} {
		require.ErrorIs(t, (&Config{Registry: registry}).validate(), ErrInvalidConfig, registry)
	}
}

// Mainnet values at block 26,598,300: the strUSD vault holds nothing; the share token's views and
// previewRedeem(1e24 + 1) as the chain returned them. Methods in revert are left unanswered, so
// their calls fail.
func strUSDResponder(t *testing.T, revert ...string) *testutil.MethodResponder {
	r := testutil.NewMethodResponder(t, vaultABI, shareABI)
	for method, value := range map[string]string{
		"referenceAssets":  "0",
		"totalPendingFace": "0",
		"idleCash":         "0",
		"epochRoom":        "0",
		"totalAssets":      "54917418201448898135541016",
		"totalSupply":      "52477055686911180933703849",
		"cooldownDuration": "604800",
		"previewRedeem":    "1046503419115154207109977",
	} {
		if !slices.Contains(revert, method) {
			r.Set(method, wordOf(value))
		}
	}
	return r
}

func trackStrUSD(t *testing.T, responder *testutil.MethodResponder) (entity.Pool, error) {
	t.Helper()
	stub := testutil.NewMulticallStub(t, responder.Respond).At(26598300, 1796887679)
	tracker, err := NewPoolTracker(&Config{DexID: DexType, Registry: mainnetRegistry}, stub.Client())
	require.NoError(t, err)
	p := fixturePool(strUSDVault, strUSD, trUSD, kindCooldown, "{}")
	return tracker.GetNewPoolState(t.Context(), p, pool.GetNewPoolStateParams{})
}

func TestPoolTracker(t *testing.T) {
	t.Parallel()
	tracked, err := trackStrUSD(t, strUSDResponder(t))
	require.NoError(t, err)
	require.JSONEq(t, emptyStrUSD, tracked.Extra)
	require.Equal(t, uint64(26598300), tracked.BlockNumber)
	require.Equal(t, entity.PoolReserves{"0", "0"}, tracked.Reserves)

	// A preview the tracker cannot reproduce (the source changed its conversion) stops quoting.
	tracked, err = trackStrUSD(t, strUSDResponder(t).Set("previewRedeem", wordOf("1046503419115154207109978")))
	require.NoError(t, err)
	var extra Extra
	require.NoError(t, json.Unmarshal([]byte(tracked.Extra), &extra))
	require.False(t, extra.SourceOK)

	// So does a source view that reverts, as quoteInstantExit's staticcall would see it.
	for _, method := range []string{"totalAssets", "totalSupply", "cooldownDuration", "previewRedeem"} {
		tracked, err = trackStrUSD(t, strUSDResponder(t, method))
		require.NoError(t, err, method)
		require.NoError(t, json.Unmarshal([]byte(tracked.Extra), &extra))
		require.False(t, extra.SourceOK, method)
	}

	// A vault view that fails is an error, not an empty vault.
	_, err = trackStrUSD(t, strUSDResponder(t, "idleCash"))
	require.ErrorIs(t, err, ErrInvalidState)
}

// wordOf is a uint256 return value as the 32-byte word the ABIs declare.
func wordOf(dec string) [32]byte {
	return uint256.MustFromDecimal(dec).Bytes32()
}

// The seasoned fork state, read through the tracker: every word decodes to the value the
// simulator fixture holds, and the reserves are the largest sale (the single-buy cap, 200,000 of
// the asset) and the shares whose face is that much.
func TestPoolTracker_Seasoned(t *testing.T) {
	t.Parallel()
	r := strUSDResponder(t).
		Set("referenceAssets", wordOf("1000000000000000000000000")).
		Set("idleCash", wordOf("1000000000000000000000000")).
		Set("epochRoom", wordOf("500000000000000000000000")).
		Set("totalAssets", wordOf("54922789979425088611731491")).
		Set("previewRedeem", wordOf("1046605783432394861757026"))
	tracked, err := trackStrUSD(t, r)
	require.NoError(t, err)
	require.JSONEq(t, seasonedStrUSD, tracked.Extra)
	require.Equal(t, entity.PoolReserves{"191093918231648039387547", "200000000000000000000000"}, tracked.Reserves)
	sim, err := NewPoolSimulator(pool.FactoryParams{EntityPool: tracked})
	require.NoError(t, err)
	reserves := sim.GetReserves()
	require.Equal(t, tracked.Reserves, entity.PoolReserves{reserves[0].Dec(), reserves[1].Dec()})
}

func TestPoolsListUpdater(t *testing.T) {
	t.Parallel()
	registry := common.HexToAddress(mainnetRegistry)
	vaults := []common.Address{common.HexToAddress(strUSDVault), common.HexToAddress(sUSDxVault)}
	tokens := map[common.Address][2]common.Address{
		vaults[0]: {common.HexToAddress(strUSD), common.HexToAddress(trUSD)},
		vaults[1]: {common.HexToAddress(sUSDx), common.HexToAddress(usdx)},
	}
	respond := func(target common.Address, data []byte) (bool, []byte) {
		if target == registry {
			method, err := registryABI.MethodById(data[:4])
			require.NoError(t, err)
			args, err := method.Inputs.Unpack(data[4:])
			require.NoError(t, err)
			which := args[0].(uint8)
			if int(which) >= len(vaults) {
				return false, nil // UnknownQueue()
			}
			out, err := method.Outputs.Pack(vaults[which])
			require.NoError(t, err)
			return true, out
		}
		method, err := vaultABI.MethodById(data[:4])
		require.NoError(t, err)
		var out []byte
		switch method.Name {
		case "SHARE":
			out, err = method.Outputs.Pack(tokens[target][0])
		case "asset":
			out, err = method.Outputs.Pack(tokens[target][1])
		case "KIND":
			out, err = method.Outputs.Pack(map[common.Address]uint8{vaults[0]: kindCooldown, vaults[1]: kindAxis}[target])
		case "MIN_FACE":
			out, err = method.Outputs.Pack(wordOf("100000000000000000000"))
		}
		require.NoError(t, err)
		return true, out
	}
	stub := testutil.NewMulticallStub(t, respond)
	lister, err := NewPoolsListUpdater(&Config{DexID: DexType, Registry: mainnetRegistry}, stub.Client())
	require.NoError(t, err)

	pools, metadata, err := lister.GetNewPools(t.Context(), nil)
	require.NoError(t, err)
	require.Len(t, pools, 2)
	require.Equal(t, strUSDVault, pools[0].Address)
	require.Equal(t, []string{strUSD, trUSD}, []string{pools[0].Tokens[0].Address, pools[0].Tokens[1].Address})
	require.Equal(t, []string{sUSDx, usdx}, []string{pools[1].Tokens[0].Address, pools[1].Tokens[1].Address})
	require.JSONEq(t, `{"kind":0,`+minFace100+`}`, pools[0].StaticExtra)
	require.JSONEq(t, `{"kind":1,`+minFace100+`}`, pools[1].StaticExtra)

	// The registry is immutable: a second run lists nothing new.
	pools, _, err = lister.GetNewPools(t.Context(), metadata)
	require.NoError(t, err)
	require.Empty(t, pools)
}
