package uniswapv4

import (
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"math/big"
	"reflect"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/KyberNetwork/ethrpc"
	ethrpcabi "github.com/KyberNetwork/ethrpc/abi"
	"github.com/KyberNetwork/int256"
	"github.com/KyberNetwork/logger"
	"github.com/ethereum/go-ethereum/common"
	ethtypes "github.com/ethereum/go-ethereum/core/types"
	"github.com/ethereum/go-ethereum/ethclient/gethclient"
	"github.com/goccy/go-json"
	"github.com/holiman/uint256"
	"github.com/samber/lo"
	"github.com/sourcegraph/conc/pool"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	uniswapv3 "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/uniswap/v3"
	tickspkg "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/uniswap/v3/ticks"
	poolpkg "github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	pooltrack "github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool/tracker"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/abi"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/big256"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/ephemeral"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/eth"
	graphqlpkg "github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/graphql"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/metrics"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/ticklens"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/tokentax"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/valueobject"
)

var _ = pooltrack.RegisterFactoryCEG(DexType, NewPoolTracker)

// NowFn is the wall clock (unix seconds) behind the activity Timestamp; a variable so tests can pin it.
var NowFn = func() int64 { return time.Now().Unix() }

type PoolTracker struct {
	config        *Config
	ethrpcClient  *ethrpc.Client
	graphqlClient *graphqlpkg.Client
	lensGuard     *ephemeral.Guard
}

func NewPoolTracker(
	config *Config,
	ethrpcClient *ethrpc.Client,
	graphqlClient *graphqlpkg.Client,
) (*PoolTracker, error) {
	if err := config.TokenTax.Validate(); err != nil {
		return nil, err
	}
	return &PoolTracker{
		config:        config,
		ethrpcClient:  ethrpcClient,
		graphqlClient: graphqlClient,
		lensGuard:     ephemeral.NewGuard(config.LensGuard),
	}, nil
}

// newHook builds the pool's hook and its HookParam from StaticExtra and the persisted hX.
func (t *PoolTracker) newHook(p *entity.Pool, overrides map[common.Address]gethclient.OverrideAccount,
) (Hook, *HookParam, StaticExtra) {
	var staticExtra StaticExtra
	var hookAddress common.Address
	if err := json.Unmarshal([]byte(p.StaticExtra), &staticExtra); err != nil {
		logger.WithFields(logger.Fields{
			"poolAddress": p.Address,
			"dexID":       t.config.DexID,
			"error":       err,
		}).Error("failed to unmarshal static extra")
	} else {
		hookAddress = staticExtra.HooksAddress
	}

	// GetHook reads the carried model from HookParam.HookExtra, not Pool.Extra.
	var extra Extra
	_ = json.Unmarshal([]byte(p.Extra), &extra)

	hookParam := &HookParam{
		Cfg: t.config, RpcClient: t.ethrpcClient, Pool: p, Overrides: overrides,
		HookExtra: HookExtra(extra.HookExtra), TrackedAt: extra.TrackedAt,
	}
	hook, _ := GetHook(hookAddress, hookParam)
	return hook, hookParam, staticExtra
}

// fetchOnchainState fetches liquidity/slot0 via RPC and constructs the hook.
// It deliberately stops short of hook.GetReserves/Track/GetExchange: those
// must run only once ticks are known (see resolveHookState), since
// GetReserves' fallback (EstimateReservesFromTicks) and some hooks'
// Track (e.g. the auto-detect hook's calibration, which sizes its probe
// amounts off Pool.Reserves) would otherwise observe the pool's stale
// pre-refresh reserves.
// overrides carries eth_call state overrides (e.g. post-victim-tx prestate) and is threaded
// into the slot0/liquidity request as well as hookParam.Overrides, so the hook's own Track
// (dynamic-fee config, oracle state, ...) run later by resolveHookState observes the same
// overridden state. It is nil on the normal-flow (GetNewPoolState) path.
func (t *PoolTracker) fetchOnchainState(
	ctx context.Context, p *entity.Pool, blockNumber uint64,
	overrides map[common.Address]gethclient.OverrideAccount,
) (*FetchRPCResult, Hook, *HookParam, error) {
	hook, hookParam, staticExtra := t.newHook(p, overrides)

	result := &FetchRPCResult{
		TickSpacing: staticExtra.TickSpacing,
	}
	if _, ok := hook.(HookWithLiveness); ok {
		result.TrackedAt = hookParam.TrackedAt // buildExtra restamps it
	}
	rpcRequests := t.ethrpcClient.NewRequest().SetContext(ctx).SetOverrides(overrides)
	if blockNumber > 0 {
		rpcRequests.SetBlockNumber(big.NewInt(int64(blockNumber)))
	}

	var slot0Word, liquidityWord [32]byte
	if t.useExtsload() {
		base := stateSlot(common.HexToHash(p.Address))
		rpcRequests.AddCall(t.extsloadCall(base), []any{&slot0Word}).
			AddCall(t.extsloadCall(addOffset(base, liquidityOffset)), []any{&liquidityWord})
	} else {
		rpcRequests.AddCall(&ethrpc.Call{
			ABI:    stateViewABI,
			Target: t.config.StateViewAddress,
			Method: "getLiquidity",
			Params: []any{common.HexToHash(p.Address)},
		}, []any{&result.Liquidity}).AddCall(&ethrpc.Call{
			ABI:    stateViewABI,
			Target: t.config.StateViewAddress,
			Method: "getSlot0",
			Params: []any{common.HexToHash(p.Address)},
		}, []any{&result.Slot0})
	}

	for i, token := range p.Tokens {
		metadata, ok := fewWrapped(t.config.ChainID, token.Address)
		if !ok {
			continue
		}
		if result.FewReserves == nil {
			result.FewReserves = make([]*uint256.Int, len(p.Tokens))
		}
		rpcRequests.AddCall(&ethrpc.Call{
			ABI:    abi.Erc20ABI,
			Target: metadata.GetUnwrapToken(),
			Method: abi.Erc20BalanceOfMethod,
			Params: []any{common.HexToAddress(token.Address)},
		}, []any{&result.FewReserves[i]})
	}

	res, err := rpcRequests.Aggregate()
	if err != nil {
		return result, hook, hookParam, err
	}
	if t.useExtsload() {
		result.Slot0, result.Liquidity = decodeSlot0(slot0Word), decodeLiquidity(liquidityWord)
	}
	hookParam.BlockNumber = res.BlockNumber
	if res.BlockNumber != nil && len(overrides) == 0 { // overridden state exists at no block
		result.StateBlock = res.BlockNumber.Uint64()
	}
	result.staticExtra = staticExtra

	// SwapFee is the zeroForOne fee (https://github.com/Uniswap/v4-core/blob/main/src/libraries/ProtocolFeeLibrary.sol#L38).
	// The protocol fee differs per direction, so ToExtra also stores slot0's packed fees (pF) and
	// the simulator derives each direction's fee from them.
	result.SwapFee = uint32(CalculateSwapFee(directionalProtocolFee(result.Slot0.ProtocolFee, true),
		FeeAmount(result.Slot0.LpFee)))

	return result, hook, hookParam, nil
}

