package efficientprop

import (
	"context"
	"fmt"
	"math/big"
	"os"
	"strconv"
	"strings"
	"testing"

	"github.com/KyberNetwork/ethrpc"
	"github.com/ethereum/go-ethereum"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/goccy/go-json"
	"github.com/holiman/uint256"
	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/abi"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/valueobject"
)

// forkCheck is one size checked on the fork: the simulator's answer and the door's at the refresh block.
type forkCheck struct {
	Door     string `json:"door"`
	TokenIn  string `json:"tokenIn"`
	AmountIn string `json:"amountIn"`
	Sim      string `json:"sim,omitempty"`   // empty: the simulator quotes nothing
	Quote    string `json:"quote,omitempty"` // empty: the door refuses
	GapBps   int64  `json:"gapBps,omitempty"`
}

// TestForkSimulatorAgainstTheDoor runs against a chain with a deployed front, door factory and opened listing doors
// (a local fork with a listing, or the chain itself). It lists the front's doors, refreshes each, and checks the
// simulator against the door's own quote at the refresh block: at every sampled size, between them, outside them,
// and at a sweep of sizes by the input token's decimals. The simulator must never pay more than the door, nor quote a
// size the door refuses.
//
//	EFFICIENT_PROP_RPC=<rpc> EFFICIENT_PROP_FRONT=<front> EFFICIENT_PROP_FACTORY=<door factory> \
//	  EFFICIENT_PROP_CELL_CODEHASH=<the front's CELL_CODEHASH> \
//	  go test ./pkg/liquidity-source/efficient-prop -run TestFork -v
//
// EFFICIENT_PROP_CHAIN sets the chain id (default Base), EFFICIENT_PROP_MULTICALL the Multicall3 address,
// EFFICIENT_PROP_SOURCES the front's approved price
// sources (a comma list; default none, so a listing that reads a source quotes nothing), EFFICIENT_PROP_IMPLEMENTATIONS
// the front's listed implementations (a comma list; default the one its proxy runs at the head),
// EFFICIENT_PROP_CREDIT_LISTINGS the front's credit listings (the config's JSON list; default none: one that borrows on
// fill is then charged by its pool's lenders, and quotes nothing where they have no row), EFFICIENT_PROP_LISTING_GAS the
// listings' own gas (the config's JSON list; default none: each is then charged its class's figure, and quotes nothing
// where that is not measured), and EFFICIENT_PROP_OUT a file the checks are written to. Each pool's meta must name its
// door's front and listing, and, on a listing with no credit mode, the front must name the listing's pool (payPoolOf), so
// the adapter takes the paid entry whose gas is declared. An older front build names none for a listing with a credit
// mode, and the adapter then takes the pull, so there its answer is logged alone.
//
// EFFICIENT_PROP_STATE names a file of refreshed pools. Where it holds an earlier run's, their simulators are first
// priced against the door now (gapToNow): with no refresh trigger logged since, never over it; after a post or a
// fill, which the event parser maps to the door, the gap is logged. The fresh pools are then written to it.
//
// EFFICIENT_PROP_EXPIRE=1, on a local fork only (it moves the fork's clock and mines): after the checks, each listing's
// fork is moved to its state's ValidUntil, where the door must still fill the ladder's first size and route finding
// must quote no later fill, then a second at a time to the word's end, where the door must refuse it and a new
// refresh must quote nothing.
func TestForkSimulatorAgainstTheDoor(t *testing.T) {
	rpcURL, front, factory := os.Getenv("EFFICIENT_PROP_RPC"), os.Getenv("EFFICIENT_PROP_FRONT"),
		os.Getenv("EFFICIENT_PROP_FACTORY")
	if rpcURL == "" || front == "" || factory == "" {
		t.Skip("EFFICIENT_PROP_RPC, EFFICIENT_PROP_FRONT, EFFICIENT_PROP_FACTORY are " +
			"not all set")
	}
	skipOnABuilderChain(t, rpcURL)
	ctx := context.Background()
	f := &forkRun{t: t, ctx: ctx, client: ethrpc.New(rpcURL).SetMulticallContract(forkMulticall())}
	cfg := forkConfig(t, forkFront(front, factory))

	if path := os.Getenv("EFFICIENT_PROP_STATE"); path != "" {
		if b, err := os.ReadFile(path); err == nil {
			var earlier []entity.Pool
			require.NoError(t, json.Unmarshal(b, &earlier))
			parser := NewPoolFactory(cfg, f.client)
			for _, p := range earlier {
				f.gapToNow(p, parser)
			}
		}
	}

	u, err := NewPoolsListUpdater(cfg, f.client)
	require.NoError(t, err)
	pools, _, err := u.GetNewPools(ctx, nil)
	require.NoError(t, err)
	require.NotEmpty(t, pools, "the front has no opened listing door")

	tr, err := NewPoolTracker(cfg, f.client)
	require.NoError(t, err)
	var checks []forkCheck
	for k, p := range pools {
		for _, tok := range p.Tokens {
			var dec uint8
			_, err := f.client.NewRequest().SetContext(ctx).
				AddCall(&ethrpc.Call{ABI: abi.Erc20ABI, Target: tok.Address, Method: "decimals"}, []any{&dec}).Call()
			require.NoError(t, err)
			tok.Decimals = dec
		}
		// the second refresh sizes from the first's ladder, as every refresh after a listing's first does
		for range 2 {
			p, err = tr.GetNewPoolState(ctx, p, pool.GetNewPoolStateParams{})
			require.NoError(t, err)
		}
		pools[k] = p
		var se StaticExtra
		require.NoError(t, json.Unmarshal([]byte(p.StaticExtra), &se))
		doorHash, err := newCodeHashes(f.client).door(ctx, cfg.Fronts[0])
		require.NoError(t, err)
		require.Equal(t, p.Address, doorOf(cfg.Fronts[0], doorHash, se.Listing),
			"the parser's door is the factory's doorOf")
		f.checkMeta(p, se)
		e := f.extra(p)
		var tops [2]string
		for dir, l := range e.Ladders {
			if len(l) > 0 {
				tops[dir] = l[len(l)-1][0].Dec() + " -> " + l[len(l)-1][1].Dec()
			}
		}
		t.Logf("door %s at block %d (unix %d): %d and %d points, tops %v, valid until %d, custody %v, tip cap %d wei",
			p.Address, p.BlockNumber, f.blockTime(p.BlockNumber), len(e.Ladders[0]), len(e.Ladders[1]), tops,
			e.ValidUntil, p.Reserves, e.TipCapWei)
		checks = append(checks, f.check(p)...)
	}
	if out := os.Getenv("EFFICIENT_PROP_OUT"); out != "" {
		b, err := json.MarshalIndent(checks, "", " ")
		require.NoError(t, err)
		require.NoError(t, os.WriteFile(out, b, 0o644))
	}
	if path := os.Getenv("EFFICIENT_PROP_STATE"); path != "" {
		b, err := json.Marshal(pools)
		require.NoError(t, err)
		require.NoError(t, os.WriteFile(path, b, 0o644))
	}
	if os.Getenv("EFFICIENT_PROP_EXPIRE") == "1" {
		for _, p := range pools {
			f.expire(tr, p)
		}
	}
}

