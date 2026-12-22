package everlongflamm

import (
	"context"
	"math/big"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/goccy/go-json"
	"github.com/samber/lo"
	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
)

func TestListerListsEveryConfiguredFactorysPoolsOnce(t *testing.T) {
	w := testWorld()
	two := func(f string) *fakePool {
		return &fakePool{factory: common.HexToAddress(f), listed: true,
			tokens: []tokenConfig{tokenCfg(usdc, 6), tokenCfg(usdt, 6)},
			hook:   common.HexToAddress(hookA), laneConfig: new(big.Int)}
	}
	pY, pZ := common.HexToAddress("0xa2"), common.HexToAddress("0xa3")
	w.add(pY, two(factoryB))
	w.add(common.HexToAddress("0xa4"), &fakePool{factory: common.HexToAddress(factoryA), noCount: true})
	many := two(factoryA)
	for k := range 15 {
		many.tokens = append(many.tokens, tokenCfg(common.BigToAddress(big.NewInt(int64(0x100+k))).Hex(), 18))
	}
	w.add(common.HexToAddress("0xa5"), many) // 17 tokens: past what the source routes
	twin := two(factoryA)
	twin.tokens[1] = twin.tokens[0]
	w.add(common.HexToAddress("0xa6"), twin)                     // a token twice
	w.add(pZ, two("0x00000000000000000000000000000000000000f3")) // a Factory not configured

	cfg := testConfig()
	cfg.Factories = []string{"0x00000000000000000000000000000000000000F1", factoryB}
	n := newNode(t, testBlk, w.respond, w.codeAt)
	u := NewPoolsListUpdater(cfg, n.client())
	pools, md, err := u.GetNewPools(context.Background(), nil)
	require.NoError(t, err)
	require.Equal(t, []string{poolX, "0x00000000000000000000000000000000000000a2"},
		lo.Map(pools, func(p entity.Pool, _ int) string { return p.Address }))
	x := pools[0]
	require.Equal(t, DexType, x.Exchange)
	require.Equal(t, DexType, x.Type)
	require.Equal(t, []string{cbBTC, usdc, usdt}, lo.Map(x.Tokens, func(t *entity.PoolToken, _ int) string {
		return t.Address
	}), "the pool's own order, lower case")
	require.True(t, lo.EveryBy(x.Tokens, func(t *entity.PoolToken) bool { return t.Swappable && t.Decimals == 0 }))
	require.Equal(t, entity.PoolReserves{"0", "0", "0"}, x.Reserves)
	require.JSONEq(t, `{"factory":"`+factoryA+`"}`, x.StaticExtra)
	require.JSONEq(t, `{"factory":"`+factoryB+`"}`, pools[1].StaticExtra)

	// the cursor lists nothing twice
	again, md2, err := u.GetNewPools(context.Background(), md)
	require.NoError(t, err)
	require.Empty(t, again)

	// a token added later lists the pool again, with it
	w.pools[pY].tokens = append(w.pools[pY].tokens, tokenCfg(cbBTC, 8))
	again, _, err = u.GetNewPools(context.Background(), md2)
	require.NoError(t, err)
	require.Len(t, again, 1)
	require.Len(t, again[0].Tokens, 3)
	var cur Metadata
	require.NoError(t, json.Unmarshal(md2, &cur))
	require.Equal(t, map[string]int{poolX: 3, "0x00000000000000000000000000000000000000a2": 2}, cur.Pools)

	// an unreadable cursor lists afresh
	afresh, _, err := u.GetNewPools(context.Background(), []byte("x"))
	require.NoError(t, err)
	require.Len(t, afresh, 2)
}

func TestListerListsTheOtherFactoriesWhenOneDoesNotRead(t *testing.T) {
	w := testWorld()
	n := newNode(t, testBlk, w.respond, w.codeAt)
	cfg := testConfig()
	cfg.Factories = append([]string{"0x00000000000000000000000000000000000000f9"}, cfg.Factories...) // no contract
	u := NewPoolsListUpdater(cfg, n.client())
	pools, md, err := u.GetNewPools(context.Background(), nil)
	require.NoError(t, err)
	require.Len(t, pools, 1)
	require.JSONEq(t, `{"pools":{"`+poolX+`":3}}`, string(md))

	n.setDown(true)
	pools, md2, err := u.GetNewPools(context.Background(), md)
	require.NoError(t, err)
	require.Empty(t, pools)
	require.JSONEq(t, string(md), string(md2), "the cursor is kept")
}