// poolState is the part of a pool that markActivity compares, the same fields as pool-service's
// hasNoStateChange. resolveHookState rewrites the pool in place, so snapshot it before the fetch.
type poolState struct {
	extra    string
	swapFee  float64
	reserves entity.PoolReserves
	// block is the pool's BlockNumber, the tick-sync cursor.
	block uint64
	// stateBlock is the sB of extra: the change test leaves it out, it moves on every read.
	stateBlock uint64
	// lensDue is the block a lens read of the pool must reach (see tickspkg.LensDue), 0 if none.
	lensDue uint64
	// tax is the tT of extra: the tracker's own, so the change test counts its rates only.
	tax *tokentax.TaxInfo
}

func snapshotState(p *entity.Pool) poolState {
	var head struct { // the few fields of extra read here, in one pass
		StateBlock uint64            `json:"sB"`
		LensDue    uint64            `json:"lensDue"`
		TaxInfo    *tokentax.TaxInfo `json:"tT"`
	}
	_ = json.Unmarshal([]byte(p.Extra), &head)
	return poolState{extra: p.Extra, swapFee: p.SwapFee, reserves: slices.Clone(p.Reserves), block: p.BlockNumber,
		stateBlock: head.StateBlock, lensDue: head.LensDue, tax: head.TaxInfo}
}

// taxOf is the pool's TaxInfo for this refresh (trackTokenTax), once its state is accepted: read at
// hookParam.BlockNumber, the exchange its hook gives it, and behind no block the pool was read,
// logged (logs of this refresh, in either order, included) or due at before. Here, not in
// fetchOnchainState, so that a refresh that fails while reading its state spends no probe.
func (t *PoolTracker) taxOf(ctx context.Context, hookParam *HookParam, rpc *FetchRPCResult, prev poolState,
	logs []ethtypes.Log, overrides bool) *tokentax.TaxInfo {
	seen := max(prev.block, prev.stateBlock, prev.lensDue, eth.GetBlockNumberFromLogs(logs))
	return t.trackTokenTax(ctx, hookParam.Pool, hookParam.Pool.Exchange, rpc.staticExtra, taxRequest{
		stored: prev.tax, block: hookParam.BlockNumber, seen: seen, overrides: overrides, now: NowFn()})
}

// buildExtra marshals the pool's new Extra and reports whether the pool state changed against
// prev, with the StateBlock of prev in the Extra so that a newer read block alone is no change. The
// Extra stored carries the block of this read. A HookWithLiveness hook then gets "lv" restamped to now
// when the state changed or its interval passed; the change test runs before the restamp so lv alone
// never counts as a change.
// now is read before the RPC reads start, so lv's age includes the time Track took.
func buildExtra(hook Hook, res *FetchRPCResult, ticks []Tick, prev poolState, now int64) ([]byte, bool, error) {
	extra := res.ToExtra(ticks)
	extra.StateBlock = prev.stateBlock
	if tokentax.SameRates(res.TaxInfo, prev.tax) {
		extra.TaxInfo = prev.tax
	}
	extraBytes, err := json.Marshal(extra)
	if err != nil {
		return nil, false, err
	}
	changed := string(extraBytes) != prev.extra || float64(res.SwapFee) != prev.swapFee ||
		!slices.Equal(res.Reserves, prev.reserves)
	restamp := false
	if lh, ok := hook.(HookWithLiveness); ok {
		if changed || now-res.TrackedAt >= int64(lh.LivenessInterval()/time.Second) {
			res.TrackedAt = now
			restamp = true
		}
	}
	if restamp || res.StateBlock != prev.stateBlock || !reflect.DeepEqual(res.TaxInfo, prev.tax) {
		extraBytes, err = json.Marshal(res.ToExtra(ticks))
	}
	return extraBytes, changed, err
}

// markActivity bumps Timestamp (wall clock) and BlockNumber (the fetched block) of an opted-in
// hook's pool whose refresh changed the state. p must already hold the new state.
func markActivity(hook Hook, hookParam *HookParam, p *entity.Pool) {
	if _, ok := hook.(HookTracksActivity); !ok {
		return
	}
	p.Timestamp = max(p.Timestamp, NowFn())
	if hookParam.BlockNumber != nil {
		p.BlockNumber = max(p.BlockNumber, hookParam.BlockNumber.Uint64())
	}
}

