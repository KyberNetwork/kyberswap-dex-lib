package uniswapv2

import (
	"cmp"
	"context"
	"fmt"
	"math/big"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/goccy/go-json"
	"github.com/holiman/uint256"
	"github.com/samber/lo"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/abi"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/testutil"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/tokentax"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/tokentax/tokentaxtest"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/valueobject"
)

const (
	flapPair  = "0x00000000000000000000000000000000000000a1"
	flapQuote = "0x1111111111111111111111111111111111111111"
	flapToken = "0x2222222222222222222222222222222222227777" // token1, a FlapDirectTaxToken clone
)

// flapNode is a BSC node with the pair at reserves (1000, 1000) of (quote, Flap token). A zero
// transfer of the token to the pair sells its fees into it, leaving post as the pair's reserves.
// The tax probe answers taxes (quote, token), counted in probes.
type flapNode struct {
	*testutil.NodeStub
	probes atomic.Int32
	chain  valueobject.ChainID // the tracker's; BSC when not set
}

func newFlapNode(t *testing.T, post [2]int64, taxes ...tokentaxtest.Tax) *flapNode {
	t.Helper()
	return newFlapNodeWithCode(t, flapClone, post, taxes...)
}

// newFlapNodeWithCode is newFlapNode with code at the token.
func newFlapNodeWithCode(t *testing.T, code []byte, post [2]int64, taxes ...tokentaxtest.Tax) *flapNode {
	t.Helper()
	n := &flapNode{}
	answer := tokentaxtest.Answer(t, tokentax.ProbeContract, taxes...)
	pair, token := common.HexToAddress(flapPair), common.HexToAddress(flapToken)
	pack := func(m string, args ...any) []byte {
		out, err := flapABI.Methods[m].Outputs.Pack(args...)
		assert.NoError(t, err) // the node goroutine: no FailNow
		return out
	}
	n.NodeStub = testutil.NewNodeStubWithCode(t, uint64(valueobject.ChainIDBSC), 100,
		map[common.Address][]byte{token: code}, func(c testutil.NodeCall) ([]byte, error) {
			if c.To == nil {
				n.probes.Add(1)
				return answer()
			}
			flushed := false
			ret, _, err := testutil.Multicall(*c.To, c.Data, c.Block, 0, func(to common.Address, data []byte) (bool, []byte) {
				switch {
				case to == pair && [4]byte(data) == [4]byte(flapABI.Methods["getReserves"].ID):
					r := [2]int64{1000, 1000}
					if flushed {
						r = post
					}
					return true, pack("getReserves", big.NewInt(r[0]), big.NewInt(r[1]), big.NewInt(300))
				case [4]byte(data) == [4]byte(abi.Erc20ABI.Methods[abi.Erc20BalanceOfMethod].ID):
					out, err := abi.Erc20ABI.Methods[abi.Erc20BalanceOfMethod].Outputs.Pack(big.NewInt(1000))
					assert.NoError(t, err) // the node goroutine: no FailNow
					return true, out
				case to == token && [4]byte(data) == [4]byte(flapABI.Methods["mainPool"].ID):
					return true, pack("mainPool", pair)
				case to == token && [4]byte(data) == [4]byte(flapABI.Methods["transfer"].ID):
					flushed = true
					return true, pack("transfer", true)
				case to == token && [4]byte(data) == [4]byte(flapABI.Methods["sellTaxRate"].ID):
					return true, pack("sellTaxRate", big.NewInt(300))
				}
				t.Errorf("unexpected call to %s: %x", to, data)
				return false, nil
			})
			return ret, err
		})
	return n
}

// refresh runs GetNewPoolState on the Pancake pair (exchange) whose Extra is extra.
func (n *flapNode) refresh(t *testing.T, exchange, extra string) *tokentax.TaxInfo {
	t.Helper()
	tracker := &PoolTracker{config: &Config{ChainID: cmp.Or(n.chain, valueobject.ChainIDBSC), Fee: 25,
		FeePrecision: 10000, TokenTax: tokentax.Config{Enabled: lo.ToPtr(true)}},
		ethrpcClient: n.Client(), logDecoder: NewLogDecoder()}
	got, err := tracker.GetNewPoolState(context.Background(), entity.Pool{Address: flapPair, Exchange: exchange,
		Tokens: []*entity.PoolToken{{Address: flapQuote}, {Address: flapToken}}, Reserves: entity.PoolReserves{"1", "1"},
		Extra: extra, BlockNumber: 10}, pool.GetNewPoolStateParams{})
	require.NoError(t, err)
	return trackedTax(t, got.Extra)
}

func bps(v uint64) *uint256.Int { return uint256.NewInt(v) }

// With reserves (1000, 1000) going to (990, 1010) on the fee sale, a 3% sell tax prices as 4.93%.
var flushed = [2]int64{990, 1010}

