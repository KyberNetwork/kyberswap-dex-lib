package uniswapv2

import (
	"math/big"
	"time"

	ethabi "github.com/KyberNetwork/ethrpc/abi"
	"github.com/ethereum/go-ethereum/core/types"
	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
)

type ILogDecoder interface {
	Decode(logs []types.Log, blockHeaders map[uint64]entity.BlockHeader) (ReserveData, *big.Int, error)
}

type LogDecoder struct{}

func NewLogDecoder() *LogDecoder {
	return &LogDecoder{}
}

func (d *LogDecoder) Decode(logs []types.Log, blockHeaders map[uint64]entity.BlockHeader) (ReserveData, *big.Int, error) {
	latestSyncEvent := d.findLatestSyncEvent(logs)

	if len(latestSyncEvent.Data) == 0 {
		return ReserveData{}, nil, nil
	}

	var syncEvent struct{ Reserve0, Reserve1 uint256.Int }
	if err := ethabi.UnpackLog(&uniswapV2PairABI, &syncEvent, "Sync", &latestSyncEvent); err != nil {
		return ReserveData{}, nil, err
	}

	blockNumber := latestSyncEvent.BlockNumber

	blockTimestamp := time.Now().Unix()
	if blockHeader, ok := blockHeaders[blockNumber]; ok {
		blockTimestamp = int64(blockHeader.Timestamp)
	}

	return ReserveData{
		Reserve0:           &syncEvent.Reserve0,
		Reserve1:           &syncEvent.Reserve1,
		BlockTimestampLast: uint32(blockTimestamp),
	}, new(big.Int).SetUint64(blockNumber), nil
}

func (d *LogDecoder) findLatestSyncEvent(logs []types.Log) types.Log {
	var latestEvent types.Log

	for _, log := range logs {
		if log.Removed {
			continue
		}

		if !d.isSyncEvent(log) {
			continue
		}

		if latestEvent.BlockNumber < log.BlockNumber ||
			(latestEvent.BlockNumber == log.BlockNumber && latestEvent.TxIndex < log.TxIndex) ||
			(latestEvent.BlockNumber == log.BlockNumber && latestEvent.TxIndex == log.TxIndex && latestEvent.Index < log.Index) {
			latestEvent = log
		}
	}

	return latestEvent
}

// isSyncEvent returns true if the first topic is a uniswap-v2 sync event
func (d *LogDecoder) isSyncEvent(log types.Log) bool {
	if len(log.Topics) == 0 {
		return false
	}

	return log.Topics[0] == uniswapV2PairABI.Events["Sync"].ID
}