// resolveHookState refreshes hookParam.Pool's Reserves and Extra to this round's
// state and runs hook.Track.
//
// Reserves are needed in two directions that can conflict: some hooks' Track
// reads Pool.Reserves as an input (e.g. the auto-detect hook sizes its
// calibration probes off it), so Reserves must already be current *before*
// Track runs. Other hooks' GetReserves reads data Track just produced (e.g.
// pancake infinity's stable hook pulls balances out of Track's HookExtra
// output, fetched in the same RPC batch), so GetReserves must run *after*
// Track to avoid a duplicate RPC round-trip.
//
// Both are satisfied with a single GetReserves call: seed Reserves with the
// tick-based estimate (pure math, no RPC) before Track, then call
// hook.GetReserves once afterward and let it override the estimate when the
// hook has a more accurate source.
func (t *PoolTracker) resolveHookState(
	ctx context.Context, hook Hook, hookParam *HookParam, result *FetchRPCResult, ticks []Tick,
) error {
	reserve0, reserve1 := EstimateReservesFromTicks(result.Slot0.SqrtPriceX96, ticks)
	hookParam.Pool.Reserves = entity.PoolReserves{reserve0.String(), reserve1.String()}

	if extraBytes, err := json.Marshal(result.ToExtra(ticks)); err == nil {
		hookParam.Pool.Extra = string(extraBytes)
	}

	var err error
	if result.HookExtra, err = hook.Track(ctx, hookParam); err != nil {
		return err
	}
	hookParam.HookExtra = HookExtra(result.HookExtra) // what GetReserves reads is this Track's output
	hookParam.Pool.Exchange = ExchangeOf(hook, hookParam.Cfg.DexID, hookParam.Pool.Exchange)

	hookReserves, err := hook.GetReserves(ctx, hookParam)
	if err != nil {
		return err
	}
	if hookReserves != nil {
		hookParam.Pool.Reserves = hookReserves
	}
	result.Reserves = rescaleNativeReserves(hookParam.Cfg.ChainID, hookParam.Pool)
	return nil
}

// rescaleNativeReserves converts a native-flagged reserve from its real on-chain decimals to
// the wrapped-native address's decimals used elsewhere for that token; a no-op except on Arc.
func rescaleNativeReserves(chainID valueobject.ChainID, p *entity.Pool) entity.PoolReserves {
	reserves := p.Reserves
	var staticExtra StaticExtra
	if err := json.Unmarshal([]byte(p.StaticExtra), &staticExtra); err != nil {
		return reserves
	}
	for i, isNative := range staticExtra.IsNative {
		if isNative && i < len(reserves) {
			amount, err := big256.NewUint256(reserves[i])
			if err == nil {
				if chainID == valueobject.ChainIDArc {
					amount.Div(amount, arcNativeScale)
				}
				reserves[i] = amount.Dec()
			}
		}
	}
	return reserves
}

func (t *PoolTracker) BootstrapPoolState(
	ctx context.Context,
	p entity.Pool,
	param poolpkg.GetNewPoolStateParams,
) (entity.Pool, error) {
	l := logger.WithFields(logger.Fields{
		"poolAddress": p.Address,
		"dexID":       t.config.DexID,
	})
	l.Info("Start getting new state of univ4 pool")

	if t.config.UseLens {
		lensPool, _, err := t.bootstrapFromLens(ctx, p, param, nil, l)
		if err == nil {
			return lensPool, nil
		}
		// A node that cannot serve a lens read at all, as one ignoring a pinned block (HyperEVM's)
		// does for a read across blocks, has the pool bootstrapped without the lens rather than left
		// unsaved; any other failure is the bootstrap's own, to be tried again.
		if !ephemeral.Unreadable(err) {
			return lensPool, err
		}
		l.WithFields(logger.Fields{"error": err}).Warn("failed to bootstrap the pool through the lens, bootstrapping it without")
		return t.bootstrapWithoutLens(ctx, p, param)
	}

	return t.bootstrapPool(ctx, p, param)
}

// bootstrapPool reads the pool's state without the lens. FetchPoolTicks reads its ticks again at
// the block of that state, unless the lens is on.
func (t *PoolTracker) bootstrapPool(
	ctx context.Context,
	p entity.Pool,
	param poolpkg.GetNewPoolStateParams,
) (entity.Pool, error) {
	l := logger.WithFields(logger.Fields{
		"poolAddress": p.Address,
		"dexID":       t.config.DexID,
	})

	var (
		rpcData   *FetchRPCResult
		hook      Hook
		hookParam *HookParam
		poolTicks []ticklens.TickResp
		prev      = snapshotState(&p)
		now       = NowFn()
	)

	g := pool.New().WithContext(ctx)
	g.Go(func(context.Context) error {
		var err error
		rpcData, hook, hookParam, err = t.fetchOnchainState(ctx, &p, 0, nil)
		if err != nil {
			l.WithFields(logger.Fields{
				"error": err,
			}).Error("failed to fetch data from RPC")

		}

		return err
	})

	g.Go(func(context.Context) error {
		var err error
		if t.config.FetchTickFromStateView {
			poolTicks, err = t.getPoolTicksFromStateView(ctx, p, param)
			if err != nil {
				l.WithFields(logger.Fields{
					"error": err,
				}).Error("failed to call SC for pool ticks")
			}
			return err
		}

		poolTicks, err = t.getPoolTicks(ctx, p.Address)
		if err != nil {
			l.WithFields(logger.Fields{
				"error": err,
			}).Error("failed to query subgraph for pool ticks")
		}

		return err
	})

	if err := g.Wait(); err != nil {
		l.WithFields(logger.Fields{
			"error": err,
		}).Error("failed to fetch pool state")
		return entity.Pool{}, err
	}

	var ticks = make([]Tick, 0, len(poolTicks))
	for _, tickResp := range poolTicks {
		tick, err := transformTickRespToTick(tickResp)
		if err != nil {
			l.WithFields(logger.Fields{
				"error": err,
			}).Error("failed to transform tickResp to tick")
			continue
		}
		ticks = append(ticks, tick)
	}

	return t.withState(ctx, p, rpcData, hook, hookParam, ticks, param, prev, now, l)
}

// bootstrapWithoutLens bootstraps the pool without the lens and reads its ticks again at the block
// of its state, as FetchPoolTicks does when the lens is off: with the lens on, FetchPoolTicks
// leaves them as they are.
func (t *PoolTracker) bootstrapWithoutLens(ctx context.Context, p entity.Pool,
	param poolpkg.GetNewPoolStateParams) (entity.Pool, error) {
	p, err := t.bootstrapPool(ctx, p, param)
	if err != nil {
		return p, err
	}
	return t.refetchTicks(ctx, p)
}

var _ poolpkg.IPoolTrackerWithReset = (*PoolTracker)(nil)

// ResetPoolState drops the pool's state for its next update to read it whole through the lens, at
// a block no lower than block. Without the lens nothing can read it whole, and the pool is kept.
func (t *PoolTracker) ResetPoolState(p entity.Pool, block uint64) (entity.Pool, bool) {
	if !t.config.UseLens {
		return p, false
	}
	return tickspkg.WithoutState(p, block), true
}