// skipOnABuilderChain skips a head-read fork test where the node's chain is a builder chain (Ethereum). These tests
// read a listing at the head and fill or quote it there, which is the storage build's path (Base). On a builder chain
// a listing's word stands only in the block a builder lands its desk's update in, so the head holds no quote, the
// parser maps no lane's post, and a tip cap of 0 means no cap: a listing there is read through /state, which
// TestForkBuilderFillsTheSampledQuote covers, with TestForkBuilderMapsAFillsSwappedToItsDoor for its logs.
func skipOnABuilderChain(t *testing.T, rpcURL string) {
	t.Helper()
	id, err := ethrpc.New(rpcURL).GetETHClient().ChainID(context.Background())
	require.NoError(t, err)
	if builderChains[valueobject.ChainID(id.Uint64())] {
		t.Skipf("chain %d is a builder chain: this test reads the head, the storage build's path; run "+
			"TestForkBuilder there", id)
	}
}

// forkDesks is the desk contracts the fork tests approve: EFFICIENT_PROP_DESKS, comma separated. A fork's listings are
// listed and quoted only where their desks are named there.
func forkDesks() []string {
	var out []string
	for _, a := range strings.Split(os.Getenv("EFFICIENT_PROP_DESKS"), ",") {
		if a = strings.TrimSpace(a); a != "" {
			out = append(out, a)
		}
	}
	return out
}

