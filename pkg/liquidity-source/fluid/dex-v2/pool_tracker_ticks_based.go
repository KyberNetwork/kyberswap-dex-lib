package dexv2

import (
	"context"
	"math/big"
	"sort"
	"time"

	"github.com/KyberNetwork/blockchain-toolkit/i256"
	"github.com/KyberNetwork/ethrpc"
	ethabi "github.com/KyberNetwork/ethrpc/abi"
	"github.com/KyberNetwork/int256"
	"github.com/KyberNetwork/logger"
	"github.com/ethereum/go-ethereum/common"
	ethtypes "github.com/ethereum/go-ethereum/core/types"
	"github.com/goccy/go-json"
	"github.com/holiman/uint256"
	"github.com/samber/lo"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/fluid/dex-v2/abis"
	tickspkg "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/uniswap/v3/ticks"
	poolpkg "github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/eth"
)

func (t *PoolTracker) FetchRPCData(ctx context.Context, p *entity.Pool, blockNumber uint64) (Extra, error) {
	l := logger.WithFields(logger.Fields{
		"poolAddress": p.Address,
		"dexID":       t.config.DexID,
	})

	res, err := t.fetchRPCData(ctx, *p, blockNumber, nil)
	if err != nil {
		l.WithFields(logger.Fields{
			"error":       err,
			"blockNumber": blockNumber,
		}).Error("failed to fetch pool state from RPC")
		return Extra{}, err
	}

	return res, nil
}

func (t *PoolTracker) FetchPoolTicks(ctx context.Context, p entity.Pool,
) (entity.Pool, error) {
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

	refetchedTicks, err := t.readTicks(ctx, p.Address, ticksToRefetch, p.BlockNumber)
	if err != nil {
		return entity.Pool{}, err
	}

	// convert back to uniswap v3 ticks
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
	extra.TicksBlock = p.BlockNumber // ticks were re-read at the pool's snapshot block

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

func (t *PoolTracker) GetNewPoolState(
	ctx context.Context,
	p entity.Pool,
	param poolpkg.GetNewPoolStateParams,
) (entity.Pool, error) {
	if len(param.Logs) == 0 {
		return p, nil
	}

	l := logger.WithFields(logger.Fields{
		"poolAddress": p.Address,
		"exchange":    p.Exchange,
	})

	if t.config.UseLens && !tickspkg.HasState(p) {
		return tickspkg.StateFromLens(ctx, t.lensGuard, p, param,
			func(ctx context.Context, block *big.Int) (entity.Pool, uint64, error) {
				return t.bootstrapFromLens(ctx, p, param, block)
			},
			func(ctx context.Context) (entity.Pool, error) {
				return t.bootstrapWithoutLens(ctx, p, param)
			},
			l), nil
	}

	// Ticks already include every event up to TicksBlock (bootstrap reads them at a block that can be
	// ahead of the worker's replay checkpoint), and liquidity deltas are not idempotent.
	var current Extra
	if len(p.Extra) > 0 {
		if err := json.Unmarshal([]byte(p.Extra), &current); err != nil {
			return p, err
		}
	}
	ticksBasedPool, err := t.newTicksBasedPool(ctx, p, dropAppliedLogs(param.Logs, current.TicksBlock))
	if err != nil {
		l.Error(err.Error())
		return p, err
	}

	return t.updateState(ctx, p, ticksBasedPool, param.Logs, param.BlockHeaders)
}

// dropAppliedLogs removes position logs the stored ticks already include. The empty trigger log of an
// interval task and logs of reverted blocks are kept: the former carries no event, the latter are
// resolved by re-reading the affected ticks.
func dropAppliedLogs(logs []ethtypes.Log, ticksBlock uint64) []ethtypes.Log {
	if ticksBlock == 0 {
		return logs
	}
	return lo.Filter(logs, func(l ethtypes.Log, _ int) bool {
		return l.Removed || eth.IsZeroAddress(l.Address) || l.BlockNumber > ticksBlock
	})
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
		return tickspkg.TicksBasedPool{}, err
	}

	held := ticksBasedPool.Holds(logs, p.BlockNumber)
	blockNumber := eth.GetBlockNumberFromLogs(logs)
	ticksBasedPool.BlockNumber = blockNumber

	// Log ordering: [optional empty log] + [logs from reverted blocks] + [logs from new blocks]
	// If reorg happens, only extract affected tick ids from logs and fetch their state from RPC
	if eth.HasRevertedLog(logs) {
		return t.fetchTicksFromLogs(ctx, ticksBasedPool, logs, l)
	}

	// Ticks are refetched at the batch's block, never at one older than the pool's own: logs that
	// arrive late, from a retry or a backfill of a gap, would otherwise put the ticks they touch
	// back to their values at that older block.
	if blockNumber != 0 {
		ticksBasedPool.BlockNumber = max(blockNumber, held)
	}

	// A log at or below the block the pool's state holds may be in its ticks already, replayed
	// after a crash or by a backfill of a gap, or may never have been, a retry's or one a reorg
	// brought in below a lens snapshot. Adding its delta could count it twice or never, so the
	// ticks the batch touches are read whole instead, at that block, which holds the log either way.
	if tickspkg.HasLateLog(logs, held) {
		return t.fetchTicksFromLogs(ctx, ticksBasedPool, logs, l)
	}

	return t.computeTicksFromLogs(ctx, ticksBasedPool, logs, l)
}

