package ekuboob

import (
	"bytes"
	"cmp"
	"context"
	"fmt"
	"math/big"
	"slices"
	"time"

	"github.com/KyberNetwork/ethrpc"
	"github.com/KyberNetwork/kutils/klog"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/ethereum/go-ethereum/core/types"
	"github.com/ethereum/go-ethereum/ethclient/gethclient"
	"github.com/goccy/go-json"
	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	pooltrack "github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool/tracker"
)

var (
	_ = pooltrack.RegisterFactoryCE(DexType, NewPoolTracker)

	_ pool.IPoolTracker              = (*PoolTracker)(nil)
	_ pool.IPoolTrackerWithOverrides = (*PoolTracker)(nil)
	_ pool.IPoolTrackerWithReset     = (*PoolTracker)(nil)
	_ pool.IPoolTrackerWithSchedule  = (*PoolTracker)(nil)
	_ pool.IPoolTrackerWithBootstrap = (*PoolTracker)(nil)
)

type PoolTracker struct {
	cfg          *Config
	ethrpcClient *ethrpc.Client
	limitOrders  common.Address
}

type levelDepthRPC struct {
	Level     *big.Int `abi:"level"`
	Remaining *big.Int `abi:"remaining"`
	Queued    *big.Int `abi:"queued"`
}

func NewPoolTracker(cfg *Config, ethrpcClient *ethrpc.Client) (*PoolTracker, error) {
	if err := cfg.validate(); err != nil {
		return nil, err
	}
	return &PoolTracker{
		cfg:          cfg,
		ethrpcClient: ethrpcClient,
		limitOrders:  common.HexToAddress(cfg.LimitOrders),
	}, nil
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
	return t.getNewPoolState(ctx, p, pool.GetNewPoolStateParams{
		Logs: params.Logs,
	}, params.Overrides)
}

// Refresh quiet, nonempty books before route finding rejects them for age.
// Empty books are reactivated by the next placement.
func (t *PoolTracker) NextUpdateAt(p entity.Pool) int64 {
	if len(p.Reserves) != 2 || (p.Reserves[0] == "0" && p.Reserves[1] == "0") {
		return 0
	}
	// The simulator goes by the max age stored when the book was discovered, which a later config does not change.
	var static struct {
		MaxAgeSec int64 `json:"maxAgeSec"`
	}
	_ = json.Unmarshal([]byte(p.StaticExtra), &static)
	age := min(maxAgeSeconds(static.MaxAgeSec), maxAgeSeconds(t.cfg.MaxAgeSec))
	return p.Timestamp + age - age/4
}

// NextBootstrapAt is now for a book still without its state: its first read failed, or a reset dropped it.
// Such a book may see no log for a long time. 0 for a tracked book, empty or not.
func (t *PoolTracker) NextBootstrapAt(p entity.Pool) int64 {
	var state struct {
		Tracked bool `json:"tracked"`
	}
	if json.Unmarshal([]byte(p.Extra), &state) == nil && state.Tracked {
		return 0
	}
	return time.Now().Unix()
}

// ResetPoolState preserves the height the replacement snapshot must reach,
// even when several resets arrive before a successful refresh.
func (t *PoolTracker) ResetPoolState(p entity.Pool, block uint64) (entity.Pool, bool) {
	var due struct {
		ResetDue uint64 `json:"resetDue"`
	}
	if p.Extra != "" {
		if err := json.Unmarshal([]byte(p.Extra), &due); err != nil {
			return p, false
		}
	}
	due.ResetDue = max(block, due.ResetDue)
	raw, err := json.Marshal(due)
	if err != nil {
		return p, false
	}
	p.Extra = string(raw)
	p.Reserves = entity.PoolReserves{"0", "0"}
	p.BlockNumber = 0
	return p, true
}

