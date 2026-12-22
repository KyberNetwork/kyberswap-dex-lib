package efficientprop

import (
	"bytes"
	"context"
	"math/big"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/KyberNetwork/msgpack/v5"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/goccy/go-json"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/testutil"
)

const testFeeDoorGas int64 = 35_000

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

// TestFeeDoorConfigValidation verifies R1 and R4 config rules:
//   - empty FeeDoorFactory with zero FeeDoorGas is valid;
//   - valid FeeDoorFactory with positive FeeDoorGas is lowercased;
//   - FeeDoorFactory with unset/zero/negative FeeDoorGas is refused;
//   - non-zero FeeDoorGas without FeeDoorFactory is refused;
//   - malformed/zero FeeDoorFactory is refused.
func TestFeeDoorConfigValidation(t *testing.T) {
	cfg := testConfig()
	require.NoError(t, cfg.validate())

	cfg = testConfig()
	cfg.Fronts[0].FeeDoorFactory = "0x44444444444444444444444444444444444444AA"
	cfg.Fronts[0].FeeDoorGas = testFeeDoorGas
	require.NoError(t, cfg.validate())
	assert.Equal(t, "0x44444444444444444444444444444444444444aa", cfg.Fronts[0].FeeDoorFactory)
	cfg.Fronts[0].FeeDoorGas = maxCreditGas
	require.NoError(t, cfg.validate(), "the most")

	// R1: configured factory with feeDoorGas unset or non-positive must be refused, as is one past every configured gas
	// figure's bound: a typo that would price each door route out.
	for name, gas := range map[string]int64{
		"unset (0)":     0,
		"negative":      -1,
		"past the most": maxCreditGas + 1,
	} {
		bad := testConfig()
		bad.Fronts[0].FeeDoorFactory = hexutil.Encode(testFeeFactory[:])
		bad.Fronts[0].FeeDoorGas = gas
		assert.ErrorIs(t, bad.validate(), ErrInvalidConfig, name)
	}

	// Non-zero FeeDoorGas without FeeDoorFactory refused.
	for name, gas := range map[string]int64{
		"positive without factory": testFeeDoorGas,
		"negative without factory": -100,
	} {
		bad := testConfig()
		bad.Fronts[0].FeeDoorGas = gas
		assert.ErrorIs(t, bad.validate(), ErrInvalidConfig, name)
	}

	// Malformed or zero FeeDoorFactory refused.
	for name, addr := range map[string]string{
		"zero address": "0x0000000000000000000000000000000000000000",
		"not hex":      "not-an-address",
	} {
		bad := testConfig()
		bad.Fronts[0].FeeDoorFactory = addr
		bad.Fronts[0].FeeDoorGas = testFeeDoorGas
		assert.ErrorIs(t, bad.validate(), ErrInvalidConfig, name)
	}
}

