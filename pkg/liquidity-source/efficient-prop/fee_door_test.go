package efficientprop

import (
	"bytes"
	"context"
	"math/big"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/goccy/go-json"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/msgpack/v5"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/testutil"
)

var (
	testFeeFactory  = common.HexToAddress("0x4444444444444444444444444444444444444444")
	testFeeClaimant = common.HexToAddress("0x8888888888888888888888888888888888888888")
	testFeeDoorHash = common.HexToHash("0x7a7a7a7a7a7a7a7a7a7a7a7a7a7a7a7a7a7a7a7a7a7a7a7a7a7a7a7a7a7a7a7a")
)

// fakeFeeDoor describes one listing's fee door in tests.
type fakeFeeDoor struct {
	open        bool
	code        []byte // custom code (defaults to []byte{0x60} when open)
	wrongFront  common.Address
	wrongList   uint32
	wrongMaxFee *big.Int
	claimant    common.Address
	wrongPair   bool
	revertImm   bool
}

type feeDoorCounts struct {
	factoryCalls atomic.Int64
	doorOfCalls  atomic.Int64
	codeCalls    atomic.Int64
	doorImmCalls atomic.Int64
}

func (c *feeDoorCounts) total() int64 {
	return c.factoryCalls.Load() + c.doorOfCalls.Load() + c.codeCalls.Load() + c.doorImmCalls.Load()
}

// feeDoorNode wraps chain.node so it answers PropAMMFeeDoors and PropAMMFeeDoor calls,
// eth_getCode for fee doors, and counts every fee-door RPC call.
func feeDoorNode(
	t testing.TB,
	chain *fakeChain,
	block uint64,
	feeFactory common.Address,
	feeFactoryFront common.Address,
	noFeeHash bool,
	revertFactory bool,
	doors map[uint32]*fakeFeeDoor,
) (*node, *feeDoorCounts) {
	t.Helper()
	counts := &feeDoorCounts{}
	feeDoorAddr := func(id uint32) common.Address {
		return crypto.CreateAddress2(feeFactory, common.BigToHash(big.NewInt(int64(id))), testFeeDoorHash[:])
	}
	baseNode := chain.node(t, block)
	baseRespond := baseNode.respond
	baseCode := baseNode.code

	baseNode.code = func(a common.Address) []byte {
		if a == feeFactory {
			return []byte{0x60}
		}
		for id, fd := range doors {
			if feeDoorAddr(id) == a {
				counts.codeCalls.Add(1)
				if len(fd.code) > 0 {
					return fd.code
				}
				if fd.open {
					return []byte{0x60}
				}
				return nil
			}
		}
		return baseCode(a)
	}

	baseNode.respond = func(to common.Address, data []byte, at, number uint64, sub int64) (bool, []byte) {
		if to == feeFactory {
			m, err := factoryABI.MethodById(data[:4])
			if err != nil {
				return false, nil
			}
			if m.Name == "doorOf" {
				counts.doorOfCalls.Add(1)
			} else {
				counts.factoryCalls.Add(1)
			}
			if revertFactory {
				return false, nil
			}
			switch m.Name {
			case "FRONT":
				f := chain.front
				if feeFactoryFront != (common.Address{}) {
					f = feeFactoryFront
				}
				return true, packOut(factoryABI, "FRONT", f)
			case "DOOR_CODEHASH":
				if noFeeHash {
					return false, nil
				}
				return true, packOut(factoryABI, "DOOR_CODEHASH", testFeeDoorHash)
			case "doorOf":
				args, _ := m.Inputs.Unpack(data[4:])
				id := uint32(args[0].(*big.Int).Uint64())
				return true, packOut(factoryABI, "doorOf", feeDoorAddr(id))
			}
			return false, nil
		}
		for id, fd := range doors {
			if feeDoorAddr(id) != to {
				continue
			}
			counts.doorImmCalls.Add(1)
			if fd.revertImm {
				return false, nil
			}
			if !fd.open && len(fd.code) == 0 {
				return true, nil // EOA: call succeeds with empty data
			}
			m, err := feeDoorABI.MethodById(data[:4])
			if err != nil {
				return false, nil
			}
			l := chain.listings[id]
			switch m.Name {
			case "FRONT":
				f := chain.front
				if fd.wrongFront != (common.Address{}) {
					f = fd.wrongFront
				}
				return true, packOut(feeDoorABI, "FRONT", f)
			case "LISTING":
				lid := id
				if fd.wrongList != 0 {
					lid = fd.wrongList
				}
				return true, packOut(feeDoorABI, "LISTING", big.NewInt(int64(lid)))
			case "TOKEN0":
				if fd.wrongPair {
					return true, packOut(feeDoorABI, "TOKEN0", l.view.Token1)
				}
				return true, packOut(feeDoorABI, "TOKEN0", l.view.Token0)
			case "TOKEN1":
				if fd.wrongPair {
					return true, packOut(feeDoorABI, "TOKEN1", l.view.Token0)
				}
				return true, packOut(feeDoorABI, "TOKEN1", l.view.Token1)
			case "CLAIMANT":
				c := testFeeClaimant
				if fd.claimant != (common.Address{}) {
					c = fd.claimant
				}
				return true, packOut(feeDoorABI, "CLAIMANT", c)
			case "MAX_EXTRA_FEE_PPM":
				capVal := big.NewInt(int64(feeDoorCeilingPPM))
				if fd.wrongMaxFee != nil {
					capVal = fd.wrongMaxFee
				}
				return true, packOut(feeDoorABI, "MAX_EXTRA_FEE_PPM", capVal)
			}
			return false, nil
		}
		return baseRespond(to, data, at, number, sub)
	}
	return baseNode, counts
}

