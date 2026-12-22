package efficientprop

import (
	"context"
	"math/big"
	"testing"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/goccy/go-json"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
)

// testHook is a hook contract a pool names.
var testHook = common.HexToAddress("0xb00c")

// hookRig is one chain whose listings 1 and 4 are filled alike, on pools A and B, and a refresh of either by its id on
// one tracker, from the state that tracker answered last.
type hookRig struct {
	chain   *fakeChain
	refresh func(id uint32) entity.Pool
}

// hookRigs are the two ways a front is read: at the head (Base, a storage build) and through /state (Ethereum, a
// builder build), each with the front settings given (setFront).
var hookRigs = map[string]func(*testing.T, ...string) hookRig{"head": headHookRig, "state": stateHookRig}

// setFront gives cfg's front each of settings, a front's JSON as a consumer's per-dex properties name it.
func setFront(t *testing.T, cfg *Config, settings ...string) *Config {
	t.Helper()
	for _, s := range settings {
		require.NoError(t, json.Unmarshal([]byte(s), &cfg.Fronts[0]), s)
	}
	return cfg
}

// onTwoPools gives chain's listing 4, on pool B, the levels of its listing 1, and pool B the balances of pool A.
func onTwoPools(chain *fakeChain) *fakeChain {
	second := chain.listings[4]
	second.sides = chain.listings[1].sides
	chain.balances[[2]common.Address{testWETH, testPoolB}] = big.NewInt(9e18)
	chain.balances[[2]common.Address{testUSDC, testPoolB}] = big.NewInt(40_000e6)
	return chain
}

// refreshing answers the refresh of listing 1 or 4 on tr, from the state it answered last, after next.
func refreshing(t *testing.T, tr *PoolTracker, n *node, cfg *Config, next func()) func(uint32) entity.Pool {
	t.Helper()
	pools := map[uint32]entity.Pool{1: ethListedAt(t, n, cfg, 1), 4: ethListedAt(t, n, cfg, 4)}
	return func(id uint32) entity.Pool {
		t.Helper()
		next()
		got, err := tr.GetNewPoolState(context.Background(), pools[id], pool.GetNewPoolStateParams{})
		require.NoError(t, err)
		pools[id] = got
		return got
	}
}

func headHookRig(t *testing.T, settings ...string) hookRig {
	t.Helper()
	chain := onTwoPools(trackedChain())
	n := chain.node(t, 1234)
	cfg := setFront(t, testConfig(), settings...)
	tr, err := NewPoolTracker(cfg, n.client())
	require.NoError(t, err)
	return hookRig{chain: chain, refresh: refreshing(t, tr, n, cfg, func() {})}
}

// stateHookRig's listing 4 is bound to desk 9, at its pair slot 0, its /state answer covers both desks' updates for
// block 1235, and each refresh finds a new head, a share window after the last: a pool's hooks move with a block, and
// what the tracker holds of a head it holds for that head alone.
func stateHookRig(t *testing.T, settings ...string) hookRig {
	t.Helper()
	chain := onTwoPools(ethChain())
	chain.listings[4].view.Desk, chain.listings[4].view.WordIndex = 9, 0
	n := builderNode(t, chain, 1234)
	st := newStateServer(t)
	st.set(slotAfter(n.time), 1235, map[common.Address]*big.Int{
		testCellA: deskSlot0(1235, false), testCellB: deskSlot0(1235, false)})
	cfg := setFront(t, ethConfig(st.URL), settings...)
	now := time.Now()
	tr := ethTracker(t, n, cfg, now)
	tr.now = func() time.Time { return now }
	return hookRig{chain: chain, refresh: refreshing(t, tr, n, cfg, func() {
		n.mu.Lock()
		n.reorg++
		n.mu.Unlock()
		now = now.Add(stateShareWindow)
	})}
}

// pointsOf is how many sizes p's state quotes, both directions.
func pointsOf(t *testing.T, p entity.Pool) int {
	t.Helper()
	e := extraOf(t, p)
	l := e.ladders()
	return len(l[0]) + len(l[1])
}