func (t *PoolTracker) getNewPoolState(
	ctx context.Context,
	p entity.Pool,
	params pool.GetNewPoolStateParams,
	overrides map[common.Address]gethclient.OverrideAccount,
) (entity.Pool, error) {
	lg := klog.WithFields(ctx, klog.Fields{
		"dexId":       DexType,
		"poolAddress": p.Address,
	})

	staticExtra, token0, token1, err := parseStaticExtra(p.StaticExtra)
	if err != nil {
		return p, err
	}

	if common.HexToAddress(staticExtra.LimitOrders) != t.limitOrders ||
		common.HexToAddress(staticExtra.Core) != common.HexToAddress(t.cfg.Core) ||
		common.HexToAddress(staticExtra.DataFetcher) != common.HexToAddress(t.cfg.DataFetcher) {
		return p, ErrInvalidConfig
	}
	var extra Extra
	if p.Extra != "" {
		if err := json.Unmarshal([]byte(p.Extra), &extra); err != nil {
			return p, fmt.Errorf("unmarshalling extra: %w", err)
		}
	}

	blockNumber := p.BlockNumber
	// A scheduled or manual refresh comes as a log without an address.
	needRPC := !extra.Tracked || len(params.Logs) == 0 || overrides != nil ||
		slices.ContainsFunc(params.Logs, func(l types.Log) bool { return l.Address == (common.Address{}) })
	if !needRPC {
		newBlock, err := t.applyLogs(params.Logs, &extra, blockNumber, token0, token1)
		if err != nil {
			lg.Warnf("incremental log update failed (%v), falling back to pinned RPC snapshot", err)
			needRPC = true
		} else if newBlock == blockNumber {
			// A duplicate or unrelated log must not make stale state look fresh.
			return p, nil
		} else {
			blockNumber = newBlock
		}
	}

	if needRPC {
		if t.ethrpcClient == nil {
			return p, fmt.Errorf("%w: nil ethrpcClient for RPC refresh", ErrInvalidConfig)
		}
		due := extra.ResetDue
		reorg := false
		for i := range params.Logs {
			l := &params.Logs[i]
			if l.Address != t.limitOrders || len(l.Topics) != 0 {
				continue
			}
			if l.Removed {
				reorg = true
				continue
			}
			due = max(due, l.BlockNumber)
		}
		if !reorg {
			due = max(due, p.BlockNumber)
		}
		fetchedExtra, fetchedBlock, err := t.fetchBookSnapshot(ctx, &staticExtra, token0, token1, overrides, due)
		if err != nil {
			return p, err
		}
		extra = fetchedExtra
		blockNumber = fetchedBlock
	}

	extraBytes, err := json.Marshal(extra)
	if err != nil {
		return p, err
	}

	askReserve := sumSideDepth(extra.Asks)
	bidReserve := sumSideDepth(extra.Bids)

	p.Extra = string(extraBytes)
	p.Reserves = entity.PoolReserves{askReserve.Dec(), bidReserve.Dec()}
	p.BlockNumber = blockNumber
	p.Timestamp = time.Now().Unix()
	return p, nil
}

func (t *PoolTracker) applyLogs(
	rawLogs []types.Log,
	extra *Extra,
	currentBlock uint64,
	token0, token1 common.Address,
) (uint64, error) {
	logs := slices.Clone(rawLogs)
	slices.SortFunc(logs, func(a, b types.Log) int {
		if n := cmp.Compare(a.BlockNumber, b.BlockNumber); n != 0 {
			return n
		}
		return cmp.Compare(a.Index, b.Index)
	})
	maxBlock := currentBlock
	var prev *types.Log
	for i := range logs {
		lg := &logs[i]
		if lg.Address != t.limitOrders || len(lg.Topics) != 0 {
			continue
		}
		if lg.Removed {
			return 0, ErrReorg
		}
		// pool-service supplies complete blocks. A snapshot includes its block.
		if lg.BlockNumber <= currentBlock {
			continue
		}
		if prev != nil && prev.BlockNumber == lg.BlockNumber {
			if prev.BlockHash != lg.BlockHash {
				return 0, ErrReorg
			}
			if prev.Index == lg.Index {
				if !bytes.Equal(prev.Data, lg.Data) {
					return 0, ErrBookStateDrift
				}
				continue
			}
		}
		prev = lg
		parsed, err := ParseLimitOrdersLog(lg.Data)
		if err != nil {
			return 0, err
		}
		if parsed.Token0 != token0 || parsed.Token1 != token1 {
			continue
		}
		if err := ApplyParsedLog(extra, token0, token1, parsed); err != nil {
			return 0, err
		}
		// Keep the same bounded, best-price prefix as a snapshot.
		n := t.cfg.maxLevelsPerSide()
		if uint64(len(extra.Asks)) > n {
			extra.Asks = extra.Asks[:n]
			extra.AsksTruncated = true
		}
		if uint64(len(extra.Bids)) > n {
			extra.Bids = extra.Bids[:n]
			extra.BidsTruncated = true
		}
		maxBlock = lg.BlockNumber
	}

	return maxBlock, nil
}