// bootstrapFromLens reads the pool's price, liquidity and ticks through the lens, then the rest of
// its state, its fee and its hook's, at the same block. It returns the pool with the block the lens
// read it at.
func (t *PoolTracker) bootstrapFromLens(ctx context.Context, p entity.Pool, param poolpkg.GetNewPoolStateParams,
	block *big.Int, l logger.Logger) (entity.Pool, uint64, error) {
	prev, now := snapshotState(&p), NowFn()

	snap, err := t.snapshot(ctx, p, block)
	if err != nil {
		l.WithFields(logger.Fields{
			"error": err,
		}).Warn("failed to read pool through the lens")
		return entity.Pool{}, 0, err
	}

	rpcData, hook, hookParam, err := t.fetchOnchainState(ctx, &p, snap.block, nil)
	if err != nil {
		l.WithFields(logger.Fields{
			"error": err,
		}).Error("failed to fetch data from RPC")
		return entity.Pool{}, 0, err
	}
	if rpcData.Liquidity.Cmp(snap.liquidity) != 0 || int(*rpcData.Slot0.Tick) != snap.tick {
		return entity.Pool{}, 0, fmt.Errorf("pool %s at block %d: RPC and lens disagree on liquidity or tick",
			p.Address, snap.block)
	}
	rpcData.LensBlock = snap.block

	p, err = t.withState(ctx, p, rpcData, hook, hookParam, snap.ticks, param, prev, now, l)
	return p, snap.block, err
}

// withState resolves the hook's state over the fetched state and ticks and writes them into p, at
// rpcData.LensBlock when the lens read them.
func (t *PoolTracker) withState(ctx context.Context, p entity.Pool, rpcData *FetchRPCResult, hook Hook,
	hookParam *HookParam, ticks []Tick, param poolpkg.GetNewPoolStateParams, prev poolState, now int64,
	l logger.Logger) (entity.Pool, error) {
	if err := t.resolveHookState(ctx, hook, hookParam, rpcData, ticks); err != nil {
		l.WithFields(logger.Fields{
			"error": err,
		}).Error("failed to resolve hook state")
		return entity.Pool{}, err
	}
	// The hook names the pool's exchange on the pool hookParam points at, the caller's, not p.
	p.Exchange = hookParam.Pool.Exchange
	rpcData.TaxInfo = t.taxOf(ctx, hookParam, rpcData, prev, param.Logs, false)

	extraBytes, changed, err := buildExtra(hook, rpcData, ticks, prev, now)
	if err != nil {
		l.WithFields(logger.Fields{
			"error": err,
		}).Error("failed to marshal extra data")
		return entity.Pool{}, err
	}

	p.SwapFee = float64(rpcData.SwapFee)
	p.Timestamp = max(p.Timestamp, int64(lo.LastOrEmpty(param.Logs).BlockTimestamp))
	p.Reserves = rpcData.Reserves
	p.Extra = string(extraBytes)
	p.BlockNumber = max(p.BlockNumber, rpcData.LensBlock, lo.LastOrEmpty(param.Logs).BlockNumber)
	if changed {
		markActivity(hook, hookParam, &p)
	}

	l.Infof("Finish updating state of pool")
	return p, nil
}

func (t *PoolTracker) GetNewPoolState(ctx context.Context, p entity.Pool, param poolpkg.GetNewPoolStateParams) (entity.Pool, error) {
	return t.getNewPoolState(ctx, p, param.Logs, param.BlockHeaders, nil)
}

// GetNewPoolStateWithOverrides behaves like GetNewPoolState but reads all base pool state
// (slot0, liquidity, ticks) AND each hook's own state (dynamic-fee config, oracle/volatility
// data, ...) under the given eth_call state overrides (e.g. a pending tx's post-victim
// prestate), so the fee/config recomputed from the resulting Extra reflects that overridden
// state rather than the latest on-chain state. BlockHeaders is not threaded through since the
// override path isn't driven by a historical log window.
func (t *PoolTracker) GetNewPoolStateWithOverrides(ctx context.Context, p entity.Pool,
	params poolpkg.GetNewPoolStateWithOverridesParams) (entity.Pool, error) {
	return t.getNewPoolState(ctx, p, params.Logs, nil, params.Overrides)
}

var _ poolpkg.IPoolTrackerWithBootstrap = (*PoolTracker)(nil)

// NextBootstrapAt is when the guard would take the lens read of a pool still without state, its read
// declined or failed: it may see no log for a long time, and only an update gives it its state.
// 0 for a pool with its state, or with the lens off.
func (t *PoolTracker) NextBootstrapAt(p entity.Pool) int64 {
	if t.config.UseLens && !tickspkg.HasState(p) {
		return t.lensGuard.ReadyAt(p.Address, time.Unix(NowFn(), 0)).Unix()
	}
	return 0
}

// NextUpdateAt returns the unix time the hook wants the pool updated again, or 0. No RPC.
func (t *PoolTracker) NextUpdateAt(p entity.Pool) int64 {
	hook, hookParam, _ := t.newHook(&p, nil)
	if h, ok := hook.(HookWithSchedule); ok {
		return h.NextTrackAt(hookParam)
	}
	return 0
}

func (t *PoolTracker) getNewPoolState(ctx context.Context, p entity.Pool, logs []ethtypes.Log,
	blockHeaders map[uint64]entity.BlockHeader, overrides map[common.Address]gethclient.OverrideAccount,
) (entity.Pool, error) {
	// The lens cannot see state overrides, so a simulation keeps to the logs.
	if t.config.UseLens && overrides == nil && !tickspkg.HasState(p) {
		param := poolpkg.GetNewPoolStateParams{Logs: logs, BlockHeaders: blockHeaders}
		l := logger.WithFields(logger.Fields{"address": p.Address, "exchange": p.Exchange})
		return tickspkg.StateFromLens(ctx, t.lensGuard, p, param,
			func(ctx context.Context, block *big.Int) (entity.Pool, uint64, error) {
				return t.bootstrapFromLens(ctx, p, param, block, l)
			},
			func(ctx context.Context) (entity.Pool, error) {
				return t.bootstrapWithoutLens(ctx, p, param)
			},
			l), nil
	}

	ticksBasedPool, err := t.newTicksBasedPool(ctx, p, logs, overrides)
	if err != nil {
		logger.WithFields(logger.Fields{
			"address":  p.Address,
			"exchange": p.Exchange,
		}).Error(err.Error())
		return p, err
	}

	return t.updateState(ctx, p, ticksBasedPool, logs, blockHeaders, overrides)
}

