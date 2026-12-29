package efficientprop

import (
	"context"
	"math/big"
	"slices"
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

// chargedOf is what the simulator of state p charges a fill of each direction's first size.
func chargedOf(t *testing.T, p entity.Pool) (gas [2]int64) {
	t.Helper()
	sim, err := NewPoolSimulator(pool.FactoryParams{EntityPool: p})
	require.NoError(t, err)
	e := extraOf(t, p)
	for dir, l := range e.ladders() {
		require.NotEmpty(t, l, "direction %d", dir)
		res, err := calc(sim, p.Tokens[dir].Address, p.Tokens[1-dir].Address, l[0][0].ToBig(), nil)
		require.NoError(t, err)
		gas[dir] = res.Gas
	}
	return gas
}

// pointsOf is how many sizes p's state quotes, both directions.
func pointsOf(t *testing.T, p entity.Pool) int {
	t.Helper()
	e := extraOf(t, p)
	l := e.ladders()
	return len(l[0]) + len(l[1])
}

// A pool can refuse a fill its front quotes for who makes it: the quote asks the pool its room alone, while the fill
// also asks the pool's compliance hook about the caller and the recipient. So a listing is quoted only where its pool
// answers, at the refresh's own block, that it has no such hook:
//
//   - a pool of version 5 is quoted where complianceConfig() answers whole and names no compliance hook asked about a
//     swap's caller or recipient;
//   - a pool of any other version is not quoted, and waits as a listing does that no new block brings back (idle);
//   - a view that reverts, or answers anything but its own layout to the byte, leaves the listing unquoted for that
//     refresh.
//
// A safety hook asks nothing of a config: a pool that names one is quoted. Listing 4, on another pool, is quoted
// through all of it.
func TestAListingIsQuotedOnlyWhereItsPoolCannotRefuseItsTaker(t *testing.T) {
	pack := func(view string, v ...any) []byte { return packOut(fakePoolABI, view, v...) }
	answer := func(view string, ret []byte) func(*fakeChain) {
		return func(c *fakeChain) { c.poolAnswer(testPoolA, view, ret) }
	}
	version := func(v uint32) func(*fakeChain) { return answer("poolCodeVersion", pack("poolCodeVersion", v)) }
	compliance := func(hook common.Address, mask, hookType uint8) func(*fakeChain) {
		return answer("complianceConfig", pack("complianceConfig", hook, mask, hookType))
	}
	word := make([]byte, 32)
	longer := func(ret []byte) []byte { return append(append([]byte{}, ret...), word...) }
	five := pack("safetyHooks", slices.Repeat([]common.Address{testHook}, maxSafetyHooks+1))
	// what a pool with no hook answers
	noHook := pack("complianceConfig", common.Address{}, uint8(0), uint8(0))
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
		{"version 5, a safety hook", answer("safetyHooks", pack("safetyHooks", []common.Address{testHook})), true, false},
		{"a compliance hook asked about deposits alone", compliance(testHook, deposit, full), true, false},
		{"a compliance hook asked about all but a swap", compliance(testHook, 0x3f&^(caller|recipient), full), true, false},
		{"a deposit list, which no swap asks", compliance(testHook, 0x3f, list), true, false},
		{"the swap bits and no hook", compliance(common.Address{}, caller|recipient, full), true, false},

		{"a compliance hook that screens the caller", compliance(testHook, caller, full), false, true},
		{"a compliance hook that screens the recipient", compliance(testHook, recipient, full), false, true},
		{"a compliance hook that screens both, and deposits", compliance(testHook, 0x3f, full), false, true},
		{"version 0", version(0), false, true},
		{"version 1", version(1), false, true},
		{"version 2", version(2), false, true},
		{"version 3", version(3), false, true},
		{"version 4", version(4), false, true},
		{"version 6", version(6), false, true},

		{"poolCodeVersion reverts", answer("poolCodeVersion", nil), false, false},
		{"poolCodeVersion answers a word too many", answer("poolCodeVersion", longer(pack("poolCodeVersion", uint32(5)))),
			false, false},
		{"complianceConfig reverts", answer("complianceConfig", nil), false, false},
		{"complianceConfig answers a word short", answer("complianceConfig", noHook[:64]), false, false},
		{"complianceConfig answers a word too many", answer("complianceConfig", longer(noHook)), false, false},
		{"complianceConfig answers nothing", answer("complianceConfig", []byte{}), false, false},
		{"a hook address with bits above its 160", answer("complianceConfig", dirty), false, false},
		{"safetyHooks reverts", answer("safetyHooks", nil), false, false},
		{"safetyHooks answers a word too many", answer("safetyHooks", longer(pack("safetyHooks", []common.Address{}))),
			false, false},
		{"more safety hooks than a pool can name", answer("safetyHooks", five), false, false},
		{"a mask no pool has", compliance(testHook, 0x40, full), false, false},
		{"a hook type no pool has", compliance(testHook, deposit, 2), false, false},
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

// A pool's owner can set a compliance hook at any time, so every refresh asks the pool again: one set between two
// refreshes takes the listing off at the second, one lifted brings it back, and the other pool's listing is quoted
// throughout.
func TestAHookSetBetweenTwoRefreshesTakesTheListingOff(t *testing.T) {
	for kind, rig := range hookRigs {
		t.Run(kind, func(t *testing.T) {
			r := rig(t)
			require.Positive(t, pointsOf(t, r.refresh(1)))

			for _, asked := range []uint8{1 << 1, 1 << 2} {
				r.chain.poolAnswer(testPoolA, "complianceConfig",
					packOut(fakePoolABI, "complianceConfig", testHook, asked, uint8(1)))
				unserved(t, r.refresh(1), "a compliance hook that screens a swap, set since the last refresh")
				assert.Positive(t, pointsOf(t, r.refresh(4)), "the listing of another pool")

				delete(r.chain.poolAnswers[testPoolA], "complianceConfig")
				require.Positive(t, pointsOf(t, r.refresh(1)), "the hook lifted")
			}
		})
	}
}

// A refresh whose node leaves out one of the pool's answers cannot tell: the state held stands, as where no answer names
// the next block, and a listing its pool had ruled out stays off.
func TestOneMissingPoolAnswerKeepsTheStateHeld(t *testing.T) {
	for kind, rig := range hookRigs {
		for _, view := range []string{"poolCodeVersion", "complianceConfig", "safetyHooks"} {
			t.Run(view+"/"+kind, func(t *testing.T) {
				r := rig(t)
				held := extraOf(t, r.refresh(1))
				require.NotEmpty(t, held.Ladders[0])
				r.chain.poolAnswer(testPoolA, view, nil)
				got := extraOf(t, r.refresh(1))
				assert.Equal(t, held.Ladders, got.Ladders)
				assert.Equal(t, held.ValidUntil, got.ValidUntil, "to the end it had")
				assert.False(t, got.Idle)

				delete(r.chain.poolAnswers[testPoolA], view)
				r.chain.poolAnswer(testPoolA, "complianceConfig",
					packOut(fakePoolABI, "complianceConfig", testHook, uint8(1<<1), uint8(1)))
				unserved(t, r.refresh(1), "a compliance hook that screens the caller")
				r.chain.poolAnswer(testPoolA, view, nil)
				unserved(t, r.refresh(1), "and an answer missing after it")
			})
		}
	}
}

// A refresh no /state answer covers does not ask the pool: a listing its pool rules out stays idle there, as the last
// refresh that asked found it, and one its pool takes is not idle and keeps the state it holds.
func TestAListingItsPoolRulesOutStaysIdleWithNoAnswer(t *testing.T) {
	r := newHeadRig(t)
	uncovered := func() Extra {
		r.newHead()
		r.st.setEntries(0, 1234, nil)
		r.refresh()
		return extraOf(t, r.p)
	}
	r.chain.poolAnswer(testPoolA, "complianceConfig",
		packOut(fakePoolABI, "complianceConfig", testHook, uint8(1<<1), uint8(1)))
	r.answer(0, 1)
	r.refresh()
	require.True(t, extraOf(t, r.p).Idle, "a compliance hook that screens a swap")
	assert.True(t, uncovered().Idle)
	unserved(t, r.p, "no answer")
	assert.True(t, uncovered().Idle, "a head later")
	unserved(t, r.p, "a head later")

	delete(r.chain.poolAnswers[testPoolA], "complianceConfig")
	r.newHead()
	r.answer(0, 2)
	r.refresh()
	lifted := extraOf(t, r.p)
	require.NotEmpty(t, lifted.Ladders[0], "the hook lifted")
	held := uncovered()
	assert.False(t, held.Idle)
	assert.Equal(t, lifted.Ladders, held.Ladders)
}

// A listing with a credit mode is held to the same rule: on a pool of version 3, or one whose compliance hook screens a
// swap, it is not quoted.
func TestACreditListingIsHeldToItsPoolsHooks(t *testing.T) {
	for name, set := range map[string]func(*fakeChain){
		"version 3": func(c *fakeChain) { c.poolCodeVersion = 3 },
		"a compliance hook that screens the caller": func(c *fakeChain) {
			c.poolAnswer(testPoolA, "complianceConfig", packOut(fakePoolABI, "complianceConfig", testHook, uint8(1<<1), uint8(1)))
		},
	} {
		chain := creditChain()
		set(chain)
		got, _, _ := creditTrack(t, chain, false)
		unserved(t, got, name)
		assert.Nil(t, extraOf(t, got).Credit, name)
		assert.True(t, extraOf(t, got).Idle, name)
	}
}

// Every fill runs its pool's safety hooks, and a tokenized stock's its asset module, whose gas comes on top of each
// size's charge and limit, on a plain listing and on a credit one, however the size fills. The quote is the same.
func TestSafetyHooksAndAStockAddTheirGasToEverySize(t *testing.T) {
	hooks := func(n int) func(*fakeChain) {
		return func(c *fakeChain) {
			for _, pool := range []common.Address{testPoolA} {
				c.poolAnswer(pool, "safetyHooks", packOut(fakePoolABI, "safetyHooks", slices.Repeat([]common.Address{testHook}, n)))
			}
		}
	}
	stock := func(c *fakeChain) {
		for _, l := range c.listings {
			l.view.PairWord = new(big.Int).SetBit(l.view.PairWord, 15, 1)
		}
	}
	for _, c := range []struct {
		name string
		set  []func(*fakeChain)
		// lender is the credit pool's lender's kind
		lender uint8
		over   int64
	}{
		{"none", nil, lenderVenus, 0},
		{"one", []func(*fakeChain){hooks(1)}, lenderMorphoBlue, gasLimitHook},
		{"four", []func(*fakeChain){hooks(4)}, lenderAaveV3, gasLimitHook + 3*gasLimitHookMore},
		{"one beside Venus", []func(*fakeChain){hooks(1)}, lenderVenus, gasLimitHookVenus},
		{"three beside Venus", []func(*fakeChain){hooks(3)}, lenderVenus, gasLimitHookVenus + 2*gasLimitHookMore},
		{"a stock", []func(*fakeChain){stock}, lenderMorphoBlue, gasLimitStock},
		{"a stock and two", []func(*fakeChain){stock, hooks(2)}, lenderMorphoBlue, gasLimitStock + gasLimitHook + gasLimitHookMore},
	} {
		t.Run(c.name, func(t *testing.T) {
			ladder := func(set []func(*fakeChain)) (Extra, *PoolSimulator) {
				chain := creditChain()
				chain.lenders = map[common.Address][]fakeLender{testPoolA: {{0, 1, c.lender}}}
				for _, s := range set {
					s(chain)
				}
				got, _, _ := creditTrack(t, chain, false)
				sim, err := NewPoolSimulator(pool.FactoryParams{EntityPool: got})
				require.NoError(t, err)
				return extraOf(t, got), sim
			}
			plainExtra, plain := ladder(nil)
			extra, sim := ladder(c.set)
			require.NotNil(t, extra.Credit)
			assert.Equal(t, c.over, extra.LimitOver)
			assert.Equal(t, plainExtra.Credit, extra.Credit, "the ladders and each class's own gas are the same")
			routed := map[bool]int{}
			for dir := range 2 {
				in, out := sim.Info.Tokens[dir], sim.Info.Tokens[1-dir]
				for _, x := range sim.curves[dir].x {
					want, err := calc(plain, in, out, x.ToBig(), nil)
					require.NoError(t, err)
					res, err := calc(sim, in, out, x.ToBig(), nil)
					require.NoError(t, err)
					assert.Equal(t, want.TokenAmountOut.Amount, res.TokenAmountOut.Amount)
					assert.Equal(t, want.Gas, res.Gas, "what it costs, without them")
					i, w := res.SwapInfo.(SwapInfo), want.SwapInfo.(SwapInfo)
					assert.Equal(t, w.GasLimit+c.over, i.GasLimit)
					routed[i.Routed]++
				}
			}
			assert.Positive(t, routed[false])
			assert.Positive(t, routed[true])
		})
	}

	// a state that names less than none is none a tracker wrote
	n := trackedChain().node(t, 1234)
	p := track(t, n, listed(t, n))
	e := extraOf(t, p)
	assert.Zero(t, e.LimitOver)
	e.LimitOver = -1
	bad, err := json.Marshal(e)
	require.NoError(t, err)
	p.Extra = string(bad)
	_, err = NewPoolSimulator(pool.FactoryParams{EntityPool: p})
	assert.ErrorIs(t, err, ErrInvalidState)
}

// A pool of a version past 5 is not quoted until its front's config names the version (poolCodeVersions). It is then
// read as one of version 5 is: its compliance hook counts, and an answer that is not its layout to the byte leaves it
// unquoted for that refresh. Naming one changes nothing for the versions beside it.
func TestALaterPoolVersionIsReadOnceItsFrontNamesIt(t *testing.T) {
	const none, six = `{}`, `{"poolCodeVersions":[6]}`
	views := func(view string, ret []byte) func(*fakeChain) {
		return func(c *fakeChain) { c.poolAnswer(testPoolA, view, ret) }
	}
	as := func(*fakeChain) {}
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
		{"version 3 beside it", six, 3, as, false, true},
		{"version 6, a compliance hook that screens the caller", six, 6,
			views("complianceConfig", packOut(fakePoolABI, "complianceConfig", testHook, uint8(1<<1), uint8(1))), false, true},
		{"version 6, complianceConfig reverts", six, 6, views("complianceConfig", nil), false, false},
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

// A plain listing whose pool names safety hooks holds them in its limit, with no setting that names a hook or its gas.
func TestAPlainListingHoldsItsPoolsSafetyHooks(t *testing.T) {
	for kind, rig := range hookRigs {
		r := rig(t)
		r.chain.poolAnswer(testPoolA, "safetyHooks",
			packOut(fakePoolABI, "safetyHooks", []common.Address{testHook, testOther, testThird}))
		for id, limit := range map[uint32]int64{1: gasLimitOwn + gasLimitHook + 2*gasLimitHookMore, 4: gasLimitOwn} {
			p := r.refresh(id)
			assert.Equal(t, [2]int64{gasPlain, gasPlain}, chargedOf(t, p), "%s, %d", kind, id)
			sim, err := NewPoolSimulator(pool.FactoryParams{EntityPool: p})
			require.NoError(t, err)
			res, err := calc(sim, simWETH, simUSDC, extraOf(t, p).Ladders[0][0][0].ToBig(), nil)
			require.NoError(t, err)
			assert.Equal(t, SwapInfo{GasLimit: limit}, res.SwapInfo, "%s, %d", kind, id)
		}
	}
}
