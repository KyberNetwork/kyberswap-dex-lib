package efficientprop

import (
	"context"
	"errors"
	"fmt"
	"math/big"
	"sync"
	"time"

	"github.com/KyberNetwork/ethrpc"
	"github.com/KyberNetwork/logger"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/ethereum/go-ethereum/crypto"
)

const (
	// feeDoorCeilingPPM is PropAMMFeeDoor.FEE_CEILING_PPM (50,000 = 5%): fixed in the door bytecode,
	// verified against MAX_EXTRA_FEE_PPM() when validating an opened fee door.
	feeDoorCeilingPPM uint64 = 50_000
)

var (
	ErrFeeDoorFrontMismatch = errors.New("efficient-prop: fee door factory serves another front")
	ErrFeeDoorCodehash      = errors.New("efficient-prop: fee door factory does not answer its door code hash")
	ErrFeeDoorNoCode        = errors.New("efficient-prop: fee door address has no code")
	ErrFeeDoorMismatch      = errors.New("efficient-prop: fee door immutables do not match listing")
)

// feeDoorABI is the minimal ABI of IPropAMMFeeDoor (selector 0x9e51844f for swapWithExtraFees,
// topic 0xed665031e4fcde2b3bd64646c0471a50a67d44827d133fff5bff723a473cd504 for ExtraFeeTaken).
var feeDoorABI = mustABI([]byte(`[
	{"type":"function","name":"FRONT","stateMutability":"view","inputs":[],"outputs":[{"name":"","type":"address"}]},
	{"type":"function","name":"LISTING","stateMutability":"view","inputs":[],"outputs":[{"name":"","type":"uint24"}]},
	{"type":"function","name":"TOKEN0","stateMutability":"view","inputs":[],"outputs":[{"name":"","type":"address"}]},
	{"type":"function","name":"TOKEN1","stateMutability":"view","inputs":[],"outputs":[{"name":"","type":"address"}]},
	{"type":"function","name":"CLAIMANT","stateMutability":"view","inputs":[],"outputs":[{"name":"","type":"address"}]},
	{"type":"function","name":"MAX_EXTRA_FEE_PPM","stateMutability":"view","inputs":[],"outputs":[{"name":"","type":"uint256"}]},
	{"type":"function","name":"payPool","stateMutability":"view","inputs":[],"outputs":[{"name":"","type":"address"}]},
	{"type":"function","name":"quoteGrossOut","stateMutability":"view","inputs":[{"name":"tokenIn","type":"address"},{"name":"tokenOut","type":"address"},{"name":"amountIn","type":"uint256"}],"outputs":[{"name":"grossOut","type":"uint256"}]},
	{"type":"function","name":"feeOf","stateMutability":"pure","inputs":[{"name":"grossOut","type":"uint256"},{"name":"extraFeePpm","type":"uint256"}],"outputs":[{"name":"fee","type":"uint256"},{"name":"appliedFeePpm","type":"uint256"}]},
	{"type":"function","name":"swapWithExtraFees","stateMutability":"payable","inputs":[{"name":"tokenIn","type":"address"},{"name":"tokenOut","type":"address"},{"name":"amountIn","type":"uint256"},{"name":"minAmountOut","type":"uint256"},{"name":"expiry","type":"uint256"},{"name":"extraFeePpm","type":"uint256"}],"outputs":[{"name":"amountOut","type":"uint256"}]},
	{"type":"event","name":"ExtraFeeTaken","anonymous":false,"inputs":[{"name":"caller","type":"address","indexed":true},{"name":"feeToken","type":"address","indexed":true},{"name":"feeBase","type":"uint256","indexed":false},{"name":"fee","type":"uint256","indexed":false},{"name":"extraFeePpm","type":"uint256","indexed":false}]}
]`))