// TestFeeDoorInterfaceSelectorsMatchContract pins the ABI selector and event topic against
// PropAMMFeeDoor / FeeDoorNetAndCap.t.sol byte for byte.
func TestFeeDoorInterfaceSelectorsMatchContract(t *testing.T) {
	assert.Equal(t, "0x9e51844f", hexutil.Encode(feeDoorABI.Methods["swapWithExtraFees"].ID),
		"swapWithExtraFees(address,address,uint256,uint256,uint256,uint256)")
	assert.Equal(t, "0xed665031e4fcde2b3bd64646c0471a50a67d44827d133fff5bff723a473cd504",
		feeDoorABI.Events["ExtraFeeTaken"].ID.Hex(),
		"ExtraFeeTaken(address,address,uint256,uint256,uint256)")
}

// TestFeeDoorConfigValidation: FeeDoorFactory is optional, kept lowercased, and a malformed or zero one is refused.
func TestFeeDoorConfigValidation(t *testing.T) {
	cfg := testConfig()
	require.NoError(t, cfg.validate())
	cfg.Fronts[0].FeeDoorFactory = "0x44444444444444444444444444444444444444AA"
	require.NoError(t, cfg.validate())
	assert.Equal(t, "0x44444444444444444444444444444444444444aa", cfg.Fronts[0].FeeDoorFactory)

	for name, addr := range map[string]string{
		"zero address": "0x0000000000000000000000000000000000000000",
		"not hex":      "not-an-address",
	} {
		bad := testConfig()
		bad.Fronts[0].FeeDoorFactory = addr
		assert.ErrorIs(t, bad.validate(), ErrInvalidConfig, name)
	}
}

