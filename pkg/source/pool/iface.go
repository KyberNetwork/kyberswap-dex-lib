package pool

import (
	"context"
	"math/big"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/core/types"
	"github.com/ethereum/go-ethereum/ethclient/gethclient"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/valueobject"
)

type IPoolsListUpdater interface {
	// GetNewPools returns list of new pools
	// @param ctx context.Context
	// @param metadataBytes []byte the arbitrary metadata that liquidity source needs to perform its fetching round
	// @return []entity.Pool list of new pools
	// @return []byte the new metadataBytes for the next round
	// @return error if there is any error
	GetNewPools(ctx context.Context, metadataBytes []byte) ([]entity.Pool, []byte, error)
}

type GetNewPoolStateParams struct {
	Logs         []types.Log
	BlockHeaders map[uint64]entity.BlockHeader
}

type GetNewPoolStateWithOverridesParams struct {
	Logs      []types.Log
	Overrides map[common.Address]gethclient.OverrideAccount
}

type IPoolTrackerWithOverrides interface {
	GetNewPoolStateWithOverrides(ctx context.Context, p entity.Pool,
		params GetNewPoolStateWithOverridesParams) (entity.Pool, error)
}

type IPoolTracker interface {
	GetNewPoolState(ctx context.Context, p entity.Pool, params GetNewPoolStateParams) (entity.Pool, error)
}

type IPoolTrackerWithDependencies interface {
	GetDependencies(ctx context.Context, p entity.Pool) ([]string, bool, error)
	SetDependenciesStored(p *entity.Pool, isStored bool) error
}

// IPoolTrackerWithReset is implemented by trackers that can read a pool's state whole from the
// chain, needing none of the logs it was built from: a pool whose logs cannot be applied can then
// drop them and its state, rather than keep a state that misses them.
type IPoolTrackerWithReset interface {
	// ResetPoolState drops the state p's logs built, for its next update to read whole, holding
	// every log up to block at least. It reports false, and returns p as it is, when the tracker
	// cannot read the state whole.
	ResetPoolState(p entity.Pool, block uint64) (entity.Pool, bool)
}

// IPoolTrackerWithSchedule is implemented by trackers that want a pool updated again at a
// unix time even with no event. 0 = no scheduled update.
type IPoolTrackerWithSchedule interface{ NextUpdateAt(p entity.Pool) int64 }

// IPoolTrackerWithBootstrap is implemented by trackers that may leave a pool without its state, for
// a later update to read it whole, as a lens tracker does when its guard declines the read. Such a
// pool may see no log for a long time, so its update must be scheduled.
type IPoolTrackerWithBootstrap interface {
	// NextBootstrapAt is the unix time the tracker can next read p's state whole. 0 = p has its
	// state, or the tracker does not read it whole.
	NextBootstrapAt(p entity.Pool) int64
}

type IPoolSimulator interface {
	// CloneState clones IPoolSimulator to back up old balance state before UpdateBalance by a swap.
	// Only clones fields updated by UpdateBalance. Returns nil if unimplemented.
	CloneState() IPoolSimulator
	// UpdateBalance updates the pool state after a swap
	UpdateBalance(params UpdateBalanceParams)
	CanSwapTo(address string) []string
	CanSwapFrom(address string) []string
	GetTokens() []string
	GetReserves() []*big.Int
	GetAddress() string
	GetExchange() string
	GetType() string
	GetMetaInfo(tokenIn, tokenOut string) any
	GetTokenIndex(address string) int
	CalculateLimit() map[string]*big.Int
	// GetApprovalAddress returns the address that should be approved to spend tokenIn
	GetApprovalAddress(tokenIn, tokenOut string) string
}

// ILegacyCalcAmountOut is the big.Int CalcAmountOut that legacy pools implement. DefaultCalcAmtOut uses it when a
// pool has no native CalcAmtOut. Remove it with the last legacy pool.
type ILegacyCalcAmountOut interface {
	// CalcAmountOut amountOut, fee, gas
	// the required params is TokenAmountIn and TokenOut.
	// SwapLimitBig is optional, individual dex logic will choose to ignore it if it is nil
	CalcAmountOut(params CalcAmountOutParams) (*CalcAmountOutResult, error)
}

type IPoolExactOutSimulator interface {
	// CalcAmountIn returns amountIn, fee, gas.
	// It reverses exact-in: the min amountIn for which CalcAmountOut gives TokenAmountOut. It is NOT on-chain
	// exact-out; swaps are always executed exact-in, so exact-in fees/rounding apply, not exact-out branches.
	// the required params is TokenAmountOut and TokenIn.
	// SwapLimitBig is optional, individual dex logic will choose to ignore it if it is nil
	CalcAmountIn(param CalcAmountInParams) (*CalcAmountInResult, error)
}

// IAmountInRange is implemented by pools that can state the range of amountIn they will quote for
// a direction, without being asked to quote one.
//
// A router that samples a pool at a fixed size cannot tell a refusal caused by price from one
// caused by capacity: an RFQ ladder, a concentrated-liquidity range and an inventory are all
// priced normally right up to a hard limit and then simply unavailable. Knowing the range lets the
// caller sample inside it instead of discarding the pool, and lets it bound how much it allocates.
//
// Both bounds are optional and a nil bound means unbounded on that side. Both are needed: a
// maximum alone cannot express a pool that refuses sizes below a minimum, nor one whose window
// excludes the size the caller would otherwise have tried.
//
// Implementations must not understate the range. A caller can detect an overstated bound -- it
// samples inside the range and gets refused -- but an understated one silently narrows what the
// caller will consider, with nothing to reveal it. When in doubt, return ErrUnsupported rather
// than a guess; a caller that gets no range falls back to its own sampling.
//
// limit carries the same inventory as CalcAmountOut, for pools whose capacity depends on it.
type IAmountInRange interface {
	// AmountInRange returns the smallest and largest amountIn this pool would quote for
	// tokenIn->tokenOut, or ErrUnsupported if it cannot say.
	AmountInRange(tokenIn, tokenOut string, limit SwapLimit) (minIn, maxIn *big.Int, err error)
}

