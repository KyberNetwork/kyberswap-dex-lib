package nadfun

import (
	"bytes"
	"text/template"

	"github.com/holiman/uint256"
)

const (
	graphFirstLimit = 1000
)

type CurvesQueryParams struct {
	LastBlockTimestamp *uint256.Int
	First              int
}

type SubgraphCurve struct {
	Token          string `json:"token"`
	BlockTimestamp string `json:"blockTimestamp"`
}

func getCurvesQuery(lastBlockTimestamp *uint256.Int, first int) string {
	var tpl bytes.Buffer
	td := CurvesQueryParams{
		lastBlockTimestamp,
		first,
	}

	t, err := template.New("curvesQuery").Parse(`{
		curves(
			where: {
				blockTimestamp_gte: {{ .LastBlockTimestamp }},
				isLocked: false,
				isGraduated: false
			},
			first: {{ .First }},
			orderBy: blockTimestamp,
			orderDirection: asc
		) {
			token
			blockTimestamp
		}
	}`)

	if err != nil {
		panic(err)
	}

	err = t.Execute(&tpl, td)

	if err != nil {
		panic(err)
	}

	return tpl.String()
}