// getPoolTicks
func (t *PoolTracker) getPoolTicks(ctx context.Context, poolAddress string) ([]ticklens.TickResp, error) {
	l := logger.WithFields(logger.Fields{
		"poolAddress": poolAddress,
		"dexID":       t.config.DexID,
	})

	allowSubgraphError := t.config.IsAllowSubgraphError()
	lastTickIdx := ""
	var ticks []ticklens.TickResp

	for {
		req := graphqlpkg.NewRequest(getPoolTicksQuery(allowSubgraphError, poolAddress, lastTickIdx))

		var resp struct {
			Ticks []ticklens.TickResp `json:"ticks"`
		}

		if err := t.graphqlClient.Run(ctx, req, &resp); err != nil {
			// Workaround at the moment to live with the error subgraph on Arbitrum
			if allowSubgraphError {
				if resp.Ticks == nil {
					l.WithFields(logger.Fields{
						"error":              err,
						"allowSubgraphError": allowSubgraphError,
					}).Error("failed to query subgraph")

					return nil, err
				}
			} else {
				l.WithFields(logger.Fields{
					"error":              err,
					"allowSubgraphError": allowSubgraphError,
				}).Error("failed to query subgraph")

				return nil, err
			}
		}

		if len(resp.Ticks) == 0 {
			break
		}

		ticks = append(ticks, resp.Ticks...)

		if len(resp.Ticks) < graphFirstLimit {
			break
		}

		lastTickIdx = resp.Ticks[len(resp.Ticks)-1].TickIdx
	}

	return ticks, nil
}

type stateViewTick struct {
	LiquidityGross        *uint256.Int
	LiquidityNet          *int256.Int
	FeeGrowthOutside0X128 *uint256.Int
	FeeGrowthOutside1X128 *uint256.Int
}

func (t *PoolTracker) getPoolTicksFromStateView(
	ctx context.Context,
	p entity.Pool,
	param poolpkg.GetNewPoolStateParams,
) ([]ticklens.TickResp, error) {
	l := logger.WithFields(logger.Fields{
		"poolAddress": p.Address,
		"dexID":       t.config.DexID,
	})

	var extra Extra
	if p.Extra != "" { // a pool the lister just added has no extra yet
		if err := json.Unmarshal([]byte(p.Extra), &extra); err != nil {
			return nil, fmt.Errorf("failed to unmarshal pool extra: %w", err)
		}
	}
	if extra.Extra == nil {
		extra.Extra = &uniswapv3.Extra{}
	}

	changedTicks, err := changedTicksFromLogs(common.HexToHash(p.Address), param.Logs)
	if err != nil {
		return nil, err
	}
	l.Infof("Fetch changed ticks %v", changedTicks)

	// A read without logs (a bootstrap or a resync), a pool never tracked with no stored ticks to patch, or more
	// changed ticks than are worth reading one by one reads every initialized tick. A tracked pool whose ticks are
	// all gone (drained) is patched from its logs like any other, rather than read in full on every event. Logs
	// that change no tick keep the stored ticks.
	changedTicksCount := len(changedTicks)
	neverTracked := p.Extra == "" || p.BlockNumber == 0
	switch {
	case len(param.Logs) == 0 || (len(extra.Ticks) == 0 && neverTracked) || changedTicksCount > maxChangedTicks:
		return t.readTicksFromStateView(ctx, p)
	case changedTicksCount == 0:
		return storedTickResps(extra.Ticks), nil
	}

	rpcRequest := t.ethrpcClient.NewRequest()
	rpcRequest.SetContext(ctx)

	stateViewTicks := make([]stateViewTick, changedTicksCount)
	tickWords := make([][32]byte, changedTicksCount)
	for i, tickIdx := range changedTicks {
		if t.useExtsload() {
			rpcRequest.AddCall(t.extsloadCall(tickSlot(stateSlot(common.HexToHash(p.Address)), tickIdx)), []any{&tickWords[i]})
			continue
		}
		rpcRequest.AddCall(&ethrpc.Call{
			ABI:    stateViewABI,
			Target: t.config.StateViewAddress,
			Method: "getTickInfo",
			Params: []any{common.HexToHash(p.Address), int32(tickIdx)},
		}, []any{&stateViewTicks[i]})
	}

	resp, err := rpcRequest.Aggregate()
	if err != nil {
		return nil, fmt.Errorf("failed to read %d changed ticks: %w", changedTicksCount, err)
	}
	if t.useExtsload() {
		for i := range stateViewTicks {
			stateViewTicks[i].LiquidityGross, stateViewTicks[i].LiquidityNet = decodeTickInfo(tickWords[i])
		}
	}

	resTicks := make(map[int64]stateViewTick, len(resp.Request.Calls))
	for i, tick := range stateViewTicks {
		resTicks[changedTicks[i]] = tick
	}

	combined := make([]ticklens.TickResp, 0, len(changedTicks)+len(extra.Ticks))
	for _, t := range extra.Ticks {
		if !slices.Contains(changedTicks, int64(t.Index)) { // unchanged, use old value
			combined = append(combined, ticklens.TickResp{
				TickIdx:        strconv.Itoa(t.Index),
				LiquidityGross: t.LiquidityGross.String(),
				LiquidityNet:   t.LiquidityNet.Dec(),
			})
		}
	}
	for _, tIdx := range changedTicks {
		tick := resTicks[tIdx]
		if tick.LiquidityNet == nil || tick.LiquidityNet.Sign() == 0 {
			// a changed tick consumed entirely (or never initialized) is dropped
			logger.Debugf("deleted tick %v %v", p.Address, tIdx)
			continue
		}
		// changed or newly initialized, use the read value
		combined = append(combined, ticklens.TickResp{
			TickIdx:        strconv.FormatInt(tIdx, 10),
			LiquidityGross: tick.LiquidityGross.String(),
			LiquidityNet:   tick.LiquidityNet.Dec(),
		})
	}

	// Sort the ticks because function NewTickListDataProvider needs
	sort.SliceStable(combined, func(i, j int) bool {
		iTick, _ := strconv.Atoi(combined[i].TickIdx)
		jTick, _ := strconv.Atoi(combined[j].TickIdx)

		return iTick < jTick
	})

	return combined, nil
}

