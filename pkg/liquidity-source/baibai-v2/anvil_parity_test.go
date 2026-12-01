package baibaiv2

// Live Go <-> EVM parity harness for baibai-v2.
//
// The test starts an ephemeral anvil, deploys the production-compiled BaiBai v2
// suite from testdata/anvil_artifacts.json (PropVaultFactory, PropVault via
// CREATE2, PropVaultExtension, QuoteStore, BaibaiRouterV2 behind an
// ERC1967Proxy, MockToken ERC-20s and a B20 registry; regenerate with
// testdata/gen_anvil_artifacts.sh), discovers the pools with PoolsListUpdater
// and snapshots them with PoolTracker over the live RPC, then compares
// PoolSimulator against PropVault.quote/quoteAt and state-mutating
// PropVault.swap calls to the wei.
//
// Every swap is sent with minAmountOut equal to the Go quote, so an over-quote
// reverts on chain; the Swap event's amountOut must also equal the Go quote,
// so an under-quote fails too. Go errors must coincide with on-chain reverts.
//
// Block timestamps are pinned to the snapshot's timestamp for every swap so
// leaky-bucket refills are identical to the snapshot (Kyber's simulator holds
// the refilled bucket fixed by design).
//
// Skipped when anvil is not installed. BAIBAI_V2_PARITY_SWAPS and
// BAIBAI_V2_PARITY_SEQUENCES override the 10,000 / 1,000 defaults (-short
// runs 500 / 50); BAIBAI_V2_PARITY_SEED fixes the seed.

import (
	"context"
	"errors"
	"fmt"
	"math"
	"math/big"
	"math/rand"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/KyberNetwork/ethrpc"
	"github.com/ethereum/go-ethereum/accounts/abi"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/ethereum/go-ethereum/core/types"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/ethereum/go-ethereum/ethclient"
	"github.com/ethereum/go-ethereum/rpc"
	"github.com/goccy/go-json"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/swaplimit"
)

// ---------------------------------------------------------------------------------------------
// Anvil plumbing
// ---------------------------------------------------------------------------------------------

type anvilArtifact struct {
	ABI      abi.ABI
	Bytecode []byte
}

type anvilChain struct {
	t      testing.TB
	ctx    context.Context
	rpc    *rpc.Client
	eth    *ethclient.Client
	url    string
	arts   map[string]anvilArtifact
	errors map[[4]byte]string
}

func anvilBinary() string {
	if p := os.Getenv("ANVIL_BIN"); p != "" {
		return p
	}
	if p, err := exec.LookPath("anvil"); err == nil {
		return p
	}
	if home, err := os.UserHomeDir(); err == nil {
		p := filepath.Join(home, ".foundry", "bin", "anvil")
		if _, err := os.Stat(p); err == nil {
			return p
		}
	}
	return ""
}

func freePort(t testing.TB) int {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	return l.Addr().(*net.TCPAddr).Port
}

func startAnvil(t testing.TB) *anvilChain {
	bin := anvilBinary()
	if bin == "" {
		t.Skip("anvil not installed (set ANVIL_BIN or install foundry)")
	}
	raw, err := os.ReadFile(filepath.Join("testdata", "anvil_artifacts.json"))
	if err != nil {
		t.Fatal(err)
	}
	var files map[string]struct {
		ABI      json.RawMessage `json:"abi"`
		Bytecode string          `json:"bytecode"`
	}
	if err = json.Unmarshal(raw, &files); err != nil {
		t.Fatal(err)
	}
	c := &anvilChain{t: t, ctx: context.Background(), arts: map[string]anvilArtifact{}, errors: map[[4]byte]string{}}
	for name, f := range files {
		parsed, err := abi.JSON(strings.NewReader(string(f.ABI)))
		if err != nil {
			t.Fatalf("%s abi: %v", name, err)
		}
		c.arts[name] = anvilArtifact{ABI: parsed, Bytecode: common.FromHex(f.Bytecode)}
		for _, e := range parsed.Errors {
			c.errors[[4]byte(e.ID[:4])] = e.Name
		}
	}
	c.errors[[4]byte{0x4e, 0x48, 0x7b, 0x71}] = "Panic"

	var port int
	var cmd *exec.Cmd
	for attempt := 0; ; attempt++ {
		port = freePort(t)
		cmd = exec.Command(bin, "--port", strconv.Itoa(port), "--hardfork", "osaka",
			"--block-base-fee-per-gas", "0", "--gas-limit", "1000000000", "--auto-impersonate",
			"--accounts", "1", "--silent", "--no-request-size-limit")
		if err = cmd.Start(); err != nil {
			t.Fatal(err)
		}
		c.url = fmt.Sprintf("http://127.0.0.1:%d", port)
		if c.waitReady(10 * time.Second) {
			break
		}
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		if attempt == 2 {
			t.Fatal("anvil did not start")
		}
	}
	t.Cleanup(func() {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
	})
	return c
}

func (c *anvilChain) waitReady(timeout time.Duration) bool {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		r, err := rpc.Dial(c.url)
		if err == nil {
			var id hexutil.Uint64
			if err = r.CallContext(c.ctx, &id, "eth_chainId"); err == nil {
				c.rpc, c.eth = r, ethclient.NewClient(r)
				return true
			}
			r.Close()
		}
		time.Sleep(50 * time.Millisecond)
	}
	return false
}

func (c *anvilChain) rawCall(method string, out any, args ...any) {
	c.t.Helper()
	if err := c.rpc.CallContext(c.ctx, out, method, args...); err != nil {
		c.t.Fatalf("%s: %v", method, err)
	}
}

func (c *anvilChain) header() *types.Header {
	c.t.Helper()
	h, err := c.eth.HeaderByNumber(c.ctx, nil)
	if err != nil {
		c.t.Fatal(err)
	}
	return h
}

func (c *anvilChain) mine(blocks uint64) {
	if blocks > 0 {
		c.rawCall("anvil_mine", nil, hexutil.Uint64(blocks))
	}
}

// pinNextTimestamp makes the next block reuse the latest block's timestamp.
func (c *anvilChain) pinNextTimestamp(ts uint64) {
	c.rawCall("evm_setNextBlockTimestamp", nil, ts)
}

func (c *anvilChain) setBalance(who common.Address, wei *big.Int) {
	c.rawCall("anvil_setBalance", nil, who, (*hexutil.Big)(wei))
}

// revertName decodes revert data from an RPC error into a custom error name.
func (c *anvilChain) revertName(err error) string {
	var de rpc.DataError
	if !errors.As(err, &de) {
		return "rpc:" + err.Error()
	}
	s, _ := de.ErrorData().(string)
	data := common.FromHex(s)
	if len(data) < 4 {
		return "empty"
	}
	if name, ok := c.errors[[4]byte(data[:4])]; ok {
		return name
	}
	return fmt.Sprintf("0x%x", data[:4])
}

type txOpts struct {
	gasPrice *big.Int
	gas      uint64
}

func (c *anvilChain) send(from common.Address, to *common.Address, data []byte, o txOpts) *types.Receipt {
	c.t.Helper()
	msg := map[string]any{"from": from, "data": hexutil.Bytes(data)}
	if to != nil {
		msg["to"] = *to
	}
	gas := o.gas
	if gas == 0 {
		gas = 15_000_000
	}
	msg["gas"] = hexutil.Uint64(gas)
	price := o.gasPrice
	if price == nil {
		price = new(big.Int)
	}
	msg["gasPrice"] = (*hexutil.Big)(price)
	var hash common.Hash
	if err := c.rpc.CallContext(c.ctx, &hash, "eth_sendTransaction", msg); err != nil {
		c.t.Fatalf("eth_sendTransaction: %v", err)
	}
	// Automine seals the block asynchronously; poll until the receipt exists.
	for start := time.Now(); ; {
		receipt, err := c.eth.TransactionReceipt(c.ctx, hash)
		if err == nil {
			return receipt
		}
		if time.Since(start) > 10*time.Second {
			c.t.Fatalf("receipt %s: %v", hash, err)
		}
		time.Sleep(200 * time.Microsecond)
	}
}

