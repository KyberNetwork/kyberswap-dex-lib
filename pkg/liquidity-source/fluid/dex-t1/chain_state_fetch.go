package dexT1

import (
	"context"
	"encoding/binary"
	"fmt"
	"math/big"
	"strings"
	"sync"

	"github.com/KyberNetwork/ethrpc"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/ethereum/go-ethereum/rpc"
	"github.com/pkg/errors"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/abi"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/valueobject"
)

// operateSig is the operate(address,int256,int256,address,address,bytes) selector whose userModule
// implementation carries the STORAGE_UPDATE_THRESHOLD immutable (20 on ethereum, 10 on the other
// new-module chains). The old module (bsc) has no such immutable: the probe reverts.
var operateSig = [4]byte{0xad, 0x96, 0x7e, 0x15}

// moduleInfo is the detected Liquidity module variant for one (client, Liquidity) deployment.
type moduleInfo struct {
	threshold uint64 // STORAGE_UPDATE_THRESHOLD immutable; 0 for the old module (config word holds it)
	oldModule bool
}

// moduleCache holds one detection per (ethrpc client, Liquidity address): the same Liquidity address
// is deployed on every chain with different module variants / immutables, each chain has its own
// client, so the cache lives in process memory keyed by both.
var moduleCache sync.Map

type moduleCacheKey struct {
	client    *ethrpc.Client
	liquidity string
}

// DetectModule identifies the Liquidity module variant by probing the operate userModule
// implementation's STORAGE_UPDATE_THRESHOLD immutable, once per process per (client, Liquidity).
// A valid value means the new (post-2026) module and is returned as the threshold; a revert means the
// old module (bsc), which keeps the threshold in the config word instead (oldModule=true, threshold 0).
// The config word's decimals bits cannot distinguish the two (they mean different things per variant),
// so the implementation is the source of truth. A non-revert RPC error fails closed so the refresh
// retries rather than caching a wrong variant. blockNumber pins both reads; nil reads at latest (the
// values are deployment immutables, identical at every block).
func DetectModule(ctx context.Context, client *ethrpc.Client, liquidity string, blockNumber *big.Int) (threshold uint64, oldModule bool, err error) {
	key := moduleCacheKey{client, strings.ToLower(liquidity)}
	if v, ok := moduleCache.Load(key); ok {
		mi := v.(moduleInfo)
		return mi.threshold, mi.oldModule, nil
	}
	var impl common.Address
	if _, err := client.R().SetContext(ctx).SetBlockNumber(blockNumber).AddCall(&ethrpc.Call{
		ABI:    LiquidityModuleABI,
		Target: liquidity,
		Method: "getSigsImplementation",
		Params: []any{operateSig},
	}, []any{&impl}).Call(); err != nil {
		return 0, false, fmt.Errorf("%w: %w", errPinnedRead, err)
	}
	var thr *big.Int
	if _, err := client.R().SetContext(ctx).SetBlockNumber(blockNumber).AddCall(&ethrpc.Call{
		ABI:    LiquidityModuleABI,
		Target: hexutil.Encode(impl[:]),
		Method: "STORAGE_UPDATE_THRESHOLD",
	}, []any{&thr}).Call(); err != nil {
		if isExecutionReverted(err) {
			mi := moduleInfo{oldModule: true}
			moduleCache.Store(key, mi)
			return 0, true, nil
		}
		return 0, false, fmt.Errorf("%w: %w", errPinnedRead, err)
	}
	if thr == nil || thr.Sign() <= 0 || !thr.IsUint64() {
		return 0, false, errors.Errorf("invalid STORAGE_UPDATE_THRESHOLD %v on %s impl %s", thr, liquidity, impl.Hex())
	}
	mi := moduleInfo{threshold: thr.Uint64()}
	moduleCache.Store(key, mi)
	return mi.threshold, false, nil
}

// isExecutionReverted reports a contract revert (JSON-RPC error code 3, or a node whose message says
// "execution reverted"), as opposed to a transport / rate-limit / unknown-block error. Only a genuine
// revert of the STORAGE_UPDATE_THRESHOLD probe identifies the old module; anything else fails closed.
func isExecutionReverted(err error) bool {
	if err == nil {
		return false
	}
	var re rpc.Error
	if errors.As(err, &re) && re.ErrorCode() == 3 {
		return true
	}
	return strings.Contains(strings.ToLower(err.Error()), "execution reverted")
}

