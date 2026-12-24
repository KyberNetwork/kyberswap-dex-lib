package gmxglp

import "github.com/holiman/uint256"

const (
	glpManagerMethodGlp          = "glp"
	glpManagerMethodGetAumInUsdg = "getAumInUsdg"
	erc20MethodTotalSupply       = "totalSupply"
)

type GlpManager struct {
	Address  string
	Glp      string `json:"glp"`
	StakeGlp string `json:"stakeGlp"`

	// getAumInUsdg(true)
	MaximiseAumInUsdg *uint256.Int `json:"maximiseAumInUsdg"`
	// getAumInUsdg(false)
	NotMaximiseAumInUsdg *uint256.Int `json:"notMaximiseAumInUsdg"`
	GlpTotalSupply       *uint256.Int `json:"glpSupply"`
}
