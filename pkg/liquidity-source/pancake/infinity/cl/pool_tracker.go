package cl

import (
	"context"
	"fmt"
	"math/big"
	"slices"
	"sort"
	"strconv"
	"time"

	"github.com/KyberNetwork/ethrpc"
	ethabi "github.com/KyberNetwork/ethrpc/abi"
	"github.com/KyberNetwork/int256"
	"github.com/KyberNetwork/logger"
	"github.com/ethereum/go-ethereum/common"
	ethtypes "github.com/ethereum/go-ethereum/core/types"
	"github.com/goccy/go-json"
	"github.com/holiman/uint256"
	"github.com/pkg/errors"
	"github.com/samber/lo"
	"github.com/sourcegraph/conc/pool"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/pancake/infinity/shared"
	uniswapv3 "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/uniswap/v3"
	tickspkg "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/uniswap/v3/ticks"
	uniswapv4 "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/uniswap/v4"
	poolpkg "github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	pooltrack "github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool/tracker"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/ephemeral"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/eth"
	graphqlpkg "github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/graphql"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/metrics"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/ticklens"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/valueobject"
)

var _ = pooltrack.RegisterFactoryCEG0(DexType, NewPoolTracker)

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
) *PoolTracker {
	return &PoolTracker{
		config:        config,
		ethrpcClient:  ethrpcClient,
		graphqlClient: graphqlClient,
		lensGuard:     ephemeral.NewGuard(config.LensGuard),
	}
}

var _ poolpkg.IPoolTrackerWithSchedule = (*PoolTracker)(nil)

// NextUpdateAt returns the unix time the hook wants the pool updated again, or 0. No RPC.
func (t *PoolTracker) NextUpdateAt(p entity.Pool) int64 {
	var staticExtra StaticExtra
	if err := json.Unmarshal([]byte(p.StaticExtra), &staticExtra); err != nil {
		return 0
	}
	cfg := *t.config
	cfg.StableHookFactories = nil // keep GetHook from classifying stable hooks on-chain
	hookParam := &HookParam{Cfg: &cfg, RpcClient: t.ethrpcClient, Pool: &p}
	hook, _ := GetHook(staticExtra.HooksAddress, hookParam)
	if h, ok := hook.(HookWithSchedule); ok {
		return h.NextTrackAt(hookParam)
	}
	return 0
}

// fetchOnchainState fetches liquidity/slot0 via RPC and constructs the hook.
// It deliberately stops short of hook.GetReserves/Track/GetExchange — see
// resolveHookState's doc comment for why those must run only once ticks are
// known.
func (t *PoolTracker) fetchOnchainState(
	ctx context.Context, p *entity.Pool, blockNumber uint64,
) (*FetchRPCResult, Hook, *HookParam, error) {
	var staticExtra StaticExtra
	var hookAddress common.Address
	if err := json.Unmarshal([]byte(p.StaticExtra), &staticExtra); err != nil {
		return nil, nil, nil, err
	} else {
		hookAddress = staticExtra.HooksAddress
	}

	var bBlockNumber *big.Int
	if blockNumber > 0 {
		bBlockNumber = big.NewInt(int64(blockNumber))
	}
	result := &FetchRPCResult{
		TickSpacing: staticExtra.TickSpacing,
	}
	hookParam := &HookParam{Cfg: t.config, RpcClient: t.ethrpcClient, Pool: p, BlockNumber: bBlockNumber}
	hook, _ := GetHook(hookAddress, hookParam)

	res, err := t.ethrpcClient.NewRequest().SetContext(ctx).SetBlockNumber(bBlockNumber).AddCall(&ethrpc.Call{
		ABI:    shared.CLPoolManagerABI,
		Target: t.config.CLPoolManagerAddress,
		Method: shared.CLPoolManagerMethodGetLiquidity,
		Params: []any{common.HexToHash(p.Address)},
	}, []any{&result.Liquidity}).AddCall(&ethrpc.Call{
		ABI:    shared.CLPoolManagerABI,
		Target: t.config.CLPoolManagerAddress,
		Method: shared.CLPoolManagerMethodGetSlot0,
		Params: []any{common.HexToHash(p.Address)},
	}, []any{&result.Slot0}).Aggregate()
	if err != nil {
		return result, hook, hookParam, err
	}
	if res.BlockNumber != nil && res.BlockNumber.IsUint64() && res.BlockNumber.Sign() > 0 {
		result.StateBlock = res.BlockNumber.Uint64()
		// With no block asked for, the hook reads below get the block of the state read above. A hook
		// that does not pass HookParam.BlockNumber to its own calls still reads at latest.
		if blockNumber == 0 {
			hookParam.BlockNumber = res.BlockNumber
		}
	}

	protocolFee, lpFee := uint64(result.Slot0.ProtocolFee&_MASK12), uint64(result.Slot0.LpFee)
	if shared.IsDynamicFee(staticExtra.Fee) {
		lpFee = uint64(hook.GetDynamicFee(ctx, hookParam, uint32(lpFee)))
		result.Slot0.LpFee = uint32(lpFee) // the LP fee Extra.pF combines the protocol fee with
	}
	// https://github.com/pancakeswap/infinity-core/blob/6d0b5ee/src/libraries/ProtocolFeeLibrary.sol#L52
	result.SwapFee = uint32(protocolFee + lpFee - (protocolFee * lpFee / 1_000_000))

	return result, hook, hookParam, nil
}

