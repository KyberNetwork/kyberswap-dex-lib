package dexT1

import (
	"context"
	"errors"
	"fmt"
	"math/big"
	"time"

	"github.com/KyberNetwork/ethrpc"
	"github.com/KyberNetwork/logger"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/ethclient/gethclient"
	"github.com/goccy/go-json"
	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	pooltrack "github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool/tracker"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/big256"
)

type PoolTracker struct {
	config       *Config
	ethrpcClient *ethrpc.Client
}

var _ = pooltrack.RegisterBackupFactoryCE0(DexType, NewPoolTracker)

func NewPoolTracker(config *Config, ethrpcClient *ethrpc.Client) *PoolTracker {
	return &PoolTracker{
		config:       config,
		ethrpcClient: ethrpcClient,
	}
}

func (t *PoolTracker) GetNewPoolState(
	ctx context.Context,
	p entity.Pool,
	params pool.GetNewPoolStateParams,
) (entity.Pool, error) {
	return t.getNewPoolState(ctx, p, params, nil)
}

func (t *PoolTracker) GetNewPoolStateWithOverrides(
	ctx context.Context,
	p entity.Pool,
	params pool.GetNewPoolStateWithOverridesParams,
) (entity.Pool, error) {
	return t.getNewPoolState(ctx, p, pool.GetNewPoolStateParams{Logs: params.Logs}, params.Overrides)
}

func (t *PoolTracker) getNewPoolState(
	ctx context.Context,
	p entity.Pool,
	_ pool.GetNewPoolStateParams,
	overrides map[common.Address]gethclient.OverrideAccount,
) (entity.Pool, error) {
	// Pin every read to the RPC head: eth_blockNumber is the L2 number on Arbitrum, unlike the
	// multicall's Solidity block.number. A pinned block may be pruned or lag on some nodes: when a
	// pinned read fails, re-read the head and rerun the whole refresh once, never mixing unpinned
	// reads in. Other failures (state that cannot decode or build) would fail again: no retry.
	for attempt := 0; ; attempt++ {
		head, err := t.ethrpcClient.GetBlockNumber(ctx)
		if err != nil {
			return p, err
		}
		out, err := t.refresh(ctx, p, overrides, new(big.Int).SetUint64(head))
		if err == nil || attempt == 1 || !errors.Is(err, errPinnedRead) {
			return out, err
		}
		logger.WithFields(logger.Fields{"dexType": DexType, "address": p.Address, "error": err}).
			Warn("pinned refresh failed; retrying once at a fresh head")
	}
}

func (t *PoolTracker) refresh(
	ctx context.Context,
	p entity.Pool,
	overrides map[common.Address]gethclient.OverrideAccount,
	blockNumber *big.Int,
) (entity.Pool, error) {
	constants, err := PoolConstantsOf(p)
	if err != nil {
		return p, err
	}
	// One aggregate: reserves, dexVariables2 and every chain-state read execute against the pinned
	// head. Pools listed before StaticExtra cached the constants need constantsView first, then a
	// second aggregate at the same head.
	d := NewRPCData()
	req := t.ethrpcClient.R().SetContext(ctx).SetOverrides(overrides).SetBlockNumber(blockNumber)
	AddRPCCalls(func(c *ethrpc.Call, o []any) { req.AddCall(c, o) }, p.Address, t.config.DexReservesResolver, d, constants)

	if _, err := req.Aggregate(); err != nil {
		logger.WithFields(logger.Fields{"dexType": DexType, "error": err}).Error("Failed to get pool reserves")
		return p, fmt.Errorf("%w: %w", errPinnedRead, err)
	}

	if constants == nil {
		constants = d.ConstantsReader.PoolConstants()
		req2 := t.ethrpcClient.R().SetContext(ctx).SetOverrides(overrides).SetBlockNumber(blockNumber)
		d.Fetch.AddCalls(func(c *ethrpc.Call, o []any) { req2.AddCall(c, o) }, p.Address, t.config.DexReservesResolver, constants)
		if _, err := req2.Aggregate(); err != nil {
			return p, fmt.Errorf("%w: %w", errPinnedRead, err)
		}
	}
	// Persist newly-resolved constants so existing pools converge to a single aggregate next refresh.
	p.StaticExtra, err = PersistConstants(p.StaticExtra, t.config.DexReservesResolver, constants)
	if err != nil {
		return p, err
	}
	d.ChainState, err = d.Fetch.Build(d.DexVariables2)
	if err != nil {
		return p, err
	}
	d.ChainState.StorageUpdateThreshold, d.ChainState.OldModule, err = DetectModule(ctx, t.ethrpcClient, constants.Liquidity, blockNumber)
	if err != nil {
		return p, err
	}

	return BuildPoolState(p, d, blockNumber)
}

// errPinnedRead marks an RPC read at the pinned head that failed: the only refresh failure a rerun
// at a fresh head can fix.
var errPinnedRead = errors.New("pinned read failed")

// RPCData holds the result targets of one refresh batch (also used by the lazy tracker).
type RPCData struct {
	PoolReserves    *PoolWithReserves
	DexVariables2   *uint256.Int
	ChainState      *ChainState
	Fetch           *ChainStateFetch
	ConstantsReader PoolConstantsReader
}

func NewRPCData() *RPCData {
	return &RPCData{
		PoolReserves:  &PoolWithReserves{},
		DexVariables2: new(uint256.Int),
		Fetch:         NewChainStateFetch(),
	}
}