// pricesAndExchangePrice mirrors IFluidDexT1.PricesAndExchangePrice as returned by the resolver's
// getDexPricesAndExchangePrices (which decodes the pool's reverting getPricesAndExchangePrices).
type pricesAndExchangePrice struct {
	LastStoredPrice           *big.Int `json:"lastStoredPrice"`
	CenterPrice               *big.Int `json:"centerPrice"`
	UpperRange                *big.Int `json:"upperRange"`
	LowerRange                *big.Int `json:"lowerRange"`
	GeometricMean             *big.Int `json:"geometricMean"`
	SupplyToken0ExchangePrice *big.Int `json:"supplyToken0ExchangePrice"`
	BorrowToken0ExchangePrice *big.Int `json:"borrowToken0ExchangePrice"`
	SupplyToken1ExchangePrice *big.Int `json:"supplyToken1ExchangePrice"`
	BorrowToken1ExchangePrice *big.Int `json:"borrowToken1ExchangePrice"`
}

// constantViews mirrors IFluidDexT1.ConstantViews field-for-field (go-ethereum's tuple decoder maps
// struct fields by position, so every component must be present in order).
type constantViews struct {
	DexId                   *big.Int
	Liquidity               common.Address
	Factory                 common.Address
	Implementations         implementationViews
	DeployerContract        common.Address
	Token0                  common.Address
	Token1                  common.Address
	SupplyToken0Slot        common.Hash
	BorrowToken0Slot        common.Hash
	SupplyToken1Slot        common.Hash
	BorrowToken1Slot        common.Hash
	ExchangePriceToken0Slot common.Hash
	ExchangePriceToken1Slot common.Hash
	OracleMapping           *big.Int
}

type implementationViews struct {
	Shift                      common.Address
	Admin                      common.Address
	ColOperations              common.Address
	DebtOperations             common.Address
	PerfectOperationsAndOracle common.Address
}

// PoolConstantsReader decodes a constantsView call into the immutable PoolConstants a refresh needs.
type PoolConstantsReader struct {
	cv constantViews
}

func AddPoolConstantsCall(addFn func(*ethrpc.Call, []any), poolAddress string, r *PoolConstantsReader) {
	cv := &r.cv
	addFn(&ethrpc.Call{
		ABI:    DexT1PoolABI,
		Target: poolAddress,
		Method: PoolMethodConstantsView,
	}, []any{&cv})
}

func (r *PoolConstantsReader) PoolConstants() *PoolConstants {
	return &PoolConstants{
		Liquidity:               hexutil.Encode(r.cv.Liquidity[:]),
		Token0:                  hexutil.Encode(r.cv.Token0[:]),
		Token1:                  hexutil.Encode(r.cv.Token1[:]),
		SupplyToken0Slot:        hexutil.Encode(r.cv.SupplyToken0Slot[:]),
		BorrowToken0Slot:        hexutil.Encode(r.cv.BorrowToken0Slot[:]),
		SupplyToken1Slot:        hexutil.Encode(r.cv.SupplyToken1Slot[:]),
		BorrowToken1Slot:        hexutil.Encode(r.cv.BorrowToken1Slot[:]),
		ExchangePriceToken0Slot: hexutil.Encode(r.cv.ExchangePriceToken0Slot[:]),
		ExchangePriceToken1Slot: hexutil.Encode(r.cv.ExchangePriceToken1Slot[:]),
	}
}

// ChainStateFetch holds the result targets of every chain-state read of a refresh. All calls are
// added to the tracker's single aggregate, so they execute against one block's state; the block
// timestamp comes from Multicall3 in the same aggregate. A reverting sub-call fails the whole
// aggregate (multicall3.aggregate), so the refresh fails and the previous state is kept.
type ChainStateFetch struct {
	pex                                                      pricesAndExchangePrice
	rawSupply0, rawBorrow0, rawSupply1, rawBorrow1           *big.Int
	config0, config1, totals0, totals1, configs20, configs21 *big.Int
	timestamp                                                *big.Int
	balance0, balance1                                       *big.Int
	dexVariables0                                            *big.Int
}

func NewChainStateFetch() *ChainStateFetch {
	return &ChainStateFetch{
		rawSupply0: new(big.Int), rawBorrow0: new(big.Int),
		rawSupply1: new(big.Int), rawBorrow1: new(big.Int),
		config0: new(big.Int), config1: new(big.Int),
		totals0: new(big.Int), totals1: new(big.Int),
		configs20: new(big.Int), configs21: new(big.Int),
		timestamp: new(big.Int),
		balance0:  new(big.Int), balance1: new(big.Int),
		dexVariables0: new(big.Int),
	}
}