// fetchBookSnapshot reads asks and bids across 3 bounded bitmap windows per side (~6.2M gas per empty window),
// pinning every subsequent call to the exact block number returned by the first Multicall3.aggregate call
// and validating that LIMIT_ORDERS() on the lens matches staticExtra.LimitOrders.
func (t *PoolTracker) fetchBookSnapshot(
	ctx context.Context,
	staticExtra *StaticExtra,
	token0, token1 common.Address,
	overrides map[common.Address]gethclient.OverrideAccount,
	due uint64,
) (Extra, uint64, error) {
	maxLevels := t.cfg.maxLevelsPerSide()
	expectedLimitOrders := common.HexToAddress(staticExtra.LimitOrders)

	var pinnedBlock *big.Int

	fetchSide := func(isToken1 bool, windows [3]depthScanWindow, verifyLens bool) ([]Level, bool, error) {
		var collected []Level
		for i, w := range windows {
			remaining := maxLevels - uint64(len(collected))
			// Request one extra level so truncation is detected deterministically without another scan.
			queryMax := new(big.Int).SetUint64(remaining + 1)

			req := t.ethrpcClient.NewRequest().SetContext(ctx)
			if pinnedBlock != nil {
				req.SetBlockNumber(pinnedBlock)
			}
			if overrides != nil {
				req.SetOverrides(overrides)
			}

			var lensBook common.Address
			if verifyLens && i == 0 {
				req.AddCall(&ethrpc.Call{
					ABI:    dataFetcherABI,
					Target: staticExtra.DataFetcher,
					Method: methodLimitOrders,
				}, []any{&lensBook})
			}

			var rawLevels []levelDepthRPC
			req.AddCall(&ethrpc.Call{
				ABI:    dataFetcherABI,
				Target: staticExtra.DataFetcher,
				Method: methodGetDepthInRange,
				Params: []any{
					token0,
					token1,
					isToken1,
					big.NewInt(int64(w.start)),
					big.NewInt(int64(w.limit)),
					queryMax,
				},
			}, []any{&rawLevels})

			resp, err := req.Aggregate()
			if err != nil {
				return nil, false, fmt.Errorf("getDepthInRange(isToken1=%v, [%d,%d]): %w", isToken1, w.start, w.limit, err)
			}
			if resp.BlockNumber == nil || !resp.BlockNumber.IsUint64() || resp.BlockNumber.Sign() <= 0 {
				return nil, false, fmt.Errorf("%w: missing multicall block number", ErrUnpinnedBlock)
			}
			if pinnedBlock == nil {
				if resp.BlockNumber.Uint64() < due {
					return nil, false, fmt.Errorf("%w: snapshot %s is behind required block %d", ErrUnpinnedBlock, resp.BlockNumber, due)
				}
				pinnedBlock = new(big.Int).Set(resp.BlockNumber)
			} else if resp.BlockNumber.Cmp(pinnedBlock) != 0 {
				return nil, false, fmt.Errorf("%w: got %s, pinned %s", ErrUnpinnedBlock, resp.BlockNumber, pinnedBlock)
			}

			if verifyLens && i == 0 && lensBook != expectedLimitOrders {
				return nil, false, fmt.Errorf("%w: dataFetcher LIMIT_ORDERS=%s != %s",
					ErrInvalidConfig, hexutil.Encode(lensBook[:]), staticExtra.LimitOrders)
			}

			for _, item := range rawLevels {
				lvl, depth, err := decodeRPCLevelDepth(item)
				if err != nil {
					return nil, false, err
				}
				if depth.IsZero() {
					continue
				}
				if len(collected) > 0 {
					prev := collected[len(collected)-1].Level
					if (isToken1 && lvl >= prev) || (!isToken1 && lvl <= prev) {
						return nil, false, fmt.Errorf("%w: level %d after %d (isToken1=%v)", ErrDuplicateLevel, lvl, prev, isToken1)
					}
				}
				if uint64(len(collected)) == maxLevels {
					return collected, true, nil
				}
				collected = append(collected, Level{Level: lvl, Depth: depth})
			}
		}
		return collected, false, nil
	}

	asks, asksTruncated, err := fetchSide(false, askScanWindows, true)
	if err != nil {
		return Extra{}, 0, err
	}
	bids, bidsTruncated, err := fetchSide(true, bidScanWindows, false)
	if err != nil {
		return Extra{}, 0, err
	}

	return Extra{
		Tracked:       true,
		Asks:          asks,
		Bids:          bids,
		AsksTruncated: asksTruncated,
		BidsTruncated: bidsTruncated,
	}, pinnedBlock.Uint64(), nil
}