type IMetaPoolSimulator interface {
	IPoolSim
	basePoolAccess
}

type basePoolAccess interface {
	GetBasePools() []IPoolSim
	SetBasePool(basePool IPoolSim)
}

type IPoolSupportNativeSwap interface {
	SwapReceiveNativeIn(tokenIn, tokenOut string, chainId valueobject.ChainID) bool
	SwapReturnNativeOut(tokenIn, tokenOut string, chainId valueobject.ChainID) bool
}

type (
	// ICustomFuncs provides customizable functions for calculating amount out and cloning pool states
	ICustomFuncs interface {
		ICustomCalcAmountOut
		ICustomClone
	}

	// ICustomCalcAmountOut can CalcAmountOut and customize this function
	ICustomCalcAmountOut interface {
		CalcAmountOut(ctx context.Context, pool IPoolSim, tokenAmountIn TokenAmt, tokenOut string,
			swapLimit SwapLimit) (*CalcAmtOutResult, error)
		SetCustomCalcAmountOutFunc(f CalcAmountOutFunc)
	}
	// ICustomClone can ClonePool and CloneSwapLimit and customize these functions
	ICustomClone interface {
		ClonePool(ctx context.Context, pool IPoolSim) IPoolSim
		SetCustomClonePoolFunc(f ClonePoolFunc)
		CloneSwapLimit(ctx context.Context, limit SwapLimit) SwapLimit
		SetCustomCloneSwapLimitFunc(f CloneSwapLimitFunc)
	}

	CalcAmountOutFunc func(ctx context.Context, pool IPoolSim, tokenAmountIn TokenAmt,
		tokenOut string, swapLimit SwapLimit) (*CalcAmtOutResult, error)
	ClonePoolFunc      func(ctx context.Context, pool IPoolSim) IPoolSim
	CloneSwapLimitFunc func(ctx context.Context, limit SwapLimit) SwapLimit
)

type IPoolSingleRFQ interface {
	RFQ(ctx context.Context, params RFQParams) (*RFQResult, error)
}

type IPoolRFQ interface {
	IPoolSingleRFQ
	BatchRFQ(ctx context.Context, paramsSlice []RFQParams) ([]*RFQResult, error)
	SupportBatch() bool
}

type IPoolDecoder interface {
	Decode(ctx context.Context, logs []types.Log) (addressLogs map[string][]types.Log, err error)
}

type ITBPoolTracker[T any] interface {
	FetchRPCData(ctx context.Context, pool *entity.Pool, blockNumber uint64) (T, error)
}

// ITicksBasedPoolTracker fetches ticks for pool from Swap, Mint and Burn events.
// GetNewPoolState (from IPoolTracker) applies log-based updates using params.Logs and params.BlockHeaders.
// BootstrapPoolState performs full RPC/subgraph refresh (e.g. when params have no logs).
type ITicksBasedPoolTracker interface {
	IPoolTracker
	BootstrapPoolState(ctx context.Context, p entity.Pool, params GetNewPoolStateParams) (entity.Pool, error)
	FetchPoolTicks(ctx context.Context, p entity.Pool) (entity.Pool, error)
}

type IPoolFactoryDecoder interface {
	DecodePoolCreated(event types.Log) (*entity.Pool, error)
	IsEventSupported(hash common.Hash) bool
}

// IPoolFactoryDecoderWithTopics is an optional extension to IPoolFactoryDecoder.
// A decoder that implements it lets a FilterLogs-based scanner (see
// poolfactory.FilterLogsBackfiller) narrow its query to only these event
// signatures (topic0), instead of fetching every log emitted by the factory
// address and relying on IsEventSupported to filter client-side. The returned
// hashes are intrinsic to the decoder's own ABI, so this belongs on the
// decoder rather than being threaded through as separate config.
type IPoolFactoryDecoderWithTopics interface {
	IPoolFactoryDecoder
	SupportedEventTopics() []common.Hash
}

// IPoolsBackfiller performs a bounded historical scan for pool-creation events,
// reusing an IPoolFactoryDecoder's decode logic. Unlike IPoolsListUpdater (built
// for perpetual polling against a moving chain tip), Backfill reports explicitly
// when it has caught up to its target so the caller can stop scheduling further
// calls instead of polling forever.
type IPoolsBackfiller interface {
	// Backfill scans forward from the cursor encoded in metadataBytes (or a
	// configured start point on a cold/empty call) up to a fixed target
	// established on the first call, in bounded windows.
	// @return []entity.Pool newly discovered pools from this window
	// @return []byte the new metadataBytes for the next call
	// @return bool true once the scan has caught up to its target -- the
	//   caller should stop calling Backfill for this instance
	// @return error if there is any error
	Backfill(ctx context.Context, metadataBytes []byte) ([]entity.Pool, []byte, bool, error)
}