func (c *anvilChain) call(from, to common.Address, data []byte, gasPrice *big.Int) ([]byte, error) {
	msg := map[string]any{"from": from, "to": to, "data": hexutil.Bytes(data), "gas": hexutil.Uint64(30_000_000)}
	if gasPrice != nil {
		msg["gasPrice"] = (*hexutil.Big)(gasPrice)
	}
	var out hexutil.Bytes
	err := c.rpc.CallContext(c.ctx, &out, "eth_call", msg, "latest")
	return out, err
}

func (c *anvilChain) pack(art, method string, args ...any) []byte {
	c.t.Helper()
	data, err := c.arts[art].ABI.Pack(method, args...)
	if err != nil {
		c.t.Fatalf("pack %s.%s: %v", art, method, err)
	}
	return data
}

func (c *anvilChain) deploy(from common.Address, art string, args ...any) common.Address {
	c.t.Helper()
	ctor, err := c.arts[art].ABI.Pack("", args...)
	if err != nil {
		c.t.Fatalf("pack %s constructor: %v", art, err)
	}
	r := c.send(from, nil, append(slices.Clone(c.arts[art].Bytecode), ctor...), txOpts{})
	if r.Status != types.ReceiptStatusSuccessful {
		c.t.Fatalf("deploy %s reverted", art)
	}
	return r.ContractAddress
}

// exec sends a transaction that must succeed.
func (c *anvilChain) exec(from, to common.Address, art, method string, args ...any) *types.Receipt {
	c.t.Helper()
	data := c.pack(art, method, args...)
	r := c.send(from, &to, data, txOpts{})
	if r.Status != types.ReceiptStatusSuccessful {
		_, err := c.call(from, to, data, nil)
		c.t.Fatalf("%s.%s reverted: %v", art, method, c.revertName(err))
	}
	return r
}

// view eth_calls a method and returns its unpacked outputs.
func (c *anvilChain) view(from, to common.Address, art, method string, args ...any) []any {
	c.t.Helper()
	out, err := c.call(from, to, c.pack(art, method, args...), nil)
	if err != nil {
		c.t.Fatalf("%s.%s: %s", art, method, c.revertName(err))
	}
	res, err := c.arts[art].ABI.Unpack(method, out)
	if err != nil {
		c.t.Fatal(err)
	}
	return res
}

// ---------------------------------------------------------------------------------------------
// BaiBai v2 deployment
// ---------------------------------------------------------------------------------------------

type listPairParams struct {
	QuoteStore           common.Address
	RefSqrtX96           *big.Int
	BandPpm              uint32
	OffsetStepPpb        uint32
	Lot                  *big.Int
	AgeStepPips          uint16
	AgeSlopePipsPerBlock uint16
	Oracle               common.Address
	OracleKind           uint8
	OracleMaxAge         uint32
	B20Registry          common.Address
	BaseDecimals         uint8
	QuoteDecimals        uint8
	Pricer               common.Address
}

type anvilPair struct {
	name        string
	vault       common.Address
	owner       common.Address
	base        common.Address
	store       common.Address
	baseDec     uint8
	usdPerToken float64
	sqrtReal    float64 // sqrt(quote atoms per base atom)
	b20         bool
	pool        entity.Pool
	paused      bool
	b20Mode     int // 0 ok, 1 paused, 2 multiplier mismatch
}

type v2Deployment struct {
	c                          *anvilChain
	gov, guardian, feeAdmin    common.Address
	poster, executor, feeRecip common.Address
	usdc                       common.Address
	factory, router, multicall common.Address
	registry                   common.Address
	pairs                      []*anvilPair
	client                     *ethrpc.Client
}

var (
	bigOne256 = new(big.Int).Lsh(big.NewInt(1), 250)
	maxU128   = new(big.Int).Sub(new(big.Int).Lsh(big.NewInt(1), 128), big.NewInt(1))
)

func addr(n uint64) common.Address {
	return common.BigToAddress(new(big.Int).SetUint64(0xba1ba1_0000 + n))
}

func refSqrt(sqrtReal float64) *big.Int {
	f := new(big.Float).SetPrec(200).SetFloat64(sqrtReal)
	f.Mul(f, new(big.Float).SetInt(uQ96.ToBig()))
	r, _ := f.Int(nil)
	return r
}

func deployV2(t testing.TB) *v2Deployment {
	c := startAnvil(t)
	d := &v2Deployment{
		c: c, gov: addr(1), guardian: addr(2), feeAdmin: addr(3), poster: addr(4), executor: addr(5), feeRecip: addr(6),
	}
	d.multicall = c.deploy(d.gov, "Multicall")
	d.client = ethrpc.New(c.url).SetMulticallContract(d.multicall)
	t.Cleanup(func() { d.client.GetETHClient().Close() })

	token := func(name string, dec uint8) common.Address { return c.deploy(d.gov, "MockToken", name, dec) }
	d.usdc = token("USDC", 6)
	weth, nvdac, cngn := token("WETH", 18), token("NVDAc", 18), token("cNGN", 6)
	d.registry = c.deploy(d.gov, "MockB20Registry")
	c.exec(d.gov, d.registry, "MockB20Registry", "set", nvdac, big.NewInt(1e18), false)

	ext := c.deploy(d.gov, "PropVaultExtension")
	defaultPricer := c.deploy(d.gov, "KinkedCurvePricer")
	routerImpl := c.deploy(d.gov, "BaibaiRouterV2", d.usdc)
	nonce, err := c.eth.NonceAt(c.ctx, d.gov, nil)
	if err != nil {
		t.Fatal(err)
	}
	predicted := crypto.CreateAddress(d.gov, nonce+1)
	d.factory = c.deploy(d.gov, "PropVaultFactory", d.gov, d.usdc, predicted, ext, defaultPricer, d.feeRecip, common.Address{},
		uint16(2), uint16(60))
	d.router = c.deploy(d.gov, "ERC1967Proxy", routerImpl,
		c.pack("BaibaiRouterV2", "initialize", d.gov, d.factory))
	if d.router != predicted {
		t.Fatalf("router %s != predicted %s", d.router, predicted)
	}

	createVault := func(owner common.Address, salt string) common.Address {
		var s [32]byte
		copy(s[:], salt)
		out := c.view(owner, d.factory, "PropVaultFactory", "createVault", owner, d.guardian, d.feeAdmin, s)
		c.exec(owner, d.factory, "PropVaultFactory", "createVault", owner, d.guardian, d.feeAdmin, s)
		v := out[0].(common.Address)
		c.exec(d.gov, d.factory, "PropVaultFactory", "setApprovedVault", v, true)
		return v
	}
	ownerA, ownerB := addr(10), addr(11)
	vaultA, vaultB := createVault(ownerA, "majors"), createVault(ownerB, "frontier")

	d.pairs = []*anvilPair{
		{name: "WETH@A", vault: vaultA, owner: ownerA, base: weth, baseDec: 18, usdPerToken: 3000},
		{name: "NVDAc@A", vault: vaultA, owner: ownerA, base: nvdac, baseDec: 18, usdPerToken: 180, b20: true},
		{name: "WETH@B", vault: vaultB, owner: ownerB, base: weth, baseDec: 18, usdPerToken: 3010},
		{name: "cNGN@B", vault: vaultB, owner: ownerB, base: cngn, baseDec: 6, usdPerToken: 0.00066},
		// Listed after the first discovery pass to exercise incremental discovery.
		{name: "cNGN@A", vault: vaultA, owner: ownerA, base: cngn, baseDec: 6, usdPerToken: 0.000655},
	}
	for _, p := range d.pairs {
		p.sqrtReal = math.Sqrt(p.usdPerToken * 1e6 / math.Pow10(int(p.baseDec)))
	}
	for _, v := range []common.Address{vaultA, vaultB} {
		for _, tok := range []common.Address{d.usdc, weth, nvdac, cngn} {
			c.exec(d.gov, tok, "MockToken", "mint", v, new(big.Int).Lsh(big.NewInt(1), 160))
			c.exec(d.gov, tok, "MockToken", "mint", d.executor, bigOne256)
			c.exec(d.executor, tok, "MockToken", "approve", v, abi.MaxUint256)
		}
	}
	c.setBalance(d.executor, new(big.Int).Lsh(big.NewInt(1), 200))
	for _, p := range d.pairs[:4] {
		d.listPair(p)
	}
	return d
}