// TestFeeDoorQuoteIsTheFronts verifies R4, F1, and msgpack:
//   - door route CalcAmountOut equals the front route's GROSS quote across every rung and midpoint, its Gas and its
//     SwapInfo too;
//   - Fee is zero (router applies extraFeePpm per swap);
//   - PoolMeta carries FeeDoor and ApprovalAddress=FeeDoor, and no extraFeePpm key;
//   - CalcAmountIn passes testutil.TestCalcAmountIn;
//   - msgpack round-trip preserves feeDoor;
//   - invalid FeeDoor states are rejected.
func TestFeeDoorQuoteIsTheFronts(t *testing.T) {
	feeDoorAddr := "0x4444444444444444444444444444444444444401"
	frontSim := newFixtureSim(t, false)

	// Build an identical fixture pool routed through a fee door (with a non-zero credit routeLimit).
	ep := loadFixturePool(t)
	var ex Extra
	require.NoError(t, json.Unmarshal([]byte(ep.Extra), &ex))
	routeLim := [2]int64{1_200_000, 0}
	ex.Credit.Limit = &routeLim
	epFrontBytes, err := json.Marshal(ex)
	require.NoError(t, err)
	epFront := ep
	epFront.Extra = string(epFrontBytes)
	frontWithLimit, err := NewPoolSimulator(pool.FactoryParams{EntityPool: epFront})
	require.NoError(t, err)

	ex.FeeDoor = feeDoorAddr
	epDoorBytes, err := json.Marshal(ex)
	require.NoError(t, err)
	epDoor := ep
	epDoor.Extra = string(epDoorBytes)
	doorSim, err := NewPoolSimulator(pool.FactoryParams{EntityPool: epDoor})
	require.NoError(t, err)

	// PoolMeta carries feeDoor and approvalAddress=feeDoor, and carries NO extraFeePpm field.
	meta := doorSim.GetMetaInfo("", "").(PoolMeta)
	assert.Equal(t, feeDoorAddr, meta.FeeDoor)
	assert.Equal(t, feeDoorAddr, meta.ApprovalAddress)
	metaJSON, err := json.Marshal(meta)
	require.NoError(t, err)
	var metaMap map[string]any
	require.NoError(t, json.Unmarshal(metaJSON, &metaMap))
	assert.NotContains(t, metaMap, "extraFeePpm", "PoolMeta must carry no fee of ours (R4)")
	assert.Equal(t, feeDoorAddr, metaMap["feeDoor"])
	assert.Equal(t, feeDoorAddr, metaMap["approvalAddress"])

	// Across every rung boundary and midpoint in both directions:
	// - door route output == front route gross output to the wei (R4)
	// - door route Fee.Amount == 0 (R4)
	// - door route Gas and GasLimit == front route's and the door's own over them
	throughDoor := func(info any) SwapInfo {
		i := info.(SwapInfo)
		i.GasLimit += gasLimitFeeDoor
		return i
	}
	for dir := range 2 {
		tokIn, tokOut := frontWithLimit.Info.Tokens[dir], frontWithLimit.Info.Tokens[1-dir]
		pts := frontWithLimit.curves[dir].x
		var sizes []*big.Int
		for i := range pts {
			sizes = append(sizes, pts[i].ToBig())
			if i > 0 {
				mid := new(big.Int).Add(pts[i-1].ToBig(), pts[i].ToBig())
				sizes = append(sizes, mid.Rsh(mid, 1))
			}
		}
		for _, x := range sizes {
			fRes, err := calc(frontWithLimit, tokIn, tokOut, x, nil)
			require.NoError(t, err)
			dRes, err := calc(doorSim, tokIn, tokOut, x, nil)
			require.NoError(t, err)

			assert.Equal(t, fRes.TokenAmountOut.Amount, dRes.TokenAmountOut.Amount,
				"dir=%d x=%s: door route must quote exact gross equal to front route (R4)", dir, x)
			assert.Zero(t, dRes.Fee.Amount.Sign(), "door route Fee must be 0 (router applies fee per swap)")
			assert.Equal(t, fRes.Gas+gasFeeDoor, dRes.Gas, "dir=%d x=%s", dir, x)
			assert.Equal(t, throughDoor(fRes.SwapInfo), dRes.SwapInfo, "dir=%d x=%s", dir, x)
		}
	}

	// CalcAmountIn passes testutil.TestCalcAmountIn on the fee-door pool.
	testutil.TestCalcAmountIn(t, doorSim, 16)
	wstETH, weth := frontSim.Info.Tokens[0], frontSim.Info.Tokens[1]
	inRes, err := doorSim.CalcAmountIn(pool.CalcAmountInParams{
		TokenAmountOut: pool.TokenAmount{Token: weth, Amount: bi("312468744624537600")},
		TokenIn:        wstETH,
	})
	require.NoError(t, err)
	fExactOut, err := calc(frontWithLimit, wstETH, weth, bi("250000000000000000"), nil)
	require.NoError(t, err)
	assert.Equal(t, bi("250000000000000000"), inRes.TokenAmountIn.Amount)
	assert.Equal(t, fExactOut.Gas+gasFeeDoor, inRes.Gas)
	assert.Equal(t, throughDoor(fExactOut.SwapInfo), inRes.SwapInfo)

	// Msgpack round-trip preserves feeDoor.
	var buf bytes.Buffer
	en := msgpack.NewEncoder(&buf)
	en.IncludeUnexported(true)
	en.SetForceAsArray(true)
	require.NoError(t, en.Encode(doorSim))
	var decoded PoolSimulator
	de := msgpack.NewDecoder(&buf)
	de.IncludeUnexported(true)
	de.SetForceAsArray(true)
	require.NoError(t, de.Decode(&decoded))
	assert.Equal(t, doorSim.GetMetaInfo("", ""), decoded.GetMetaInfo("", ""))
	decRes, err := calc(&decoded, wstETH, weth, bi("250000000000000000"), nil)
	require.NoError(t, err)
	assert.Equal(t, fExactOut.TokenAmountOut.Amount, decRes.TokenAmountOut.Amount)
	assert.Equal(t, fExactOut.Gas+gasFeeDoor, decRes.Gas)

	// Invalid states refused.
	for name, door := range map[string]string{
		"zero feeDoor":      "0x0000000000000000000000000000000000000000",
		"malformed feeDoor": "not-an-address",
	} {
		badEP := loadFixturePool(t)
		var badEx Extra
		require.NoError(t, json.Unmarshal([]byte(badEP.Extra), &badEx))
		badEx.FeeDoor = door
		eb, err := json.Marshal(badEx)
		require.NoError(t, err)
		badEP.Extra = string(eb)
		_, err = NewPoolSimulator(pool.FactoryParams{EntityPool: badEP})
		assert.ErrorIs(t, err, ErrInvalidState, name)
	}
}