// A pool of version 5 can refuse a fill its front quotes. The quote asks the pool its room alone; the fill also asks
// the pool's compliance hook about the caller and the recipient, and each safety hook about the fill made. So a
// listing is quoted only where its pool answers, at the refresh's own block, that it has no such hook:
//
//   - a pool of version 1, 2 or 3 has none, and is quoted as it was;
//   - a pool of version 5 is quoted where complianceConfig() and safetyHooks() both answer whole and name no safety
//     hook and no compliance hook asked about a swap's caller or recipient;
//   - a pool of any other version is not quoted, and waits as a listing does that no new block brings back (idle);
//   - a view that reverts, or answers anything but its own layout to the byte, leaves the listing unquoted for that
//     refresh.
//
// Listing 4, on another pool, is quoted through all of it.
func TestAListingIsQuotedOnlyWhereItsPoolCannotRefuseItsFill(t *testing.T) {
	pack := func(view string, v ...any) []byte { return packOut(fakePoolABI, view, v...) }
	answer := func(view string, ret []byte) func(*fakeChain) {
		return func(c *fakeChain) { c.poolAnswer(testPoolA, view, ret) }
	}
	version := func(v uint32) func(*fakeChain) { return answer("poolCodeVersion", pack("poolCodeVersion", v)) }
	compliance := func(hook common.Address, mask, hookType uint8) func(*fakeChain) {
		return answer("complianceConfig", pack("complianceConfig", hook, mask, hookType))
	}
	safety := func(hooks ...common.Address) func(*fakeChain) {
		return answer("safetyHooks", pack("safetyHooks", append([]common.Address{}, hooks...)))
	}
	// every pool of the chain is of version v, which before 5 has neither view
	all := func(v uint32) func(*fakeChain) { return func(c *fakeChain) { c.poolCodeVersion = v } }
	word := make([]byte, 32)
	longer := func(ret []byte) []byte { return append(append([]byte{}, ret...), word...) }
	// what a pool with no hook answers
	noHook := pack("complianceConfig", common.Address{}, uint8(0), uint8(0))
	noHooks := pack("safetyHooks", []common.Address{})
	dirty := append([]byte{}, noHook...)
	dirty[0] = 1
	const (
		deposit, caller, recipient = 1 << 0, 1 << 1, 1 << 2
		list, full                 = 0, 1
	)
	for _, c := range []struct {
		name         string
		set          func(*fakeChain)
		quoted, idle bool
	}{
		{"version 5, no hook", func(*fakeChain) {}, true, false},
		{"version 1", all(1), true, false},
		{"version 2", all(2), true, false},
		{"version 3", all(3), true, false},
		{"a compliance hook asked about deposits alone", compliance(testHook, deposit, full), true, false},
		{"a compliance hook asked about all but a swap", compliance(testHook, 0x3f&^(caller|recipient), full), true, false},
		{"a deposit list, which no swap asks", compliance(testHook, 0x3f, list), true, false},
		{"the swap bits and no hook", compliance(common.Address{}, caller|recipient, full), true, false},

		{"a safety hook", safety(testHook), false, true},
		{"four safety hooks", safety(testHook, testHook, testHook, testHook), false, true},
		{"a compliance hook that screens the caller", compliance(testHook, caller, full), false, true},
		{"a compliance hook that screens the recipient", compliance(testHook, recipient, full), false, true},
		{"a compliance hook that screens both, and deposits", compliance(testHook, 0x3f, full), false, true},
		{"version 0", version(0), false, true},
		{"version 4", version(4), false, true},
		{"version 6, both views clean", version(6), false, true},

		{"poolCodeVersion reverts", answer("poolCodeVersion", nil), false, false},
		{"poolCodeVersion answers a word too many", answer("poolCodeVersion", longer(pack("poolCodeVersion", uint32(5)))),
			false, false},
		{"complianceConfig reverts", answer("complianceConfig", nil), false, false},
		{"complianceConfig answers a word short", answer("complianceConfig", noHook[:64]), false, false},
		{"complianceConfig answers a word too many", answer("complianceConfig", longer(noHook)), false, false},
		{"complianceConfig answers nothing", answer("complianceConfig", []byte{}), false, false},
		{"a hook address with bits above its 160", answer("complianceConfig", dirty), false, false},
		{"a mask no pool has", compliance(testHook, 0x40, full), false, false},
		{"a hook type no pool has", compliance(testHook, deposit, 2), false, false},
		{"safetyHooks reverts", answer("safetyHooks", nil), false, false},
		{"safetyHooks answers a word short", answer("safetyHooks", noHooks[:32]), false, false},
		{"safetyHooks answers a word too many", answer("safetyHooks", longer(noHooks)), false, false},
		{"safetyHooks answers nothing", answer("safetyHooks", []byte{}), false, false},
	} {
		for kind, rig := range hookRigs {
			t.Run(c.name+"/"+kind, func(t *testing.T) {
				r := rig(t)
				c.set(r.chain)
				p := r.refresh(1)
				if c.quoted {
					assert.Positive(t, pointsOf(t, p))
				} else {
					unserved(t, p, c.name)
				}
				assert.Equal(t, c.idle, extraOf(t, p).Idle, "idle only where no new block brings the listing back")
				assert.Positive(t, pointsOf(t, r.refresh(4)), "the listing of another pool")
			})
		}
	}
}