// TestFeeDoorGrossQuoteMatchesFrontAndAddsDoorGas verifies R4, R1, F1, and msgpack:
//   - door route CalcAmountOut equals the front route's GROSS quote across every rung and midpoint;
//   - Fee is zero (router applies extraFeePpm per swap);
//   - PoolMeta carries FeeDoor and ApprovalAddress=FeeDoor, and no extraFeePpm key;
//   - Gas adds FeeDoorGas (including with gasFirstOfInput); non-zero SwapInfo.GasLimit adds FeeDoorGas;
//   - CalcAmountIn passes testutil.TestCalcAmountIn and inherits door gas;
//   - msgpack round-trip preserves feeDoor and feeDoorGas;
//   - invalid FeeDoor/FeeDoorGas states are rejected.
func TestFeeDoorGrossQuoteMatchesFrontAndAddsDoorGas(t *testing.T) {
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
	ex.FeeDoorGas = testFeeDoorGas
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
	// - door route Gas == front route Gas + feeDoorGas (R1)
	// - door route SwapInfo.GasLimit == front GasLimit + feeDoorGas when non-zero, 0 when zero (R1)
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
			assert.Equal(t, fRes.Gas+testFeeDoorGas, dRes.Gas,
				"dir=%d x=%s: door route must add feeDoorGas to Gas (R1)", dir, x)

			fSI := fRes.SwapInfo.(SwapInfo)
			dSI := dRes.SwapInfo.(SwapInfo)
			assert.Equal(t, fSI.Routed, dSI.Routed)
			if fSI.GasLimit > 0 {
				assert.Equal(t, fSI.GasLimit+testFeeDoorGas, dSI.GasLimit,
					"dir=%d x=%s: non-zero GasLimit must add feeDoorGas (R1)", dir, x)
			} else {
				assert.Zero(t, dSI.GasLimit, "zero GasLimit must stay zero")
			}
		}
	}

	// Verify gasFirstOfInput stacks cleanly with feeDoorGas on a non-credit custody pool.
	pCust := simPool(t, simLadders(), time.Now().Unix())
	var eCust Extra
	require.NoError(t, json.Unmarshal([]byte(pCust.Extra), &eCust))
	eCust.NoneHeld = 1 // token 0 none held
	bF, err := json.Marshal(eCust)
	require.NoError(t, err)
	pCustFront := pCust
	pCustFront.Extra = string(bF)
	sCustFront, err := NewPoolSimulator(pool.FactoryParams{EntityPool: pCustFront})
	require.NoError(t, err)

	eCust.FeeDoor = feeDoorAddr
	eCust.FeeDoorGas = testFeeDoorGas
	bD, err := json.Marshal(eCust)
	require.NoError(t, err)
	pCustDoor := pCust
	pCustDoor.Extra = string(bD)
	sCustDoor, err := NewPoolSimulator(pool.FactoryParams{EntityPool: pCustDoor})
	require.NoError(t, err)

	rCF, err := calc(sCustFront, simWETH, simUSDC, big.NewInt(1e18), nil)
	require.NoError(t, err)
	rCD, err := calc(sCustDoor, simWETH, simUSDC, big.NewInt(1e18), nil)
	require.NoError(t, err)
	assert.Equal(t, rCF.TokenAmountOut.Amount, rCD.TokenAmountOut.Amount)
	assert.Equal(t, rCF.Gas+testFeeDoorGas, rCD.Gas)

	// CalcAmountIn passes testutil.TestCalcAmountIn on the fee-door pool and inherits door gas.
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
	assert.Equal(t, fExactOut.Gas+testFeeDoorGas, inRes.Gas)
	assert.Equal(t, fExactOut.SwapInfo.(SwapInfo).GasLimit+testFeeDoorGas, inRes.SwapInfo.(SwapInfo).GasLimit)

	// Msgpack round-trip preserves feeDoor and feeDoorGas.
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
	assert.Equal(t, fExactOut.Gas+testFeeDoorGas, decRes.Gas)

	// Invalid states refused (R1).
	for name, edit := range map[string]func(*Extra){
		"feeDoor without feeDoorGas": func(e *Extra) { e.FeeDoor = feeDoorAddr; e.FeeDoorGas = 0 },
		"feeDoor with negative gas":  func(e *Extra) { e.FeeDoor = feeDoorAddr; e.FeeDoorGas = -1 },
		"feeDoorGas without feeDoor": func(e *Extra) { e.FeeDoor = ""; e.FeeDoorGas = testFeeDoorGas },
		"zero feeDoor": func(e *Extra) {
			e.FeeDoor = "0x0000000000000000000000000000000000000000"
			e.FeeDoorGas = testFeeDoorGas
		},
		"malformed feeDoor": func(e *Extra) { e.FeeDoor = "not-an-address"; e.FeeDoorGas = testFeeDoorGas },
	} {
		badEP := loadFixturePool(t)
		var badEx Extra
		require.NoError(t, json.Unmarshal([]byte(badEP.Extra), &badEx))
		edit(&badEx)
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
	feeCfg.Fronts[0].FeeDoorGas = testFeeDoorGas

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
		cfg.Fronts[0].FeeDoorGas = testFeeDoorGas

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
		cfg.Fronts[0].FeeDoorGas = testFeeDoorGas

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

func feeDoorTestConfig(gas int64) *Config {
	cfg := testConfig()
	cfg.Fronts[0].FeeDoorFactory = hexutil.Encode(testFeeFactory[:])
	cfg.Fronts[0].FeeDoorGas = gas
	return cfg
}

// TestFeeDoorFactoryOfAnotherFrontIsRefused: a factory whose FRONT() is not the configured front is
// refused, so the pool routes to the front although its door would otherwise verify.
func TestFeeDoorFactoryOfAnotherFrontIsRefused(t *testing.T) {
	chain := trackedChain()
	doors := map[uint32]*fakeFeeDoor{1: {open: true}}

	// Control: the matching factory yields the door route.
	good, _ := feeDoorNode(t, chain, 900, testFeeFactory, common.Address{}, false, false, doors)
	assert.NotEmpty(t, feeDoorRefresh(t, feeDoorTestConfig(testFeeDoorGas), good).GetMetaInfo("", "").(PoolMeta).FeeDoor)

	bad, _ := feeDoorNode(t, chain, 900, testFeeFactory, testPoolB, false, false, doors)
	meta := feeDoorRefresh(t, feeDoorTestConfig(testFeeDoorGas), bad).GetMetaInfo("", "").(PoolMeta)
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

	meta := feeDoorRefresh(t, feeDoorTestConfig(testFeeDoorGas), n).GetMetaInfo("", "").(PoolMeta)
	assert.Empty(t, meta.FeeDoor, "a zero DOOR_CODEHASH must give no door route")
	assert.Equal(t, hexutil.Encode(testFront[:]), meta.ApprovalAddress, "the pool must route to the front")
}

// TestFeeDoorConfiguredGasReachesQuoteAndSwapInfo: a configured FeeDoorGas of N, taken through the
// tracker, makes the door route quote Gas and SwapInfo.GasLimit exactly N above the same pool's front route.
func TestFeeDoorConfiguredGasReachesQuoteAndSwapInfo(t *testing.T) {
	const doorGas int64 = 41_234
	require.NotEqual(t, testFeeDoorGas, doorGas)
	chain := trackedChain()
	doors := map[uint32]*fakeFeeDoor{1: {open: true}}
	n, _ := feeDoorNode(t, chain, 900, testFeeFactory, common.Address{}, false, false, doors)

	doorSim := feeDoorRefresh(t, feeDoorTestConfig(doorGas), n)
	frontSim := feeDoorRefresh(t, testConfig(), n)
	require.NotEmpty(t, doorSim.GetMetaInfo("", "").(PoolMeta).FeeDoor)
	require.Empty(t, frontSim.GetMetaInfo("", "").(PoolMeta).FeeDoor)

	weth, usdc := hexutil.Encode(testWETH[:]), hexutil.Encode(testUSDC[:])
	fRes, err := calc(frontSim, weth, usdc, big.NewInt(1e18), nil)
	require.NoError(t, err)
	dRes, err := calc(doorSim, weth, usdc, big.NewInt(1e18), nil)
	require.NoError(t, err)
	assert.Equal(t, fRes.Gas+doorGas, dRes.Gas, "door route Gas must be the front route's plus the configured FeeDoorGas")
	assert.Zero(t, dRes.SwapInfo.(SwapInfo).GasLimit, "a zero GasLimit must stay zero")

	// Single source of truth: when gasFeeDoor is populated, a front with FeeDoorGas=0 passes config validation and
	// quotes charge gasFeeDoor directly without requiring a duplicate per-front value.
	const classDoorGas int64 = 29_876
	savedFeeDoorGas := gasFeeDoor
	t.Cleanup(func() { gasFeeDoor = savedFeeDoorGas })
	gasFeeDoor = classDoorGas
	classCfg := feeDoorTestConfig(0)
	require.NoError(t, classCfg.validate(), "FeeDoorGas=0 must be accepted once gasFeeDoor is measured")
	classSim := feeDoorRefresh(t, classCfg, n)
	cRes, err := calc(classSim, weth, usdc, big.NewInt(1e18), nil)
	require.NoError(t, err)
	assert.Equal(t, fRes.Gas+classDoorGas, cRes.Gas, "door route with FeeDoorGas=0 must charge gasFeeDoor")
	gasFeeDoor = savedFeeDoorGas

	// A routed (credit) quote carries a non-zero GasLimit, which must add the same FeeDoorGas.
	ep := loadFixturePool(t)
	var ex Extra
	require.NoError(t, json.Unmarshal([]byte(ep.Extra), &ex))
	routeLim := [2]int64{1_200_000, 0}
	ex.Credit.Limit = &routeLim
	build := func(door string, gas int64) *PoolSimulator {
		e := ex
		e.FeeDoor, e.FeeDoorGas = door, gas
		b, err := json.Marshal(e)
		require.NoError(t, err)
		p := ep
		p.Extra = string(b)
		s, err := NewPoolSimulator(pool.FactoryParams{EntityPool: p})
		require.NoError(t, err)
		return s
	}
	fCredit := build("", 0)
	dCredit := build("0x4444444444444444444444444444444444444401", doorGas)
	tokIn, tokOut := fCredit.Info.Tokens[0], fCredit.Info.Tokens[1]
	x := fCredit.curves[0].x[1].ToBig()
	fc, err := calc(fCredit, tokIn, tokOut, x, nil)
	require.NoError(t, err)
	dc, err := calc(dCredit, tokIn, tokOut, x, nil)
	require.NoError(t, err)
	require.Positive(t, fc.SwapInfo.(SwapInfo).GasLimit, "fixture must give a non-zero GasLimit")
	assert.Equal(t, fc.Gas+doorGas, dc.Gas)
	assert.Equal(t, fc.SwapInfo.(SwapInfo).GasLimit+doorGas, dc.SwapInfo.(SwapInfo).GasLimit,
		"door route GasLimit must add the configured FeeDoorGas")
}

// TestReleaseCheckFeeDoorGasMeasured enforces before a release PR that gasFeeDoor is measured
// on the deployed build through the adapter and fee door, with no MEASURE: placeholder remaining.
// Run alongside TestReleaseCheckGasClassesMeasured with:
//
//	RELEASE_CHECK=1 GOFLAGS=-mod=mod GOPROXY=off go test -v -run TestReleaseCheck ./pkg/liquidity-source/efficient-prop/...
func TestReleaseCheckFeeDoorGasMeasured(t *testing.T) {
	if os.Getenv("RELEASE_CHECK") != "1" {
		t.Skip("set RELEASE_CHECK=1 to enforce measured fee-door gas class before release")
	}

	g, ok := resolveFeeDoorGas(0)
	assert.True(t, ok, "release blocker: resolveFeeDoorGas(0) is unmeasured (%d)", g)
	assert.Positive(t, gasFeeDoor, "release blocker: gasFeeDoor is unmeasured (%d)", gasFeeDoor)

	raw, err := os.ReadFile("constant.go")
	require.NoError(t, err)
	for _, line := range strings.Split(string(raw), "\n") {
		if strings.Contains(line, "gasFeeDoor") {
			assert.NotContains(t, line, "MEASURE:",
				"release blocker: constant.go still has unmeasured gasFeeDoor placeholder")
		}
	}
}

// TestFeeDoorUpdateBalanceWithSwapInfoVsMissing complements update_balance_test.go (L3):
// with SwapInfo{Routed: false}, a non-credit door fill decrements poolKey by 1;
// without SwapInfo (nil or wrong type), it closes poolKey to 0.
func TestFeeDoorUpdateBalanceWithSwapInfoVsMissing(t *testing.T) {
	makeDoorPool := func() *PoolSimulator {
		p := simPool(t, simLadders(), time.Now().Unix())
		var e Extra
		require.NoError(t, json.Unmarshal([]byte(p.Extra), &e))
		e.FeeDoor = "0x4444444444444444444444444444444444444401"
		e.FeeDoorGas = testFeeDoorGas
		b, err := json.Marshal(e)
		require.NoError(t, err)
		p.Extra = string(b)
		s, err := NewPoolSimulator(pool.FactoryParams{EntityPool: p})
		require.NoError(t, err)
		return s
	}

	// Normal path with SwapInfo{Routed: false}: poolKey decrements by 1 (not closed).
	s1 := makeDoorPool()
	inv1 := invFromBig(s1.CalculateLimit())
	res, err := calc(s1, simWETH, simUSDC, big.NewInt(1e18), inv1)
	require.NoError(t, err)
	s1.UpdateBalance(pool.UpdateBalanceParams{
		TokenAmountIn:  pool.TokenAmount{Token: simWETH, Amount: big.NewInt(1e18)},
		TokenAmountOut: *res.TokenAmountOut,
		SwapInfo:       res.SwapInfo,
		SwapLimitBig:   inv1,
	})
	assert.Equal(t, new(big.Int).Sub(poolOpen, big.NewInt(1)), inv1.GetLimit(s1.poolKey()))

	// Missing SwapInfo (nil) on a fee-door route: closes poolKey to 0.
	s2 := makeDoorPool()
	inv2 := invFromBig(s2.CalculateLimit())
	s2.UpdateBalance(pool.UpdateBalanceParams{
		TokenAmountIn:  pool.TokenAmount{Token: simWETH, Amount: big.NewInt(1e18)},
		TokenAmountOut: *res.TokenAmountOut,
		SwapLimitBig:   inv2,
	})
	assert.Zero(t, inv2.GetLimit(s2.poolKey()).Sign(), "missing SwapInfo on door route must close poolKey (L3)")
}