func (t *PoolTracker) fetchTicksFromLogs(
	ctx context.Context,
	tickBasedPool tickspkg.TicksBasedPool,
	logs []ethtypes.Log,
	l logger.Logger,
) (tickspkg.TicksBasedPool, error) {
	affectedTickIds, err := t.getAffectedTickIdsFromLogs(logs)
	if err != nil {
		l.WithFields(logger.Fields{
			"error": err,
		}).Error("failed to get affected tick IDs from logs")
		return tickBasedPool, err
	}

	if len(affectedTickIds) == 0 {
		return tickBasedPool, nil
	}

	l.WithFields(logger.Fields{
		"affectedTicks": affectedTickIds,
		"blockNumber":   tickBasedPool.BlockNumber,
	}).Info("fetching affected ticks from RPC for reverted blocks")

	affectedTicks, err := t.readTicks(ctx, tickBasedPool.Address, affectedTickIds, tickBasedPool.BlockNumber)
	if err != nil {
		l.WithFields(logger.Fields{
			"error": err,
		}).Error("failed to fetch affected ticks from RPC")
		return tickBasedPool, err
	}

	updateTicksMap(tickBasedPool.Ticks, affectedTicks)
	if tickBasedPool.HasValidTicks() {
		return tickBasedPool, err
	}

	l.WithFields(logger.Fields{
		"affectedTicks": affectedTickIds,
		"blockNumber":   tickBasedPool.BlockNumber,
	}).Warn("invalid pool ticks data after fetching ticks from logs")

	if err := t.refetchAllTicks(ctx, &tickBasedPool); err != nil {
		l.WithFields(logger.Fields{
			"error": err,
		}).Error("failed to fetch all ticks from RPC")
		return tickBasedPool, err
	}
	if !tickBasedPool.HasAllValidTicks() {
		l.WithFields(logger.Fields{
			"blockNumber": tickBasedPool.BlockNumber,
		}).Error("invalid pool ticks data after fetching all ticks stored in pool")

		return tickBasedPool, err
	}

	return tickBasedPool, nil
}

