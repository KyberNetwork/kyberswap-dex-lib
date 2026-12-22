package efficientprop

import (
	"context"
	"fmt"
	"math/big"
	"slices"
	"testing"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/ethereum/go-ethereum/core/types"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/goccy/go-json"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/valueobject"
)

// On an Arbitrum chain a contract reads the parent chain's block as block.number, so Multicall3 answers that one,
// where a node names blocks by the chain's own number. The lister, the head read, the print's life and the window's
// samples are read at the chain's own block, whichever multicall the service uses: Multicall3, or one that answers the
// chain's own number (parent block 0).
func TestArbitrumChainsAreReadAtTheirOwnBlock(t *testing.T) {
	const own = 535_538_021
	for _, id := range []valueobject.ChainID{valueobject.ChainIDArbitrumOne, valueobject.ChainIDRobinhood} {
		for _, parent := range []uint64{24_000_000, 0} {
			t.Run(fmt.Sprintf("chain %d, parent block %d", id, parent), func(t *testing.T) {
				cfg := testConfig()
				cfg.ChainID, cfg.Fronts[0].BaseTime = id, ""
				chain := trackedChain()
				chain.clockMode = clockSeconds
				l := chain.listings[1]
				n := chain.node(t, own)
				l.shrinkAt, l.shrinkTo = n.time+5, 2e18
				n.parentBlock = parent

				u, err := NewPoolsListUpdater(cfg, n.client())
				require.NoError(t, err)
				pools, _, err := u.GetNewPools(context.Background(), nil)
				require.NoError(t, err)
				require.NotEmpty(t, pools)
				p := pools[0]
				p.Tokens[0].Decimals, p.Tokens[1].Decimals = 18, 6

				tr, err := NewPoolTracker(cfg, n.client())
				require.NoError(t, err)
				got, err := tr.GetNewPoolState(context.Background(), p, pool.GetNewPoolStateParams{})
				require.NoError(t, err)
				assert.Equal(t, uint64(own), got.BlockNumber)
				ladder := extraOf(t, got).Ladders[0]
				require.NotEmpty(t, ladder)
				assert.LessOrEqual(t, ladder[len(ladder)-1][0].Uint64(), uint64(2e18), "the window's end is sampled")

				l.shrinkAt, l.view.Scopes = 0, 0 // the fence kind PRINT
				l.printMs, l.printMaxAgeMs = n.time*1000, 8_000
				got, err = tr.GetNewPoolState(context.Background(), p, pool.GetNewPoolStateParams{})
				require.NoError(t, err)
				require.NotEmpty(t, extraOf(t, got).Ladders[0])
				assert.Greater(t, extraOf(t, got).ValidUntil, uint64(got.Timestamp), "the print's life is read")

				for _, c := range n.calls() {
					if c.tag != "latest" {
						require.Equal(t, hexutil.EncodeUint64(own), c.tag, "a read of %s", c.to)
					}
				}
			})
		}
	}
}