// forkConfig is the config of fronts on the fork's chain: EFFICIENT_PROP_CHAIN's, Base where that is unset.
func forkConfig(t *testing.T, fronts ...Front) *Config {
	t.Helper()
	chain := valueobject.ChainIDBase
	if s := os.Getenv("EFFICIENT_PROP_CHAIN"); s != "" {
		id, err := strconv.ParseUint(s, 10, 64)
		require.NoError(t, err)
		chain = valueobject.ChainID(id)
	}
	return &Config{ChainID: chain, ApprovedDesks: forkDesks(), Fronts: fronts}
}

// forkMulticall is the fork's Multicall3: EFFICIENT_PROP_MULTICALL's, the usual address where that is unset.
func forkMulticall() common.Address {
	if s := os.Getenv("EFFICIENT_PROP_MULTICALL"); s != "" {
		return common.HexToAddress(s)
	}
	return multicall3
}

// forkFront is the fork's front config: its approved
// sources, EFFICIENT_PROP_SOURCES (a comma list, default none), its implementations, EFFICIENT_PROP_IMPLEMENTATIONS
// (a comma list, default the one the front's proxy runs at the head of EFFICIENT_PROP_RPC), its credit listings,
// EFFICIENT_PROP_CREDIT_LISTINGS (the config's JSON list, default none), its listings' own gas,
// EFFICIENT_PROP_LISTING_GAS (the config's JSON list, default none: no class figure is measured, so a listing on a
// chain read at the head is quoted only with its own), and the chain's millisecond-time contract,
// EFFICIENT_PROP_BASE_TIME (forkBaseTime).
func forkFront(front, factory string) Front {
	bt := forkBaseTime()
	f := Front{Address: front, DoorFactory: factory,
		CellCodehash: os.Getenv("EFFICIENT_PROP_CELL_CODEHASH"), BaseTime: hexutil.Encode(bt[:])}
	if s := os.Getenv("EFFICIENT_PROP_SOURCES"); s != "" {
		f.ApprovedSources = strings.Split(s, ",")
	}
	if s := os.Getenv("EFFICIENT_PROP_IMPLEMENTATIONS"); s != "" {
		f.Implementations = strings.Split(s, ",")
	} else if impl := forkImplementation(front); impl != (common.Address{}) {
		f.Implementations = []string{hexutil.Encode(impl[:])}
	}
	if s := os.Getenv("EFFICIENT_PROP_CREDIT_LISTINGS"); s != "" {
		if err := json.Unmarshal([]byte(s), &f.CreditListings); err != nil {
			panic("EFFICIENT_PROP_CREDIT_LISTINGS: " + err.Error())
		}
	}
	if s := os.Getenv("EFFICIENT_PROP_LISTING_GAS"); s != "" {
		if err := json.Unmarshal([]byte(s), &f.ListingGas); err != nil {
			panic("EFFICIENT_PROP_LISTING_GAS: " + err.Error())
		}
	}
	return f
}

// forkBaseTime is the chain's millisecond-time contract, EFFICIENT_PROP_BASE_TIME, default Base's predeploy.
func forkBaseTime() common.Address {
	if s := os.Getenv("EFFICIENT_PROP_BASE_TIME"); s != "" {
		return common.HexToAddress(s)
	}
	return testBaseTime
}

// forkImplementation is the front proxy's implementation at the head of EFFICIENT_PROP_RPC (its ERC-1967 slot), the
// zero address where it cannot be read.
func forkImplementation(front string) common.Address {
	b, err := ethrpc.New(os.Getenv("EFFICIENT_PROP_RPC")).GetETHClient().StorageAt(context.Background(),
		common.HexToAddress(front), implementationSlot, nil)
	if err != nil || len(b) != common.HashLength {
		return common.Address{}
	}
	return common.BytesToAddress(b)
}