// AddCalls adds the resolver price read, the 10 Liquidity storage words, the block timestamp and
// the two Liquidity token balances to a refresh batch.
func (f *ChainStateFetch) AddCalls(addFn func(*ethrpc.Call, []any), poolAddress, resolverAddress string, c *PoolConstants) {
	pex := &f.pex
	addFn(&ethrpc.Call{
		ABI:    DexReservesResolverABI,
		Target: resolverAddress,
		Method: DRRMethodGetDexPricesAndExchange,
		Params: []any{common.HexToAddress(poolAddress)},
	}, []any{&pex})

	// dexVariables slot 0 (the pool's own storage): older/last/center oracle price + last swap time.
	addFn(&ethrpc.Call{ABI: StorageReadABI, Target: poolAddress, Method: SRMethodReadFromStorage,
		Params: []any{common.HexToHash("0x0")}}, []any{&f.dexVariables0})

	liq := c.Liquidity
	storage := func(slot common.Hash, target **big.Int) {
		addFn(&ethrpc.Call{ABI: StorageReadABI, Target: liq, Method: SRMethodReadFromStorage,
			Params: []any{slot}}, []any{target})
	}
	storage(common.HexToHash(c.SupplyToken0Slot), &f.rawSupply0)
	storage(common.HexToHash(c.BorrowToken0Slot), &f.rawBorrow0)
	storage(common.HexToHash(c.SupplyToken1Slot), &f.rawSupply1)
	storage(common.HexToHash(c.BorrowToken1Slot), &f.rawBorrow1)
	storage(common.HexToHash(c.ExchangePriceToken0Slot), &f.config0)
	storage(common.HexToHash(c.ExchangePriceToken1Slot), &f.config1)
	token0, token1 := common.HexToAddress(c.Token0), common.HexToAddress(c.Token1)
	storage(mappingSlot(token0, 7), &f.totals0) // LIQUIDITY_TOTAL_AMOUNTS_MAPPING_SLOT
	storage(mappingSlot(token1, 7), &f.totals1)
	storage(mappingSlot(token0, 11), &f.configs20) // LIQUIDITY_CONFIGS2_MAPPING_SLOT
	storage(mappingSlot(token1, 11), &f.configs21)

	addFn(&ethrpc.Call{ABI: abi.Multicall3ABI, Target: multicall3Address,
		Method: ethrpc.MethodGetCurrentBlockTimestamp}, []any{&f.timestamp})

	balance := func(token common.Address, target **big.Int) {
		if strings.EqualFold(token.Hex(), valueobject.NativeAddress) {
			addFn(&ethrpc.Call{ABI: abi.Multicall3ABI, Target: multicall3Address,
				Method: abi.Multicall3GetEthBalance, Params: []any{common.HexToAddress(liq)}}, []any{target})
		} else {
			addFn(&ethrpc.Call{ABI: erc20, Target: hexutil.Encode(token[:]),
				Method: TokenMethodBalanceOf, Params: []any{common.HexToAddress(liq)}}, []any{target})
		}
	}
	balance(token0, &f.balance0)
	balance(token1, &f.balance1)
}