// TestFeeDoorTrackerSingleSourceAndOffSwitch verifies R3:
//  1. A failing fee-door factory read NEVER blocks PoolsListUpdater from listing new pools.
//  2. A pool listed and refreshed with a fee door switches back to the front on its next refresh
//     as soon as feeDoorFactory is emptied in config.
//  3. Any legacy StaticExtra JSON carrying a "feeDoor" field is ignored once Extra.FeeDoor is empty.
func TestFeeDoorTrackerSingleSourceAndOffSwitch(t *testing.T) {
	chain := trackedChain()
	doors := map[uint32]*fakeFeeDoor{
		1: {open: true},
		4: {open: false},
	}

	// 1. Misconfigured / reverting fee-door factory must NOT block PoolsListUpdater.
	badNode, badCounts := feeDoorNode(t, chain, 900, testFeeFactory, testPoolB, false, true, doors)
	feeCfg := testConfig()
	feeCfg.Fronts[0].FeeDoorFactory = hexutil.Encode(testFeeFactory[:])

	uBad, err := NewPoolsListUpdater(feeCfg, badNode.client())
	require.NoError(t, err)
	listed, _, err := uBad.GetNewPools(context.Background(), nil)
	require.NoError(t, err, "fee factory failure must never block new listings (R3)")
	require.Len(t, listed, 2)
	assert.Zero(t, badCounts.total(), "lister must make zero fee-door RPCs (R3)")

	// 2. Refresh with feeDoorFactory configured -> routes through opened fee door.
	n, _ := feeDoorNode(t, chain, 900, testFeeFactory, common.Address{}, false, false, doors)
	p := listed[0]
	p.Tokens[0].Decimals, p.Tokens[1].Decimals = 18, 6

	trFee, err := NewPoolTracker(feeCfg, n.client())
	require.NoError(t, err)
	doorPool, err := trFee.GetNewPoolState(context.Background(), p, pool.GetNewPoolStateParams{})
	require.NoError(t, err)
	doorSim, err := NewPoolSimulator(pool.FactoryParams{EntityPool: doorPool})
	require.NoError(t, err)
	wantDoorAddr := feeDoorCreate2(testFeeFactory, testFeeDoorHash, 1)
	wantDoor := hexutil.Encode(wantDoorAddr[:])
	assert.Equal(t, wantDoor, doorSim.GetMetaInfo("", "").(PoolMeta).FeeDoor)
	assert.Equal(t, wantDoor, doorSim.GetMetaInfo("", "").(PoolMeta).ApprovalAddress)

	// 3. Empty feeDoorFactory in config -> next refresh routes the same pool back to the front.
	frontCfg := testConfig()
	trFront, err := NewPoolTracker(frontCfg, n.client())
	require.NoError(t, err)
	revertedPool, err := trFront.GetNewPoolState(context.Background(), doorPool, pool.GetNewPoolStateParams{})
	require.NoError(t, err)
	revertedSim, err := NewPoolSimulator(pool.FactoryParams{EntityPool: revertedPool})
	require.NoError(t, err)
	frontMeta := revertedSim.GetMetaInfo("", "").(PoolMeta)
	assert.Empty(t, frontMeta.FeeDoor, "emptying feeDoorFactory must route back to front on next refresh (R3)")
	assert.Equal(t, hexutil.Encode(testFront[:]), frontMeta.ApprovalAddress)

	// 4. Even if StaticExtra JSON carries a legacy "feeDoor" field, Extra alone rules (no fallback).
	var rawStatic map[string]any
	require.NoError(t, json.Unmarshal([]byte(revertedPool.StaticExtra), &rawStatic))
	rawStatic["feeDoor"] = wantDoor
	sb, err := json.Marshal(rawStatic)
	require.NoError(t, err)
	revertedPool.StaticExtra = string(sb)
	noFallbackSim, err := NewPoolSimulator(pool.FactoryParams{EntityPool: revertedPool})
	require.NoError(t, err)
	assert.Empty(t, noFallbackSim.GetMetaInfo("", "").(PoolMeta).FeeDoor,
		"simulator must never fall back to StaticExtra.FeeDoor (R3)")
	assert.Equal(t, hexutil.Encode(testFront[:]), noFallbackSim.GetMetaInfo("", "").(PoolMeta).ApprovalAddress)
}

