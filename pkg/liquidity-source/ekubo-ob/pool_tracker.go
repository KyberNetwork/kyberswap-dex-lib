package ekuboob

import (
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

// ResetPoolState drops incremental log-built depth so the next GetNewPoolState reads the book whole from RPC.
func (t *PoolTracker) ResetPoolState(p entity.Pool, _ uint64) (entity.Pool, bool) {
	p.Extra = "{}"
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

	var extra Extra
	if p.Extra != "" {
		if err := json.Unmarshal([]byte(p.Extra), &extra); err != nil {
			return p, fmt.Errorf("unmarshalling extra: %w", err)
		}
	}

	blockNumber := p.BlockNumber
	needRPC := !extra.Tracked || len(params.Logs) == 0 || overrides != nil
	if !needRPC {
		newBlock, err := t.applyLogs(params.Logs, &extra, blockNumber, token0, token1)
		if err != nil {
			lg.Warnf("incremental log update failed (%v), falling back to pinned RPC snapshot", err)
			needRPC = true
		} else {
			blockNumber = newBlock
		}
	}

	if needRPC {
		if t.ethrpcClient == nil {
			return p, fmt.Errorf("%w: nil ethrpcClient for RPC refresh", ErrInvalidConfig)
		}
		fetchedExtra, fetchedBlock, err := t.fetchBookSnapshot(ctx, &staticExtra, token0, token1, overrides)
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
	for i := range rawLogs {
		if rawLogs[i].Removed {
			return 0, ErrReorg
		}
	}

	logs := slices.Clone(rawLogs)
	slices.SortFunc(logs, func(a, b types.Log) int {
		if a.BlockNumber != b.BlockNumber {
			if a.BlockNumber < b.BlockNumber {
				return -1
			}
			return 1
		}
		if a.Index < b.Index {
			return -1
		}
		if a.Index > b.Index {
			return 1
		}
		return 0
	})

	maxBlock := currentBlock
	for i := range logs {
		lg := &logs[i]
		// State at currentBlock already reflects all events up to and including currentBlock.
		if lg.BlockNumber <= currentBlock {
			continue
		}
		if lg.Address != t.limitOrders || len(lg.Topics) != 0 {
			continue
		}
		parsed, err := ParseLimitOrdersLog(lg.Data)
		if err != nil {
			return 0, err
		}
		if err := ApplyParsedLog(extra, token0, token1, parsed); err != nil {
			return 0, err
		}
		if lg.BlockNumber > maxBlock {
			maxBlock = lg.BlockNumber
		}
	}

	return maxBlock, nil
}

// fetchBookSnapshot reads asks and bids across 3 bounded bitmap windows per side (~6.2M gas max per eth_call),
// pinning every subsequent call to the exact block number returned by the first Multicall3.aggregate call
// and validating that LIMIT_ORDERS() on the lens matches staticExtra.LimitOrders.
func (t *PoolTracker) fetchBookSnapshot(
	ctx context.Context,
	staticExtra *StaticExtra,
	token0, token1 common.Address,
	overrides map[common.Address]gethclient.OverrideAccount,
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