func transformTickRespToTick(tickResp ticklens.TickResp) (Tick, error) {
	liquidityGross, err := uint256.FromDecimal(tickResp.LiquidityGross)
	if err != nil {
		return Tick{}, fmt.Errorf("can not convert liquidityGross string to bigInt, tick: %v", tickResp.TickIdx)
	}

	liquidityNet, err := int256.FromDec(tickResp.LiquidityNet)
	if err != nil {
		return Tick{}, fmt.Errorf("can not convert liquidityNet string to bigInt, tick: %v", tickResp.TickIdx)
	}

	tickIdx, err := strconv.Atoi(tickResp.TickIdx)
	if err != nil {
		return Tick{}, fmt.Errorf("can not convert tickIdx string to int, tick: %v", tickResp.TickIdx)
	}

	return Tick{
		Index:          tickIdx,
		LiquidityGross: liquidityGross,
		LiquidityNet:   liquidityNet,
	}, nil
}

func (t *PoolTracker) FetchPoolTicks(ctx context.Context, p entity.Pool) (entity.Pool, error) {
	// The lens read the ticks at the block it read the state, which is what reading them again is
	// for; a bootstrap that fell back from the lens read them again itself.
	if t.config.UseLens {
		return p, nil
	}
	return t.refetchTicks(ctx, p)
}

// refetchTicks reads the pool's stored ticks again at the block of its state.
func (t *PoolTracker) refetchTicks(ctx context.Context, p entity.Pool) (entity.Pool, error) {
	// Extract current ticks from entity pool extra
	var extra Extra
	if len(p.Extra) > 0 {
		err := json.Unmarshal([]byte(p.Extra), &extra)
		if err != nil {
			return entity.Pool{}, err
		}
	}

	ticks := map[int]struct{}{}
	for _, tick := range extra.Ticks {
		ticks[tick.Index] = struct{}{}
	}

	ticksToRefetch := make([]int, 0, len(ticks))
	for tickIdx := range ticks {
		ticksToRefetch = append(ticksToRefetch, tickIdx)
	}

	if len(ticksToRefetch) == 0 {
		return p, nil
	}

	refetchedTicks, err := t.queryRPCTicksByIndexes(ctx, p.Address, ticksToRefetch, p.BlockNumber, nil)
	if err != nil {
		return entity.Pool{}, err
	}

	// convert back to uniswap v4 ticks
	entityPoolTicks := make([]Tick, 0, len(refetchedTicks))
	for _, tick := range refetchedTicks {
		// skip uninitialized ticks
		if tick.LiquidityGross.Sign() == 0 {
			continue
		}

		entityPoolTicks = append(entityPoolTicks, Tick{
			Index:          tick.TickIdx,
			LiquidityGross: tick.LiquidityGross,
			LiquidityNet:   tick.LiquidityNet,
		})
	}

	// Sort the ticks by tick index
	sort.Slice(entityPoolTicks, func(i, j int) bool {
		return entityPoolTicks[i].Index < entityPoolTicks[j].Index
	})

	extra.Ticks = entityPoolTicks

	extraBytes, err := json.Marshal(extra)
	if err != nil {
		logger.WithFields(logger.Fields{
			"error": err,
		}).Error("failed to marshal extra data")
		return entity.Pool{}, err
	}

	p.Extra = string(extraBytes)
	p.Timestamp = time.Now().Unix()

	return p, nil
}

func (t *PoolTracker) newTicksBasedPool(
	ctx context.Context,
	p entity.Pool,
	logs []ethtypes.Log,
	overrides map[common.Address]gethclient.OverrideAccount,
) (tickspkg.TicksBasedPool, error) {
	l := logger.WithFields(logger.Fields{
		"address":  p.Address,
		"exchange": p.Exchange,
	})

	ticksBasedPool, err := tickspkg.NewTicksBasedPool(p)
	if err != nil {
		l.WithFields(logger.Fields{
			"error": err,
		}).Error("failed to transform entity pool to ticks based pool")
		return ticksBasedPool, err
	}
	held := ticksBasedPool.Holds(logs, p.BlockNumber)

	// Ticks are read whole at the batch's block, never at one older than the pool's own: logs that
	// arrive late, from a retry or a backfill of a gap, would otherwise put the ticks they touch back
	// to their values at that older block; a reorg is read at its own blocks (see tickspkg.ReadBlock).
	// A simulation under overrides reads where it asks.
	blockNumber := eth.GetBlockNumberFromLogs(logs)
	if overrides == nil {
		blockNumber = tickspkg.ReadBlock(logs, held)
	}
	ticksBasedPool.BlockNumber = blockNumber

	ticks, err := t.fetchTicksFromLogs(ctx, p.Address, logs, blockNumber, overrides)
	if err != nil {
		l.WithFields(logger.Fields{
			"error": err,
		}).Error("failed to FetchTicksFromLogs")
		return ticksBasedPool, err
	}

	if len(ticks) == 0 {
		return ticksBasedPool, nil
	}

	if err := tickspkg.ValidatePoolTicks(ticksBasedPool, ticks); err != nil {
		l.WithFields(logger.Fields{
			"numTicks": len(ticks),
			"error":    err,
		}).Warn("invalid pool ticks data after fetching ticks from logs")

		l.WithFields(logger.Fields{
			"numTicks": len(ticksBasedPool.Ticks),
		}).Info("fetch all ticks for pool")

		// The lens cannot see state overrides, so a simulation keeps reading ticks one by one.
		// Through the guard, so the update never waits for the lens: when the guard declines the
		// read, or it fails, the stored ticks are refetched as without the lens.
		if t.config.UseLens && overrides == nil {
			ran, err := t.lensGuard.Try(ctx, p.Address, func(ctx context.Context) error {
				return t.replaceTicksFromLens(ctx, p, &ticksBasedPool)
			})
			if ran && err == nil {
				return ticksBasedPool, nil
			}
			l.WithFields(logger.Fields{
				"ran":   ran,
				"error": err,
			}).Warn("ticks not read through the lens; refetching the stored ones")
		}

		ticks, err = t.fetchAllTicksForPool(ctx, ticksBasedPool, ticks, overrides)
		if err != nil {
			l.WithFields(logger.Fields{
				"error": err,
			}).Error("failed to fetch all ticks")

			return ticksBasedPool, err
		}

		if err := tickspkg.ValidateAllPoolTicks(ticksBasedPool, ticks); err != nil {
			l.WithFields(logger.Fields{
				"numTicks": len(ticks),
				"error":    err,
			}).Warnf("invalid pool ticks data after fetching all ticks stored in pool")
		}
	}

	for _, tick := range ticks {
		ticksBasedPool.Ticks[tick.TickIdx] = tick
	}

	return ticksBasedPool, nil
}