// checkMeta checks the pool's meta against the chain: the door answers its front and listing, and, on a listing with
// no credit mode, the front names the listing's pool (payPoolOf), the paid entry the declared gas was measured on. An
// older front build names none for a listing with a credit mode, so there its answer is logged alone.
func (f *forkRun) checkMeta(p entity.Pool, se StaticExtra) {
	t := f.t
	sim, err := NewPoolSimulator(pool.FactoryParams{EntityPool: p})
	require.NoError(t, err)
	meta := sim.GetMetaInfo("", "").(PoolMeta)
	var doorFront common.Address
	var doorListing *big.Int
	_, err = f.client.NewRequest().SetContext(f.ctx).
		AddCall(&ethrpc.Call{ABI: doorABI, Target: p.Address, Method: "FRONT"}, []any{&doorFront}).
		AddCall(&ethrpc.Call{ABI: doorABI, Target: p.Address, Method: "LISTING"}, []any{&doorListing}).Aggregate()
	require.NoError(t, err)
	require.Equal(t, hexutil.Encode(doorFront[:]), meta.Front, "the meta's front is the door's")
	require.Equal(t, doorListing.Uint64(), uint64(meta.Listing), "the meta's listing is the door's")
	require.Equal(t, meta.Front, meta.ApprovalAddress)
	sel := crypto.Keccak256([]byte("payPoolOf(uint24)"))[:4]
	out, err := f.client.GetETHClient().CallContract(f.ctx, ethereum.CallMsg{To: &doorFront,
		Data: append(sel, common.BigToHash(doorListing).Bytes()...)}, new(big.Int).SetUint64(p.BlockNumber))
	require.NoError(t, err)
	require.Len(t, out, 32)
	payPool := common.BytesToAddress(out)
	credit := f.view(p).CreditMode
	if credit == 0 {
		require.Equal(t, se.Custody, hexutil.Encode(payPool[:]), "the front pays a quoted listing's pool directly")
	}
	t.Logf("door %s: data front %s listing %d, credit mode %d, payPoolOf %s", p.Address, meta.Front, meta.Listing,
		credit, hexutil.Encode(payPool[:]))
}

// forkRun is one fork test's chain.
type forkRun struct {
	t      *testing.T
	ctx    context.Context
	client *ethrpc.Client
}

// view is the listing's doorView at the head, read as the tracker reads it, in a multicall (a plain call unpacks into
// the first of viewCall's two outputs alone): a view of another generation fails.
func (f *forkRun) view(p entity.Pool) DoorView {
	var se StaticExtra
	require.NoError(f.t, json.Unmarshal([]byte(p.StaticExtra), &se))
	var out doorViewOut
	resp, err := tryAll(f.client.NewRequest().SetContext(f.ctx).AddCall(viewCall(se.Front, se.Listing, &out)))
	require.NoError(f.t, err)
	require.Equal(f.t, []bool{true}, resp.Result, "the front's doorView of listing %d", se.Listing)
	require.NoError(f.t, viewOf(out.View))
	return out.View
}

func (f *forkRun) extra(p entity.Pool) Extra {
	var e Extra
	require.NoError(f.t, json.Unmarshal([]byte(p.Extra), &e))
	return e
}

func (f *forkRun) blockTime(n uint64) uint64 {
	h, err := f.client.GetETHClient().HeaderByNumber(f.ctx, new(big.Int).SetUint64(n))
	require.NoError(f.t, err)
	return h.Time
}

// doorQuote is the door's quote at block (nil: the latest); ok false where it refuses.
func (f *forkRun) doorQuote(door, tokenIn, tokenOut string, size, block *big.Int) (*big.Int, bool) {
	quote := new(big.Int)
	req := f.client.NewRequest().SetContext(f.ctx)
	if block != nil {
		req.SetBlockNumber(block)
	}
	_, err := req.AddCall(&ethrpc.Call{ABI: doorABI, Target: door, Method: "quote",
		Params: []any{common.HexToAddress(tokenIn), common.HexToAddress(tokenOut), size}}, []any{&quote}).Call()
	return quote, err == nil
}

// sizes are a direction's ladder sizes (forkSizes) and a sweep from 10^(d-4) to 10^(d+3) of its input token.
func sizes(p entity.Pool, e Extra, dir int) []*big.Int {
	out := forkSizes(e.ladders()[dir])
	d := int64(p.Tokens[dir].Decimals)
	for x := max(d-4, 0); x <= d+3; x++ {
		out = append(out, new(big.Int).Exp(big.NewInt(10), big.NewInt(x), nil))
	}
	return out
}

