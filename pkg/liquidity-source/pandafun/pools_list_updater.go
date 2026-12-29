package pandafun

import (
	"context"
	"time"

	"github.com/KyberNetwork/ethrpc"
	"github.com/KyberNetwork/logger"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/goccy/go-json"
	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	poollist "github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool/list"
)

type PoolsListUpdater struct {
	config       *Config
	ethrpcClient *ethrpc.Client
}

var _ = poollist.RegisterFactoryCE(DexType, NewPoolsListUpdater)

func NewPoolsListUpdater(
	config *Config,
	ethrpcClient *ethrpc.Client,
) *PoolsListUpdater {
	return &PoolsListUpdater{
		config:       config,
		ethrpcClient: ethrpcClient,
	}
}

func (d *PoolsListUpdater) GetNewPools(ctx context.Context, metadataBytes []byte) ([]entity.Pool, []byte, error) {
	var metadata Metadata
	if len(metadataBytes) != 0 {
		if err := json.Unmarshal(metadataBytes, &metadata); err != nil {
			return nil, metadataBytes, err
		}
	}

	factoryABI, _ := FactoryContractMetaData.GetAbi()
	var lengthBI *uint256.Int
	if _, err := d.ethrpcClient.NewRequest().AddCall(&ethrpc.Call{
		ABI:    *factoryABI,
		Target: d.config.FactoryAddress,
		Method: "allPoolsLength",
		Params: nil,
	}, []any{&lengthBI}).Call(); err != nil {
		logger.WithFields(logger.Fields{
			"error": err,
		}).Errorf("failed to get number of pools from master address")

		return nil, metadataBytes, err
	}

	totalNumberOfPools := int(lengthBI.Uint64())
	batchSize := d.config.NewPoolLimit
	currentOffset := metadata.Offset
	if currentOffset+batchSize > totalNumberOfPools {
		batchSize = totalNumberOfPools - currentOffset
		if batchSize <= 0 {
			return nil, metadataBytes, nil
		}
	}
	getPoolAddressRequest := d.ethrpcClient.NewRequest()
	var poolAddresses = make([]common.Address, batchSize)
	for i := range batchSize {
		getPoolAddressRequest.AddCall(&ethrpc.Call{
			ABI:    *factoryABI,
			Target: d.config.FactoryAddress,
			Method: "allPools",
			Params: []any{uint256.NewInt(uint64(currentOffset + i))},
		}, []any{&poolAddresses[i]})
	}
	if _, err := getPoolAddressRequest.Aggregate(); err != nil {
		logger.WithFields(logger.Fields{
			"error": err,
		}).Errorf("failed to get pool addresses")

		return nil, metadataBytes, err
	}

	pools, err := d.processBatch(ctx, poolAddresses)
	if err != nil {
		logger.WithFields(logger.Fields{
			"error": err,
		}).Errorf("failed to process get pool states")

		return nil, metadataBytes, err
	}

	if len(pools) > 0 {
		logger.WithFields(logger.Fields{
			"dexID":                     d.config.DexID,
			"batchSize":                 batchSize,
			"totalNumberOfUpdatedPools": currentOffset + batchSize,
			"totalNumberOfPools":        totalNumberOfPools,
		}).Info("scan NomiSwapStablePoolMaster")
	}

	nextOffset := min(currentOffset+batchSize, totalNumberOfPools)

	newMetadataBytes, err := json.Marshal(Metadata{
		Offset: nextOffset,
	})
	if err != nil {
		return nil, metadataBytes, err
	}

	return pools, newMetadataBytes, nil
}

func (d *PoolsListUpdater) processBatch(ctx context.Context, poolAddresses []common.Address) ([]entity.Pool, error) {
	var (
		tokens    = make([][2]common.Address, len(poolAddresses))
		graduated = make([]bool, len(poolAddresses))
	)

	poolABI, _ := PoolContractMetaData.GetAbi()
	calls := d.ethrpcClient.NewRequest().SetContext(ctx)

	for i := range poolAddresses {
		calls.AddCall(&ethrpc.Call{
			ABI:    *poolABI,
			Target: poolAddresses[i].Hex(),
			Method: "baseToken",
			Params: nil,
		}, []any{&tokens[i][0]})
		calls.AddCall(&ethrpc.Call{
			ABI:    *poolABI,
			Target: poolAddresses[i].Hex(),
			Method: "pandaToken",
			Params: nil,
		}, []any{&tokens[i][1]})
		calls.AddCall(&ethrpc.Call{
			ABI:    *poolABI,
			Target: poolAddresses[i].Hex(),
			Method: "graduated",
			Params: nil,
		}, []any{&graduated[i]})
	}

	if _, err := calls.Aggregate(); err != nil {
		logger.WithFields(logger.Fields{
			"error": err,
		}).Errorf("failed to get pool type and assets")

		return nil, err
	}

	var pools = make([]entity.Pool, 0, len(poolAddresses))
	for i := range poolAddresses {
		if graduated[i] {
			continue
		}

		poolAddress := hexutil.Encode(poolAddresses[i][:])
		token0Address := hexutil.Encode(tokens[i][0][:])
		token1Address := hexutil.Encode(tokens[i][1][:])
		var token0 = entity.PoolToken{
			Address:   token0Address,
			Swappable: true,
		}
		var token1 = entity.PoolToken{
			Address:   token1Address,
			Swappable: true,
		}

		newPool := entity.Pool{
			Address:   poolAddress,
			Exchange:  d.config.DexID,
			Type:      DexType,
			Timestamp: time.Now().Unix(),
			Reserves:  entity.PoolReserves{"0", "0"},
			Tokens:    []*entity.PoolToken{&token0, &token1},
		}

		pools = append(pools, newPool)
	}
	return pools, nil
}