// TestAllFiveChainsStorageAndBuilderEndToEnd exercises discovery, tracking, simulation, and log mapping across all
// five production chains:
//   - Storage chains (laneKind=1, the desk codehash the config names, sub-second default allowance 1 s):
//     Base (8453, clockMode=2 with BaseTime), Arbitrum One (42161, clockMode=0 without BaseTime),
//     and Robinhood Chain (4663, clockMode=0 without BaseTime).
//   - Builder chains (builder desk codehash 0x531dbe74...9e07):
//     Ethereum (1, laneKind=0, clockMode=0, poolCodeVersion() == 5 at its class's figures without ListingGas)
//     and BNB Chain (56, laneKind=2, clockMode=3, fail-closed without ListingGas).
func TestAllFiveChainsStorageAndBuilderEndToEnd(t *testing.T) {
	const (
		builderHashHex = "0x531dbe74be7f7326b30d9d2bf030853193a26aadf59185a30b26f4a3c17a9e07"
		storageHashHex = "0x2222222222222222222222222222222222222222222222222222222222222222"
		unknownHashHex = "0x1111111111111111111111111111111111111111111111111111111111111111"
	)

	t.Run("storage chains: Base, Arbitrum One, Robinhood Chain", func(t *testing.T) {
		for _, tc := range []struct {
			name      string
			chainID   valueobject.ChainID
			clockMode uint64
			baseTime  string
		}{
			{"Base", valueobject.ChainIDBase, clockBlocks, hexutil.Encode(testBaseTime[:])},
			{"Arbitrum One", valueobject.ChainIDArbitrumOne, clockSeconds, ""},
			{"Robinhood Chain", valueobject.ChainIDRobinhood, clockSeconds, ""},
		} {
			t.Run(tc.name, func(t *testing.T) {
				assert.False(t, builderChains[tc.chainID], "%s is a storage chain", tc.name)
				assert.True(t, subSecondChains[tc.chainID], "%s has sub-second blocks", tc.name)

				chain := trackedChain()
				chain.clockMode = tc.clockMode
				chain.cellHash = common.HexToHash(storageHashHex)
				chain.poolCodeVersion = poolCodeVersionCurrent
				n := chain.node(t, 1234)

				cfg := testConfig()
				cfg.ChainID = tc.chainID
				cfg.Fronts[0].BaseTime = tc.baseTime
				assert.Equal(t, uint64(subSecondInclusionAllowance), cfg.inclusionAllowance(),
					"%s defaults to 1 s inclusion allowance", tc.name)

				// Discovery succeeds under the desk hash the config names.
				u, err := NewPoolsListUpdater(cfg, n.client())
				require.NoError(t, err)
				pools, _, err := u.GetNewPools(context.Background(), nil)
				require.NoError(t, err)
				require.NotEmpty(t, pools)
				p := pools[0]
				p.Tokens[0].Decimals, p.Tokens[1].Decimals = 18, 6

				// A front that answers any other desk hash than the config's is refused.
				for _, badHash := range []string{unknownHashHex, builderHashHex} {
					badChain := trackedChain()
					badChain.clockMode = tc.clockMode
					badChain.cellHash = common.HexToHash(badHash)
					badNode := badChain.node(t, 1234)
					bu, err := NewPoolsListUpdater(cfg, badNode.client())
					require.NoError(t, err)
					_, _, err = bu.GetNewPools(context.Background(), nil)
					assert.ErrorIs(t, err, ErrCellCodehash, "%s must reject desk hash %s", tc.name, badHash)
				}

				// A front of another desk build is read once the config names its hash, with no change of this source.
				nextChain := trackedChain()
				nextChain.clockMode = tc.clockMode
				nextChain.cellHash = common.HexToHash(unknownHashHex)
				nextChain.poolCodeVersion = poolCodeVersionCurrent
				nextNode := nextChain.node(t, 1234)
				nextCfg := testConfig()
				nextCfg.ChainID = tc.chainID
				nextCfg.Fronts[0].BaseTime = tc.baseTime
				nextCfg.Fronts[0].CellCodehash = unknownHashHex
				desk := deskContractOf(testFront, nextChain.cellHash, testDesk)
				nextCfg.ApprovedDesks = []string{hexutil.Encode(desk[:])}
				nu, err := NewPoolsListUpdater(nextCfg, nextNode.client())
				require.NoError(t, err)
				nextPools, _, err := nu.GetNewPools(context.Background(), nil)
				require.NoError(t, err)
				require.NotEmpty(t, nextPools)
				nextPools[0].Tokens[0].Decimals, nextPools[0].Tokens[1].Decimals = 18, 6
				nt, err := NewPoolTracker(nextCfg, nextNode.client())
				require.NoError(t, err)
				quoted, err := nt.GetNewPoolState(context.Background(), nextPools[0], pool.GetNewPoolStateParams{})
				require.NoError(t, err)
				assert.False(t, extraOf(t, quoted).Idle, "%s quotes a front of another desk build", tc.name)

				// Tracking with explicit ListingGas quotes cleanly and records ChainID, PoolCodeVersion == 5, and Allowance == 1.
				tr, err := NewPoolTracker(cfg, n.client())
				require.NoError(t, err)
				got, err := tr.GetNewPoolState(context.Background(), p, pool.GetNewPoolStateParams{})
				require.NoError(t, err)
				e := extraOf(t, got)
				assert.False(t, e.Builder)
				assert.False(t, e.Idle)
				assert.Equal(t, tc.chainID, e.ChainID)
				assert.Equal(t, poolCodeVersionCurrent, e.PoolCodeVersion)
				assert.Equal(t, uint64(subSecondInclusionAllowance), e.Allowance)
				require.NotEmpty(t, e.Ladders[0])
				require.NotEmpty(t, e.Ladders[1])

				sim, err := NewPoolSimulator(pool.FactoryParams{EntityPool: got, Opts: pool.FactoryOpts{StaleCheck: true}})
				require.NoError(t, err)
				res, err := calc(sim, got.Tokens[0].Address, got.Tokens[1].Address, e.Ladders[0][0][0].ToBig(), nil)
				require.NoError(t, err)
				assert.Equal(t, int64(testGasBaseIn), res.Gas)
				assert.Equal(t, e.Ladders[0][0][1].ToBig(), res.TokenAmountOut.Amount)

				// Without explicit ListingGas, unmeasured storage chains fail closed (idle, no ladders).
				noGasCfg := *cfg
				noGasCfg.Fronts = []Front{cfg.Fronts[0]}
				noGasCfg.Fronts[0].ListingGas = nil
				trNoGas, err := NewPoolTracker(&noGasCfg, n.client())
				require.NoError(t, err)
				dark, err := trNoGas.GetNewPoolState(context.Background(), p, pool.GetNewPoolStateParams{})
				require.NoError(t, err)
				de := extraOf(t, dark)
				assert.True(t, de.Idle, "%s without ListingGas stays idle until measured", tc.name)
				assert.Empty(t, de.Ladders[0])
				assert.Empty(t, de.Ladders[1])
				_, err = NewPoolSimulator(pool.FactoryParams{EntityPool: dark})
				require.NoError(t, err, "%s idle empty state constructs simulator cleanly", tc.name)

				// EventParser validates the storage desks' hash and maps DeskPush and door Swapped logs.
				ep := NewPoolFactory(cfg, n.client())
				deskAddr := deskContractOf(testFront, common.HexToHash(storageHashHex), testDesk)
				doorAddr := common.HexToAddress(p.Address)
				mapped, err := ep.Decode(context.Background(), []types.Log{
					{Address: deskAddr, Topics: []common.Hash{topicDeskPush}},
					{Address: doorAddr, Topics: []common.Hash{topicSwapped}},
				})
				require.NoError(t, err)
				assert.Len(t, mapped[p.Address], 2, "%s maps both DeskPush and door Swapped", tc.name)
			})
		}
	})

	t.Run("builder chains: Ethereum and BNB Chain", func(t *testing.T) {
		// Ethereum (1): laneKind=0, clockMode=0, builder desk 0x531dbe74...9e07, poolCodeVersion() == 5 quoted at its
		// class's measured figures without ListingGas, and at the listing's own with it.
		t.Run("Ethereum", func(t *testing.T) {
			assert.True(t, builderChains[valueobject.ChainIDEthereum])
			assert.False(t, subSecondChains[valueobject.ChainIDEthereum])

			chain := ethChain()
			chain.cellHash = common.HexToHash(builderHashHex)
			chain.poolCodeVersion = poolCodeVersionCurrent
			n := builderNode(t, chain, 1234)
			st := newStateServer(t)
			st.set(slotAfter(n.time), 1235, map[common.Address]*big.Int{testCellA: deskSlot0(1235, false)})

			// Without ListingGas, Ethereum poolCodeVersion() == 5 quotes at the measured figures of its hook pair.
			noGasCfg := ethConfig(st.URL)
			noGasCfg.Fronts[0].ListingGas = nil
			assert.Equal(t, uint64(1_000), noGasCfg.builderAllowanceMs())
			p := ethListed(t, n, noGasCfg)
			byClass := ethTrack(t, n, noGasCfg, p)
			de := extraOf(t, byClass)
			assert.False(t, de.Idle, "Ethereum's hook pair is measured")
			assert.Equal(t, [2]int64{130_175, 127_976}, chargedOf(t, byClass))
			assert.Equal(t, valueobject.ChainIDEthereum, de.ChainID)
			assert.Equal(t, poolCodeVersionCurrent, de.PoolCodeVersion)

			// With explicit ListingGas, Ethereum quotes and simulates cleanly.
			cfg := ethConfig(st.URL)
			got := ethTrack(t, n, cfg, p)
			e := extraOf(t, got)
			assert.True(t, e.Builder)
			assert.False(t, e.Idle)
			assert.Equal(t, valueobject.ChainIDEthereum, e.ChainID)
			assert.Equal(t, poolCodeVersionCurrent, e.PoolCodeVersion)
			require.NotNil(t, e.Gas)
			require.NotEmpty(t, e.Ladders[0])

			sim, err := NewPoolSimulator(pool.FactoryParams{EntityPool: got})
			require.NoError(t, err)
			res, err := calc(sim, got.Tokens[0].Address, got.Tokens[1].Address, e.Ladders[0][0][0].ToBig(), nil)
			require.NoError(t, err)
			assert.Equal(t, int64(testGasBaseIn), res.Gas)
		})

		// BNB Chain (56): laneKind=2, clockMode=3 (BNB Chain millisecond precompile, whole seconds until BEP-706 is active on-chain), builder desk 0x531dbe74...9e07, sub-second blocks,
		// fail-closed without ListingGas and quoted cleanly with explicit ListingGas.
		t.Run("BNB Chain", func(t *testing.T) {
			assert.True(t, builderChains[valueobject.ChainIDBSC])
			assert.True(t, subSecondChains[valueobject.ChainIDBSC])

			chain := bnbChain()
			chain.cellHash = common.HexToHash(builderHashHex)
			chain.poolCodeVersion = poolCodeVersionCurrent
			now := uint64(time.Now().Unix()) + 5
			headMs := now*1000 + 700
			active := true
			n := bnbNode(t, chain, 1234, headMs, true, &active)
			st := newStateServer(t)
			st.set(1235, 1235, map[common.Address]*big.Int{testCellA: deskSlot0(1235, false)})

			// Without ListingGas, BNB Chain fails closed.
			noGasCfg := bnbConfig(st.URL)
			noGasCfg.Fronts[0].ListingGas = nil
			assert.Equal(t, uint64(100), noGasCfg.builderAllowanceMs())
			p := ethListed(t, n, noGasCfg)
			dark := ethTrack(t, n, noGasCfg, p)
			de := extraOf(t, dark)
			assert.True(t, de.Idle, "BNB Chain without ListingGas fails closed")
			assert.Empty(t, de.Ladders[0])
			assert.Equal(t, valueobject.ChainIDBSC, de.ChainID)
			assert.Equal(t, poolCodeVersionCurrent, de.PoolCodeVersion)

			// With explicit ListingGas, BNB Chain quotes and simulates cleanly.
			cfg := bnbConfig(st.URL)
			got := ethTrack(t, n, cfg, p)
			e := extraOf(t, got)
			assert.True(t, e.Builder)
			assert.False(t, e.Idle)
			assert.Equal(t, valueobject.ChainIDBSC, e.ChainID)
			assert.Equal(t, poolCodeVersionCurrent, e.PoolCodeVersion)
			assert.Equal(t, uint64(100), e.AllowanceMs)
			require.NotEmpty(t, e.Ladders[0])

			sim, err := NewPoolSimulator(pool.FactoryParams{EntityPool: got, Opts: pool.FactoryOpts{StaleCheck: true}})
			require.NoError(t, err)
			res, err := calc(sim, got.Tokens[0].Address, got.Tokens[1].Address, e.Ladders[0][0][0].ToBig(), nil)
			require.NoError(t, err)
			assert.Equal(t, int64(testGasBaseIn), res.Gas)
		})
	})
}