// TestFeeDoorTrackerNoDoorOfFallbackAndBackoff verifies R2:
//  1. Zero doorOf calls are made (address is derived locally via CREATE2).
//  2. Any factory or door resolve error routes to the front and never fails the refresh.
//  3. Failed/unopened/refused answers are cached for backoff: a second refresh within backoff makes
//     zero fee-door calls.
//  4. After backoff elapses, a newly opened door is picked up and then cached (zero calls after).
func TestFeeDoorTrackerNoDoorOfFallbackAndBackoff(t *testing.T) {
	weth, usdc := hexutil.Encode(testWETH[:]), hexutil.Encode(testUSDC[:])

	t.Run("failing factory read routes to front and backs off", func(t *testing.T) {
		chain := trackedChain()
		doors := map[uint32]*fakeFeeDoor{1: {open: true}}
		n, counts := feeDoorNode(t, chain, 900, testFeeFactory, common.Address{}, false, true, doors)

		cfg := testConfig()
		cfg.Fronts[0].FeeDoorFactory = hexutil.Encode(testFeeFactory[:])

		u, err := NewPoolsListUpdater(cfg, n.client())
		require.NoError(t, err)
		pools, _, err := u.GetNewPools(context.Background(), nil)
		require.NoError(t, err)
		p := pools[0]
		p.Tokens[0].Decimals, p.Tokens[1].Decimals = 18, 6

		tr, err := NewPoolTracker(cfg, n.client())
		require.NoError(t, err)
		now := time.Unix(1_700_000_000, 0)
		tr.feeDoors.now = func() time.Time { return now }

		// First refresh: factory call fails -> refresh STILL SUCCEEDS and routes to front.
		st1, err := tr.GetNewPoolState(context.Background(), p, pool.GetNewPoolStateParams{})
		require.NoError(t, err, "failing fee factory must never fail a refresh (R2)")
		sim1, err := NewPoolSimulator(pool.FactoryParams{EntityPool: st1})
		require.NoError(t, err)
		assert.Empty(t, sim1.GetMetaInfo("", "").(PoolMeta).FeeDoor)
		res1, err := calc(sim1, weth, usdc, big.NewInt(1e18), nil)
		require.NoError(t, err)
		assert.Positive(t, res1.TokenAmountOut.Amount.Sign())
		assert.Zero(t, counts.doorOfCalls.Load(), "must never call doorOf (R2)")
		afterFirst := counts.total()
		assert.Positive(t, afterFirst)

		// Second refresh within backoff: zero additional fee-factory / door calls.
		now = now.Add(backoff / 2)
		st2, err := tr.GetNewPoolState(context.Background(), p, pool.GetNewPoolStateParams{})
		require.NoError(t, err)
		sim2, err := NewPoolSimulator(pool.FactoryParams{EntityPool: st2})
		require.NoError(t, err)
		assert.Empty(t, sim2.GetMetaInfo("", "").(PoolMeta).FeeDoor)
		assert.Equal(t, afterFirst, counts.total(), "second refresh within backoff must make zero door calls (R2)")
		assert.Zero(t, counts.doorOfCalls.Load())
	})

	t.Run("unopened, EIP-7702, mismatched, and reverting door back off then pick up open", func(t *testing.T) {
		chain := trackedChain()
		doors := map[uint32]*fakeFeeDoor{1: {open: false}}
		n, counts := feeDoorNode(t, chain, 900, testFeeFactory, common.Address{}, false, false, doors)

		cfg := testConfig()
		cfg.Fronts[0].FeeDoorFactory = hexutil.Encode(testFeeFactory[:])

		u, err := NewPoolsListUpdater(cfg, n.client())
		require.NoError(t, err)
		pools, _, err := u.GetNewPools(context.Background(), nil)
		require.NoError(t, err)
		p := pools[0]
		p.Tokens[0].Decimals, p.Tokens[1].Decimals = 18, 6

		tr, err := NewPoolTracker(cfg, n.client())
		require.NoError(t, err)
		now := time.Unix(1_700_000_000, 0)
		tr.feeDoors.now = func() time.Time { return now }

		// 1. Unopened (no code) -> routes to front, zero doorOf calls.
		st1, err := tr.GetNewPoolState(context.Background(), p, pool.GetNewPoolStateParams{})
		require.NoError(t, err)
		sim1, err := NewPoolSimulator(pool.FactoryParams{EntityPool: st1})
		require.NoError(t, err)
		assert.Empty(t, sim1.GetMetaInfo("", "").(PoolMeta).FeeDoor)
		assert.Zero(t, counts.doorOfCalls.Load(), "must never call doorOf (R2)")
		afterUnopened := counts.total()

		// Second refresh within backoff -> zero additional calls even if door opens mid-backoff.
		doors[1].open = true
		now = now.Add(backoff - time.Millisecond)
		_, err = tr.GetNewPoolState(context.Background(), p, pool.GetNewPoolStateParams{})
		require.NoError(t, err)
		assert.Equal(t, afterUnopened, counts.total(), "no door RPCs within no-code backoff (R2)")

		// 2. Test refused cases (EIP-7702 delegation, mismatched immutables, reverting immutables)
		// each after advancing past backoff: never fail refresh, back off on immediate retry.
		delegation := append([]byte{0xef, 0x01, 0x00}, make([]byte, 20)...)
		badCases := []struct {
			name string
			fd   *fakeFeeDoor
		}{
			{"EIP-7702 delegation", &fakeFeeDoor{code: delegation}},
			{"wrong front", &fakeFeeDoor{open: true, wrongFront: testPoolB}},
			{"wrong listing", &fakeFeeDoor{open: true, wrongList: 99}},
			{"wrong pair", &fakeFeeDoor{open: true, wrongPair: true}},
			{"wrong max fee", &fakeFeeDoor{open: true, wrongMaxFee: big.NewInt(100_000)}},
			{"claimant=front", &fakeFeeDoor{open: true, claimant: testFront}},
			{"reverting immutables", &fakeFeeDoor{open: true, revertImm: true}},
		}
		for _, tc := range badCases {
			doors[1] = tc.fd
			now = now.Add(backoff + time.Second)
			st, err := tr.GetNewPoolState(context.Background(), p, pool.GetNewPoolStateParams{})
			require.NoError(t, err, tc.name+": must route to front, never fail refresh")
			s, err := NewPoolSimulator(pool.FactoryParams{EntityPool: st})
			require.NoError(t, err)
			assert.Empty(t, s.GetMetaInfo("", "").(PoolMeta).FeeDoor, tc.name)
			beforeRetry := counts.total()

			// Immediate retry within backoff makes zero door calls.
			_, err = tr.GetNewPoolState(context.Background(), p, pool.GetNewPoolStateParams{})
			require.NoError(t, err)
			assert.Equal(t, beforeRetry, counts.total(), tc.name+": refused door must back off (R2)")
		}

		// 3. Door is now genuinely opened and backoff expires -> picked up, verified, and cached.
		doors[1] = &fakeFeeDoor{open: true}
		now = now.Add(backoff + time.Second)
		stOpen, err := tr.GetNewPoolState(context.Background(), p, pool.GetNewPoolStateParams{})
		require.NoError(t, err)
		simOpen, err := NewPoolSimulator(pool.FactoryParams{EntityPool: stOpen})
		require.NoError(t, err)
		wantDoor := feeDoorCreate2(testFeeFactory, testFeeDoorHash, 1)
		assert.Equal(t, hexutil.Encode(wantDoor[:]), simOpen.GetMetaInfo("", "").(PoolMeta).FeeDoor)
		assert.Zero(t, counts.doorOfCalls.Load(), "must never call doorOf across full lifecycle (R2)")
		afterOpen := counts.total()

		// Subsequent refreshes (even far later) hit verified door cache -> zero calls.
		now = now.Add(time.Hour)
		stCached, err := tr.GetNewPoolState(context.Background(), p, pool.GetNewPoolStateParams{})
		require.NoError(t, err)
		simCached, err := NewPoolSimulator(pool.FactoryParams{EntityPool: stCached})
		require.NoError(t, err)
		assert.Equal(t, hexutil.Encode(wantDoor[:]), simCached.GetMetaInfo("", "").(PoolMeta).FeeDoor)
		assert.Equal(t, afterOpen, counts.total(), "verified door must stay cached with zero extra calls")
	})

	t.Run("unsorted pair tokens still match verified fee door (L6)", func(t *testing.T) {
		imm := feeDoorImmutables{
			front:     testFront,
			listing:   big.NewInt(1),
			token0:    testUSDC, // > testWETH
			token1:    testWETH,
			claimant:  testFeeClaimant,
			maxFeePpm: big.NewInt(int64(feeDoorCeilingPPM)),
		}
		assert.True(t, imm.matches(testFront, 1, testUSDC, testWETH))
		assert.False(t, imm.matches(testFront, 1, testWETH, testUSDC))
		assert.False(t, imm.matches(testFront, 1, testWETH, testWETH))
	})
}

