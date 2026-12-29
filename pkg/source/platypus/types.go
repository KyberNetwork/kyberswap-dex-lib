package platypus

import (
	"net/http"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/holiman/uint256"
)

type Config struct {
	DexID           string      `json:"dexID"`
	SubgraphAPI     string      `json:"subgraphAPI"`
	SubgraphHeaders http.Header `json:"subgraphHeaders"`
}

type SubgraphPool struct {
	ID         string `json:"id"`
	LastUpdate string `json:"lastUpdate"`
}

type Metadata struct {
	LastUpdate string `json:"lastUpdate"`
}

type Asset struct {
	Address          string       `json:"address"`
	Decimals         uint8        `json:"decimals"`
	Cash             *uint256.Int `json:"cash"`
	Liability        *uint256.Int `json:"liability"`
	UnderlyingToken  string       `json:"underlyingToken"`
	AggregateAccount string       `json:"aggregateAccount"`
}

type Extra struct {
	PriceOracle    string           `json:"priceOracle"`
	OracleType     string           `json:"oracleType"`
	C1             *uint256.Int     `json:"c1"`
	HaircutRate    *uint256.Int     `json:"haircutRate"`
	RetentionRatio *uint256.Int     `json:"retentionRatio"`
	SlippageParamK *uint256.Int     `json:"slippageParamK"`
	SlippageParamN *uint256.Int     `json:"slippageParamN"`
	XThreshold     *uint256.Int     `json:"xThreshold"`
	Paused         bool             `json:"paused"`
	SAvaxRate      *uint256.Int     `json:"sAvaxRate"`
	AssetByToken   map[string]Asset `json:"assetByToken"`
}

func newExtra(poolState PoolState, assetStates []AssetState, sAvaxRate *uint256.Int) Extra {
	assetByToken := make(map[string]Asset, len(assetStates))
	for _, assetState := range assetStates {
		token := hexutil.Encode(assetState.UnderlyingToken[:])
		assetByToken[token] = Asset{
			Address:          assetState.Address,
			Decimals:         assetState.Decimals,
			Cash:             assetState.Cash,
			Liability:        assetState.Liability,
			UnderlyingToken:  token,
			AggregateAccount: hexutil.Encode(assetState.AggregateAccount[:]),
		}
	}

	priceOracle := hexutil.Encode(poolState.PriceOracle[:])
	extra := Extra{
		PriceOracle:    priceOracle,
		OracleType:     getOracleType(priceOracle),
		C1:             poolState.C1,
		HaircutRate:    poolState.HaircutRate,
		RetentionRatio: poolState.RetentionRatio,
		SlippageParamK: poolState.SlippageParamK,
		SlippageParamN: poolState.SlippageParamN,
		XThreshold:     poolState.XThreshold,
		Paused:         poolState.Paused,
		AssetByToken:   assetByToken,
	}

	poolType := getPoolTypeByPriceOracle(priceOracle)
	if poolType == PoolTypePlatypusAvax {
		extra.SAvaxRate = sAvaxRate
	}

	return extra
}

// PoolState represents data of pool smart contract
type PoolState struct {
	Address        string
	C1             *uint256.Int
	HaircutRate    *uint256.Int
	PriceOracle    common.Address
	RetentionRatio *uint256.Int
	SlippageParamK *uint256.Int
	SlippageParamN *uint256.Int
	TokenAddresses []common.Address
	XThreshold     *uint256.Int
	Paused         bool
}

// AssetState represents data of asset smart contract
type AssetState struct {
	Address          string
	Decimals         uint8
	Cash             *uint256.Int
	Liability        *uint256.Int
	UnderlyingToken  common.Address
	AggregateAccount common.Address
}

// SwapInfo carries the haircut of a quote to UpdateState.
type SwapInfo struct {
	haircut uint256.Int
}

type Gas struct {
	Swap int64
}