// A pool's owner can set a hook at any time, so every refresh asks the pool again: a hook set between two refreshes
// takes the listing off at the second, one lifted brings it back, and the other pool's listing is quoted throughout.
func TestAHookSetBetweenTwoRefreshesTakesTheListingOff(t *testing.T) {
	for kind, rig := range hookRigs {
		t.Run(kind, func(t *testing.T) {
			r := rig(t)
			require.Positive(t, pointsOf(t, r.refresh(1)))

			r.chain.poolAnswer(testPoolA, "safetyHooks", packOut(fakePoolABI, "safetyHooks", []common.Address{testHook}))
			unserved(t, r.refresh(1), "a safety hook set since the last refresh")
			assert.Positive(t, pointsOf(t, r.refresh(4)), "the listing of another pool")

			delete(r.chain.poolAnswers[testPoolA], "safetyHooks")
			require.Positive(t, pointsOf(t, r.refresh(1)), "the hook lifted")

			r.chain.poolAnswer(testPoolA, "complianceConfig",
				packOut(fakePoolABI, "complianceConfig", testHook, uint8(1<<2), uint8(1)))
			unserved(t, r.refresh(1), "a compliance hook that screens the recipient, set since")
			assert.Positive(t, pointsOf(t, r.refresh(4)), "the listing of another pool")
		})
	}
}

// A listing with a credit mode is held to the same rule: on a pool of version 3 it is quoted as it was, in its credit
// entry's figures, and on a pool of version 5 with a safety hook not at all.
func TestACreditListingIsHeldToItsPoolsHooks(t *testing.T) {
	chain := creditChain()
	chain.poolCodeVersion = 3
	got, _, _ := creditTrack(t, chain, false, testCredit)
	e := extraOf(t, got)
	require.NotNil(t, e.Credit)
	assert.NotEmpty(t, e.Credit.Ladders[0])
	assert.NotEmpty(t, e.Credit.Ladders[1])
	assert.False(t, e.Idle)

	chain = creditChain()
	chain.poolAnswer(testPoolA, "safetyHooks", packOut(fakePoolABI, "safetyHooks", []common.Address{testHook}))
	got, _, _ = creditTrack(t, chain, false, testCredit)
	unserved(t, got, "a safety hook")
	e = extraOf(t, got)
	assert.Nil(t, e.Credit)
	assert.True(t, e.Idle)
}

// A pool of a version past 5 is not quoted until its front's config names the version (poolCodeVersions). It is then
// read as one of version 5 is: its hooks count, and an answer that is not its layout to the byte leaves it unquoted
// for that refresh. Naming one changes nothing for the versions beside it.
func TestALaterPoolVersionIsReadOnceItsFrontNamesIt(t *testing.T) {
	const none, six = `{}`, `{"poolCodeVersions":[6]}`
	views := func(view string, ret []byte) func(*fakeChain) {
		return func(c *fakeChain) { c.poolAnswer(testPoolA, view, ret) }
	}
	as := func(*fakeChain) {}
	noHooks := packOut(fakePoolABI, "safetyHooks", []common.Address{})
	for _, c := range []struct {
		name, settings string
		version        uint32
		set            func(*fakeChain)
		quoted, idle   bool
	}{
		{"version 6, none named", none, 6, as, false, true},
		{"version 6, named", six, 6, as, true, false},
		{"version 7 beside it", six, 7, as, false, true},
		{"version 5 beside it", six, 5, as, true, false},
		{"version 4 beside it", six, 4, as, false, true},
		{"version 3 beside it", six, 3, as, true, false},
		{"version 6, a safety hook", six, 6,
			views("safetyHooks", packOut(fakePoolABI, "safetyHooks", []common.Address{testHook})), false, true},
		{"version 6, a compliance hook that screens the caller", six, 6,
			views("complianceConfig", packOut(fakePoolABI, "complianceConfig", testHook, uint8(1<<1), uint8(1))), false, true},
		{"version 6, complianceConfig reverts", six, 6, views("complianceConfig", nil), false, false},
		{"version 6, safetyHooks answers a word too many", six, 6,
			views("safetyHooks", append(append([]byte{}, noHooks...), make([]byte, 32)...)), false, false},
	} {
		for kind, rig := range hookRigs {
			t.Run(c.name+"/"+kind, func(t *testing.T) {
				r := rig(t, c.settings)
				r.chain.poolCodeVersion = c.version
				c.set(r.chain)
				p := r.refresh(1)
				if c.quoted {
					assert.Positive(t, pointsOf(t, p))
				} else {
					unserved(t, p, c.name)
				}
				assert.Equal(t, c.idle, extraOf(t, p).Idle, "idle only where no new block brings the listing back")
			})
		}
	}
}