// PoolConstantsOf returns the immutable constants cached in the pool's StaticExtra, nil when not cached yet.
func PoolConstantsOf(p entity.Pool) (*PoolConstants, error) {
	var staticExtra StaticExtra
	if len(p.StaticExtra) > 0 {
		if err := json.Unmarshal([]byte(p.StaticExtra), &staticExtra); err != nil {
			return nil, err
		}
	}
	return staticExtra.Constants, nil
}

// AddRPCCalls batches reserves, dexVariables2 and, when the pool's immutable constants are cached
// in StaticExtra, every chain-state read into one aggregate. Otherwise only constantsView is added
// and the caller reads the chain state in a second aggregate at the same pinned head.
func AddRPCCalls(addFn func(*ethrpc.Call, []any), poolAddress, resolverAddress string, d *RPCData, constants *PoolConstants) {
	addFn(&ethrpc.Call{
		ABI:    DexReservesResolverABI,
		Target: resolverAddress,
		Method: DRRMethodGetPoolReservesAdjusted,
		Params: []any{common.HexToAddress(poolAddress)},
	}, []any{&d.PoolReserves})
	addFn(&ethrpc.Call{
		ABI:    StorageReadABI,
		Target: poolAddress,
		Method: SRMethodReadFromStorage,
		Params: []any{common.HexToHash("0x1")}, // slot 1
	}, []any{&d.DexVariables2})
	if constants != nil {
		d.Fetch.AddCalls(addFn, poolAddress, resolverAddress, constants)
	} else {
		AddPoolConstantsCall(addFn, poolAddress, &d.ConstantsReader)
	}
}

// BuildPoolState writes the fetched state into the pool. A nil blockNumber keeps the pool's block.
func BuildPoolState(p entity.Pool, d *RPCData, blockNumber *big.Int) (entity.Pool, error) {
	poolReserves := d.PoolReserves
	extra := PoolExtra{
		CollateralReserves:       poolReserves.CollateralReserves,
		DebtReserves:             poolReserves.DebtReserves,
		IsSwapAndArbitragePaused: new(uint256.Int).Rsh(d.DexVariables2, 255).Uint64() == 1,
		DexLimits:                poolReserves.Limits,
		CenterPrice:              poolReserves.CenterPrice,
		ChainState:               d.ChainState,
	}

	extraBytes, err := json.Marshal(extra)
	if err != nil {
		logger.WithFields(logger.Fields{"dexType": DexType, "error": err}).Error("Error marshaling extra data")
		return p, err
	}

	p.SwapFee = float64(int64(poolReserves.Fee.Uint64())) / FeePercentPrecision
	p.Extra = string(extraBytes)
	if blockNumber != nil {
		p.BlockNumber = blockNumber.Uint64()
	}
	p.Timestamp = time.Now().Unix()
	p.Reserves = entity.PoolReserves{
		GetMaxReserves(
			p.Tokens[0].Decimals,
			poolReserves.Limits.WithdrawableToken0,
			poolReserves.Limits.BorrowableToken0,
			poolReserves.CollateralReserves.Token0RealReserves,
			poolReserves.DebtReserves.Token0RealReserves).Dec(),
		GetMaxReserves(
			p.Tokens[1].Decimals,
			poolReserves.Limits.WithdrawableToken1,
			poolReserves.Limits.BorrowableToken1,
			poolReserves.CollateralReserves.Token1RealReserves,
			poolReserves.DebtReserves.Token1RealReserves).Dec(),
	}

	return p, nil
}

// PersistConstants caches resolved immutable constants into a pool's StaticExtra so every later
// refresh batches all reads into one aggregate. Existing fields are preserved and Constants is only
// filled when missing; when already cached the original bytes are returned unchanged.
func PersistConstants(staticExtraBytes, resolver string, constants *PoolConstants) (string, error) {
	var se StaticExtra
	if len(staticExtraBytes) > 0 {
		if err := json.Unmarshal([]byte(staticExtraBytes), &se); err != nil {
			return staticExtraBytes, err
		}
	}
	if se.Constants != nil {
		return staticExtraBytes, nil
	}
	se.Constants = constants
	if se.DexReservesResolver == "" {
		se.DexReservesResolver = resolver
	}
	b, err := json.Marshal(&se)
	if err != nil {
		return staticExtraBytes, err
	}
	return string(b), nil
}

func GetMaxReserves(
	decimals uint8,
	withdrawableLimit TokenLimit,
	borrowableLimit TokenLimit,
	realColReserves *uint256.Int,
	realDebtReserves *uint256.Int,
) *uint256.Int {
	// max available reserves: the smaller possible value between real reserves and the expandTo limits
	// the expandTo limits include liquidity layer balances, utilization limits, withdrawable and borrowable limits

	// if expandTo for borrowable and withdrawable match, that means they are a hard limit like liquidity layer balance
	// or utilization limit. In that case expandTo can not be summed up. Otherwise it's the case of expanding withdrawal
	// and borrow limits, for which we must sum up the max available reserve amount.
	maxLimitReserves := new(uint256.Int).Set(borrowableLimit.ExpandsTo)
	if borrowableLimit.ExpandsTo.Cmp(withdrawableLimit.ExpandsTo) != 0 {
		maxLimitReserves.Add(maxLimitReserves, withdrawableLimit.ExpandsTo)
	}

	maxRealReserves := new(uint256.Int).Add(realColReserves, realDebtReserves)
	if decimals > DexAmountsDecimals {
		maxRealReserves.Mul(maxRealReserves, big256.TenPow(decimals-DexAmountsDecimals))
	} else if decimals < DexAmountsDecimals {
		maxRealReserves.Div(maxRealReserves, big256.TenPow(DexAmountsDecimals-decimals))
	}

	if maxRealReserves.Cmp(maxLimitReserves) < 0 {
		return maxRealReserves
	}
	return maxLimitReserves
}