// resolveFeeDoorGas is the single source of truth for fee-door extra gas: an explicit positive override
// (Front.FeeDoorGas / Extra.FeeDoorGas) takes precedence, otherwise the measured class constant gasFeeDoor
// (constant.go, 0 until measured on the deployed build). Negative values or two zeros fail closed (ok=false).
func resolveFeeDoorGas(configured int64) (int64, bool) {
	if configured < 0 {
		return 0, false
	}
	if configured > 0 {
		return configured, true
	}
	return gasFeeDoor, gasFeeDoor > 0
}

// validateFeeDoorConfig validates Front.FeeDoorFactory and Front.FeeDoorGas.
// A configured FeeDoorFactory requires a resolved positive gas figure (either gasFeeDoor or Front.FeeDoorGas) so door
// routes never under-report gas.
func validateFeeDoorConfig(i int, f *Front) error {
	if f.FeeDoorFactory != "" {
		if !common.IsHexAddress(f.FeeDoorFactory) || common.HexToAddress(f.FeeDoorFactory) == (common.Address{}) {
			return fmt.Errorf("%w: fronts[%d].feeDoorFactory=%q", ErrInvalidConfig, i, f.FeeDoorFactory)
		}
		if _, ok := resolveFeeDoorGas(f.FeeDoorGas); !ok {
			return fmt.Errorf("%w: fronts[%d].feeDoorGas=%d must be positive while gasFeeDoor is unmeasured",
				ErrInvalidConfig, i, f.FeeDoorGas)
		}
		if f.FeeDoorGas > maxCreditGas {
			return fmt.Errorf("%w: fronts[%d].feeDoorGas=%d, want at most %d", ErrInvalidConfig, i, f.FeeDoorGas,
				maxCreditGas)
		}
		addr := common.HexToAddress(f.FeeDoorFactory)
		f.FeeDoorFactory = hexutil.Encode(addr[:])
	} else if f.FeeDoorGas != 0 {
		return fmt.Errorf("%w: fronts[%d].feeDoorGas=%d requires feeDoorFactory", ErrInvalidConfig, i, f.FeeDoorGas)
	}
	return nil
}

// feeDoorCreate2 computes PropAMMFeeDoors.doorOf(listing) locally: CREATE2(factory, bytes32(listing), codehash).
func feeDoorCreate2(factory common.Address, codehash common.Hash, listing uint32) common.Address {
	return crypto.CreateAddress2(factory, common.BigToHash(big.NewInt(int64(listing))), codehash.Bytes())
}

// isContractCode mirrors PropAMMFeeDoor._isContract: non-empty bytecode and not an EIP-7702
// 23-byte delegation (0xef0100...).
func isContractCode(code []byte) bool {
	if len(code) == 0 {
		return false
	}
	return len(code) != 23 || code[0] != 0xef || code[1] != 0x01 || code[2] != 0x00
}

func blockTagOf(block *big.Int) string {
	if block == nil {
		return "latest"
	}
	return hexutil.EncodeBig(block)
}

// readFeeFactory verifies that f.FeeDoorFactory serves f.Address and answers a non-zero DOOR_CODEHASH.
func readFeeFactory(ctx context.Context, client *ethrpc.Client, f Front, block *big.Int) (common.Hash, error) {
	front := common.HexToAddress(f.Address)
	var factoryFront common.Address
	var codehash common.Hash
	req := client.NewRequest().SetContext(ctx)
	if block != nil {
		req.SetBlockNumber(block)
	}
	req.AddCall(&ethrpc.Call{ABI: factoryABI, Target: f.FeeDoorFactory, Method: "FRONT"}, []any{&factoryFront}).
		AddCall(&ethrpc.Call{ABI: factoryABI, Target: f.FeeDoorFactory, Method: "DOOR_CODEHASH"}, []any{&codehash})
	resp, err := req.TryAggregate()
	if err != nil {
		return common.Hash{}, err
	}
	if len(resp.Result) < 1 || !resp.Result[0] || factoryFront != front {
		return common.Hash{}, fmt.Errorf("%w: fee door factory %s answers front %s",
			ErrFeeDoorFrontMismatch, f.FeeDoorFactory, hexutil.Encode(factoryFront[:]))
	}
	if len(resp.Result) < 2 || !resp.Result[1] || codehash == (common.Hash{}) {
		return common.Hash{}, fmt.Errorf("%w: fee door factory %s answers no door codehash",
			ErrFeeDoorCodehash, f.FeeDoorFactory)
	}
	return codehash, nil
}