// TestFiveChainClassGasTableEntriesPresent verifies that all five production chains have explicit entries in
// classGasByChainVersion for poolCodeVersionCurrent == 5, that Ethereum's hook pair has the figures measured on its
// front (README, Execution and gas), and that every other class, chain, version and build fails closed.
func TestFiveChainClassGasTableEntriesPresent(t *testing.T) {
	allChains := []valueobject.ChainID{
		valueobject.ChainIDEthereum,
		valueobject.ChainIDBase,
		valueobject.ChainIDBSC,
		valueobject.ChainIDArbitrumOne,
		valueobject.ChainIDRobinhood,
	}
	for _, cid := range allChains {
		_, exists := classGasByChainVersion[classGasKey{chainID: cid, poolCodeVersion: poolCodeVersionCurrent}]
		assert.True(t, exists, "chain %d missing classGasByChainVersion entry for poolCodeVersion=%d",
			cid, poolCodeVersionCurrent)

		for _, ver := range []uint32{0, 4, poolCodeVersionCurrent, poolCodeVersionCurrent + 1} {
			for _, builder := range []bool{false, true} {
				for _, past := range []bool{false, true} {
					var want [2]int64
					if cid == valueobject.ChainIDEthereum && ver == poolCodeVersionCurrent && builder && !past {
						want = [2]int64{130_175, 127_976}
					}
					bIn, qIn, ok := gasOfClass(cid, ver, builder, past)
					assert.Equal(t, want, [2]int64{bIn, qIn}, "chain %d ver=%d builder=%v past=%v", cid, ver, builder, past)
					assert.Equal(t, want != [2]int64{}, ok, "chain %d ver=%d builder=%v past=%v must fail closed until measured",
						cid, ver, builder, past)
				}
			}
		}
	}
}