// check prices the pool's simulator against the door at the refresh block, both ways.
func (f *forkRun) check(p entity.Pool) []forkCheck {
	t := f.t
	sim, err := NewPoolSimulator(pool.FactoryParams{EntityPool: p})
	require.NoError(t, err)
	e := f.extra(p)
	block := new(big.Int).SetUint64(p.BlockNumber)
	var checks []forkCheck
	for dir := range 2 {
		tokenIn, tokenOut := p.Tokens[dir].Address, p.Tokens[1-dir].Address
		for _, size := range sizes(p, e, dir) {
			c := forkCheck{Door: p.Address, TokenIn: tokenIn, AmountIn: size.String()}
			res, simErr := calc(sim, tokenIn, tokenOut, size, nil)
			quote, quoted := f.doorQuote(p.Address, tokenIn, tokenOut, size, block)
			if quoted {
				c.Quote = quote.String()
			}
			if simErr == nil {
				out := res.TokenAmountOut.Amount
				c.Sim = out.String()
				require.True(t, quoted, "%s: the simulator quotes %s in where the door refuses", p.Address, size)
				require.LessOrEqual(t, out.Cmp(quote), 0, "%s: at %s in the simulator pays %s, the door %s",
					p.Address, size, out, quote)
				gap := new(big.Int).Sub(quote, out)
				c.GapBps = gap.Mul(gap, big.NewInt(10_000)).Div(gap, quote).Int64()
			}
			checks = append(checks, c)
		}
	}
	return checks
}

// gapToNow prices an earlier refresh's simulator against the door now, at its sampled sizes. Where nothing the event
// parser maps to the door was logged since the state's block (no post, no fill, no settings change) and the state may
// still be quoted (the head's time no later than its ValidUntil), the bound is 0 bp: the state never pays more than
// the door and the door refuses none of its sizes. Where such a log was, the gap is logged: that log is the refresh's
// trigger.
func (f *forkRun) gapToNow(p entity.Pool, parser *EventParser) {
	t := f.t
	sim, err := NewPoolSimulator(pool.FactoryParams{EntityPool: p})
	require.NoError(t, err)
	e := f.extra(p)
	head, err := f.client.GetETHClient().HeaderByNumber(f.ctx, nil)
	require.NoError(t, err)
	var triggers []string
	if head.Number.Uint64() > p.BlockNumber {
		logs, err := f.client.GetETHClient().FilterLogs(f.ctx, ethereum.FilterQuery{
			FromBlock: new(big.Int).SetUint64(p.BlockNumber + 1), ToBlock: head.Number})
		require.NoError(t, err)
		mapped, err := parser.Decode(f.ctx, logs)
		require.NoError(t, err)
		for _, l := range mapped[p.Address] {
			triggers = append(triggers, fmt.Sprintf("%s@%d", l.Topics[0].Hex()[:10], l.BlockNumber))
		}
	}
	bound := len(triggers) == 0 && head.Time <= e.ValidUntil
	for dir := range 2 {
		tokenIn, tokenOut := p.Tokens[dir].Address, p.Tokens[1-dir].Address
		var worst int64
		var refused, n int
		for _, size := range forkSizes(e.Ladders[dir]) {
			res, err := calc(sim, tokenIn, tokenOut, size, nil)
			if err != nil {
				continue
			}
			n++
			quote, ok := f.doorQuote(p.Address, tokenIn, tokenOut, size, nil)
			if !ok {
				refused++
				continue
			}
			over := new(big.Int).Sub(res.TokenAmountOut.Amount, quote)
			worst = max(worst, over.Mul(over, big.NewInt(10_000)).Div(over, quote).Int64())
		}
		f.t.Logf("earlier state of %s (block %d, valid until %d), direction %d: %d sizes, the door now (block %d, "+
			"+%d s) refuses %d, the earlier ladder over the door by up to %d bp; refresh triggers since: %v",
			p.Address, p.BlockNumber, e.ValidUntil, dir, n, head.Number, int64(head.Time)-p.Timestamp, refused, worst,
			triggers)
		if bound {
			require.Zero(t, refused, "%s: no trigger, and the door refuses a size of the state", p.Address)
			require.LessOrEqual(t, worst, int64(0), "%s: no trigger, and the state pays over the door", p.Address)
		}
	}
}