// The three safety hooks of a test pool, and threeHooks a front's approval of them (approvedHooks), each with the most
// gas it adds to a fill, 71,000 together. The second is written in mixed case.
var (
	hookOne   = common.HexToAddress("0xb00c000000000000000000000000000000000001")
	hookTwo   = common.HexToAddress("0xb00c00000000000000000000000000000000abcd")
	hookThree = common.HexToAddress("0xb00c000000000000000000000000000000000003")
)

const threeHooks = `{"approvedHooks":{"0xb00c000000000000000000000000000000000001":11000,` +
	`"0xb00c00000000000000000000000000000000AbCd":23000,"0xb00c000000000000000000000000000000000003":37000}}`

// naming makes pool A of c name hooks as its safety hooks.
func naming(c *fakeChain, hooks ...common.Address) {
	c.poolAnswer(testPoolA, "safetyHooks", packOut(fakePoolABI, "safetyHooks", append([]common.Address{}, hooks...)))
}

// A pool of version 5 with three safety hooks that screens no swap: left out by a config that names none of its
// settings, and quoted once its front's names the three hooks and its class a figure, at the class's gas and the three
// hooks' together.
func TestAPoolOfThreeHooksIsQuotedOnceTheyAndItsClassAreNamed(t *testing.T) {
	builtIn(t, chainClassGas{})
	for kind, rig := range hookRigs {
		t.Run(kind, func(t *testing.T) {
			dark := rig(t, noOwnGas)
			naming(dark.chain, hookOne, hookTwo, hookThree)
			p := dark.refresh(1)
			unserved(t, p, "empty settings")
			assert.True(t, extraOf(t, p).Idle)

			lit := rig(t, noOwnGas, classFive, threeHooks)
			naming(lit.chain, hookOne, hookTwo, hookThree)
			p = lit.refresh(1)
			require.Positive(t, pointsOf(t, p))
			assert.Equal(t, [2]int64{151_000 + 71_000, 142_000 + 71_000}, chargedOf(t, p))
			assert.Equal(t, [2]int64{151_000, 142_000}, chargedOf(t, lit.refresh(4)), "a pool with no hook")
		})
	}
}