// A new storage front takes settings alone, no release: one on Arbitrum One whose proxy, door factory, implementation,
// door code and desk code are hashes made here, so in no file of this source, on a pool of version 5. Its config names
// it, an approved desk and its class's gas, and no listing. The lister then finds its listing, the tracker samples it
// at the chain's own block, and the simulator pays the door's own answer at the class's gas.
func TestAStorageFrontIsAddedBySettingsAlone(t *testing.T) {
	const own = 612_000_000
	hash := func(of string) common.Hash { return crypto.Keccak256Hash([]byte("a storage front's " + of)) }
	address := func(of string) common.Address { return common.BytesToAddress(hash(of).Bytes()) }

	chain := trackedChain()
	chain.front, chain.factory, chain.impl = address("proxy"), address("door factory"), address("implementation")
	chain.factoryCodehash, chain.cellHash = hash("door code"), hash("desk code")
	chain.clockMode, chain.subMs = clockSeconds, 0
	chain.poolCodeVersion = 5
	n := chain.node(t, own)
	n.parentBlock = 24_000_000

	var cfg Config
	require.NoError(t, json.Unmarshal([]byte(fmt.Sprintf(`{
		"dexID": "efficient-prop",
		"chainID": 42161,
		"approvedDesks": ["%s"],
		"fronts": [{
			"address": "%s",
			"doorFactory": "%s",
			"cellCodehash": "%s",
			"implementations": ["%s"],
			"classGas": [{"poolCodeVersion": 5, "hookBaseIn": 151000, "hookQuoteIn": 142000}]
		}]
	}`, deskContractOf(chain.front, chain.cellHash, testDesk), chain.front, chain.factory, chain.cellHash, chain.impl)),
		&cfg))

	u, err := NewPoolsListUpdater(&cfg, n.client())
	require.NoError(t, err)
	pools, _, err := u.GetNewPools(context.Background(), nil)
	require.NoError(t, err)
	at := slices.IndexFunc(pools, func(p entity.Pool) bool {
		return common.HexToAddress(p.Address) == chain.doorAddr(1)
	})
	require.GreaterOrEqual(t, at, 0, "listing 1 is listed at its door")
	p := pools[at]
	p.Tokens[0].Decimals, p.Tokens[1].Decimals = 18, 6

	tr, err := NewPoolTracker(&cfg, n.client())
	require.NoError(t, err)
	got, err := tr.GetNewPoolState(context.Background(), p, pool.GetNewPoolStateParams{})
	require.NoError(t, err)
	assert.Equal(t, uint64(own), got.BlockNumber)
	e := extraOf(t, got)
	assert.False(t, e.Idle)

	sim, err := NewPoolSimulator(pool.FactoryParams{EntityPool: got, Opts: pool.FactoryOpts{StaleCheck: true}})
	require.NoError(t, err)
	for dir, gas := range [2]int64{151_000, 142_000} {
		require.NotEmpty(t, e.Ladders[dir], "direction %d", dir)
		for _, point := range e.Ladders[dir] {
			size := point[0].ToBig()
			res, err := calc(sim, got.Tokens[dir].Address, got.Tokens[1-dir].Address, size, nil)
			require.NoError(t, err)
			paid, err := chain.listings[1].sides[dir].quote(size)
			require.NoError(t, err)
			assert.Equal(t, paid, res.TokenAmountOut.Amount, "direction %d, %s in", dir, size)
			assert.Equal(t, gas, res.Gas)
		}
	}
}