func TestPoolTracker_FlapSellTax(t *testing.T) {
	t.Parallel()
	measured := []tokentaxtest.Tax{tokentaxtest.Probed(0, 0, 0), tokentaxtest.Probed(0, 300, 300)}
	future := time.Now().Unix() + 600

	t.Run("main's record: probed, then raised for the fee sale", func(t *testing.T) {
		n := newFlapNode(t, flushed, measured...)
		got := n.refresh(t, valueobject.ExchangePancake, `{"fee":25,"feePrecision":10000,"taxInfo":{"token":"`+
			flapToken+`","buyTax":"300","sellTax":"463","baseSellTax":"300","checked":true,"taxCheckVersion":2}}`)
		assert.Equal(t, int32(1), n.probes.Load())
		assert.Equal(t, flapToken, got.Token)
		assert.Equal(t, bps(300), got.BuyTaxBps)
		assert.Equal(t, bps(493), got.SellTaxBps)
		assert.Equal(t, bps(300), got.BaseSellTaxBps)
		assert.Equal(t, tokentax.MinCheckInterval, got.CheckInterval)
	})

	stored := func(sell, base uint64) string {
		return fmt.Sprintf(`{"fee":25,"feePrecision":10000,"taxInfo":{"token":"%s","buyTax":"300","sellTax":"%d",`+
			`"baseSellTax":"%d","nC":%d,"cI":7200,"b":50,"pv":2}}`, flapToken, sell, base, future)
	}

	t.Run("an older probe's record, not due: its sell dropped, the token's own raised", func(t *testing.T) {
		n := newFlapNode(t, flushed, measured...)
		got := n.refresh(t, valueobject.ExchangePancake, strings.Replace(stored(493, 300), `,"pv":2`, "", 1))
		assert.Zero(t, n.probes.Load())
		assert.Equal(t, bps(300), got.BuyTaxBps)
		assert.Equal(t, bps(493), got.SellTaxBps)
		assert.Equal(t, bps(0), got.BaseSellTaxBps, "the older probe's 300 is no base")
		assert.EqualValues(t, tokentax.CurrentProbeVersion, got.ProbeVersion)
		assert.Equal(t, future, got.NextCheckAt)
	})

	t.Run("not due, the fee sale gone: the base rate, unprobed", func(t *testing.T) {
		n := newFlapNode(t, [2]int64{1000, 1000}, measured...)
		got := n.refresh(t, valueobject.ExchangePancake, stored(493, 300))
		assert.Zero(t, n.probes.Load())
		assert.Equal(t, bps(300), got.SellTaxBps)
		assert.Nil(t, got.BaseSellTaxBps)
		assert.Equal(t, future, got.NextCheckAt)
		assert.Equal(t, int64(7200), got.CheckInterval)
	})

	t.Run("not due, still selling fees: raised again, the schedule kept", func(t *testing.T) {
		n := newFlapNode(t, flushed, measured...)
		got := n.refresh(t, valueobject.ExchangePancake, stored(493, 300))
		assert.Zero(t, n.probes.Load())
		assert.Equal(t, bps(493), got.SellTaxBps)
		assert.Equal(t, bps(300), got.BaseSellTaxBps)
		assert.Equal(t, future, got.NextCheckAt)
		assert.Equal(t, int64(7200), got.CheckInterval)
	})

	t.Run("a stored 100% sell, not due: no rate that stands, the token's own raised", func(t *testing.T) {
		n := newFlapNode(t, flushed, measured...)
		got := n.refresh(t, valueobject.ExchangePancake, fmt.Sprintf(`{"fee":25,"feePrecision":10000,"taxInfo":{"token":"%s",`+
			`"buyTax":"300","sellTax":"10000","nC":%d,"cI":7200,"b":50}}`, flapToken, future))
		assert.Zero(t, n.probes.Load())
		assert.Equal(t, bps(300), got.BuyTaxBps)
		assert.Equal(t, bps(493), got.SellTaxBps)
		assert.Equal(t, bps(0), got.BaseSellTaxBps)
		assert.Equal(t, future, got.NextCheckAt)
	})

	t.Run("another exchange: not raised", func(t *testing.T) {
		n := newFlapNode(t, flushed, measured...)
		got := n.refresh(t, valueobject.ExchangeUniSwap, stored(300, 300))
		assert.Equal(t, bps(300), got.SellTaxBps)
		assert.Nil(t, got.BaseSellTaxBps)
	})

	t.Run("another chain: not raised", func(t *testing.T) {
		n := newFlapNode(t, flushed, measured...)
		n.chain = valueobject.ChainIDEthereum
		got := n.refresh(t, valueobject.ExchangePancake, stored(300, 300))
		assert.Equal(t, bps(300), got.SellTaxBps)
		assert.Nil(t, got.BaseSellTaxBps)
	})

	t.Run("not a Flap clone: not raised", func(t *testing.T) {
		n := newFlapNodeWithCode(t, append([]byte{0x60}, flapClone[1:]...), flushed, measured...)
		got := n.refresh(t, valueobject.ExchangePancake, stored(300, 300))
		assert.Equal(t, bps(300), got.SellTaxBps)
		assert.Nil(t, got.BaseSellTaxBps)
	})

	t.Run("a sell the probe saw revert is no rate: the token's sell rate, raised", func(t *testing.T) {
		n := newFlapNode(t, flushed, tokentaxtest.Probed(0, 0, 0), tokentaxtest.Probed(1, 300, 10000))
		got := n.refresh(t, valueobject.ExchangePancake, `{"fee":25,"feePrecision":10000}`)
		assert.Equal(t, bps(493), got.SellTaxBps)
		assert.Equal(t, bps(0), got.BaseSellTaxBps)
	})

	// Without a quote source the probe's sell hits the pair's lock: no sell rate (0). The token's
	// own sellTaxRate() is priced, with no fee sale as with one; the probe's 0 is the base kept, so
	// the next check, answering the same, backs off.
	t.Run("a sell locked, no fee sale: the token's sell rate", func(t *testing.T) {
		n := newFlapNode(t, [2]int64{1000, 1000}, tokentaxtest.Probed(0, 0, 0), tokentaxtest.Probed(5, 300, 300))
		got := n.refresh(t, valueobject.ExchangePancake, `{"fee":25,"feePrecision":10000}`)
		assert.Equal(t, bps(300), got.SellTaxBps)
		assert.Equal(t, bps(0), got.BaseSellTaxBps)
	})

	t.Run("a sell locked, the fee sale gone before the next check: the token's sell rate", func(t *testing.T) {
		locked := []tokentaxtest.Tax{tokentaxtest.Probed(0, 0, 0), tokentaxtest.Probed(5, 300, 300)}
		got := newFlapNode(t, flushed, locked...).refresh(t, valueobject.ExchangePancake, `{"fee":25,"feePrecision":10000}`)
		require.Equal(t, bps(493), got.SellTaxBps)
		extra, err := json.Marshal(Extra{Fee: 25, FeePrecision: 10000, TaxInfo: got})
		require.NoError(t, err)
		n := newFlapNode(t, [2]int64{1000, 1000}, locked...)
		again := n.refresh(t, valueobject.ExchangePancake, string(extra))
		assert.Zero(t, n.probes.Load(), "not due")
		assert.Equal(t, bps(300), again.SellTaxBps)
		assert.Equal(t, bps(0), again.BaseSellTaxBps)
	})

	t.Run("a sell locked: the probe's rate is the base, the wait doubles", func(t *testing.T) {
		locked := []tokentaxtest.Tax{tokentaxtest.Probed(0, 0, 0), tokentaxtest.Probed(5, 300, 300)}
		n := newFlapNode(t, flushed, locked...)
		got := n.refresh(t, valueobject.ExchangePancake, `{"fee":25,"feePrecision":10000}`)
		assert.Equal(t, bps(493), got.SellTaxBps)
		assert.Equal(t, bps(0), got.BaseSellTaxBps)
		require.Equal(t, tokentax.MinCheckInterval, got.CheckInterval)

		got.NextCheckAt = time.Now().Unix() - 1 // due
		extra, err := json.Marshal(Extra{Fee: 25, FeePrecision: 10000, TaxInfo: got})
		require.NoError(t, err)
		again := n.refresh(t, valueobject.ExchangePancake, string(extra))
		assert.Equal(t, int32(2), n.probes.Load())
		assert.Equal(t, bps(493), again.SellTaxBps)
		assert.Equal(t, 2*tokentax.MinCheckInterval, again.CheckInterval)
	})
}

// A raise is a copy: the TaxInfo given is left as it was.
func TestApplyFlapSellTax_Copies(t *testing.T) {
	t.Parallel()
	n := newFlapNode(t, flushed)
	info := &tokentax.TaxInfo{Token: flapToken, BuyTaxBps: bps(300), SellTaxBps: bps(300), NextCheckAt: 5,
		CheckInterval: 7200}
	got := applyFlapSellTax(context.Background(), n.Client(), big.NewInt(100), flapPair,
		[2]string{flapQuote, flapToken}, [2]*uint256.Int{uint256.NewInt(1000), uint256.NewInt(1000)}, info)
	assert.Equal(t, bps(493), got.SellTaxBps)
	assert.Equal(t, &tokentax.TaxInfo{Token: flapToken, BuyTaxBps: bps(300), SellTaxBps: bps(300), NextCheckAt: 5,
		CheckInterval: 7200}, info)
}
