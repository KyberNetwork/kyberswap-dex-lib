package shared

import (
	"fmt"
	"strings"
)

type SubgraphPool struct {
	ID              string `json:"id"`
	Address         string `json:"address"`
	PoolType        string `json:"poolType"`
	PoolTypeVersion *int64 `json:"poolTypeVersion"`
	CreateTime      int64  `json:"createTime"`
	Tokens          []struct {
		Address  string `json:"address"`
		Decimals int    `json:"decimals"`
		Weight   string `json:"weight"`
	} `json:"tokens"`
}

func BuildSubgraphPoolsQuery(
	poolTypes []string,
	lastCreateTime int64,
	first int,
	skip int,
) string {
	q := `{
		pools(
			where : {
				poolType_in: %v,
				createTime_gte: %v
			},
			first: %v,
			skip: %v,
			orderBy: createTime,
			orderDirection: asc,
		) {
			id
			address
			poolType
			poolTypeVersion
			createTime
			tokens {
			  address
			  decimals
			  weight
			}
		}
	}`

	poolTypesStr := fmt.Sprintf(
		`["%v"]`,
		strings.Join(poolTypes, `","`),
	)

	return fmt.Sprintf(q, poolTypesStr, lastCreateTime, first, skip)
}