// The lister selects pools by their own swap hook (hooks().hook) and cheap-lane state (lane()): only pools whose swap
// hook is a supported automated hook family (not a front, not listed as a front by the Factory, cheap lane off) are
// listed. Front pools (even pricing no pairs, with lane off), unknown/zero hooks, cheap-lane pools, and pools whose
// hook/lane/code read fails are not listed (fail closed), without stopping healthy automated-hook pools from listing.
func TestListerSelectsPoolsByAutomatedSwapHook(t *testing.T) {
	w := newWorld()
	autoHook := common.HexToAddress(hookA)
	frontProxy := common.HexToAddress("0x0000000000000000000000000000000000000f01")
	frontBare := common.HexToAddress("0x0000000000000000000000000000000000000f02")
	frontListedAutoCode := common.HexToAddress("0x0000000000000000000000000000000000000f03")
	unknownHook := common.HexToAddress("0x0000000000000000000000000000000000000f04")
	codeErrHook := common.HexToAddress("0x0000000000000000000000000000000000000f05")
	frontCode := []byte{0x60, 0x01, 0x60, 0x03}

	w.hook(autoHook, hookCode(0))
	w.code[frontProxy], w.impl[frontProxy] = fakeProxyCode(), autoHook
	w.hook(frontBare, frontCode)
	w.hook(frontListedAutoCode, hookCode(0x11))
	w.fronts[frontListedAutoCode] = true
	w.code[unknownHook] = []byte{0x60, 0x99}
	w.hook(codeErrHook, hookCode(0x22))

	mkPool := func(hook common.Address) *fakePool {
		return &fakePool{
			factory:    common.HexToAddress(factoryA),
			listed:     true,
			tokens:     []tokenConfig{tokenCfg(cbBTC, 8), tokenCfg(usdc, 6)},
			tradable:   new(big.Int), // front prices none of its pairs
			hook:       hook,
			pairMask:   new(big.Int),
			laneConfig: new(big.Int),
		}
	}

	pAuto := common.HexToAddress("0x0000000000000000000000000000000000000101")
	pFrontProxy := common.HexToAddress("0x0000000000000000000000000000000000000102")
	pFrontBare := common.HexToAddress("0x0000000000000000000000000000000000000103")
	pFrontListed := common.HexToAddress("0x0000000000000000000000000000000000000104")
	pLaneOn := common.HexToAddress("0x0000000000000000000000000000000000000105")
	pUnknown := common.HexToAddress("0x0000000000000000000000000000000000000106")
	pZeroHook := common.HexToAddress("0x0000000000000000000000000000000000000107")
	pNoHooks := common.HexToAddress("0x0000000000000000000000000000000000000108")
	pNoLane := common.HexToAddress("0x0000000000000000000000000000000000000109")
	pCodeErr := common.HexToAddress("0x000000000000000000000000000000000000010a")

	w.add(pAuto, mkPool(autoHook))
	w.add(pFrontProxy, mkPool(frontProxy))
	w.add(pFrontBare, mkPool(frontBare))
	w.add(pFrontListed, mkPool(frontListedAutoCode))
	lanePool := mkPool(autoHook)
	lanePool.laneConfig = new(big.Int).Lsh(big.NewInt(1), laneVersionShift)
	w.add(pLaneOn, lanePool)
	w.add(pUnknown, mkPool(unknownHook))
	w.add(pZeroHook, mkPool(common.Address{}))
	noHooksPool := mkPool(autoHook)
	noHooksPool.noHooks = true
	w.add(pNoHooks, noHooksPool)
	noLanePool := mkPool(autoHook)
	noLanePool.laneConfig = nil
	w.add(pNoLane, noLanePool)
	w.add(pCodeErr, mkPool(codeErrHook))

	cfg := testConfig()
	cfg.HookFamilies = append(cfg.HookFamilies, HookFamily{
		Name:     "front",
		CodeHash: crypto.Keccak256Hash(frontCode).Hex(),
		Front:    true,
	})
	n := newNode(t, testBlk, w.respond, w.codeAt)
	n.codeError = func(a common.Address) map[string]any {
		if a == codeErrHook {
			return map[string]any{"code": -32000, "message": "failed to read hook code"}
		}
		return nil
	}

	u := NewPoolsListUpdater(cfg, n.client())
	pools, md, err := u.GetNewPools(context.Background(), nil)
	require.NoError(t, err)
	require.Equal(t, []string{hexutil.Encode(pAuto[:])},
		lo.Map(pools, func(p entity.Pool, _ int) string { return p.Address }),
		"only the automated-hook pool is listed; front, cheap-lane, unknown, and failed-read pools are excluded")

	var cur Metadata
	require.NoError(t, json.Unmarshal(md, &cur))
	require.Equal(t, map[string]int{hexutil.Encode(pAuto[:]): 2}, cur.Pools,
		"skipped and failed pools must not be marked listed in the cursor")

	// Once pNoHooks's hooks() read recovers, the next poll lists it without re-listing pAuto.
	noHooksPool.noHooks = false
	again, _, err := u.GetNewPools(context.Background(), md)
	require.NoError(t, err)
	require.Equal(t, []string{hexutil.Encode(pNoHooks[:])},
		lo.Map(again, func(p entity.Pool, _ int) string { return p.Address }))
}