// expire moves a local fork past the pool's ValidUntil (see TestForkSimulatorAgainstTheDoor), from a snapshot it
// reverts to after, so the next listing's state is checked on the clock it was refreshed at.
func (f *forkRun) expire(tr *PoolTracker, p entity.Pool) {
	t := f.t
	rpc := f.client.GetETHClient().Client()
	var snap hexutil.Big
	require.NoError(t, rpc.CallContext(f.ctx, &snap, "evm_snapshot"))
	defer func() {
		var ok bool
		require.NoError(t, rpc.CallContext(f.ctx, &ok, "evm_revert", &snap))
		require.True(t, ok, "the fork reverted to its snapshot")
	}()
	e := f.extra(p)
	dir := 0
	if len(e.Ladders[0]) == 0 {
		dir = 1
	}
	if len(e.Ladders[dir]) == 0 {
		t.Logf("%s quotes nothing: no word to expire", p.Address)
		return
	}
	tokenIn, tokenOut := p.Tokens[dir].Address, p.Tokens[1-dir].Address
	first := e.Ladders[dir][0][0].ToBig()
	head, err := f.client.GetETHClient().HeaderByNumber(f.ctx, nil)
	require.NoError(t, err)
	mineAt := func(ts uint64) {
		require.NoError(t, rpc.CallContext(f.ctx, nil, "evm_setNextBlockTimestamp", ts))
		require.NoError(t, rpc.CallContext(f.ctx, nil, "evm_mine"))
	}
	require.GreaterOrEqual(t, e.ValidUntil, head.Time, "%s: the state is past its word already", p.Address)
	if e.ValidUntil > head.Time {
		mineAt(e.ValidUntil)
	}
	_, ok := f.doorQuote(p.Address, tokenIn, tokenOut, first, nil)
	require.True(t, ok, "%s: the door refuses at the state's last valid second %d", p.Address, e.ValidUntil)
	sim, err := NewPoolSimulator(pool.FactoryParams{EntityPool: p})
	require.NoError(t, err)
	require.False(t, sim.validAt(e.ValidUntil-e.Allowance+1), "route finding quotes a fill landing past the state")

	// on to the word's end, within the front's cap on a word's life
	end := e.ValidUntil + 1
	for ; ; end++ {
		require.LessOrEqual(t, end, e.ValidUntil+32, "%s: the word outlives the front's cap", p.Address)
		mineAt(end)
		if _, ok = f.doorQuote(p.Address, tokenIn, tokenOut, first, nil); !ok {
			break
		}
	}

	p, err = tr.GetNewPoolState(f.ctx, p, pool.GetNewPoolStateParams{})
	require.NoError(t, err)
	after := f.extra(p)
	require.Empty(t, after.Ladders[0], "a ladder from an expired word")
	require.Empty(t, after.Ladders[1], "a ladder from an expired word")
	for _, c := range f.check(p) {
		require.Empty(t, c.Sim, "the simulator quotes %s at %s past the word", c.TokenIn, c.AmountIn)
		require.Empty(t, c.Quote, "the door fills %s at %s past the word", c.TokenIn, c.AmountIn)
	}
	t.Logf("%s: the door fills at the state's ValidUntil %d and refuses from %d; a refresh then has no ladder",
		p.Address, e.ValidUntil, end)
}

// forkSizes are a ladder's points, a third and a half of the way between each two, one under the first and one
// over the last.
func forkSizes(l []Point) []*big.Int {
	var sizes []*big.Int
	for k, p := range l {
		x := p[0].ToBig()
		if k == 0 {
			sizes = append(sizes, new(big.Int).Sub(x, big.NewInt(1)), new(big.Int).Div(x, big.NewInt(2)))
		} else {
			lo := l[k-1][0].ToBig()
			span := new(big.Int).Sub(x, lo)
			sizes = append(sizes,
				new(big.Int).Add(lo, new(big.Int).Div(span, big.NewInt(3))),
				new(big.Int).Add(lo, new(big.Int).Div(span, big.NewInt(2))))
		}
		sizes = append(sizes, x)
	}
	if len(l) > 0 {
		top := l[len(l)-1][0]
		sizes = append(sizes, new(uint256.Int).AddUint64(top, 1).ToBig())
	}
	out := sizes[:0]
	for _, s := range sizes {
		if s.Sign() > 0 {
			out = append(out, s)
		}
	}
	return out
}

