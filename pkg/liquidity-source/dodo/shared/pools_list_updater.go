package shared

import (
	"context"
	"errors"
	"fmt"
	"strconv"

	"github.com/KyberNetwork/kutils"
	"github.com/KyberNetwork/logger"
	"github.com/goccy/go-json"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	graphqlpkg "github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/graphql"
)

type PoolsListUpdater struct {
	config        *Config
	graphqlClient *graphqlpkg.Client
}

func NewPoolsListUpdater(
	cfg *Config,
	graphqlClient *graphqlpkg.Client,
) *PoolsListUpdater {
	return &PoolsListUpdater{
		config:        cfg,
		graphqlClient: graphqlClient,
	}
}

func (d *PoolsListUpdater) GetNewPoolsByType(
	ctx context.Context,
	poolType string,
	subgraphPoolType string,
	metadata Metadata,
) ([]entity.Pool, Metadata, error) {
	if d.graphqlClient == nil {
		return nil, Metadata{}, errors.New("graphql client is nil")
	}
	subgraphPools, err := d.getPoolsList(ctx, d.config.NewPoolLimit, 0, subgraphPoolType, metadata.LastCreatedAtTimestamp)
	if err != nil {
		return nil, Metadata{}, err
	}

	logger.Infof("got %v pools from subgraph for type %v", len(subgraphPools), subgraphPoolType)

	pools := make([]entity.Pool, 0, len(subgraphPools))
	var staticExtra StaticExtra
	for _, pool := range subgraphPools {
		var tokens []*entity.PoolToken
		var reserves []string
		staticExtra = StaticExtra{
			PoolId:           pool.ID,
			LpToken:          pool.BaseLpToken.Address,
			Type:             pool.Type,
			DodoV1SellHelper: d.config.DodoV1SellHelper,
		}

		if pool.BaseToken.Address != "" {
			baseTokenDecimals, err := kutils.Atou[uint8](pool.BaseToken.Decimals)
			if err != nil {
				logger.WithFields(logger.Fields{
					"decimals": pool.BaseToken.Decimals,
				}).Warn("failed to convert decimals from string to int")
				baseTokenDecimals = defaultTokenDecimals
			}

			tokenModel := entity.PoolToken{
				Address:   pool.BaseToken.Address,
				Symbol:    pool.BaseToken.Symbol,
				Decimals:  baseTokenDecimals,
				Swappable: true,
			}

			tokens = append(tokens, &tokenModel)
			reserves = append(reserves, zeroString)
		} else {
			logger.WithFields(logger.Fields{
				"poolID": pool.ID,
			}).Errorf("base token address is empty")
		}

		if pool.QuoteToken.Address != "" {
			quoteTokenDecimals, err := kutils.Atou[uint8](pool.QuoteToken.Decimals)
			if err != nil {
				logger.WithFields(logger.Fields{
					"decimals": pool.BaseToken.Decimals,
				}).Warn("failed to convert decimals from string to int")
				quoteTokenDecimals = defaultTokenDecimals
			}

			tokenModel := entity.PoolToken{
				Address:   pool.QuoteToken.Address,
				Symbol:    pool.QuoteToken.Symbol,
				Decimals:  quoteTokenDecimals,
				Swappable: true,
			}

			tokens = append(tokens, &tokenModel)
			reserves = append(reserves, zeroString)
		} else {
			logger.WithFields(logger.Fields{
				"poolID": pool.ID,
			}).Errorf("quote token address is empty")
		}

		staticExtraBytes, err := json.Marshal(staticExtra)
		if err != nil {
			logger.WithFields(logger.Fields{
				"error": err,
			}).Errorf("failed to marshal static extra data")
			return nil, Metadata{}, err
		}

		createdAtTimestamp, err := strconv.ParseInt(pool.CreatedAtTimestamp, 10, 64)
		if err != nil {
			logger.WithFields(logger.Fields{
				"poolID":             pool.ID,
				"createdAtTimestamp": pool.CreatedAtTimestamp,
			}).Errorf("failed to convert createdAtTimestamp from string to int")

			createdAtTimestamp = 0
		}

		var newPool = entity.Pool{
			Address:     pool.ID,
			Exchange:    d.config.DexID,
			Type:        poolType,
			Timestamp:   createdAtTimestamp,
			Reserves:    reserves,
			Tokens:      tokens,
			StaticExtra: string(staticExtraBytes),
		}
		pools = append(pools, newPool)
	}

	var lastCreatedAtTimestamp = metadata.LastCreatedAtTimestamp
	if len(subgraphPools) > 0 {
		lastSubgraphPool := subgraphPools[len(subgraphPools)-1]
		ts, parseErr := strconv.ParseUint(lastSubgraphPool.CreatedAtTimestamp, 10, 64)
		if parseErr != nil {
			logger.WithFields(logger.Fields{
				"createdAtTimestamp": lastSubgraphPool.CreatedAtTimestamp,
				"poolID":             lastSubgraphPool.ID,
				"error":              parseErr,
			}).Errorf("failed to set string createdAtTimestamp to uint64")

			return nil, Metadata{}, parseErr
		}

		lastCreatedAtTimestamp = ts
	}

	return pools, Metadata{LastCreatedAtTimestamp: lastCreatedAtTimestamp}, nil
}

func (d *PoolsListUpdater) getPoolsList(
	ctx context.Context,
	first, skip int,
	dexType string,
	lastCreateTime uint64,
) ([]SubgraphPool, error) {
	// 'CLASSICAL', 'DVM', 'DSP', 'DPP' pools
	req := graphqlpkg.NewRequest(fmt.Sprintf(`{
		pairs(
				first: %v, 
				skip: %v, 
				where: {
						type: "%v"
						createdAtTimestamp_gte: %v
				}, 
				orderBy: createdAtTimestamp, 
				orderDirection: asc
		){
			id
			baseToken {
			    id
			    name
			    symbol
			    decimals
			}
			quoteToken {
			    id
			    name
			    symbol
			    decimals
			}
			baseLpToken { # LP token
			    id
				name
				symbol
				decimals
			}
			i
			k
			mtFeeRate
			lpFeeRate
			baseReserve
			quoteReserve
			isTradeAllowed
			type
            createdAtTimestamp
		}
	}`, first, skip, dexType, lastCreateTime))

	var response struct {
		Pairs []SubgraphPool `json:"pairs"`
	}
	if err := d.graphqlClient.Run(ctx, req, &response); err != nil {
		logger.Errorf("failed to query subgraph, err %v", err)
		return nil, err
	}

	return response.Pairs, nil
}