func (d *v2Deployment) listPair(p *anvilPair) {
	c := d.c
	out := c.view(p.owner, d.factory, "PropVaultFactory", "createQuoteStore", p.vault, p.base, d.poster)
	c.exec(p.owner, d.factory, "PropVaultFactory", "createQuoteStore", p.vault, p.base, d.poster)
	p.store = out[0].(common.Address)
	params := listPairParams{
		QuoteStore: p.store, RefSqrtX96: refSqrt(p.sqrtReal), BandPpm: 100_000, OffsetStepPpb: 625,
		Lot: lotFor(p), AgeStepPips: 50, AgeSlopePipsPerBlock: 10, BaseDecimals: p.baseDec, QuoteDecimals: 6,
	}
	if p.b20 {
		params.B20Registry = d.registry
	}
	c.exec(p.owner, p.vault, "PropVaultExtension", "listPair", p.base, params)
	for _, tok := range []common.Address{p.base, d.usdc} {
		c.exec(p.owner, p.vault, "PropVaultExtension", "configureBucket", tok, maxU128, uint64(0), maxU128)
	}
	c.exec(d.gov, d.router, "BaibaiRouterV2", "registerVault", p.base, p.vault)
}

// lotFor is about $0.01 of base, at least one atom.
func lotFor(p *anvilPair) *big.Int {
	lot := math.Max(1, math.Floor(0.01/p.usdPerToken*math.Pow10(int(p.baseDec))))
	r, _ := big.NewFloat(lot).Int(nil)
	return r
}

// ---------------------------------------------------------------------------------------------
// Words
// ---------------------------------------------------------------------------------------------

func encodeFloat16(v *big.Int) uint16 {
	if v.Sign() <= 0 {
		return 0
	}
	exp := max(v.BitLen()-10, 0)
	m := new(big.Int).Rsh(v, uint(exp)).Uint64()
	if m < 0x200 {
		m = 0x200
	}
	return uint16(exp)<<9 | uint16(m&0x1ff)
}

func bigF(f float64) *big.Int {
	if f < 1 {
		return new(big.Int)
	}
	r, _ := new(big.Float).SetFloat64(f).Int(nil)
	return r
}

func (d *v2Deployment) post(p *anvilPair, w QuoteWord) {
	word := packTestWord(w)
	b := word.Bytes32()
	head := d.c.header()
	data := make([]byte, 32)
	copy(data, b[4:])
	deadline := uint32(head.Number.Uint64() + 1_000)
	data[28], data[29], data[30], data[31] = byte(deadline>>24), byte(deadline>>16), byte(deadline>>8), byte(deadline)
	r := d.c.send(d.poster, &p.store, data, txOpts{})
	if r.Status != types.ReceiptStatusSuccessful {
		d.c.t.Fatalf("post to %s reverted", p.store)
	}
}

// ---------------------------------------------------------------------------------------------
// Snapshots and swaps
// ---------------------------------------------------------------------------------------------

func (d *v2Deployment) snapshot(t testing.TB, p *anvilPair, tipWei uint64) (*PoolSimulator, *types.Header) {
	t.Helper()
	tracker, err := NewPoolTracker(&Config{DexID: DexType, Factory: d.factory.Hex(), Executor: d.executor.Hex(),
		PriorityTipWei: tipWei}, d.client)
	if err != nil {
		t.Fatal(err)
	}
	head := d.c.header()
	updated, err := tracker.GetNewPoolState(d.c.ctx, p.pool, pool.GetNewPoolStateParams{})
	if err != nil {
		t.Fatalf("%s: GetNewPoolState: %v", p.name, err)
	}
	if updated.BlockNumber != head.Number.Uint64() {
		t.Fatalf("tracker block %d != head %d", updated.BlockNumber, head.Number.Uint64())
	}
	p.pool = updated
	sim, err := NewPoolSimulator(pool.FactoryParams{EntityPool: updated})
	if err != nil {
		t.Fatalf("%s: NewPoolSimulator: %v", p.name, err)
	}
	if sim.Extra.BlockTimestamp != head.Time {
		t.Fatalf("snapshot timestamp %d != header %d", sim.Extra.BlockTimestamp, head.Time)
	}
	return sim, head
}

type swapOutcome struct {
	out      *big.Int
	reverted bool
	gasUsed  uint64
	event    []any
}

var swapEventABI abi.Event

// swap executes PropVault.swap from the executor in the next block (timestamp pinned).
func (d *v2Deployment) swap(p *anvilPair, buy bool, amountIn, minOut *big.Int, tipWei uint64, ts uint64) swapOutcome {
	c := d.c
	tokenIn := p.base
	if buy {
		tokenIn = d.usdc
	}
	c.pinNextTimestamp(ts)
	data := c.pack("PropVault", "swap", p.base, tokenIn, amountIn, minOut, d.executor)
	r := c.send(d.executor, &p.vault, data, txOpts{gasPrice: new(big.Int).SetUint64(tipWei), gas: 2_000_000})
	o := swapOutcome{reverted: r.Status != types.ReceiptStatusSuccessful, gasUsed: r.GasUsed}
	if o.reverted {
		return o
	}
	ev := c.arts["PropVault"].ABI.Events["Swap"]
	for _, l := range r.Logs {
		if l.Address == p.vault && len(l.Topics) > 0 && l.Topics[0] == ev.ID {
			vals, err := ev.Inputs.NonIndexed().Unpack(l.Data)
			if err != nil {
				c.t.Fatal(err)
			}
			o.event = vals
			o.out = vals[2].(*big.Int)
		}
	}
	if o.out == nil {
		c.t.Fatal("swap emitted no Swap event")
	}
	return o
}

// chainQuote returns PropVault.quoteAt at an explicit block and tip.
func (d *v2Deployment) chainQuoteAt(p *anvilPair, buy bool, amountIn *big.Int, block, tip uint64) (*big.Int, string) {
	tokenIn := p.base
	if buy {
		tokenIn = d.usdc
	}
	data := d.c.pack("PropVault", "quoteAt", p.base, tokenIn, amountIn, d.executor,
		new(big.Int).SetUint64(block), new(big.Int).SetUint64(tip))
	out, err := d.c.call(d.executor, p.vault, data, nil)
	if err != nil {
		return nil, d.c.revertName(err)
	}
	vals, err := d.c.arts["PropVault"].ABI.Unpack("quoteAt", out)
	if err != nil {
		d.c.t.Fatal(err)
	}
	return vals[0].(*big.Int), ""
}