func (t *PoolTracker) computeTicksFromLogs(
	ctx context.Context,
	tickBasedPool tickspkg.TicksBasedPool,
	logs []ethtypes.Log,
	l logger.Logger,
) (tickspkg.TicksBasedPool, error) {
	sort.Slice(logs, func(i, j int) bool {
		if logs[i].BlockNumber != logs[j].BlockNumber {
			return logs[i].BlockNumber < logs[j].BlockNumber
		}
		return logs[i].Index < logs[j].Index
	})

	invalidTickSet := make(map[int]struct{})
	affectedTickSet := make(map[int]struct{})

	for _, event := range logs {
		if len(event.Topics) == 0 || eth.IsZeroAddress(event.Address) {
			continue
		}

		lower, upper, liquidityDelta, err := t.extractEventData(event)
		if err != nil {
			l.WithFields(logger.Fields{
				"blockNumber": event.BlockNumber,
				"logIndex":    event.Index,
				"error":       err,
			}).Error("failed to extract event data")
			continue
		}

		if liquidityDelta.IsZero() {
			continue
		}

		affectedTickSet[lower] = struct{}{}
		affectedTickSet[upper] = struct{}{}

		if !t.applyLiquidityChange(tickBasedPool.Ticks, lower, liquidityDelta, true) {
			invalidTickSet[lower] = struct{}{}
		}
		if !t.applyLiquidityChange(tickBasedPool.Ticks, upper, liquidityDelta, false) {
			invalidTickSet[upper] = struct{}{}
		}
	}

	if len(affectedTickSet) == 0 {
		return tickBasedPool, nil
	}

	if !tickBasedPool.HasValidTicks() || len(invalidTickSet) > 0 {
		invalidTickIds := lo.Keys(invalidTickSet)
		affectedTickIds := lo.Keys(affectedTickSet)

		logFields := logger.Fields{
			"affectedTicks": affectedTickIds,
			"blockNumber":   tickBasedPool.BlockNumber,
		}
		if len(invalidTickIds) > 0 {
			logFields["invalidTicks"] = invalidTickIds
		}
		l.WithFields(logFields).Warn("tick state accumulated from logs invalid, fetching affected ticks from RPC")

		affectedTicks, err := t.readTicks(ctx, tickBasedPool.Address, affectedTickIds, tickBasedPool.BlockNumber)
		if err != nil {
			l.WithFields(logger.Fields{
				"error": err,
			}).Error("failed to refetch affected ticks from RPC")
			return tickBasedPool, err
		}

		updateTicksMap(tickBasedPool.Ticks, affectedTicks)

		if tickBasedPool.HasValidTicks() {
			return tickBasedPool, nil
		}

		l.WithFields(logger.Fields{
			"affectedTicks": affectedTickIds,
			"blockNumber":   tickBasedPool.BlockNumber,
		}).Warn("invalid pool ticks data after fetching ticks from logs")

		if err := t.refetchAllTicks(ctx, &tickBasedPool); err != nil {
			l.WithFields(logger.Fields{
				"error": err,
			}).Error("failed to refetch all ticks from RPC")
			return tickBasedPool, err
		}

		if !tickBasedPool.HasAllValidTicks() {
			l.WithFields(logger.Fields{
				"blockNumber": tickBasedPool.BlockNumber,
			}).Error("invalid pool ticks data after fetching all ticks stored in pool")

			return tickBasedPool, err
		}
	}

	return tickBasedPool, nil
}

// refetchAllTicks reads the pool's ticks again at its block, once those accumulated from logs no
// longer sum to zero. Without the lens it reads the ticks already stored, which cannot find one the
// stored set never had; the lens reads every initialized tick and replaces the set.
//
// The lens read goes through the guard, so it never makes the update wait: when the guard declines
// it, or it fails, the stored ticks are refetched as without the lens.
func (t *PoolTracker) refetchAllTicks(ctx context.Context, p *tickspkg.TicksBasedPool) error {
	if t.config.UseLens {
		ran, err := t.lensGuard.Try(ctx, p.Address, func(ctx context.Context) error {
			snap, err := t.snapshot(ctx, p.Address, new(big.Int).SetUint64(p.BlockNumber))
			if err != nil {
				return err
			}
			p.Ticks = make(map[int]tickspkg.Tick, len(snap.ticks))
			for _, tick := range snap.ticks {
				p.Ticks[tick.Index] = tickspkg.Tick{
					TickIdx:        tick.Index,
					LiquidityGross: tick.LiquidityGross,
					LiquidityNet:   tick.LiquidityNet,
				}
			}
			p.LensBlock = max(p.LensBlock, snap.block)
			return nil
		})
		if ran && err == nil {
			return nil
		}
		logger.WithFields(logger.Fields{"address": p.Address, "ran": ran, "error": err}).
			Warn("ticks not read through the lens; refetching the stored ones")
	}

	allTicks, err := t.readTicks(ctx, p.Address, lo.Keys(p.Ticks), p.BlockNumber)
	if err != nil {
		return err
	}
	updateTicksMap(p.Ticks, allTicks)
	return nil
}

func updateTicksMap(ticksMap map[int]tickspkg.Tick, newTicks []tickspkg.Tick) {
	for _, tick := range newTicks {
		ticksMap[tick.TickIdx] = tick
	}
}