// resolveHookState finalizes hookParam.Pool.Reserves and runs hook.Track.
// Mirrors uniswap-v4's PoolTracker.resolveHookState: some hooks' Track reads
// Pool.Reserves as an input, while others' GetReserves reads data Track just
// produced (e.g. the stable hook here pulls balances out of Track's
// HookExtra output, fetched in the same RPC batch, to avoid a duplicate
// round-trip). Both are satisfied with a single GetReserves call: seed
// Reserves with the tick-based estimate (pure math, no RPC) before Track,
// then call hook.GetReserves once afterward and let it override the
// estimate when the hook has a more accurate source.
func (t *PoolTracker) resolveHookState(
	ctx context.Context, hook Hook, hookParam *HookParam, result *FetchRPCResult, ticks []Tick,
) ([]Tick, error) {
	// v4 estimate: EstimateReservesFromTicksU256 truncates in float64 and drifts from it
	reserve0, reserve1 := uniswapv4.EstimateReservesFromTicks(result.Slot0.SqrtPriceX96, ticks)
	hookParam.Pool.Reserves = entity.PoolReserves{reserve0.String(), reserve1.String()}

	// Track reads this update's state (auto-calibration quotes it against the no-fee simulator),
	// with the hook state of the last update.
	hookParam.Pool.SwapFee = float64(result.SwapFee)
	var prior Extra
	if hookParam.Pool.Extra != "" {
		_ = json.Unmarshal([]byte(hookParam.Pool.Extra), &prior)
	}
	extra := result.toExtra(ticks, 0)
	extra.HookExtra = prior.HookExtra
	if extraBytes, err := json.Marshal(extra); err == nil {
		hookParam.Pool.Extra = string(extraBytes)
	}

	var err error
	if result.HookExtra, err = hook.Track(ctx, hookParam); err != nil {
		return nil, err
	}
	hookParam.Pool.Exchange = hook.GetExchange()
	if h, ok := hook.(HookWithTicks); ok {
		result.Liquidity, ticks = h.Ticks(int(result.Slot0.Tick))
		reserve0, reserve1 = uniswapv4.EstimateReservesFromTicks(result.Slot0.SqrtPriceX96, ticks)
		hookParam.Pool.Reserves = entity.PoolReserves{reserve0.String(), reserve1.String()}
	}

	hookParam.HookExtra = result.HookExtra
	hookReserves, err := hook.GetReserves(ctx, hookParam)
	if err != nil {
		return nil, err
	}
	if hookReserves != nil {
		hookParam.Pool.Reserves = hookReserves
	}
	result.Reserves = rescaleNativeReserves(valueobject.ChainID(hookParam.Cfg.ChainID), hookParam.Pool)
	return ticks, nil
}