// chainQuote returns PropVault.quote at latest with the tip given as the call's gas price.
func (d *v2Deployment) chainQuote(p *anvilPair, buy bool, amountIn *big.Int, tip uint64) (*big.Int, string) {
	tokenIn := p.base
	if buy {
		tokenIn = d.usdc
	}
	data := d.c.pack("PropVault", "quote", p.base, tokenIn, amountIn, d.executor)
	out, err := d.c.call(d.executor, p.vault, data, new(big.Int).SetUint64(tip))
	if err != nil {
		return nil, d.c.revertName(err)
	}
	vals, err := d.c.arts["PropVault"].ABI.Unpack("quote", out)
	if err != nil {
		d.c.t.Fatal(err)
	}
	return vals[0].(*big.Int), ""
}

func calcParams(s *PoolSimulator, buy bool, amountIn *big.Int, limit pool.SwapLimit) pool.CalcAmountOutParams {
	i := 0
	if buy {
		i = 1
	}
	return pool.CalcAmountOutParams{
		TokenAmountIn: pool.TokenAmount{Token: s.Info.Tokens[i], Amount: new(big.Int).Set(amountIn)},
		TokenOut:      s.Info.Tokens[1-i], Limit: limit,
	}
}

// revertKinds lists the custom errors each Go error corresponds to.
var revertKinds = map[error][]string{
	ErrPaused:                  {"PairPaused", "SidePaused", "PairNotListed"},
	ErrB20Paused:               {"B20Paused", "B20MultiplierMismatch"},
	ErrNoQuote:                 {"NoQuote"},
	ErrInvalidQuote:            {"InvalidQuote"},
	ErrInvalidFloat:            {"InvalidFloat"},
	ErrRefEpoch:                {"StaleRefEpoch"},
	ErrExpired:                 {"QuoteExpired"},
	ErrFee:                     {"FeeTooHigh"},
	ErrOutOfBand:               {"OutOfBand", "PriceOutOfRange"},
	ErrInsufficientLiquidity:   {"InsufficientLiquidity"},
	ErrZeroOutput:              {"ZeroOutput"},
	ErrOutflowBucket:           {"OutflowBucketExceeded"},
	pool.ErrNotEnoughInventory: {"InsufficientFreeBalance"},
	ErrOverflow:                {"SafeCastOverflowedIntDowncast", "Panic"},
	ErrInvalidAmount:           {"InvalidAmount"},
}

func errKind(err error) error {
	for k := range revertKinds {
		if errors.Is(err, k) {
			return k
		}
	}
	return err
}

type parityStats struct {
	swaps, ok, reverted     int
	quoteChecks             int
	kindAgree, kindDisagree int
	byKind                  map[string]int
	kindMismatches          map[string]int
	gasBuy, gasSell         []uint64
	kinkCross               int
	legs                    int
}

func newStats() *parityStats {
	return &parityStats{byKind: map[string]int{}, kindMismatches: map[string]int{}}
}

func (s *parityStats) noteKind(goErr error, revert string) {
	k := errKind(goErr)
	s.byKind[revert]++
	if slices.Contains(revertKinds[k], revert) {
		s.kindAgree++
		return
	}
	s.kindDisagree++
	s.kindMismatches[fmt.Sprintf("go=%v chain=%s", k, revert)]++
}

func pct(xs []uint64, q float64) uint64 {
	if len(xs) == 0 {
		return 0
	}
	s := slices.Clone(xs)
	slices.Sort(s)
	return s[min(len(s)-1, int(q*float64(len(s))))]
}

// checkQuoteParity compares a Go result with the vault's quoteAt at the same block and tip.
func (d *v2Deployment) checkQuoteParity(t testing.TB, st *parityStats, tag string, p *anvilPair, buy bool,
	amountIn *big.Int, block, tip uint64, goRes *pool.CalcAmountOutResult, goErr error) {
	t.Helper()
	st.quoteChecks++
	chainOut, revert := d.chainQuoteAt(p, buy, amountIn, block, tip)
	switch {
	case goErr == nil && revert != "":
		t.Fatalf("%s %s buy=%v in=%s: Go quoted %s, quoteAt reverted %s", tag, p.name, buy, amountIn,
			goRes.TokenAmountOut.Amount, revert)
	case goErr != nil && revert == "":
		t.Fatalf("%s %s buy=%v in=%s: Go error %v, quoteAt returned %s", tag, p.name, buy, amountIn, goErr, chainOut)
	case goErr == nil && goRes.TokenAmountOut.Amount.Cmp(chainOut) != 0:
		t.Fatalf("%s %s buy=%v in=%s: Go %s != quoteAt %s", tag, p.name, buy, amountIn, goRes.TokenAmountOut.Amount,
			chainOut)
	case goErr != nil:
		st.noteKind(goErr, revert)
	}
}

// ---------------------------------------------------------------------------------------------
// Randomized market configuration
// ---------------------------------------------------------------------------------------------

type marketShape struct {
	kinkAtoms float64 // base atoms per kink
	sizeAtoms float64 // typical trade size in base atoms
	tip       uint64
}

func logUniform(rng *rand.Rand, lo, hi float64) float64 {
	return math.Exp(math.Log(lo) + rng.Float64()*(math.Log(hi)-math.Log(lo)))
}

