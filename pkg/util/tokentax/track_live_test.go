package tokentax

import (
	"context"
	"math/big"
	"testing"

	"github.com/ethereum/go-ethereum"
	"github.com/ethereum/go-ethereum/common"
	"github.com/holiman/uint256"
	"github.com/samber/lo"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/ephemeral"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/testutil"
)

// TestLiveTrack probes real Ethereum venues of every kind. CORE (cVault.finance) charges 1% on its
// transfers, but not on one out of its Uniswap V2 pair: there the probe reads buy 0, sell 100, as
// Uniswap's FeeOnTransferDetector (0xbc708b19..cf760) does, while the PoolManager pays 1% both ways.
// stETH loses a wei or two to share rounding, which is no tax (the detector rounds it up to 1 bps);
// WETH and USDC charge nothing. The V2 pairs are looked up from Uniswap's factory, and probed both
// by flash swap, which runs no sell (CORE reads untaxed), and bought for real with WETH from the
// PoolManager (quoteSource).
//
//	TOKENTAX_RPC_URL=<ethereum rpc> go test ./pkg/util/tokentax/ -run LiveTrack -v
func TestLiveTrack(t *testing.T) {
	live := testutil.DialLive(t, testutil.LiveURL(t, "TOKENTAX_RPC_URL"))
	const (
		core      = "0x62359ed7505efc61ff1d56fef82158ccaffa23d7"
		weth      = "0xc02aaa39b223fe8d0a0e5c4f27ead9083c756cc2"
		usdc      = "0xa0b86991c6218b36c1d19d4a2e9eb0ce3606eb48"
		stETH     = "0xae7ab96520de3a18e5e111b5eaab095312d7fe84"
		v2Factory = "0x5c69bee701ef814a2b6a3edd4b1652cb9cc5aa6f"
		v4PM      = "0x000000000004444c5dc75cb358380d2e3de08a90"
	)
	lookup := func(factory string, data []byte) common.Address {
		to := common.HexToAddress(factory)
		ret, err := live.Eth.CallContract(context.Background(), ethereum.CallMsg{To: &to, Data: data}, nil)
		require.NoError(t, err)
		require.Len(t, ret, 32)
		addr := common.BytesToAddress(ret)
		require.NotEqual(t, common.Address{}, addr, "no venue at %s", factory)
		return addr
	}
	word := func(a string) []byte { return common.LeftPadBytes(common.HexToAddress(a).Bytes(), 32) }
	getPair := func(a string) []byte { return append(append(common.FromHex("0xe6a43905"), word(a)...), word(weth)...) }
	coreTaxed := &TaxInfo{Token: core, BuyTaxBps: uint256.NewInt(100), SellTaxBps: uint256.NewInt(100)}

	for name, tc := range map[string]struct {
		kind   VenueKind
		venue  common.Address
		tokens []string
		want   *TaxInfo
		flash  *TaxInfo // without a quote source, if not want
	}{
		"V2 pair CORE/WETH": {VenueV2Pair, lookup(v2Factory, getPair(core)), []string{core, weth},
			&TaxInfo{Token: core, BuyTaxBps: uint256.NewInt(0), SellTaxBps: uint256.NewInt(100)}, &TaxInfo{}},
		"V2 pair stETH/WETH":  {VenueV2Pair, lookup(v2Factory, getPair(stETH)), []string{stETH, weth}, &TaxInfo{}, nil},
		"V4 PoolManager CORE": {VenueV4PoolManager, common.HexToAddress(v4PM), []string{weth, core}, coreTaxed, nil},
		"V4 stETH, USDC":      {VenueV4PoolManager, common.HexToAddress(v4PM), []string{stETH, usdc}, &TaxInfo{}, nil},
	} {
		t.Run(name, func(t *testing.T) {
			tokens := make([]common.Address, len(tc.tokens))
			for i, token := range tc.tokens {
				tokens[i] = common.HexToAddress(token)
			}
			head, err := live.Eth.BlockNumber(t.Context())
			require.NoError(t, err)
			for _, quoteSource := range []string{"", v4PM} {
				got := Track(t.Context(), live.Eth, Request{Pool: name, Kind: tc.kind, Venue: tc.venue, Tokens: tokens,
					Block: new(big.Int).SetUint64(head), Now: 1, Config: Config{Enabled: lo.ToPtr(true), QuoteSource: quoteSource}})
				require.NotNil(t, got)
				assert.Equal(t, head, got.Block, "quote source %q: answered at the block, not a miss", quoteSource)
				assert.EqualValues(t, CurrentProbeVersion, got.ProbeVersion)
				got.NextCheckAt, got.CheckInterval, got.Block, got.ProbeVersion = 0, 0, 0, 0
				want := tc.want
				if quoteSource == "" && tc.flash != nil {
					want = tc.flash
				}
				assert.Equal(t, want, got, "quote source %q", quoteSource)
			}
		})
	}
}

// TestLiveTrackAerodrome probes real Aerodrome (Solidly-style) pools on Base, by flash swap and
// bought for real with quote from the PoolManager: WETH/DEGEN, whose swap calls back hook, and two
// stable pools far off their peg (WETH/wstETH, cbETH/WETH: 2.9 and 2.4 to 1), where the curve takes
// over twice the quote a constant-product swap would. Every token is untaxed.
//
//	TOKENTAX_BASE_RPC_URL=<base rpc> go test ./pkg/util/tokentax/ -run LiveTrackAerodrome -v
func TestLiveTrackAerodrome(t *testing.T) {
	live := testutil.DialLive(t, testutil.LiveURL(t, "TOKENTAX_BASE_RPC_URL"))
	const basePM = "0x498581ff718922c3f8e6a244956af099b2652b2b"
	tokenOf := func(pool common.Address, selector string) common.Address {
		ret, err := live.Eth.CallContract(context.Background(), ethereum.CallMsg{To: &pool, Data: common.FromHex(selector)}, nil)
		require.NoError(t, err)
		require.Len(t, ret, 32)
		return common.BytesToAddress(ret)
	}
	for name, pool := range map[string]string{
		"WETH/DEGEN":         "0x9e4cb8b916289864321661ce02cf66aa5ba63c94",
		"WETH/wstETH stable": "0x29bbb5f85f01702ec85d217ceeb2d9657700cf04",
		"cbETH/WETH stable":  "0x9e8bfeb5c73f3f897bebdb49cc4161fece0b0c55",
	} {
		venue := common.HexToAddress(pool)
		tokens := []common.Address{tokenOf(venue, "0x0dfe1681"), tokenOf(venue, "0xd21220a7")} // token0, token1
		for _, quoteSource := range []string{"", basePM} {
			var res probeResult
			require.NoError(t, ephemeral.Call(t.Context(), live.Eth, tokenTaxProbe, &res, probeGas, nil, uint8(VenueV2Pair),
				venue, tokens, big.NewInt(probeAmount), common.HexToAddress(quoteSource)))
			got, _, ok := resolve(tokens, res, nil)
			assert.True(t, ok, "%s, quote source %q: measured, not a miss", name, quoteSource)
			assert.Equal(t, &TaxInfo{}, got, "%s, quote source %q: untaxed", name, quoteSource)
		}
	}
}