// replaceTicksFromLens reads every initialized tick of the pool at its block through the lens and
// replaces its set with them. Refetching the stored indices cannot find a tick the stored set never
// had; the lens reads them all, and checks them against the pool's liquidity.
func (t *PoolTracker) replaceTicksFromLens(ctx context.Context, p entity.Pool,
	ticksBasedPool *tickspkg.TicksBasedPool) error {
	snap, err := t.snapshot(ctx, p, new(big.Int).SetUint64(ticksBasedPool.BlockNumber))
	if err != nil {
		return err
	}
	ticksBasedPool.Ticks = make(map[int]tickspkg.Tick, len(snap.ticks))
	for _, tick := range snap.ticks {
		ticksBasedPool.Ticks[tick.Index] = tickspkg.Tick{
			TickIdx:        tick.Index,
			LiquidityGross: tick.LiquidityGross,
			LiquidityNet:   tick.LiquidityNet,
		}
	}
	ticksBasedPool.LensBlock = max(ticksBasedPool.LensBlock, snap.block)
	return nil
}

func (t *PoolTracker) fetchTicksFromLogs(
	ctx context.Context,
	address string,
	logs []ethtypes.Log,
	blockNumber uint64,
	overrides map[common.Address]gethclient.OverrideAccount,
) ([]tickspkg.Tick, error) {
	l := logger.WithFields(logger.Fields{
		"address": address,
	})

	if len(logs) == 0 {
		return nil, nil
	}

	tickIndexes, err := t.getTickIndexesFromLogs(logs)
	if err != nil {
		l.WithFields(logger.Fields{
			"error": err,
		}).Error("failed to getTickIndexesFromEvents")
		return nil, err
	}

	if len(tickIndexes) == 0 {
		return nil, nil
	}

	return t.queryRPCTicksByIndexes(ctx, address, tickIndexes, blockNumber, overrides)
}

// getTickIndexesFromLogs returns all tick indexes from logs.
func (t *PoolTracker) getTickIndexesFromLogs(logs []ethtypes.Log) ([]int, error) {
	tickSet := make(map[int]struct{})
	for _, event := range logs {
		if len(event.Topics) == 0 || valueobject.IsZeroAddress(event.Address) {
			continue
		}

		switch event.Topics[0] {
		case poolManagerABI.Events["ModifyLiquidity"].ID:
			if len(event.Data) == 0 { // UnpackLog skips empty data, which would leave the integers zero
				return nil, uniswapv3.ErrMalformedLog
			}
			var mint modifyLiquidityEvent
			if err := ethrpcabi.UnpackLog(&poolManagerABI, &mint, "ModifyLiquidity", &event); err != nil {
				logger.WithFields(logger.Fields{
					"event": event,
					"error": err,
				}).Error("failed to parse ModifyLiquidity event")
				return nil, err
			}

			tickSet[int(mint.TickLower)] = struct{}{}
			tickSet[int(mint.TickUpper)] = struct{}{}

		default:
			metrics.IncrUnprocessedEventTopic(DexType, event.Topics[0].Hex())
		}
	}

	ticks := make([]int, 0, len(tickSet))
	for tick := range tickSet {
		ticks = append(ticks, tick)
	}

	return ticks, nil
}

// queryRPCTicksByIndexes returns ticks data of `tickIndexes` in pool `address` at `blockNumber`.
// If `blockNumber` == 0, it returns the latest ticks data.
func (t *PoolTracker) queryRPCTicksByIndexes(
	ctx context.Context, address string, tickIndexes []int, blockNumber uint64,
	overrides map[common.Address]gethclient.OverrideAccount,
) ([]tickspkg.Tick, error) {
	if len(tickIndexes) <= tickChunkSize {
		return t.queryRPCTicksByChunk(ctx, address, tickIndexes, blockNumber, overrides)
	}

	totalTicks := len(tickIndexes)
	ticks := make([]tickspkg.Tick, 0, totalTicks)
	for i := 0; i < totalTicks; i += tickChunkSize {
		toIdx := min(i+tickChunkSize, totalTicks)

		newTicks, err := t.queryRPCTicksByChunk(ctx, address, tickIndexes[i:toIdx], blockNumber, overrides)
		if err != nil {
			return nil, err
		}

		ticks = append(ticks, newTicks...)
	}

	return ticks, nil
}