// configure randomizes every on-chain parameter the quote depends on. With
// sane=true it keeps the market tradeable (used by the sequence battery).
func (d *v2Deployment) configure(t testing.TB, rng *rand.Rand, p *anvilPair, sane bool) marketShape {
	c := d.c
	chance := func(x float64) bool { return !sane && rng.Float64() < x }

	if rng.Float64() < 0.03 {
		// Guardian reference move (<= 5%, >= 60 s apart): bumps the epoch.
		c.rawCall("evm_increaseTime", nil, hexutil.Uint64(61))
		c.mine(1)
		st := c.view(d.executor, p.vault, "PropVault", "getPairState", p.base)[0]
		ref := new(big.Int).Set(abi.ConvertType(st, new(rpcPairState)).(*rpcPairState).Config.RefSqrtX96)
		bps := int64(rng.Intn(901) - 450)
		ref.Mul(ref, big.NewInt(1_000_000+bps*100)).Quo(ref, big.NewInt(1_000_000))
		c.exec(d.guardian, p.vault, "PropVaultExtension", "setRef", p.base, ref)
	}
	band := uint32(rng.Intn(200_001) + 50_000)
	if chance(0.2) {
		band = uint32(rng.Intn(250_000) + 1)
	}
	step := uint32(rng.Intn(15_001))
	ageStep, ageSlope := uint16(rng.Intn(1_001)), uint16(rng.Intn(301))
	// Sequences always reset the collar so a narrow band left by the adversarial phase cannot stop
	// them from reaching both kinks.
	if sane || rng.Float64() < 0.5 {
		c.exec(p.owner, p.vault, "PropVaultExtension", "setPairParams", p.base, band, step, ageStep, ageSlope)
	}
	minCliff := uint16(rng.Intn(8))
	maxAge := minCliff + uint16(rng.Intn(40)) + 1
	if sane {
		maxAge = 200
	}
	c.exec(d.gov, d.factory, "PropVaultFactory", "setPairVenueFloors", p.vault, p.base, minCliff, maxAge)

	// Caller surcharge for the executor: per-base, default, or cleared.
	switch r := rng.Float64(); {
	case r < 0.3:
		c.exec(d.feeAdmin, p.vault, "PropVaultExtension", "clearCallerSurcharge", d.executor, p.base)
		c.exec(d.feeAdmin, p.vault, "PropVaultExtension", "clearCallerSurcharge", d.executor, common.Address{})
	case r < 0.65:
		c.exec(d.feeAdmin, p.vault, "PropVaultExtension", "setCallerSurcharge", d.executor, p.base,
			uint32(rng.Intn(3_000)))
	case r < 0.9:
		c.exec(d.feeAdmin, p.vault, "PropVaultExtension", "clearCallerSurcharge", d.executor, p.base)
		c.exec(d.feeAdmin, p.vault, "PropVaultExtension", "setCallerSurcharge", d.executor, common.Address{},
			uint32(rng.Intn(3_000)))
	default:
		pips := uint32(rng.Intn(100_001))
		if sane {
			pips %= 3_000
		}
		c.exec(d.feeAdmin, p.vault, "PropVaultExtension", "setCallerSurcharge", d.executor, p.base, pips)
	}

	// Protocol fee: 2-step raise or instant lower.
	if rng.Float64() < 0.5 {
		pips := uint16(rng.Intn(1_001))
		c.exec(d.gov, d.factory, "PropVaultFactory", "proposeProtocolFee", p.vault, p.base, pips)
		c.exec(p.owner, p.vault, "PropVaultExtension", "acceptProtocolFee", p.base)
	} else if rng.Float64() < 0.3 {
		c.exec(d.gov, d.factory, "PropVaultFactory", "lowerProtocolFee", p.vault, p.base, uint16(0))
	}

	// Priority fee curve and the tip both the tracker config and the tx use.
	tips := []uint64{0, 1_000_000, 5_000_000, 22_400_000, 100_000_000, 1_000_000_000}
	tip := tips[rng.Intn(len(tips))]
	if rng.Float64() < 0.5 {
		c.exec(d.feeAdmin, p.vault, "PropVaultExtension", "setPriorityFeeConfig", p.base,
			uint16(25+rng.Intn(30)), uint16(rng.Intn(400)), uint16(rng.Intn(4_000)))
	} else if rng.Float64() < 0.5 {
		c.exec(d.feeAdmin, p.vault, "PropVaultExtension", "setPriorityFeeConfig", p.base, uint16(0), uint16(0), uint16(0))
	}

	// Pause and B20 gates.
	if p.paused {
		c.exec(d.guardian, p.vault, "PropVaultExtension", "unpausePair", p.base)
		p.paused = false
	}
	if chance(0.03) {
		c.exec(d.guardian, p.vault, "PropVaultExtension", "pausePair", p.base)
		p.paused = true
	}
	if p.b20 {
		mode := 0
		if chance(0.05) {
			mode = 1 + rng.Intn(2)
		}
		if mode != p.b20Mode {
			mult := big.NewInt(1e18)
			if mode == 2 {
				mult = big.NewInt(2e18)
			}
			c.exec(d.gov, d.registry, "MockB20Registry", "set", p.base, mult, mode == 1)
			p.b20Mode = mode
		}
	}

	shape := marketShape{
		kinkAtoms: logUniform(rng, 100, 50_000) * 1e6 / (p.sqrtReal * p.sqrtReal),
		tip:       tip,
	}
	shape.sizeAtoms = shape.kinkAtoms

	// Outflow buckets: usually ample, sometimes binding, sometimes refilling.
	for _, tok := range []common.Address{p.base, d.usdc} {
		capF := 1e40
		if chance(0.3) {
			notional := shape.kinkAtoms * logUniform(rng, 0.05, 3)
			if tok == d.usdc {
				notional *= p.sqrtReal * p.sqrtReal
			}
			capF = notional
		}
		capB := bigF(capF)
		if capB.Cmp(maxU128) > 0 {
			capB.Set(maxU128)
		}
		avail := new(big.Int).Mul(capB, big.NewInt(int64(rng.Intn(101))))
		avail.Quo(avail, big.NewInt(100))
		if capF == 1e40 {
			avail.Set(capB)
		}
		rate := uint64(0)
		if rng.Float64() < 0.3 {
			rate = rng.Uint64() >> uint(rng.Intn(64))
		}
		c.exec(p.owner, p.vault, "PropVaultExtension", "configureBucket", tok, capB, rate, avail)
	}

	// Inventory: occasionally drain the outgoing balances close to trade size.
	if chance(0.1) {
		for _, tok := range []common.Address{p.base, d.usdc} {
			bal := c.view(d.executor, tok, "MockToken", "balanceOf", p.vault)[0].(*big.Int)
			keepF := shape.kinkAtoms * logUniform(rng, 0.1, 3)
			if tok == d.usdc {
				keepF *= p.sqrtReal * p.sqrtReal
			}
			keepB := bigF(keepF)
			// The vault never lets withdrawals touch reserved protocol fees.
			if tok == d.usdc {
				owed := c.view(d.executor, p.vault, "PropVault", "tokenState", tok)[0]
				keepB.Add(keepB, abi.ConvertType(owed, new(rpcTokenState)).(*rpcTokenState).ProtocolFeesOwed)
			}
			if bal.Cmp(keepB) > 0 {
				c.exec(p.owner, p.vault, "PropVaultExtension", "withdraw", tok, new(big.Int).Sub(bal, keepB), p.owner)
			}
		}
	} else {
		for _, tok := range []common.Address{p.base, d.usdc} {
			bal := c.view(d.executor, tok, "MockToken", "balanceOf", p.vault)[0].(*big.Int)
			if bal.BitLen() < 150 {
				c.exec(d.gov, tok, "MockToken", "mint", p.vault, new(big.Int).Lsh(big.NewInt(1), 160))
			}
		}
	}
	return shape
}

// randomWord builds a word against the pair's current state.
func randomWord(rng *rand.Rand, p *anvilPair, e *Extra, shape marketShape, sane bool) QuoteWord {
	chance := func(x float64) bool { return !sane && rng.Float64() < x }
	impact := logUniform(rng, 1e-4, 5e-2) // price impact at the kink on the inner segment
	if sane {
		impact = logUniform(rng, 1e-4, 4e-3)
	}
	sqrtReal := new(big.Float).Quo(new(big.Float).SetInt(e.RefSqrtX96.ToBig()), new(big.Float).SetInt(uQ96.ToBig()))
	sr, _ := sqrtReal.Float64()
	l1 := 2 * shape.kinkAtoms * sr / impact
	ratio := logUniform(rng, 1, 30)
	if sane {
		ratio = logUniform(rng, 1.5, 6)
	}
	w := QuoteWord{
		L1Float:     encodeFloat16(bigF(l1)),
		L2Float:     encodeFloat16(bigF(l1 / ratio)),
		KinkFloat:   encodeFloat16(bigF(shape.kinkAtoms)),
		AskFeePips:  uint16(rng.Intn(3_000)),
		BidFeePips:  uint16(rng.Intn(3_000)),
		CliffBlocks: uint16(rng.Intn(16)),
		RefEpoch:    e.RefEpoch,
	}
	// Center offset mostly well inside the collar.
	if e.OffsetStepPpb > 0 {
		lim := int(float64(e.BandPpm) * 1_000 * 0.6 / float64(e.OffsetStepPpb))
		if sane {
			lim /= 4
		}
		lim = min(lim, math.MaxInt16)
		w.SqrtOffset = int16(rng.Intn(2*lim+1) - lim)
	}
	if chance(0.03) {
		w.SqrtOffset = int16(rng.Intn(1 << 16))
	}
	// Coordinate: ack so the start sits within about +-1.5 kinks.
	lot := new(big.Float).SetInt(e.Lot.ToBig())
	lotF, _ := lot.Float64()
	q, _ := new(big.Int).QuoRem(e.CumAtoms.ToBig(), e.Lot.ToBig(), new(big.Int))
	startLots := int64((rng.Float64()*3 - 1.5) * shape.kinkAtoms / lotF)
	if sane {
		startLots = int64((rng.Float64()*0.4 - 0.2) * shape.kinkAtoms / lotF)
	}
	if chance(0.04) {
		startLots = int64(rng.Uint64())
	}
	w.AckCumLots = q.Int64() - startLots // q is negative after net selling
	switch {
	case chance(0.02):
		w.L1Float = 0
	case chance(0.02):
		w.L2Float = w.L1Float + 1
	case chance(0.01):
		w.KinkFloat = 119<<9 | uint16(rng.Intn(512))
	case chance(0.02):
		w.L1Float = 0xffff
	case chance(0.02):
		w.KinkFloat = w.L1Float + 2<<9 // kink beyond the inner range bound
	}
	switch {
	case chance(0.04):
		w.RefEpoch++
	case chance(0.04):
		w.Flags = askPausedFlag
	case chance(0.04):
		w.Flags = bidPausedFlag
	case chance(0.01):
		w.Flags = 4
	case chance(0.01):
		w.Reserved = uint32(rng.Intn(1<<16) + 1)
	case chance(0.02):
		w.AskFeePips, w.BidFeePips = uint16(400_000+rng.Intn(100_000)), uint16(400_000+rng.Intn(100_000))
	}
	return w
}