// feeDoorRefresh lists the tracked chain's first pool and refreshes it once under cfg against n.
func feeDoorRefresh(t *testing.T, cfg *Config, n *node) *PoolSimulator {
	t.Helper()
	u, err := NewPoolsListUpdater(cfg, n.client())
	require.NoError(t, err)
	pools, _, err := u.GetNewPools(context.Background(), nil)
	require.NoError(t, err)
	p := pools[0]
	p.Tokens[0].Decimals, p.Tokens[1].Decimals = 18, 6
	tr, err := NewPoolTracker(cfg, n.client())
	require.NoError(t, err)
	st, err := tr.GetNewPoolState(context.Background(), p, pool.GetNewPoolStateParams{})
	require.NoError(t, err, "a refused fee door must never fail a refresh")
	sim, err := NewPoolSimulator(pool.FactoryParams{EntityPool: st})
	require.NoError(t, err)
	return sim
}

func feeDoorTestConfig() *Config {
	cfg := testConfig()
	cfg.Fronts[0].FeeDoorFactory = hexutil.Encode(testFeeFactory[:])
	return cfg
}

// TestFeeDoorFactoryOfAnotherFrontIsRefused: a factory whose FRONT() is not the configured front is
// refused, so the pool routes to the front although its door would otherwise verify.
func TestFeeDoorFactoryOfAnotherFrontIsRefused(t *testing.T) {
	chain := trackedChain()
	doors := map[uint32]*fakeFeeDoor{1: {open: true}}

	// Control: the matching factory yields the door route.
	good, _ := feeDoorNode(t, chain, 900, testFeeFactory, common.Address{}, false, false, doors)
	assert.NotEmpty(t, feeDoorRefresh(t, feeDoorTestConfig(), good).GetMetaInfo("", "").(PoolMeta).FeeDoor)

	bad, _ := feeDoorNode(t, chain, 900, testFeeFactory, testPoolB, false, false, doors)
	meta := feeDoorRefresh(t, feeDoorTestConfig(), bad).GetMetaInfo("", "").(PoolMeta)
	assert.Empty(t, meta.FeeDoor, "a factory answering another front must give no door route")
	assert.Equal(t, hexutil.Encode(testFront[:]), meta.ApprovalAddress, "the pool must route to the front")
}