// hookOwnsTicks reports whether the pool's hook is a HookWithTicks, so the PoolManager's ticks are never read.
func (t *PoolTracker) hookOwnsTicks(p entity.Pool) bool {
	var staticExtra StaticExtra
	if err := json.Unmarshal([]byte(p.StaticExtra), &staticExtra); err != nil {
		return false
	}
	hook, _ := GetHook(staticExtra.HooksAddress, &HookParam{Cfg: t.config, Pool: &p})
	_, ok := hook.(HookWithTicks)
	return ok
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
		if isNative && i < len(reserves) && chainID == valueobject.ChainIDArc {
			if amount, err := uint256.FromDecimal(reserves[i]); err == nil {
				reserves[i] = amount.Div(amount, arcNativeScale).Dec()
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

	l.Info("Start getting new state of pancake-infinity-cl pool")

	if t.hookOwnsTicks(p) {
		return t.GetNewPoolState(ctx, p, param)
	}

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
	)

	g := pool.New().WithContext(ctx)
	g.Go(func(context.Context) error {
		var err error
		rpcData, hook, hookParam, err = t.fetchOnchainState(ctx, &p, 0)
		if err != nil {
			l.WithFields(logger.Fields{
				"error": err,
			}).Error("failed to fetch data from RPC")

		}

		return err
	})

	g.Go(func(context.Context) error {
		var err error
		if t.config.FetchTickFromRPC {
			poolTicks, err = t.getPoolTicksFromRPC(ctx, p, param)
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

	return t.withState(ctx, p, rpcData, hook, hookParam, ticks, param, 0, l)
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

var _ poolpkg.IPoolTrackerWithBootstrap = (*PoolTracker)(nil)

// NextBootstrapAt is when the guard would take the lens read of a pool still without state, its read
// declined or failed: it may see no log for a long time, and only an update gives it its state.
// 0 for a pool with its state, or with the lens off.
func (t *PoolTracker) NextBootstrapAt(p entity.Pool) int64 {
	if t.config.UseLens && !tickspkg.HasState(p) {
		return t.lensGuard.ReadyAt(p.Address, time.Now()).Unix()
	}
	return 0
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
	snap, err := t.snapshot(ctx, p.Address, block)
	if err != nil {
		l.WithFields(logger.Fields{
			"error": err,
		}).Warn("failed to read pool through the lens")
		return entity.Pool{}, 0, err
	}

	rpcData, hook, hookParam, err := t.fetchOnchainState(ctx, &p, snap.block)
	if err != nil {
		l.WithFields(logger.Fields{
			"error": err,
		}).Error("failed to fetch data from RPC")
		return entity.Pool{}, 0, err
	}
	if !rpcData.Liquidity.Eq(snap.liquidity) || int(rpcData.Slot0.Tick) != snap.tick {
		return entity.Pool{}, 0, fmt.Errorf("pool %s at block %d: RPC and lens disagree on liquidity or tick",
			p.Address, snap.block)
	}
	// The stored spacing comes from the pool key the pool factory decoded, which the simulator steps
	// ticks by; the lens read it from CLPoolManager's copy of the key.
	if rpcData.TickSpacing != snap.tickSpacing {
		return entity.Pool{}, 0, fmt.Errorf("pool %s: stored tick spacing %d, CLPoolManager's %d",
			p.Address, rpcData.TickSpacing, snap.tickSpacing)
	}

	p, err = t.withState(ctx, p, rpcData, hook, hookParam, snap.ticks, param, snap.block, l)
	return p, snap.block, err
}

// withState resolves the hook's state over the fetched state and ticks and writes them into p.
// lensBlock is the block the lens read the state and ticks whole at, 0 when they came another way.
func (t *PoolTracker) withState(ctx context.Context, p entity.Pool, rpcData *FetchRPCResult, hook Hook,
	hookParam *HookParam, ticks []Tick, param poolpkg.GetNewPoolStateParams, lensBlock uint64,
	l logger.Logger) (entity.Pool, error) {
	ticks, err := t.resolveHookState(ctx, hook, hookParam, rpcData, ticks)
	if err != nil {
		l.WithFields(logger.Fields{
			"error": err,
		}).Error("failed to resolve hook state")
		return entity.Pool{}, err
	}
	// The hook names the pool's exchange on the pool hookParam points at, the caller's, not p.
	p.Exchange = hookParam.Pool.Exchange

	extraBytes, err := json.Marshal(rpcData.toExtra(ticks, lensBlock))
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
	p.BlockNumber = max(p.BlockNumber, lensBlock, lo.LastOrEmpty(param.Logs).BlockNumber)

	l.Infof("Finish updating state of pool")
	return p, nil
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

type rpcTick struct {
	Data struct {
		LiquidityGross        *uint256.Int
		LiquidityNet          *int256.Int
		FeeGrowthOutside0X128 *uint256.Int
		FeeGrowthOutside1X128 *uint256.Int
	}
}

func (t *PoolTracker) getPoolTicksFromRPC(
	ctx context.Context,
	p entity.Pool,
	param poolpkg.GetNewPoolStateParams,
) ([]ticklens.TickResp, error) {
	l := logger.WithFields(logger.Fields{
		"poolAddress": p.Address,
		"dexID":       t.config.DexID,
	})

	var extra Extra
	if p.Extra != "" {
		if err := json.Unmarshal([]byte(p.Extra), &extra); err != nil {
			return nil, err
		}
	}

	changedTicks := ticklens.GetChangedTicks(param.Logs)
	l.Infof("Fetch changed ticks %v", changedTicks)

	changedTicksCount := len(changedTicks)
	if changedTicksCount == 0 || changedTicksCount > maxChangedTicks {
		return nil, ErrTooManyChangedTicks
	}

	rpcRequest := t.ethrpcClient.NewRequest()
	rpcRequest.SetContext(ctx)

	rpcTicks := make([]rpcTick, changedTicksCount)
	for i, tickIdx := range changedTicks {
		rpcRequest.AddCall(&ethrpc.Call{
			ABI:    shared.CLPoolManagerABI,
			Target: t.config.CLPoolManagerAddress,
			Method: shared.CLPoolManagerMethodGetPoolTickInfo,
			Params: []any{common.HexToHash(p.Address), int32(tickIdx)},
		}, []any{&rpcTicks[i]})
	}

	resp, err := rpcRequest.Aggregate()
	if err != nil {
		return nil, err
	}

	resTicks := make(map[int64]rpcTick, len(resp.Request.Calls))
	for i, tick := range rpcTicks {
		resTicks[changedTicks[i]] = tick
	}

	combined := make([]ticklens.TickResp, 0, len(changedTicks)+len(extra.Ticks))
	for _, t := range extra.Ticks {
		tIdx := int64(t.Index)
		if slices.Contains(changedTicks, tIdx) {
			tick := resTicks[tIdx]
			if tick.Data.LiquidityNet == nil || tick.Data.LiquidityNet.Sign() == 0 {
				// some changed ticks might be consumed entirely, delete them
				logger.Debugf("deleted tick %v %v", p.Address, t)
				continue
			}

			// changed, use new value
			combined = append(combined, ticklens.TickResp{
				TickIdx:        strconv.FormatInt(tIdx, 10),
				LiquidityGross: tick.Data.LiquidityGross.Dec(),
				LiquidityNet:   tick.Data.LiquidityNet.Dec(),
			})
		} else {
			// use old value
			combined = append(combined, ticklens.TickResp{
				TickIdx:        strconv.Itoa(t.Index),
				LiquidityGross: t.LiquidityGross.Dec(),
				LiquidityNet:   t.LiquidityNet.Dec(),
			})
		}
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

func (t *PoolTracker) GetNewPoolState(ctx context.Context, p entity.Pool, param poolpkg.GetNewPoolStateParams) (entity.Pool, error) {
	if t.hookOwnsTicks(p) {
		return t.updateState(ctx, p, tickspkg.TicksBasedPool{}, param.Logs, param.BlockHeaders)
	}

	if t.config.UseLens && !tickspkg.HasState(p) {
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

	ticksBasedPool, err := t.newTicksBasedPool(ctx, p, param.Logs)
	if err != nil {
		logger.WithFields(logger.Fields{
			"address":  p.Address,
			"exchange": p.Exchange,
		}).Error(err.Error())
		return p, err
	}

	return t.updateState(ctx, p, ticksBasedPool, param.Logs, param.BlockHeaders)
}

func (t *PoolTracker) newTicksBasedPool(
	ctx context.Context,
	p entity.Pool,
	logs []ethtypes.Log,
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
	// to their values at that older block, below a lens snapshot that already holds newer ones. A
	// reorg is read at its own blocks (see tickspkg.ReadBlock).
	blockNumber := tickspkg.ReadBlock(logs, held)
	ticksBasedPool.BlockNumber = blockNumber

	ticks, err := t.fetchTicksFromLogs(ctx, p.Address, logs, blockNumber)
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

		// Through the guard, so the update never waits for the lens: when the guard declines the
		// read, or it fails, the stored ticks are refetched as without the lens.
		if t.config.UseLens {
			ran, err := t.lensGuard.Try(ctx, p.Address, func(ctx context.Context) error {
				return t.replaceTicksFromLens(ctx, &ticksBasedPool)
			})
			if ran && err == nil {
				return ticksBasedPool, nil
			}
			l.WithFields(logger.Fields{
				"ran":   ran,
				"error": err,
			}).Warn("ticks not read through the lens; refetching the stored ones")
		}

		ticks, err = t.fetchAllTicksForPool(ctx, ticksBasedPool, ticks)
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
func (t *PoolTracker) replaceTicksFromLens(ctx context.Context, ticksBasedPool *tickspkg.TicksBasedPool) error {
	snap, err := t.snapshot(ctx, ticksBasedPool.Address, new(big.Int).SetUint64(ticksBasedPool.BlockNumber))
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

	return t.queryRPCTicksByIndexes(ctx, address, tickIndexes, blockNumber)
}

// getTickIndexesFromLogs returns all tick indexes from logs.
func (t *PoolTracker) getTickIndexesFromLogs(logs []ethtypes.Log) ([]int, error) {
	tickSet := make(map[int]struct{})
	for _, event := range logs {
		if len(event.Topics) == 0 || eth.IsZeroAddress(event.Address) {
			continue
		}

		switch event.Topics[0] {
		case shared.CLPoolManagerABI.Events["ModifyLiquidity"].ID:
			if len(event.Data) == 0 { // UnpackLog skips empty data, which would leave the integers zero
				return nil, uniswapv3.ErrMalformedLog
			}
			var modifyLiquidity modifyLiquidityEvent
			if err := ethabi.UnpackLog(&shared.CLPoolManagerABI, &modifyLiquidity, "ModifyLiquidity", &event); err != nil {
				logger.WithFields(logger.Fields{
					"event": event,
					"error": err,
				}).Error("failed to parse ModifyLiquidity event")
				return nil, err
			}

			logger.WithFields(logger.Fields{
				"address": event.Address,
				"event":   modifyLiquidity,
			}).Debug("decode ModifyLiquidity event")

			tickSet[int(modifyLiquidity.TickLower)] = struct{}{}
			tickSet[int(modifyLiquidity.TickUpper)] = struct{}{}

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
) ([]tickspkg.Tick, error) {
	if len(tickIndexes) <= tickChunkSize {
		return t.queryRPCTicksByChunk(ctx, address, tickIndexes, blockNumber)
	}

	totalTicks := len(tickIndexes)
	ticks := make([]tickspkg.Tick, 0, totalTicks)
	for i := 0; i < totalTicks; i += tickChunkSize {
		toIdx := min(i+tickChunkSize, totalTicks)

		newTicks, err := t.queryRPCTicksByChunk(ctx, address, tickIndexes[i:toIdx], blockNumber)
		if err != nil {
			return nil, err
		}

		ticks = append(ticks, newTicks...)
	}

	return ticks, nil
}

// queryRPCTicksByChunk returns pancake-infinity-bin Ticks data.
func (t *PoolTracker) queryRPCTicksByChunk(
	ctx context.Context, addr string, ticks []int, blockNumber uint64,
) ([]tickspkg.Tick, error) {
	tickResponses := make([]rpcTick, len(ticks))
	ticksRequest := t.ethrpcClient.NewRequest()
	ticksRequest.SetContext(ctx)
	if blockNumber > 0 {
		var blockNumberBI big.Int
		blockNumberBI.SetUint64(blockNumber)
		ticksRequest.SetBlockNumber(&blockNumberBI)
	}

	for id, tick := range ticks {
		ticksRequest.AddCall(&ethrpc.Call{
			ABI:    shared.CLPoolManagerABI,
			Target: t.config.CLPoolManagerAddress,
			Method: getPoolTickInfoMethod,
			Params: []any{common.HexToHash(addr), int32(tick)},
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
			return t.queryRPCTicksByChunk(ctx, addr, ticks, 0)
		}

		logger.WithFields(logger.Fields{
			"error": err,
		}).Error("failed to process aggregate to get ticks")
		return nil, err
	}

	result := make([]tickspkg.Tick, len(ticks))
	for id, tickResponse := range tickResponses {
		result[id] = tickspkg.Tick{
			TickIdx:        ticks[id],
			LiquidityGross: tickResponse.Data.LiquidityGross,
			LiquidityNet:   tickResponse.Data.LiquidityNet,
		}
	}

	return result, nil
}

func (t *PoolTracker) fetchAllTicksForPool(
	ctx context.Context,
	pool tickspkg.TicksBasedPool,
	ticksFromLogs []tickspkg.Tick,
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

	ticksFromPool, err := t.queryRPCTicksByIndexes(ctx, pool.Address, tickIdsFromPool, pool.BlockNumber)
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

func (t *PoolTracker) updateState(ctx context.Context, p entity.Pool, ticksBasedPool tickspkg.TicksBasedPool,
	logs []ethtypes.Log, blockHeaders map[uint64]entity.BlockHeader) (entity.Pool, error) {
	l := logger.WithFields(logger.Fields{
		"poolAddress": p.Address,
	})

	// Always fetch scalar state at latest, never at this batch's own block: see the
	// comment on the equivalent fetch in uniswap/v3/pool_tracker.go's updateState.
	rpcState, hook, hookParam, err := t.fetchOnchainState(ctx, &p, 0)
	if err != nil {
		l.WithFields(logger.Fields{
			"error": err,
		}).Error("failed to fetch state from RPC")
		return p, err
	}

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

	if rpcState.Slot0.SqrtPriceX96.IsZero() {
		l.Error("sqrtPriceX96 is 0")
		return p, errors.New("sqrtPriceX96 is 0")
	}

	entityPoolTicks, err = t.resolveHookState(ctx, hook, hookParam, rpcState, entityPoolTicks)
	if err != nil {
		l.WithFields(logger.Fields{
			"error": err,
		}).Error("failed to resolve hook state")
		return p, err
	}

	extraBytes, err := json.Marshal(rpcState.toExtra(entityPoolTicks, ticksBasedPool.LensBlock))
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

	return p, nil
}

func (t *PoolTracker) FetchPoolTicks(ctx context.Context, p entity.Pool) (entity.Pool, error) {
	// The lens read the ticks at the block it read the state, which is what reading them again is
	// for; a bootstrap that fell back from the lens read them again itself.
	if t.config.UseLens || t.hookOwnsTicks(p) {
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

	refetchedTicks, err := t.queryRPCTicksByIndexes(ctx, p.Address, ticksToRefetch, p.BlockNumber)
	if err != nil {
		return entity.Pool{}, err
	}

	// convert back to pancake-infinity-bin ticks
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