// queryRPCTicksByChunk returns univ4 Ticks data.
func (t *PoolTracker) queryRPCTicksByChunk(
	ctx context.Context, addr string, ticks []int, blockNumber uint64,
	overrides map[common.Address]gethclient.OverrideAccount,
) ([]tickspkg.Tick, error) {
	tickResponses := make([]TicksResp, len(ticks))
	ticksRequest := t.ethrpcClient.NewRequest()
	ticksRequest.SetContext(ctx)
	ticksRequest.SetOverrides(overrides)
	if blockNumber > 0 {
		var blockNumberBI big.Int
		blockNumberBI.SetUint64(blockNumber)
		ticksRequest.SetBlockNumber(&blockNumberBI)
	}

	tickWords := make([][32]byte, len(ticks))
	for id, tick := range ticks {
		if t.useExtsload() {
			ticksRequest.AddCall(t.extsloadCall(tickSlot(stateSlot(common.HexToHash(addr)), int64(tick))), []any{&tickWords[id]})
			continue
		}
		ticksRequest.AddCall(&ethrpc.Call{
			ABI:    stateViewABI,
			Target: t.config.StateViewAddress,
			Method: "getTickLiquidity",
			Params: []any{stringToBytes32(addr), int32(tick)},
		}, []any{&tickResponses[id]})
	}

	l := logger.WithFields(logger.Fields{
		"address": addr,
	})

	l.WithFields(logger.Fields{
		"len":   len(ticksRequest.Calls),
		"ticks": ticks,
	}).Debug("fetching ticks")

	if _, err := ticksRequest.Aggregate(); err != nil {
		if blockNumber > 0 && tickspkg.IsMissingTrieNodeError(err) {
			// Re-query ticks data with latest block number
			return t.queryRPCTicksByChunk(ctx, addr, ticks, 0, overrides)
		}

		logger.WithFields(logger.Fields{
			"error": err,
		}).Error("failed to process aggregate to get ticks")
		return nil, err
	}

	if t.useExtsload() {
		for id := range tickResponses {
			tickResponses[id].LiquidityGross, tickResponses[id].LiquidityNet = decodeTickInfo(tickWords[id])
		}
	}

	result := make([]tickspkg.Tick, len(ticks))
	for id, tickResponse := range tickResponses {
		result[id] = tickspkg.Tick{
			TickIdx:        ticks[id],
			LiquidityGross: tickResponse.LiquidityGross,
			LiquidityNet:   tickResponse.LiquidityNet,
		}
	}

	return result, nil
}

func (t *PoolTracker) fetchAllTicksForPool(
	ctx context.Context,
	pool tickspkg.TicksBasedPool,
	ticksFromLogs []tickspkg.Tick,
	overrides map[common.Address]gethclient.OverrideAccount,
) ([]tickspkg.Tick, error) {
	isTickFromLogs := map[int]struct{}{}
	lo.ForEach(ticksFromLogs, func(item tickspkg.Tick, index int) {
		isTickFromLogs[item.TickIdx] = struct{}{}
	})

	tickIdsFromPool := make([]int, 0, len(pool.Ticks))
	for tickIdx := range pool.Ticks {
		if _, ok := isTickFromLogs[tickIdx]; !ok {
			tickIdsFromPool = append(tickIdsFromPool, tickIdx)
		}
	}

	ticksFromPool, err := t.queryRPCTicksByIndexes(ctx, pool.Address, tickIdsFromPool, pool.BlockNumber, overrides)
	if err != nil {
		return nil, err
	}

	ticksMap := make(map[int]tickspkg.Tick)
	for _, tick := range ticksFromPool {
		ticksMap[tick.TickIdx] = tick
	}
	for _, tick := range ticksFromLogs {
		ticksMap[tick.TickIdx] = tick
	}

	return lo.Values(ticksMap), nil
}

func (t *PoolTracker) updateState(
	ctx context.Context,
	p entity.Pool,
	ticksBasedPool tickspkg.TicksBasedPool,
	logs []ethtypes.Log,
	blockHeaders map[uint64]entity.BlockHeader,
	overrides map[common.Address]gethclient.OverrideAccount,
) (entity.Pool, error) {
	l := logger.WithFields(logger.Fields{
		"poolAddress": p.Address,
	})

	entityPoolTicks := make([]Tick, 0, len(ticksBasedPool.Ticks))
	for _, tick := range ticksBasedPool.Ticks {
		// skip uninitialized ticks
		if tick.LiquidityGross.Sign() == 0 {
			continue
		}

		entityPoolTicks = append(entityPoolTicks, Tick{
			Index:          tick.TickIdx,
			LiquidityGross: tick.LiquidityGross,
			LiquidityNet:   tick.LiquidityNet,
		})
	}

	// Sort the ticks by tick index
	sort.Slice(entityPoolTicks, func(i, j int) bool {
		return entityPoolTicks[i].Index < entityPoolTicks[j].Index
	})

	prev, now := snapshotState(&p), NowFn()

	// Always fetch scalar state at latest, never at this batch's own block: see the
	// comment on the equivalent fetch in uniswap/v3/pool_tracker.go's updateState.
	rpcState, hook, hookParam, err := t.fetchOnchainState(ctx, &p, 0, overrides)
	if err != nil {
		l.WithFields(logger.Fields{
			"error": err,
		}).Error("failed to fetch state from RPC")
		return p, err
	} else if rpcState.Slot0.SqrtPriceX96.Sign() == 0 {
		l.Error("sqrtPriceX96 is 0")
		return p, errors.New("sqrtPriceX96 is 0")
	}

	if err := t.resolveHookState(ctx, hook, hookParam, rpcState, entityPoolTicks); err != nil {
		l.WithFields(logger.Fields{
			"error": err,
		}).Error("failed to resolve hook state")
		return p, err
	}

	rpcState.TaxInfo = t.taxOf(ctx, hookParam, rpcState, prev, logs, len(overrides) > 0)
	rpcState.LensBlock = ticksBasedPool.LensBlock
	extraBytes, changed, err := buildExtra(hook, rpcState, entityPoolTicks, prev, now)
	if err != nil {
		l.WithFields(logger.Fields{
			"error": err,
		}).Error("failed to marshal extra data")
		return p, err
	}

	p.SwapFee = float64(rpcState.SwapFee)
	p.Timestamp = tickspkg.EstimateLastActivityTime(&p, logs, blockHeaders)
	p.Reserves = rpcState.Reserves
	p.Extra = string(extraBytes)
	p.BlockNumber = max(p.BlockNumber, lo.LastOrEmpty(logs).BlockNumber)
	if changed {
		markActivity(hook, hookParam, &p)
	}

	return p, nil
}

func stringToBytes32(str string) [32]byte {
	var result [32]byte
	// If the string is hex encoded (starts with 0x), decode it first
	if strings.HasPrefix(str, "0x") {
		decoded, _ := hex.DecodeString(str[2:])
		copy(result[:], decoded)
	} else {
		copy(result[:], str)
	}
	return result
}
