package poolfactory

import (
	"context"
	"errors"
	"math/big"

	"github.com/KyberNetwork/ethrpc"
	"github.com/KyberNetwork/logger"
	"github.com/ethereum/go-ethereum"
	"github.com/ethereum/go-ethereum/common"
	"github.com/goccy/go-json"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
)

// BackfillConfig configures a FilterLogsBackfiller.
type BackfillConfig struct {
	// FactoryAddresses scopes the FilterLogs call (one backfiller can cover a
	// decoder spanning several factory addresses).
	FactoryAddresses []common.Address
	// StartBlock is the fromBlock used on a cold start (empty metadataBytes).
	StartBlock uint64
	// MaxBlockRangePerScan caps a single eth_getLogs call's block span. Must
	// be > 0; there is no silent default, since a reasonable value depends on
	// the target chain/RPC provider's own getLogs window limits.
	MaxBlockRangePerScan uint64
	// Exchange identifies which dex this backfiller is scanning for, purely
	// for logging -- one process can run a FilterLogsBackfiller per dex, so
	// without this every one of them logs as the same "component".
	Exchange string
}

type backfillMetadata struct {
	LastScannedBlock uint64 `json:"lastScannedBlock"`
	// Done is set once the scan has caught up to its target. It lets a
	// restarted process short-circuit before any RPC call, instead of
	// spending a GetBlockNumber round-trip just to re-derive what a prior
	// run already established.
	Done bool `json:"done"`
}

// FilterLogsBackfiller drives an IPoolFactoryDecoder against historical
// FilterLogs results, scanning forward in bounded windows from a persisted
// cursor until it catches up to a target block height fixed on the first
// call -- then reports done so the caller stops scheduling further calls.
type FilterLogsBackfiller struct {
	decoder      IPoolFactoryDecoder
	ethrpcClient *ethrpc.Client
	cfg          BackfillConfig
	logger       logger.Logger

	// topics narrows the FilterLogs call to decoder.SupportedEventTopics()
	// when decoder implements pool.IPoolFactoryDecoderWithTopics, nil
	// otherwise (fetch every log from FactoryAddresses, filter client-side
	// via IsEventSupported -- still correct, just less targeted).
	topics     [][]common.Hash
	targetHead *uint64
}

var _ pool.IPoolsBackfiller = (*FilterLogsBackfiller)(nil)

func NewFilterLogsBackfiller(
	decoder IPoolFactoryDecoder, ethrpcClient *ethrpc.Client, cfg BackfillConfig,
) (*FilterLogsBackfiller, error) {
	if cfg.MaxBlockRangePerScan == 0 {
		return nil, errors.New("poolfactory: BackfillConfig.MaxBlockRangePerScan must be > 0")
	}

	var topics [][]common.Hash
	if withTopics, ok := decoder.(pool.IPoolFactoryDecoderWithTopics); ok {
		topics = [][]common.Hash{withTopics.SupportedEventTopics()}
	}

	return &FilterLogsBackfiller{
		decoder:      decoder,
		ethrpcClient: ethrpcClient,
		cfg:          cfg,
		topics:       topics,
		logger: logger.WithFields(logger.Fields{
			"component": "poolfactory.FilterLogsBackfiller",
			"exchange":  cfg.Exchange,
		}),
	}, nil
}

func (u *FilterLogsBackfiller) Backfill(ctx context.Context, metadataBytes []byte) ([]entity.Pool, []byte, bool, error) {
	meta, err := u.parseMetadata(metadataBytes)
	if err != nil {
		return nil, metadataBytes, false, err
	}
	if meta.Done {
		return nil, metadataBytes, true, nil
	}

	if u.targetHead == nil {
		head, err := u.ethrpcClient.GetBlockNumber(ctx)
		if err != nil {
			return nil, metadataBytes, false, err
		}
		u.targetHead = &head
	}

	if meta.LastScannedBlock > *u.targetHead {
		return nil, metadataBytes, true, nil
	}
	fromBlock := meta.LastScannedBlock
	toBlock := min(fromBlock+u.cfg.MaxBlockRangePerScan-1, *u.targetHead)

	logs, err := u.ethrpcClient.GetETHClient().FilterLogs(ctx, ethereum.FilterQuery{
		FromBlock: new(big.Int).SetUint64(fromBlock),
		ToBlock:   new(big.Int).SetUint64(toBlock),
		Addresses: u.cfg.FactoryAddresses,
		Topics:    u.topics, // nil unless decoder implements IPoolFactoryDecoderWithTopics
	})
	if err != nil {
		return nil, metadataBytes, false, err // cursor NOT advanced; caller retries the same window
	}

	pools := make([]entity.Pool, 0, len(logs))
	for _, l := range logs {
		var topic0 common.Hash
		if len(l.Topics) > 0 {
			topic0 = l.Topics[0]
		}
		if !u.decoder.IsEventSupported(topic0) {
			continue
		}
		p, err := u.decoder.DecodePoolCreated(l)
		if err != nil {
			u.logger.WithFields(logger.Fields{"error": err, "txHash": l.TxHash.Hex()}).
				Error("failed to decode pool-created log during backfill")
			// Cursor NOT advanced (metadataBytes returned unchanged): some
			// IPoolFactoryDecoder implementations perform RPC inside
			// DecodePoolCreated (e.g. euler-swap/v1), so treating this log's
			// failure as skippable would let a transient RPC error silently
			// and permanently omit this pool once the window moves past it.
			// The retry re-decodes the whole window, safe since decoding is
			// pure and pools already saved are deduped downstream.
			return nil, metadataBytes, false, err
		}
		if p != nil {
			pools = append(pools, *p)
		}
	}

	done := toBlock >= *u.targetHead
	newMetadataBytes, err := json.Marshal(backfillMetadata{LastScannedBlock: toBlock + 1, Done: done})
	if err != nil {
		return nil, metadataBytes, false, err
	}

	u.logger.WithFields(logger.Fields{
		"newPools":  len(pools),
		"fromBlock": fromBlock,
		"toBlock":   toBlock,
		"done":      done,
	}).Info("finished backfill scan window")

	return pools, newMetadataBytes, done, nil
}

func (u *FilterLogsBackfiller) parseMetadata(metadataBytes []byte) (backfillMetadata, error) {
	if len(metadataBytes) == 0 {
		return backfillMetadata{LastScannedBlock: u.cfg.StartBlock}, nil
	}
	var meta backfillMetadata
	if err := json.Unmarshal(metadataBytes, &meta); err != nil {
		return backfillMetadata{}, err
	}
	return meta, nil
}