// TestFeeDoorFactoryWithZeroCodehashIsRefused: a factory answering a zero DOOR_CODEHASH is refused,
// even when a door with code and matching immutables sits at the address derived from that zero hash.
func TestFeeDoorFactoryWithZeroCodehashIsRefused(t *testing.T) {
	chain := trackedChain()
	doors := map[uint32]*fakeFeeDoor{1: {open: true}}
	n, _ := feeDoorNode(t, chain, 900, testFeeFactory, common.Address{}, false, false, doors)

	realDoor := feeDoorCreate2(testFeeFactory, testFeeDoorHash, 1)
	zeroDoor := feeDoorCreate2(testFeeFactory, common.Hash{}, 1)
	baseRespond, baseCode := n.respond, n.code
	n.code = func(a common.Address) []byte {
		if a == zeroDoor {
			a = realDoor
		}
		return baseCode(a)
	}
	n.respond = func(to common.Address, data []byte, at, number uint64, sub int64) (bool, []byte) {
		if to == testFeeFactory {
			if m, err := factoryABI.MethodById(data[:4]); err == nil && m.Name == "DOOR_CODEHASH" {
				return true, packOut(factoryABI, "DOOR_CODEHASH", common.Hash{})
			}
		}
		if to == zeroDoor {
			to = realDoor
		}
		return baseRespond(to, data, at, number, sub)
	}

	meta := feeDoorRefresh(t, feeDoorTestConfig(), n).GetMetaInfo("", "").(PoolMeta)
	assert.Empty(t, meta.FeeDoor, "a zero DOOR_CODEHASH must give no door route")
	assert.Equal(t, hexutil.Encode(testFront[:]), meta.ApprovalAddress, "the pool must route to the front")
}