func (t *PoolTracker) getAffectedTickIdsFromLogs(logs []ethtypes.Log) ([]int, error) {
	affectedTickIds := make(map[int]struct{})

	for _, event := range logs {
		if len(event.Topics) == 0 || eth.IsZeroAddress(event.Address) {
			continue
		}

		lower, upper, liquidityDelta, err := t.extractEventData(event)
		if err != nil {
			return nil, err
		}

		if liquidityDelta.IsZero() {
			continue
		}

		affectedTickIds[lower] = struct{}{}
		affectedTickIds[upper] = struct{}{}
	}

	return lo.Keys(affectedTickIds), nil
}

func (t *PoolTracker) extractEventData(event ethtypes.Log) (int, int, *int256.Int, error) {
	if len(event.Topics) == 0 || eth.IsZeroAddress(event.Address) {
		return 0, 0, new(int256.Int), nil
	}

	switch event.Topics[0] {
	case abis.DexV2ABI.Events["LogDeposit"].ID:
		var deposit positionEvent
		err := ethabi.UnpackLog(&abis.DexV2ABI, &deposit, "LogDeposit", &event)
		if err != nil {
			return 0, 0, nil, err
		}
		return int(*deposit.TickLower), int(*deposit.TickUpper), i256.SafeToInt256(deposit.LiquidityIncreaseRaw), nil

	case abis.DexV2ABI.Events["LogWithdraw"].ID:
		var withdraw positionEvent
		err := ethabi.UnpackLog(&abis.DexV2ABI, &withdraw, "LogWithdraw", &event)
		if err != nil {
			return 0, 0, nil, err
		}
		return int(*withdraw.TickLower), int(*withdraw.TickUpper), new(int256.Int).Neg(i256.SafeToInt256(withdraw.LiquidityDecreaseRaw)), nil

	case abis.DexV2ABI.Events["LogBorrow"].ID:
		var borrow positionEvent
		err := ethabi.UnpackLog(&abis.DexV2ABI, &borrow, "LogBorrow", &event)
		if err != nil {
			return 0, 0, nil, err
		}
		return int(*borrow.TickLower), int(*borrow.TickUpper), i256.SafeToInt256(borrow.LiquidityIncreaseRaw), nil

	case abis.DexV2ABI.Events["LogPayback"].ID:
		var payback positionEvent
		err := ethabi.UnpackLog(&abis.DexV2ABI, &payback, "LogPayback", &event)
		if err != nil {
			return 0, 0, nil, err
		}
		return int(*payback.TickLower), int(*payback.TickUpper), new(int256.Int).Neg(i256.SafeToInt256(payback.LiquidityDecreaseRaw)), nil

	default:
		return 0, 0, new(int256.Int), nil
	}
}

func (t *PoolTracker) applyLiquidityChange(
	ticks map[int]tickspkg.Tick,
	tickIdx int,
	delta *int256.Int,
	isLower bool,
) (isValid bool) {
	tick, exists := ticks[tickIdx]
	if !exists {
		tick = tickspkg.Tick{
			TickIdx:        tickIdx,
			LiquidityGross: new(uint256.Int),
			LiquidityNet:   new(int256.Int),
		}
	}

	var newLiquidityGross uint256.Int // uint128 plus a signed delta: bit 255 is the sign
	newLiquidityGross.Add(tick.LiquidityGross, (*uint256.Int)(delta))

	// exception: liquidityGross should never be negative
	if newLiquidityGross.Sign() < 0 {
		return false
	}

	tick.LiquidityGross.Set(&newLiquidityGross)

	if isLower {
		tick.LiquidityNet.Add(tick.LiquidityNet, delta)
	} else {
		tick.LiquidityNet.Sub(tick.LiquidityNet, delta)
	}

	ticks[tickIdx] = tick

	return true
}

func (t *PoolTracker) queryTicksFromRPC(
	ctx context.Context,
	address string,
	tickIndexes []int,
	blockNumber uint64,
) ([]tickspkg.Tick, error) {
	var result []tickspkg.Tick
	for i := 0; i < len(tickIndexes); i += tickChunkSize {
		end := min(i+tickChunkSize, len(tickIndexes))
		ticks, err := t.queryRPCTicksByChunk(ctx, address, tickIndexes[i:end], blockNumber)
		if err != nil {
			return nil, err
		}

		result = append(result, ticks...)
	}

	return result, nil
}