// randomAmount draws a log-uniform size around the kink, with extremes.
func randomAmount(rng *rand.Rand, p *anvilPair, shape marketShape, buy bool, sane bool) *big.Int {
	if !sane {
		switch r := rng.Float64(); {
		case r < 0.01:
			return big.NewInt(int64(rng.Intn(3) + 1))
		case r < 0.015:
			return new(big.Int).Set(maxU128)
		case r < 0.02:
			return new(big.Int).Add(maxU128, big.NewInt(1))
		case r < 0.03:
			return new(big.Int).Rsh(maxU128, uint(rng.Intn(60)))
		}
	}
	base := shape.sizeAtoms * logUniform(rng, 1e-4, 4)
	if buy {
		base *= p.sqrtReal * p.sqrtReal
	}
	a := bigF(base)
	if a.Sign() == 0 {
		a.SetInt64(1)
	}
	return a
}

func envInt(name string, def int) int {
	if v, err := strconv.Atoi(os.Getenv(name)); err == nil && v > 0 {
		return v
	}
	return def
}

// ---------------------------------------------------------------------------------------------
// The test
// ---------------------------------------------------------------------------------------------

func TestAnvilLiveParity(t *testing.T) {
	swaps, sequences := 10_000, 1_000
	if testing.Short() {
		swaps, sequences = 500, 50
	}
	swaps = envInt("BAIBAI_V2_PARITY_SWAPS", swaps)
	sequences = envInt("BAIBAI_V2_PARITY_SEQUENCES", sequences)
	seed := int64(envInt("BAIBAI_V2_PARITY_SEED", int(time.Now().UnixNano()%1_000_000_007)))
	t.Logf("seed %d (BAIBAI_V2_PARITY_SEED to reproduce)", seed)
	rng := rand.New(rand.NewSource(seed))

	d := deployV2(t)
	started := time.Now()
	discoverPools(t, d)
	t.Logf("deployment + discovery: %v", time.Since(started))

	t.Run("SingleSwaps", func(t *testing.T) { runSingleSwaps(t, d, rng, swaps) })
	t.Run("Sequences", func(t *testing.T) { runSequences(t, d, rng, sequences) })
}

