package unipoolv3

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	sdk "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/unipool/v3/internal/unipoolv3"
)

// The fixtures are states of the deployed pairs (live, at a block; or reached by real calls on a fork of the live
// chain) and swaps run on them by the deployed pair: each sequence is one transaction (its swaps run in order, in
// one block, the transient storage carried between them), each result what the pair returned (the output and the
// fee legs, or the revert) and the state it left, as a JSON merge patch on the state before the swap.

type chainFixture struct {
	ChainID       string          `json:"chainId"`
	Pair          string          `json:"pair"`
	Block         string          `json:"block"`
	CreationBlock string          `json:"creationBlock"`
	Pre           json.RawMessage `json:"pre"`
	Sequences     []struct {
		ID        string `json:"id"`
		Timestamp uint64 `json:"timestamp,string"`
		Actions   []struct {
			IsToken0Out bool   `json:"isToken0Out"`
			AmountIn    string `json:"amountIn"`
		} `json:"actions"`
		Results []struct {
			Status    string `json:"status"`
			AmountOut string `json:"amountOut"`
			Flow      *struct {
				LpFee       string `json:"lpFee"`
				MakerFee    string `json:"makerFee"`
				ProtocolFee string `json:"protocolFee"`
				WallOut     string `json:"wallOut"`
				ResidualOut string `json:"residualOut"`
			} `json:"flow"`
			Post   json.RawMessage `json:"post"`
			Revert *struct {
				Name     string `json:"name"`
				Selector string `json:"selector"`
				Data     string `json:"data"`
			} `json:"revert"`
		} `json:"results"`
	} `json:"sequences"`
}

var chainFixtures = []string{
	"ethereum_usdc_usdt_26531378.json",
	"arbitrum_usdt0_weth_529457618.json",
	"arbitrum_ev_weth_529457618.json",
	"fork_ethereum_flipped_cells.json",
	"fork_ethereum_loans_due_by_price.json",
	"fork_arbitrum_launch_walls.json",
	"fork_ethereum_tiny_curve.json",
}

func loadChainFixture(t testing.TB, name string) *chainFixture {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("testdata", name))
	require.NoError(t, err)
	var fx chainFixture
	require.NoError(t, json.Unmarshal(raw, &fx))
	return &fx
}

// poolOf is the entity.Pool the tracker writes for the fixture's state.
func poolOf(t testing.TB, fx *chainFixture) entity.Pool {
	t.Helper()
	var doc stateDoc
	require.NoError(t, json.Unmarshal(fx.Pre, &doc))
	extra, err := json.Marshal(Extra{State: &doc, Codehash: sdk.ImplementationCodehash})
	require.NoError(t, err)
	return entity.Pool{
		Address:  fx.Pair,
		Exchange: DexType,
		Type:     DexType,
		Reserves: entity.PoolReserves{doc.Token0.BalanceOf, doc.Token1.BalanceOf},
		Tokens: []*entity.PoolToken{
			{Address: doc.Token0.TokenAddress, Swappable: true},
			{Address: doc.Token1.TokenAddress, Swappable: true},
		},
		Extra:       string(extra),
		StaticExtra: `{"factory":"0x4bd8a625ecf080ba815baec7107ccc0021a25b85","creationBlock":` + fx.CreationBlock + `}`,
	}
}

func decodeJSON(t testing.TB, raw []byte) any {
	t.Helper()
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var v any
	require.NoError(t, dec.Decode(&v))
	return v
}

// mergePatch applies an RFC 7386 JSON merge patch.
func mergePatch(target, patch any) any {
	p, ok := patch.(map[string]any)
	if !ok {
		return patch
	}
	out := map[string]any{}
	if t, ok := target.(map[string]any); ok {
		for k, v := range t {
			out[k] = v
		}
	}
	for k, v := range p {
		if v == nil {
			delete(out, k)
			continue
		}
		out[k] = mergePatch(out[k], v)
	}
	return out
}

// stateOfJSON decodes a state document held as a generic JSON value.
func stateOfJSON(t testing.TB, v any) sdk.State {
	t.Helper()
	raw, err := json.Marshal(v)
	require.NoError(t, err)
	var doc stateDoc
	require.NoError(t, json.Unmarshal(raw, &doc))
	st, err := doc.state()
	require.NoError(t, err)
	return st
}

// canonical is a document's JSON with sorted keys, for comparing two documents.
func canonical(t testing.TB, v any) string {
	t.Helper()
	raw, err := json.Marshal(v)
	require.NoError(t, err)
	out, err := json.Marshal(decodeJSON(t, raw))
	require.NoError(t, err)
	return string(out)
}

// fixtureStates is every state of a fixture: the state before, then the state after each swap the pair accepted.
func fixtureStates(t testing.TB, fx *chainFixture) []any {
	t.Helper()
	pre := decodeJSON(t, fx.Pre)
	states := []any{pre}
	for _, s := range fx.Sequences {
		cur := pre
		for _, r := range s.Results {
			if r.Status != "ok" {
				continue
			}
			cur = mergePatch(cur, decodeJSON(t, r.Post))
			states = append(states, cur)
		}
	}
	return states
}
