package nadswap

import (
	"math/big"

	"github.com/KyberNetwork/ethrpc/abi"
	"github.com/ethereum/go-ethereum/core/types"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
)

type ILogDecoder interface {
	Decode(logs []types.Log, blockHeaders map[uint64]entity.BlockHeader) (ReserveData, *big.Int, error)
}

type LogDecoder struct{}

func NewLogDecoder() *LogDecoder { return &LogDecoder{} }

func (d *LogDecoder) Decode(logs []types.Log, _ map[uint64]entity.BlockHeader) (ReserveData, *big.Int, error) {
	latest := d.findLatestSyncEvent(logs)
	if len(latest.Data) == 0 {
		return ReserveData{}, nil, nil
	}

	var rd ReserveData
	if err := abi.UnpackIntoInterface(&pairABI, &rd, "Sync", latest.Data); err != nil {
		return ReserveData{}, nil, err
	}
	return rd, new(big.Int).SetUint64(latest.BlockNumber), nil
}

func (d *LogDecoder) findLatestSyncEvent(logs []types.Log) types.Log {
	var latest types.Log
	syncTopic := pairABI.Events["Sync"].ID
	for _, log := range logs {
		if log.Removed || len(log.Topics) == 0 || log.Topics[0] != syncTopic {
			continue
		}
		if latest.BlockNumber < log.BlockNumber ||
			(latest.BlockNumber == log.BlockNumber && latest.TxIndex < log.TxIndex) ||
			(latest.BlockNumber == log.BlockNumber && latest.TxIndex == log.TxIndex && latest.Index < log.Index) {
			latest = log
		}
	}
	return latest
}
