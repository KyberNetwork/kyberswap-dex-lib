package unipoolv3

import (
	"fmt"
	"strings"

	"github.com/ethereum/go-ethereum/common"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
)

// Config holds the deployment's addresses; none has a default.
type Config struct {
	DexID string `json:"dexID"`
	// FactoryAddress emits PairCreated for every pair.
	FactoryAddress string `json:"factoryAddress"`
	// BeaconAddress is the beacon every pair proxies through. A pair whose beacon serves other code than the one this
	// source ports is not quoted.
	BeaconAddress string `json:"beaconAddress"`
	// TokenGasSkew is, by token, what the pair's transfer of it out costs over its pull of it in with its two balance
	// reads, on the transaction's first swap on the pair and on a later one. A swap is charged half the skew of its OUT
	// token less half that of its IN token: what both ways cost alike is in the gas model. A pair with a token not listed
	// is charged no skew.
	TokenGasSkew map[string][2]int64 `json:"tokenGasSkew"`
}

// validate checks that both addresses are set and well formed, and the tokens of TokenGasSkew well formed, and
// lowercases them.
func (c *Config) validate() error {
	for name, addr := range map[string]*string{"factoryAddress": &c.FactoryAddress, "beaconAddress": &c.BeaconAddress} {
		if !isAddress(*addr) {
			return fmt.Errorf("%w: %s=%q", ErrInvalidConfig, name, *addr)
		}
		*addr = strings.ToLower(*addr)
	}
	skews := make(map[string][2]int64, len(c.TokenGasSkew))
	for token, skew := range c.TokenGasSkew {
		lower := strings.ToLower(token)
		if _, twice := skews[lower]; twice || !isAddress(token) {
			return fmt.Errorf("%w: tokenGasSkew token %q", ErrInvalidConfig, token)
		}
		skews[lower] = skew
	}
	c.TokenGasSkew = skews
	return nil
}

func isAddress(s string) bool {
	return common.IsHexAddress(s) && common.HexToAddress(s) != (common.Address{})
}

// pairGasSkew is the gas skew of a pair's two tokens, by token index; nil when TokenGasSkew does not list both.
func (c *Config) pairGasSkew(tokens []*entity.PoolToken) *[2][2]int64 {
	var skew [2][2]int64
	if len(tokens) != len(skew) {
		return nil
	}
	for i, token := range tokens {
		s, ok := c.TokenGasSkew[strings.ToLower(token.Address)]
		if !ok {
			return nil
		}
		skew[i] = s
	}
	return &skew
}