type feeDoorImmutables struct {
	front, token0, token1, claimant common.Address
	listing, maxFeePpm              *big.Int
}

func (g feeDoorImmutables) matches(front common.Address, id uint32, token0, token1 common.Address) bool {
	return g.front == front &&
		g.listing != nil && g.listing.IsUint64() && g.listing.Uint64() == uint64(id) &&
		g.token0 == token0 && g.token1 == token1 &&
		g.token0 != (common.Address{}) && g.token1 != (common.Address{}) && g.token0 != g.token1 &&
		g.claimant != (common.Address{}) && g.claimant != front &&
		g.maxFeePpm != nil && g.maxFeePpm.IsUint64() && g.maxFeePpm.Uint64() == feeDoorCeilingPPM
}

// verifyFeeDoor checks that a locally derived CREATE2 fee door holds contract code at block
// (ErrFeeDoorNoCode if not) and that its immutables match the listing (ErrFeeDoorMismatch if not).
// Never calls factory.doorOf: the address is derived locally from CREATE2.
func verifyFeeDoor(
	ctx context.Context,
	client *ethrpc.Client,
	front common.Address,
	door common.Address,
	id uint32,
	token0, token1 common.Address,
	block *big.Int,
) error {
	doorHex := hexutil.Encode(door[:])

	var code hexutil.Bytes
	if err := client.GetETHClient().Client().CallContext(ctx, &code, "eth_getCode", door, blockTagOf(block)); err != nil {
		return err
	}
	if !isContractCode(code) {
		return fmt.Errorf("%w: listing %d fee door %s", ErrFeeDoorNoCode, id, doorHex)
	}

	var imm feeDoorImmutables
	immReq := client.NewRequest().SetContext(ctx)
	if block != nil {
		immReq.SetBlockNumber(block)
	}
	immReq.AddCall(&ethrpc.Call{ABI: feeDoorABI, Target: doorHex, Method: "FRONT"}, []any{&imm.front}).
		AddCall(&ethrpc.Call{ABI: feeDoorABI, Target: doorHex, Method: "LISTING"}, []any{&imm.listing}).
		AddCall(&ethrpc.Call{ABI: feeDoorABI, Target: doorHex, Method: "TOKEN0"}, []any{&imm.token0}).
		AddCall(&ethrpc.Call{ABI: feeDoorABI, Target: doorHex, Method: "TOKEN1"}, []any{&imm.token1}).
		AddCall(&ethrpc.Call{ABI: feeDoorABI, Target: doorHex, Method: "CLAIMANT"}, []any{&imm.claimant}).
		AddCall(&ethrpc.Call{ABI: feeDoorABI, Target: doorHex, Method: "MAX_EXTRA_FEE_PPM"}, []any{&imm.maxFeePpm})
	immResp, err := immReq.TryAggregate()
	if err != nil {
		return err
	}
	if len(immResp.Result) != 6 ||
		!immResp.Result[0] || !immResp.Result[1] || !immResp.Result[2] ||
		!immResp.Result[3] || !immResp.Result[4] || !immResp.Result[5] ||
		!imm.matches(front, id, token0, token1) {
		return fmt.Errorf("%w: listing %d fee door %s", ErrFeeDoorMismatch, id, doorHex)
	}
	return nil
}

