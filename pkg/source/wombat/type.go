package wombat

import "github.com/holiman/uint256"

type Extra struct {
	Paused             bool             `json:"paused"`
	HaircutRate        *uint256.Int     `json:"haircutRate"`
	AmpFactor          *uint256.Int     `json:"ampFactor"`
	StartCovRatio      *uint256.Int     `json:"startCovRatio"`
	EndCovRatio        *uint256.Int     `json:"endCovRatio"`
	AssetMap           map[string]Asset `json:"assetMap"`
	DependenciesStored bool             `json:"ds"`
}

type Asset struct {
	IsPause                 bool         `json:"isPause"`
	Address                 string       `json:"address"`
	Cash                    *uint256.Int `json:"cash"`
	Liability               *uint256.Int `json:"liability"`
	UnderlyingTokenDecimals uint8        `json:"underlyingTokenDecimals"`
	RelativePrice           *uint256.Int `json:"relativePrice"`
}

type Gas struct {
	Swap int64
}

type Metadata struct {
	LastCreateTime uint64 `json:"lastCreateTime"`
}

type SubgraphPool struct {
	ID               string          `json:"id"`
	Assets           []AssetSubgraph `json:"assets"`
	CreatedTimestamp string          `json:"createdTimestamp"`
}

type SubgraphAsset struct {
	Assets []AssetSubgraph `json:"assets"`
}

type AssetSubgraph struct {
	ID              string                  `json:"id"`
	UnderlyingToken UnderlyingTokenSubgraph `json:"underlyingToken"`
	IsPaused        bool                    `json:"isPaused"`
}

type UnderlyingTokenSubgraph struct {
	ID       string `json:"id"`
	Decimals uint8  `json:"decimals"`
}