func (t *PoolTracker) updateState(ctx context.Context, p entity.Pool, ticksBasedPool tickspkg.TicksBasedPool,
	logs []ethtypes.Log, blockHeaders map[uint64]entity.BlockHeader) (entity.Pool, error) {
	l := logger.WithFields(logger.Fields{
		"poolAddress": p.Address,
	})

	// Always fetch the scalar state (prices, reserves, Liquidity budgets) at latest, never at this
	// batch's own block. Ticks are merged incrementally from logs, so event batches, replayed
	// backfill chunks and interval tasks all funnel through this one path; pinning scalars to a
	// batch block would let an older batch overwrite newer state, and a catch-up batch's block can
	// be older than the RPC's pruning window. The scalars, the exchange prices and the timestamp
	// still come from one block (the Aggregate block), so they stay mutually consistent.
	rpcState, err := t.readState(ctx, &p, 0)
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

	// Every field but the ticks and the blocks they hold comes from the state read just made.
	var stored Extra
	if err := json.Unmarshal([]byte(p.Extra), &stored); err != nil {
		return p, err
	}
	rpcState.Ticks = entityPoolTicks
	rpcState.TicksBlock = stored.TicksBlock
	rpcState.LensBlock = ticksBasedPool.LensBlock
	if p, err = withState(p, rpcState); err != nil {
		l.WithFields(logger.Fields{
			"error": err,
		}).Error("failed to write pool state")
		return entity.Pool{}, err
	}
	p.Timestamp = tickspkg.EstimateLastActivityTime(&p, logs, blockHeaders)
	p.BlockNumber = max(p.BlockNumber, rpcState.SnapshotBlock)

	return p, nil
}

// queryRPCTicksByChunk returns univ3 Ticks data.
func (t *PoolTracker) queryRPCTicksByChunk(
	ctx context.Context, addr string, ticks []int, blockNumber uint64,
) ([]tickspkg.Tick, error) {
	dexID, dexType := parseFluidDexV2PoolAddress(addr)

	liquidityNet := make([]*uint256.Int, len(ticks))
	liquidityGross := make([]*uint256.Int, len(ticks))

	ticksRequest := t.ethrpcClient.NewRequest()
	ticksRequest.SetContext(ctx)
	if blockNumber > 0 {
		var blockNumberBI big.Int
		blockNumberBI.SetUint64(blockNumber)
		ticksRequest.SetBlockNumber(&blockNumberBI)
	}

	for id, tickIdx := range ticks {
		slot := calculateTripleMappingStorageSlot(
			DEX_V2_TICK_DATA_MAPPING_SLOT,
			dexType,
			common.HexToHash(dexID),
			tickIdx,
		)
		ticksRequest.AddCall(&ethrpc.Call{
			ABI:    abis.DexV2ABI,
			Target: t.config.Dex,
			Method: "readFromStorage",
			Params: []any{slot},
		}, []any{&liquidityNet[id]})

		slot = calculateTripleMappingStorageSlot(
			DEX_V2_TICK_LIQUIDITY_GROSS_MAPPING_SLOT,
			dexType,
			common.HexToHash(dexID),
			tickIdx,
		)

		ticksRequest.AddCall(&ethrpc.Call{
			ABI:    abis.DexV2ABI,
			Target: t.config.Dex,
			Method: "readFromStorage",
			Params: []any{slot},
		}, []any{&liquidityGross[id]})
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
			// The batch's block is older than the node's pruning window (catch-up/backfill):
			// re-query the ticks at latest, as the other ticks-based dexes do.
			return t.queryRPCTicksByChunk(ctx, addr, ticks, 0)
		}

		logger.WithFields(logger.Fields{
			"error": err,
		}).Error("failed to process aggregate to get ticks")
		return nil, err
	}

	result := make([]tickspkg.Tick, len(ticks))
	for id := range len(liquidityGross) {
		result[id] = tickspkg.Tick{
			TickIdx:        ticks[id],
			LiquidityGross: liquidityGross[id].Clone(),
			LiquidityNet:   (*int256.Int)(liquidityNet[id].Clone()), // stored two's complement
		}
	}

	return result, nil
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