func discoverPools(t *testing.T, d *v2Deployment) {
	ctx := d.c.ctx
	updater, err := NewPoolsListUpdater(&Config{
		DexID: DexType, Router: d.router.Hex(),
		Bases: []string{d.pairs[0].base.Hex(), d.pairs[1].base.Hex(), d.pairs[3].base.Hex()},
	}, d.client)
	if err != nil {
		t.Fatal(err)
	}
	pools, meta, err := updater.GetNewPools(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(pools) != 4 {
		t.Fatalf("discovered %d pools, want 4", len(pools))
	}
	byAddr := map[string]entity.Pool{}
	for _, p := range pools {
		byAddr[p.Address] = p
	}
	check := func(p *anvilPair, found map[string]entity.Pool) {
		ep, ok := found[pairAddress(p.vault, p.base)]
		if !ok {
			t.Fatalf("%s not discovered", p.name)
		}
		if !strings.EqualFold(ep.Tokens[0].Address, p.base.Hex()) || !strings.EqualFold(ep.Tokens[1].Address, d.usdc.Hex()) {
			t.Fatalf("%s tokens %s/%s", p.name, ep.Tokens[0].Address, ep.Tokens[1].Address)
		}
		var static StaticExtra
		if err := json.Unmarshal([]byte(ep.StaticExtra), &static); err != nil || !strings.EqualFold(static.Vault, p.vault.Hex()) {
			t.Fatalf("%s static extra %s", p.name, ep.StaticExtra)
		}
		p.pool = ep
	}
	for _, p := range d.pairs[:4] {
		check(p, byAddr)
	}
	if again, _, err := updater.GetNewPools(ctx, meta); err != nil || len(again) != 0 {
		t.Fatalf("rediscovery returned %d pools, err %v", len(again), err)
	}
	d.listPair(d.pairs[4])
	more, _, err := updater.GetNewPools(ctx, meta)
	if err != nil || len(more) != 1 {
		t.Fatalf("incremental discovery returned %d pools, err %v", len(more), err)
	}
	check(d.pairs[4], map[string]entity.Pool{more[0].Address: more[0]})
}

func runSingleSwaps(t *testing.T, d *v2Deployment, rng *rand.Rand, total int) {
	st := newStats()
	started := time.Now()
	quoteAtLatestChecked := 0
	for st.swaps < total {
		p := d.pairs[rng.Intn(len(d.pairs))]
		shape := d.configure(t, rng, p, false)
		sim, _ := d.snapshot(t, p, shape.tip)
		w := randomWord(rng, p, &sim.Extra, shape, false)
		d.post(p, w)
		// Age: fresh, around the cliff, or past maxAge.
		switch r := rng.Float64(); {
		case r < 0.35:
		case r < 0.85:
			d.c.mine(uint64(rng.Intn(16)))
		default:
			d.c.mine(uint64(rng.Intn(50)))
		}
		for range 1 + rng.Intn(6) {
			if st.swaps >= total {
				break
			}
			sim, head := d.snapshot(t, p, shape.tip)
			block := head.Number.Uint64()
			buy := rng.Intn(2) == 0
			amountIn := randomAmount(rng, p, shape, buy, false)

			// 1. Snapshot parity: match the vault's exact block and tip.
			res, err := sim.QuoteAt(calcParams(sim, buy, amountIn, nil), block, shape.tip)
			d.checkQuoteParity(t, st, "QuoteAt(snapshot)", p, buy, amountIn, block, shape.tip, res, err)
			chainOut, revert := d.chainQuote(p, buy, amountIn, shape.tip)
			if (err == nil) != (revert == "") || (err == nil && res.TokenAmountOut.Amount.Cmp(chainOut) != 0) {
				// quote() runs in the pending block's context; it must match Go at block+1.
				res2, err2 := sim.QuoteAt(calcParams(sim, buy, amountIn, nil), block+1, shape.tip)
				if (err2 == nil) != (revert == "") || (err2 == nil && res2.TokenAmountOut.Amount.Cmp(chainOut) != 0) {
					t.Fatalf("%s buy=%v in=%s: quote() %v/%s vs Go %v/%v (block+1 %v/%v)", p.name, buy, amountIn,
						chainOut, revert, res, err, res2, err2)
				}
			} else {
				quoteAtLatestChecked++
			}

			// 2. Execution parity: QuoteAt for the swap's block vs PropVault.swap.
			goRes, goErr := sim.QuoteAt(calcParams(sim, buy, amountIn, nil), block+1, shape.tip)
			d.checkQuoteParity(t, st, "QuoteAt(next)", p, buy, amountIn, block+1, shape.tip, goRes, goErr)
			minOut := new(big.Int)
			if goErr == nil {
				minOut = goRes.TokenAmountOut.Amount
			}
			o := d.swap(p, buy, amountIn, minOut, shape.tip, head.Time)
			st.swaps++
			switch {
			case goErr == nil && o.reverted:
				t.Fatalf("swap %d %s buy=%v in=%s: Go quoted %s but swap reverted (over-quote or gate mismatch)",
					st.swaps, p.name, buy, amountIn, minOut)
			case goErr != nil && !o.reverted:
				t.Fatalf("swap %d %s buy=%v in=%s: Go error %v but swap filled %s", st.swaps, p.name, buy, amountIn,
					goErr, o.out)
			case goErr == nil && o.out.Cmp(goRes.TokenAmountOut.Amount) != 0:
				t.Fatalf("swap %d %s buy=%v in=%s: swap out %s != Go %s", st.swaps, p.name, buy, amountIn, o.out,
					goRes.TokenAmountOut.Amount)
			case goErr == nil:
				st.ok++
				checkSwapEvent(t, o, goRes, buy, amountIn)
				if buy {
					st.gasBuy = append(st.gasBuy, o.gasUsed)
				} else {
					st.gasSell = append(st.gasSell, o.gasUsed)
				}
			default:
				st.reverted++
			}
			if st.swaps%2_000 == 0 {
				t.Logf("%d/%d swaps (%d filled, %d reverted) in %v", st.swaps, total, st.ok, st.reverted,
					time.Since(started).Round(time.Second))
			}
		}
	}
	t.Logf("single swaps: %d/%d exact (%d filled, %d reverted together with Go), %d quote checks, "+
		"quote()@latest matched Go@snapshot %d times; revert kinds agree %d, differ %d %v; kinds %v; %v",
		st.swaps, total, st.ok, st.reverted, st.quoteChecks, quoteAtLatestChecked, st.kindAgree, st.kindDisagree,
		st.kindMismatches, st.byKind, time.Since(started).Round(time.Second))
	logGas(t, "single", st)
	if st.kindDisagree != 0 {
		t.Errorf("revert kind mismatches: %v", st.kindMismatches)
	}
	if st.ok < total/3 {
		t.Errorf("only %d of %d swaps filled; the generator is too hostile", st.ok, total)
	}
}

// checkSwapEvent cross-checks the Swap event's fee fields with the Go result.
func checkSwapEvent(t testing.TB, o swapOutcome, res *pool.CalcAmountOutResult, buy bool, amountIn *big.Int) {
	t.Helper()
	info := res.SwapInfo.(swapInfo)
	baseIn, in, fee, protoFee, cum := o.event[0].(bool), o.event[1].(*big.Int), o.event[3].(*big.Int),
		o.event[4].(*big.Int), o.event[5].(*big.Int)
	if baseIn == buy || in.Cmp(amountIn) != 0 || fee.Cmp(res.Fee.Amount) != 0 || protoFee.Cmp(info.protoFee.ToBig()) != 0 ||
		cum.Cmp(info.cumAtoms.ToBig()) != 0 {
		t.Fatalf("Swap event (baseIn=%v in=%s fee=%s proto=%s cum=%s) != Go (fee=%s proto=%s cum=%s)", baseIn, in, fee,
			protoFee, cum, res.Fee.Amount, info.protoFee.Dec(), info.cumAtoms.Dec())
	}
}

func logGas(t testing.TB, label string, st *parityStats) {
	// Receipt gas includes the 21k intrinsic cost and calldata (164 bytes).
	t.Logf("%s gas (receipt): buy n=%d p50=%d p95=%d max=%d | sell n=%d p50=%d p95=%d max=%d", label,
		len(st.gasBuy), pct(st.gasBuy, .5), pct(st.gasBuy, .95), pct(st.gasBuy, 1),
		len(st.gasSell), pct(st.gasSell, .5), pct(st.gasSell, .95), pct(st.gasSell, 1))
}

// runSequences replays 3-6 consecutive swaps per snapshot. The Go side only
// learns about earlier legs through UpdateBalance and a shared SwapLimit, so
// every leg checks cumAtoms, bucket and free-balance bookkeeping as well as
// the curve. Half the sequences interleave two pairs of one vault, which share
// its quote inventory and bucket.
func runSequences(t *testing.T, d *v2Deployment, rng *rand.Rand, total int) {
	st := newStats()
	started := time.Now()
	byVault := map[common.Address][]*anvilPair{}
	for _, p := range d.pairs {
		byVault[p.vault] = append(byVault[p.vault], p)
	}
	exact := 0
	for seq := 0; seq < total; seq++ {
		p := d.pairs[rng.Intn(len(d.pairs))]
		group := []*anvilPair{p}
		if rng.Intn(2) == 0 {
			for _, o := range byVault[p.vault] {
				if o != p {
					group = append(group, o)
					break
				}
			}
		}
		shapes := map[*anvilPair]marketShape{}
		tip := uint64(0)
		for i, gp := range group {
			shape := d.configure(t, rng, gp, true)
			if i == 0 {
				tip = shape.tip
			}
			shape.tip = tip
			shapes[gp] = shape
			sim, _ := d.snapshot(t, gp, tip)
			d.post(gp, randomWord(rng, gp, &sim.Extra, shape, true))
		}
		d.c.mine(uint64(rng.Intn(4)))

		sims := map[*anvilPair]*PoolSimulator{}
		var head *types.Header
		for _, gp := range group {
			sims[gp], head = d.snapshot(t, gp, tip)
		}
		var limit pool.SwapLimit = swaplimit.NewInventory(DexType, sims[p].CalculateLimit())
		if rng.Intn(4) == 0 {
			limit = nil // standalone UpdateBalance path
			if len(group) > 1 {
				group = group[:1]
			}
		}
		block := head.Number.Uint64()
		crossedHi, crossedLo := map[*anvilPair]bool{}, map[*anvilPair]bool{}
		legs := 3 + rng.Intn(4)
		if len(group) > 1 {
			legs = 4 + rng.Intn(3) // two kink-crossing legs per pair, then free legs
		}
		seqOK := true
		for leg := 0; leg < legs; leg++ {
			gp := group[leg%len(group)]
			if leg >= 2*len(group) && len(group) > 1 {
				gp = group[rng.Intn(len(group))]
			}
			sim, shape := sims[gp], shapes[gp]
			word := UnpackWord(&sim.Extra.Word)
			kinkU, _ := DecodeFloat16(word.KinkFloat)
			kink := kinkU.ToBig()
			posI := NetAtomsFromAck(&sim.Extra.CumAtoms, word.AckCumLots, &sim.Extra.Lot)
			pos := posI.ToBig()
			// Drive the coordinate across both kinks: buy up through +K, then sell down through -K.
			var buy bool
			var target *big.Int
			switch {
			case !crossedHi[gp]:
				buy, target = true, new(big.Int).Add(kink, new(big.Int).Quo(kink, big.NewInt(int64(2+rng.Intn(4)))))
			case !crossedLo[gp]:
				buy, target = false, new(big.Int).Neg(new(big.Int).Add(kink, new(big.Int).Quo(kink, big.NewInt(int64(2+rng.Intn(4))))))
			default:
				buy = rng.Intn(2) == 0
				target = new(big.Int).Set(pos)
				delta := bigF(shape.kinkAtoms * logUniform(rng, 0.05, 1.5))
				if buy {
					target.Add(target, delta)
				} else {
					target.Sub(target, delta)
				}
			}
			moveAtoms := new(big.Int).Sub(target, pos)
			moveAtoms.Abs(moveAtoms)
			moveF, _ := new(big.Float).SetInt(moveAtoms).Float64()
			moveF = math.Max(moveF, shape.kinkAtoms*0.05)
			amountIn := bigF(moveF)
			if buy {
				amountIn = bigF(moveF * gp.sqrtReal * gp.sqrtReal * 1.02)
			}
			if amountIn.Sign() == 0 {
				amountIn.SetInt64(1)
			}

			legBlock := block + 1 + uint64(leg) // every leg mines exactly one block
			if buy && target.Cmp(pos) > 0 {
				// Quote input pays fees and curve impact, so size a crossing buy from the simulator's
				// own dry run (QuoteAt does not mutate) until it reaches the target.
				for range 8 {
					r, err := sim.QuoteAt(calcParams(sim, buy, amountIn, limit), legBlock, tip)
					if err != nil {
						break
					}
					si := r.SwapInfo.(swapInfo)
					endI := NetAtomsFromAck(&si.cumAtoms, word.AckCumLots, &sim.Extra.Lot)
					end := endI.ToBig()
					if end.Cmp(target) >= 0 {
						break
					}
					got, _ := new(big.Float).SetInt(new(big.Int).Sub(end, pos)).Float64()
					need, _ := new(big.Float).SetInt(new(big.Int).Sub(target, pos)).Float64()
					f, _ := new(big.Float).SetInt(amountIn).Float64()
					amountIn = bigF(f * math.Min(need/math.Max(got, 1), 4) * 1.01)
				}
			}
			goRes, goErr := sim.QuoteAt(calcParams(sim, buy, amountIn, limit), legBlock, tip)
			minOut := new(big.Int)
			if goErr == nil {
				minOut = goRes.TokenAmountOut.Amount
			}
			o := d.swap(gp, buy, amountIn, minOut, tip, head.Time)
			st.legs++
			switch {
			case goErr == nil && o.reverted:
				t.Fatalf("seq %d leg %d %s buy=%v in=%s: Go quoted %s but swap reverted", seq, leg, gp.name, buy,
					amountIn, minOut)
			case goErr != nil && !o.reverted:
				t.Fatalf("seq %d leg %d %s buy=%v in=%s: Go error %v but swap filled %s", seq, leg, gp.name, buy,
					amountIn, goErr, o.out)
			case goErr == nil && o.out.Cmp(goRes.TokenAmountOut.Amount) != 0:
				t.Fatalf("seq %d leg %d %s buy=%v in=%s: swap out %s != Go %s", seq, leg, gp.name, buy, amountIn, o.out,
					goRes.TokenAmountOut.Amount)
			case goErr == nil:
				checkSwapEvent(t, o, goRes, buy, amountIn)
				params := calcParams(sim, buy, amountIn, limit)
				sim.UpdateBalance(pool.UpdateBalanceParams{
					TokenAmountIn: params.TokenAmountIn, TokenAmountOut: *goRes.TokenAmountOut, Fee: *goRes.Fee,
					SwapInfo: goRes.SwapInfo, SwapLimit: limit,
				})
				si := goRes.SwapInfo.(swapInfo)
				if !sim.Extra.CumAtoms.Eq(&si.cumAtoms) {
					t.Fatalf("seq %d leg %d: UpdateBalance did not apply", seq, leg)
				}
				st.ok++
				if buy {
					st.gasBuy = append(st.gasBuy, o.gasUsed)
				} else {
					st.gasSell = append(st.gasSell, o.gasUsed)
				}
				endI := NetAtomsFromAck(&sim.Extra.CumAtoms, word.AckCumLots, &sim.Extra.Lot)
				end := endI.ToBig()
				if end.Cmp(kink) > 0 {
					crossedHi[gp] = true
				}
				if end.Cmp(new(big.Int).Neg(kink)) < 0 {
					crossedLo[gp] = true
				}
			default:
				st.reverted++
				st.byKind[errKind(goErr).Error()]++
				seqOK = false
			}
		}
		// The simulator's view after the sequence must equal a fresh snapshot.
		for _, gp := range group {
			fresh, _ := d.snapshot(t, gp, tip)
			got := sims[gp].Extra
			if !fresh.Extra.CumAtoms.Eq(&got.CumAtoms) || !fresh.Extra.FreeBaseBalance.Eq(&got.FreeBaseBalance) ||
				!fresh.Extra.BaseBucketAvail.Eq(&got.BaseBucketAvail) {
				t.Fatalf("seq %d %s: post-sequence base state diverged: cum %s/%s free %s/%s bucket %s/%s", seq, gp.name,
					got.CumAtoms.Dec(), fresh.Extra.CumAtoms.Dec(), got.FreeBaseBalance.Dec(), fresh.Extra.FreeBaseBalance.Dec(),
					got.BaseBucketAvail.Dec(), fresh.Extra.BaseBucketAvail.Dec())
			}
			free, owed, bucket := got.FreeQuoteBalance, got.ProtocolFeesOwed, got.QuoteBucketAvail
			if limit != nil {
				inv := sims[gp].quoteInventory(limit)
				free, owed, bucket = inv.free, inv.owed, inv.bucket
			}
			if !fresh.Extra.FreeQuoteBalance.Eq(&free) || !fresh.Extra.ProtocolFeesOwed.Eq(&owed) ||
				!fresh.Extra.QuoteBucketAvail.Eq(&bucket) {
				t.Fatalf("seq %d %s: post-sequence quote state diverged: free %s/%s owed %s/%s bucket %s/%s", seq,
					gp.name, free.Dec(), fresh.Extra.FreeQuoteBalance.Dec(), owed.Dec(), fresh.Extra.ProtocolFeesOwed.Dec(), bucket.Dec(),
					fresh.Extra.QuoteBucketAvail.Dec())
			}
		}
		allCrossed := true
		for _, gp := range group {
			allCrossed = allCrossed && crossedHi[gp] && crossedLo[gp]
		}
		if allCrossed {
			st.kinkCross++
		}
		if seqOK {
			exact++
		}
		if (seq+1)%250 == 0 {
			t.Logf("%d/%d sequences in %v", seq+1, total, time.Since(started).Round(time.Second))
		}
	}
	t.Logf("sequences: %d/%d exact on every leg (%d legs: %d filled, %d reverted together with Go %v; %d sequences "+
		"with every leg filled), %d crossed both kinks on every pair, %v", total, total, st.legs, st.ok, st.reverted,
		st.byKind, exact, st.kinkCross, time.Since(started).Round(time.Second))
	logGas(t, "sequence", st)
	if st.kinkCross != total || exact != total {
		t.Errorf("%d of %d sequences crossed both kinks on every pair, %d filled every leg", st.kinkCross, total,
			exact)
	}
}