// TestForkQuotesNothingOffTheImplementationList refreshes every listing of the front twice: with its implementations
// listing the one its proxy runs, where a listing that reads no source (its fence kind not PRINT) is quoted, and
// listing another, where none is.
func TestForkQuotesNothingOffTheImplementationList(t *testing.T) {
	rpcURL, front, factory := os.Getenv("EFFICIENT_PROP_RPC"), os.Getenv("EFFICIENT_PROP_FRONT"),
		os.Getenv("EFFICIENT_PROP_FACTORY")
	if rpcURL == "" || front == "" || factory == "" {
		t.Skip("the fork's variables are not all set")
	}
	skipOnABuilderChain(t, rpcURL)
	ctx := context.Background()
	f := &forkRun{t: t, ctx: ctx, client: ethrpc.New(rpcURL).SetMulticallContract(forkMulticall())}
	live := forkImplementation(front)
	require.NotEqual(t, common.Address{}, live, "the front's proxy names no implementation")
	listed := forkFront(front, factory)
	listed.Implementations = []string{hexutil.Encode(live[:])}
	other := listed
	other.Implementations = []string{"0x000000000000000000000000000000000000dead"}
	u, err := NewPoolsListUpdater(forkConfig(t, listed), f.client)
	require.NoError(t, err)
	pools, _, err := u.GetNewPools(ctx, nil)
	require.NoError(t, err)
	require.NotEmpty(t, pools)
	var quoted int
	for _, fr := range []Front{listed, other} {
		tr, err := NewPoolTracker(forkConfig(t, fr), f.client)
		require.NoError(t, err)
		for _, p := range pools {
			for _, tok := range p.Tokens {
				var dec uint8
				_, err := f.client.NewRequest().SetContext(ctx).
					AddCall(&ethrpc.Call{ABI: abi.Erc20ABI, Target: tok.Address, Method: "decimals"}, []any{&dec}).Call()
				require.NoError(t, err)
				tok.Decimals = dec
			}
			q, err := tr.GetNewPoolState(ctx, p, pool.GetNewPoolStateParams{})
			require.NoError(t, err)
			e := f.extra(q)
			n := len(e.Ladders[0]) + len(e.Ladders[1])
			if fr.Implementations[0] != listed.Implementations[0] {
				require.Zero(t, n, "%s is quoted off the implementation list", p.Address)
				require.Equal(t, entity.PoolReserves{"0", "0"}, q.Reserves)
				continue
			}
			if !printed(f.view(p).Scopes) {
				require.NotZero(t, n, "%s reads no source and is not quoted on its listed implementation", p.Address)
				quoted++
			}
		}
	}
	if quoted == 0 {
		t.Skip("every listing reads a source, so none had to be quoted on the listed implementation: nothing is shown")
	}
	t.Logf("implementation %s: %d listings that read no source quoted on it, none on another", live, quoted)
}

// Both plain-chain fork tests run on the chain and the multicall the environment names, Base's where it names none.
func TestForkConfigReadsItsEnvironment(t *testing.T) {
	t.Setenv("EFFICIENT_PROP_CHAIN", "")
	t.Setenv("EFFICIENT_PROP_MULTICALL", "")
	require.Equal(t, valueobject.ChainIDBase, forkConfig(t).ChainID)
	require.Equal(t, multicall3, forkMulticall())
	t.Setenv("EFFICIENT_PROP_CHAIN", "42161")
	t.Setenv("EFFICIENT_PROP_MULTICALL", testFront.Hex())
	cfg := forkConfig(t, Front{Address: "a"}, Front{Address: "b"})
	require.Equal(t, valueobject.ChainIDArbitrumOne, cfg.ChainID)
	require.Len(t, cfg.Fronts, 2)
	require.Equal(t, testFront, forkMulticall())
}