// feeDoorCache caches validated fee-door factory codehashes and verified per-listing fee doors for
// PoolTracker, and keeps negative results (no code, refused immutables, or RPC errors) for backoff
// (same duration as code_hashes.go). A door read never fails a refresh: any failure logs once and
// routes the listing to the front until the backoff elapses.
type feeDoorCache struct {
	client     *ethrpc.Client
	now        func() time.Time
	mu         sync.Mutex
	hashes     map[feeFactoryKey]common.Hash
	hashFailed map[feeFactoryKey]feeDoorFailure
	doors      map[feeListingKey]common.Address
	doorFailed map[feeListingKey]feeDoorFailure
}

type feeFactoryKey struct {
	front, factory common.Address
}

type feeListingKey struct {
	front, factory common.Address
	listing        uint32
}

type feeDoorFailure struct {
	err   error
	until time.Time
}

func newFeeDoorCache(client *ethrpc.Client) *feeDoorCache {
	return &feeDoorCache{
		client:     client,
		now:        time.Now,
		hashes:     map[feeFactoryKey]common.Hash{},
		hashFailed: map[feeFactoryKey]feeDoorFailure{},
		doors:      map[feeListingKey]common.Address{},
		doorFailed: map[feeListingKey]feeDoorFailure{},
	}
}

// resolve returns listing's verified fee door address, or the zero address (routing directly to
// the front) when FeeDoorFactory is empty, the door is not opened/verified, or any read fails.
func (c *feeDoorCache) resolve(
	ctx context.Context,
	f Front,
	listing uint32,
	token0, token1 common.Address,
	block *big.Int,
) common.Address {
	if f.FeeDoorFactory == "" {
		return common.Address{}
	}
	front := common.HexToAddress(f.Address)
	factory := common.HexToAddress(f.FeeDoorFactory)
	fk := feeFactoryKey{front: front, factory: factory}
	lk := feeListingKey{front: front, factory: factory, listing: listing}

	c.mu.Lock()
	if door, ok := c.doors[lk]; ok {
		c.mu.Unlock()
		return door
	}
	now := c.now()
	if fail, ok := c.doorFailed[lk]; ok && now.Before(fail.until) {
		c.mu.Unlock()
		return common.Address{}
	}
	codehash, hasHash := c.hashes[fk]
	if !hasHash {
		if hf, ok := c.hashFailed[fk]; ok && now.Before(hf.until) {
			c.mu.Unlock()
			return common.Address{}
		}
	}
	c.mu.Unlock()

	if !hasHash {
		var err error
		codehash, err = readFeeFactory(ctx, c.client, f, block)
		if err != nil {
			if !errors.Is(err, context.Canceled) && !errors.Is(err, context.DeadlineExceeded) {
				c.mu.Lock()
				prev := c.hashFailed[fk]
				c.hashFailed[fk] = feeDoorFailure{err: err, until: c.now().Add(backoff)}
				c.mu.Unlock()
				if prev.err == nil || prev.err.Error() != err.Error() {
					logger.WithFields(logger.Fields{"front": f.Address, "feeDoorFactory": f.FeeDoorFactory}).
						Warnf("efficient-prop: fee door factory read failed, routing to front: %v", err)
				}
			}
			return common.Address{}
		}
		c.mu.Lock()
		delete(c.hashFailed, fk)
		c.hashes[fk] = codehash
		c.mu.Unlock()
	}

	door := feeDoorCreate2(factory, codehash, listing)
	if err := verifyFeeDoor(ctx, c.client, front, door, listing, token0, token1, block); err != nil {
		if !errors.Is(err, context.Canceled) && !errors.Is(err, context.DeadlineExceeded) {
			c.mu.Lock()
			prev := c.doorFailed[lk]
			c.doorFailed[lk] = feeDoorFailure{err: err, until: c.now().Add(backoff)}
			c.mu.Unlock()
			if prev.err == nil || prev.err.Error() != err.Error() {
				logger.WithFields(logger.Fields{"front": f.Address, "listing": listing}).
					Warnf("efficient-prop: fee door unavailable, routing to front: %v", err)
			}
		}
		return common.Address{}
	}

	c.mu.Lock()
	delete(c.doorFailed, lk)
	c.doors[lk] = door
	c.mu.Unlock()
	return door
}