func decodeRPCLevelDepth(item levelDepthRPC) (int32, *uint256.Int, error) {
	if item.Level == nil || item.Remaining == nil || item.Queued == nil {
		return 0, nil, fmt.Errorf("%w: nil level depth field", ErrInvalidPool)
	}
	if !item.Level.IsInt64() {
		return 0, nil, ErrInvalidLevel
	}
	lvl64 := item.Level.Int64()
	if lvl64 < int64(MinLevel) || lvl64 > int64(MaxLevel) {
		return 0, nil, ErrInvalidLevel
	}
	if item.Remaining.Sign() < 0 || item.Queued.Sign() < 0 {
		return 0, nil, ErrInvalidPool
	}
	rem, overRem := uint256.FromBig(item.Remaining)
	queued, overQueued := uint256.FromBig(item.Queued)
	if overRem || overQueued {
		return 0, nil, ErrAmountOverflow
	}
	var total uint256.Int
	if _, overflow := total.AddOverflow(rem, queued); overflow || total.Gt(maxLevelDepth) {
		return 0, nil, ErrAmountOverflow
	}
	return int32(lvl64), &total, nil
}

func parseStaticExtra(raw string) (StaticExtra, common.Address, common.Address, error) {
	var staticExtra StaticExtra
	if err := json.Unmarshal([]byte(raw), &staticExtra); err != nil {
		return StaticExtra{}, common.Address{}, common.Address{}, fmt.Errorf("unmarshalling staticExtra: %w", err)
	}
	if !common.IsHexAddress(staticExtra.Core) || common.HexToAddress(staticExtra.Core) == (common.Address{}) ||
		!common.IsHexAddress(staticExtra.LimitOrders) || common.HexToAddress(staticExtra.LimitOrders) == (common.Address{}) ||
		!common.IsHexAddress(staticExtra.DataFetcher) || common.HexToAddress(staticExtra.DataFetcher) == (common.Address{}) ||
		!common.IsHexAddress(staticExtra.Router) || common.HexToAddress(staticExtra.Router) == (common.Address{}) ||
		!common.IsHexAddress(staticExtra.Token0) || !common.IsHexAddress(staticExtra.Token1) {
		return StaticExtra{}, common.Address{}, common.Address{}, ErrInvalidPool
	}
	token0 := common.HexToAddress(staticExtra.Token0)
	token1 := common.HexToAddress(staticExtra.Token1)
	if compareAddress(token0, token1) >= 0 {
		return StaticExtra{}, common.Address{}, common.Address{}, ErrInvalidPool
	}
	return staticExtra, token0, token1, nil
}

func sumSideDepth(levels []Level) uint256.Int {
	var sum uint256.Int
	for i := range levels {
		if levels[i].Depth != nil {
			sum.Add(&sum, levels[i].Depth)
		}
	}
	return sum
}