// A pool that names safety hooks is quoted only where its front approves every one, and is charged its class's figure,
// the built-in one first, plus those of the hooks it names. Figures of the listing's own stand as given. A class with
// no figure is not quoted, whatever its hooks' are. A compliance hook a swap asks refuses the pool, approved or not,
// and an answer short of its layout leaves it unquoted for that refresh.
func TestAnApprovedHookAddsItsGasToTheClass(t *testing.T) {
	all := func(c *fakeChain) { naming(c, hookOne, hookTwo, hookThree) }
	screened := func(mask uint8) func(*fakeChain) {
		return func(c *fakeChain) {
			all(c)
			c.poolAnswer(testPoolA, "complianceConfig", packOut(fakePoolABI, "complianceConfig", hookOne, mask, uint8(1)))
		}
	}
	six := func(c *fakeChain) {
		all(c)
		c.poolCodeVersion = 6
	}
	class := []string{noOwnGas, classFive, threeHooks}
	later := []string{noOwnGas, threeHooks,
		`{"poolCodeVersions":[6],"classGas":[{"poolCodeVersion":6,"hookBaseIn":171000,"hookQuoteIn":172000}]}`}
	for _, c := range []struct {
		name     string
		settings []string
		table    chainClassGas
		set      func(*fakeChain)
		want     [2]int64 // zero: not quoted
		idle     bool
	}{
		{"none approved", []string{classFive}, chainClassGas{}, all, [2]int64{}, true},
		{"one of three not approved", class, chainClassGas{},
			func(c *fakeChain) { naming(c, hookOne, testHook, hookThree) }, [2]int64{}, true},
		{"the zero address among them", class, chainClassGas{},
			func(c *fakeChain) { naming(c, hookOne, common.Address{}) }, [2]int64{}, true},
		{"two of the three", class, chainClassGas{}, func(c *fakeChain) { naming(c, hookThree, hookTwo) },
			[2]int64{211_000, 202_000}, false},
		{"the listing's own figures", []string{classFive, threeHooks}, chainClassGas{}, all,
			[2]int64{testGasBaseIn, testGasQuoteIn}, false},
		{"no class figure", []string{noOwnGas, threeHooks}, chainClassGas{}, all, [2]int64{}, true},
		{"the built-in class figure", class, chainClassGas{hookBaseIn: 111_000, hookQuoteIn: 112_000}, all,
			[2]int64{182_000, 183_000}, false},
		{"a compliance hook that screens the caller", class, chainClassGas{}, screened(1 << 1), [2]int64{}, true},
		{"a compliance hook that screens the recipient", class, chainClassGas{}, screened(1 << 2), [2]int64{}, true},
		{"a compliance hook asked about deposits alone", class, chainClassGas{}, screened(1), [2]int64{222_000, 213_000},
			false},
		{"safetyHooks answers a word short", class, chainClassGas{}, func(c *fakeChain) {
			ret := packOut(fakePoolABI, "safetyHooks", []common.Address{hookOne, hookTwo})
			c.poolAnswer(testPoolA, "safetyHooks", ret[:len(ret)-32])
		}, [2]int64{}, false},
		{"safetyHooks reverts", class, chainClassGas{},
			func(c *fakeChain) { c.poolAnswer(testPoolA, "safetyHooks", nil) }, [2]int64{}, false},
		{"a later pool version", later, chainClassGas{}, six, [2]int64{242_000, 243_000}, false},
	} {
		for kind, rig := range hookRigs {
			t.Run(c.name+"/"+kind, func(t *testing.T) {
				builtIn(t, c.table)
				r := rig(t, c.settings...)
				c.set(r.chain)
				p := r.refresh(1)
				assert.Equal(t, c.idle, extraOf(t, p).Idle, "idle only where no new block brings the listing back")
				if c.want == [2]int64{} {
					unserved(t, p, c.name)
					return
				}
				require.Positive(t, pointsOf(t, p))
				assert.Equal(t, c.want, chargedOf(t, p))
			})
		}
	}
}

// Every refresh asks a pool of approved hooks again: one its front does not approve, set since the last refresh, takes
// the listing off, and once it is lifted the listing is back at the gas of the hooks that stay.
func TestAHookSetOnAnApprovedPoolIsSeenAtTheNextRefresh(t *testing.T) {
	builtIn(t, chainClassGas{})
	for kind, rig := range hookRigs {
		t.Run(kind, func(t *testing.T) {
			r := rig(t, noOwnGas, classFive, threeHooks)
			naming(r.chain, hookOne, hookTwo)
			require.Equal(t, [2]int64{185_000, 176_000}, chargedOf(t, r.refresh(1)))

			naming(r.chain, hookOne, hookTwo, testHook)
			p := r.refresh(1)
			unserved(t, p, "a hook not approved, set since the last refresh")
			assert.True(t, extraOf(t, p).Idle)
			assert.Positive(t, pointsOf(t, r.refresh(4)), "the listing of another pool")

			naming(r.chain, hookOne)
			assert.Equal(t, [2]int64{162_000, 153_000}, chargedOf(t, r.refresh(1)))
		})
	}
}

// A listing with a credit mode on a pool of approved hooks is quoted at its credit entry's figures, nothing added.
func TestACreditListingOnApprovedHooksIsChargedItsOwnFigures(t *testing.T) {
	chain := creditChain()
	naming(chain, hookOne, hookTwo, hookThree)
	n := builderNode(t, chain, 1234)
	st := newStateServer(t)
	st.set(slotAfter(n.time), 1235, map[common.Address]*big.Int{testCellA: deskSlot0(1235, false)})
	cfg := setFront(t, ethConfig(st.URL), classFive, threeHooks)
	limited := testCredit
	limited.RouteLimitBaseIn = 900_000
	setCredit(cfg, limited)
	e := extraOf(t, ethTrack(t, n, cfg, ethListed(t, n, cfg)))
	require.NotNil(t, e.Credit)
	assert.NotEmpty(t, e.Credit.Ladders[0])
	assert.Equal(t, [2][2]int64{{171_000, 610_501}, {166_000, 187_000}}, e.Credit.Gas)
	assert.Equal(t, &[2]int64{900_000, 0}, e.Credit.Limit)
}