// Build decodes the fetched words into ChainState. dexVariables2 is the pool's slot-1 word read by
// the same refresh.
func (f *ChainStateFetch) Build(dexVariables2 *big.Int) (*ChainState, error) {
	// Fail closed when a required read returned zero/nil (e.g. an independently-reverting batch
	// sub-call): a zero config word or exchange price would later divide by zero in the simulator.
	nonZero := func(v *big.Int) bool { return v != nil && v.Sign() > 0 }
	if !nonZero(f.config0) || !nonZero(f.config1) || !nonZero(f.timestamp) ||
		!nonZero(f.pex.SupplyToken0ExchangePrice) || !nonZero(f.pex.BorrowToken0ExchangePrice) ||
		!nonZero(f.pex.SupplyToken1ExchangePrice) || !nonZero(f.pex.BorrowToken1ExchangePrice) {
		return nil, ErrChainStateIncomplete
	}
	s0, s0i := decodeBigMath(f.rawSupply0)
	s1, s1i := decodeBigMath(f.rawSupply1)
	b0, b0i := decodeBigMath(f.rawBorrow0)
	b1, b1i := decodeBigMath(f.rawBorrow1)

	fee := new(big.Int).And(new(big.Int).Rsh(dexVariables2, 2), big.NewInt((1<<17)-1))
	cut := new(big.Int).And(new(big.Int).Rsh(dexVariables2, 19), big.NewInt((1<<7)-1))
	revenueCut := new(big.Int).Sub(EightDecimals, new(big.Int).Mul(cut, fee))

	cs := &ChainState{
		RawSupply0:      s0,
		RawSupply1:      s1,
		RawBorrow0:      b0,
		RawBorrow1:      b1,
		Supply0Interest: s0i,
		Supply1Interest: s1i,
		Borrow0Interest: b0i,
		Borrow1Interest: b1i,
		SupplyExPrice0:  f.pex.SupplyToken0ExchangePrice,
		SupplyExPrice1:  f.pex.SupplyToken1ExchangePrice,
		BorrowExPrice0:  f.pex.BorrowToken0ExchangePrice,
		BorrowExPrice1:  f.pex.BorrowToken1ExchangePrice,
		GeometricMean:   f.pex.GeometricMean,
		UpperRange:      f.pex.UpperRange,
		LowerRange:      f.pex.LowerRange,
		Fee:             fee,
		RevenueCut:      revenueCut,
		ColEnabled:      dexVariables2.Bit(0) == 1,
		DebtEnabled:     dexVariables2.Bit(1) == 1,

		Timestamp:         f.timestamp.Int64(),
		UserSupplyWord0:   f.rawSupply0,
		UserSupplyWord1:   f.rawSupply1,
		UserBorrowWord0:   f.rawBorrow0,
		UserBorrowWord1:   f.rawBorrow1,
		ConfigWord0:       f.config0,
		ConfigWord1:       f.config1,
		TotalAmountsWord0: f.totals0,
		TotalAmountsWord1: f.totals1,
		Configs2Word0:     f.configs20,
		Configs2Word1:     f.configs21,
		MaxUtilDex0: new(big.Int).Mul(new(big.Int).And(new(big.Int).Rsh(dexVariables2, 228),
			big.NewInt((1<<10)-1)), big.NewInt(10)),
		MaxUtilDex1: new(big.Int).Mul(new(big.Int).And(new(big.Int).Rsh(dexVariables2, 238),
			big.NewInt((1<<10)-1)), big.NewInt(10)),
		LiquidityBalance0: f.balance0,
		LiquidityBalance1: f.balance1,
	}
	// OldModule and StorageUpdateThreshold are set by the caller from DetectModule (the operate
	// implementation probe), not from the config word's decimals bits, which differ per variant.
	// Oracle snapshot from dexVariables slot 0. Only populated when a last price is stored; an
	// uninitialized/zero word leaves the fields nil so the quote uses the conservative bound.
	if f.dexVariables0 != nil && f.dexVariables0.Sign() > 0 {
		if last := decodeOraclePrice(f.dexVariables0, 41); last.Sign() > 0 {
			cs.OracleLastPrice = last
			cs.OracleOlderPrice = decodeOraclePrice(f.dexVariables0, 1)
			cs.OracleCenterPrice = decodeOraclePrice(f.dexVariables0, 81)
			cs.OracleLastSwapTime = new(big.Int).And(new(big.Int).Rsh(f.dexVariables0, 121),
				big.NewInt((1<<33)-1)).Int64()
		}
	}
	return cs, nil
}

// decodeOraclePrice decodes a 40-bit BigMathMinified price field (32-bit mantissa, 8-bit exponent)
// at the given bit shift of dexVariables, mirroring (temp >> 8) << (temp & 0xff) in _updateOracle.
func decodeOraclePrice(word *big.Int, shift uint) *big.Int {
	packed := new(big.Int).Rsh(word, shift)
	packed.And(packed, big.NewInt((1<<40)-1))
	exp := new(big.Int).And(packed, big.NewInt(0xff)).Uint64()
	mant := new(big.Int).Rsh(packed, 8)
	return mant.Lsh(mant, uint(exp))
}

// mappingSlot computes keccak256(abi.encode(address, uint256(slot))) for a Liquidity mapping.
func mappingSlot(token common.Address, slot uint64) common.Hash {
	var buf [64]byte
	copy(buf[12:32], token.Bytes())
	binary.BigEndian.PutUint64(buf[56:64], slot)
	return crypto.Keccak256Hash(buf[:])
}
