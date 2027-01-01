package shared

type SubgraphPool struct {
	Address    string `json:"address"`
	CreateTime int64  `json:"createTime"`
	Hook       struct {
		Address string   `json:"address"`
		Type    HookType `json:"type"`
	} `json:"hook"`
	PoolTokens []SubgraphToken `json:"poolTokens"`
}

type SubgraphRateProviderData struct {
	Address  string `json:"address"`
	Reviewed bool   `json:"reviewed"`
	Summary  string `json:"summary"`
}

type SubgraphTokenRateProvider struct {
	Chain                 string                   `json:"chain"`
	TokenAddress          string                   `json:"tokenAddress"`
	PriceRateProviderData SubgraphRateProviderData `json:"priceRateProviderData"`
}

type SubgraphToken struct {
	Address              string `json:"address"`
	CanUseBufferForSwaps bool   `json:"canUseBufferForSwaps"`
	PriceRateProvider    string `json:"priceRateProvider"`
	UnderlyingToken      struct {
		Address string `json:"address"`
	} `json:"underlyingToken"`
}

const (
	VarChain        = "chain"
	VarPoolType     = "poolType"
	VarCreateTimeGt = "createTimeGt"
	VarFirst        = "first"
	VarSkip         = "skip"
)

const SubgraphPoolsQuery = `query(
	$` + VarChain + `: GqlChain!
	$` + VarPoolType + `: GqlPoolType!
	$` + VarCreateTimeGt + `: Int!
	$` + VarFirst + `: Int!
	$` + VarSkip + `: Int!
) {
	poolGetPools(
		where: {
			chainIn: [$` + VarChain + `]
			protocolVersionIn: [3]
			poolTypeIn: [$` + VarPoolType + `]
			createTime: {gt: $` + VarCreateTimeGt + `}
		}
		first: $` + VarFirst + `
		skip: $` + VarSkip + `
	) {
		address
		createTime
		hook {
			address
			type
		}
		poolTokens {
			address
			canUseBufferForSwaps
			priceRateProvider
			underlyingToken {
				address
			}
		}
	}
}`

const SubgraphRateProvidersQuery = `query(
	$` + VarChain + `: GqlChain!
) {
	tokenGetRateProviders(
		chains: [$` + VarChain + `]
	) {
		chain
		tokenAddress
		priceRateProviderData {
			address
			reviewed
			summary
		}
	}
}`
