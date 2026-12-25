package ekuboob

import (
	"bytes"
	"fmt"
	"math"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/samber/lo"

	orderbook "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/order-book"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/valueobject"
)

// verifiedLimitOrderChains lists the chains in pkg/valueobject with verified Ekubo EVM LimitOrders,
// LimitOrdersManager and LimitOrdersDataFetcher deployments (commit 47a26ec6572faa1336947ced5850e745fd3c6b84).
// A YulRouter v0.9.0 deployment alone does not imply a usable book and depth lens. The same contracts are also deployed
// on MegaETH (4326), Gnosis (100), World Chain (480) and Ink (57073), whose books had no order as of 2026-12-23. A chain
// also needs its constant and wrapped native token in pkg/valueobject to be added here.
var verifiedLimitOrderChains = map[valueobject.ChainID]bool{
	valueobject.ChainIDEthereum:    true,
	valueobject.ChainIDOptimism:    true,
	valueobject.ChainIDBSC:         true,
	valueobject.ChainIDUnichain:    true,
	valueobject.ChainIDPolygon:     true,
	valueobject.ChainIDMonad:       true,
	valueobject.ChainIDRobinhood:   true,
	valueobject.ChainIDBase:        true,
	valueobject.ChainIDArbitrumOne: true,
	valueobject.ChainIDElysium:     true,
}

// IsSupportedChain reports whether chainID has a verified Ekubo LimitOrders + LimitOrdersDataFetcher deployment
// and wrapped-native token entry in pkg/valueobject.
func IsSupportedChain(chainID valueobject.ChainID) bool {
	return verifiedLimitOrderChains[chainID] && valueobject.WrappedNativeMap[chainID] != ""
}

// PairConfig seeds a pair of raw on-chain book token addresses (use 0x0000000000000000000000000000000000000000
// or 0xEeeeeEeeeEeEeeEeEeEeeEEEeeeeEeeeeeeeEEeE for native currency; order does not matter).
type PairConfig struct {
	TokenA string `json:"tokenA"`
	TokenB string `json:"tokenB"`
}

// Config is populated from the consumer's per-dex properties; no contract addresses are hardcoded.
type Config struct {
	DexID            string              `json:"dexId"`
	ChainID          valueobject.ChainID `json:"chainId"`
	Core             string              `json:"core"`
	LimitOrders      string              `json:"limitOrders"`
	DataFetcher      string              `json:"dataFetcher"`
	Router           string              `json:"router"` // Ekubo YulRouter, which executes the swaps
	Pairs            []PairConfig        `json:"pairs,omitempty"`
	MaxLevelsPerSide uint64              `json:"maxLevelsPerSide,omitempty"`
	MaxAgeSec        int64               `json:"maxAgeSec,omitempty"`
}

func (c *Config) validate() error {
	if c == nil {
		return ErrInvalidConfig
	}
	if !IsSupportedChain(c.ChainID) {
		return fmt.Errorf("%w: chainId=%d", ErrUnsupportedChain, c.ChainID)
	}
	for _, field := range []struct {
		name string
		ptr  *string
	}{
		{"core", &c.Core},
		{"limitOrders", &c.LimitOrders},
		{"dataFetcher", &c.DataFetcher},
		{"router", &c.Router},
	} {
		addr := common.HexToAddress(*field.ptr)
		if !common.IsHexAddress(*field.ptr) || addr == (common.Address{}) {
			return fmt.Errorf("%w: %s=%q", ErrInvalidConfig, field.name, *field.ptr)
		}
		*field.ptr = hexutil.Encode(addr[:])
	}
	if len(lo.Uniq([]string{c.Core, c.LimitOrders, c.DataFetcher, c.Router})) != 4 {
		return fmt.Errorf("%w: contract addresses must be distinct", ErrInvalidConfig)
	}
	// Each depth query asks for one extra row to detect truncation. Bound the
	// memory and gas of a dense window as well as the size of persisted books.
	if c.MaxLevelsPerSide > 1024 {
		return fmt.Errorf("%w: maxLevelsPerSide=%d exceeds 1024", ErrInvalidConfig, c.MaxLevelsPerSide)
	}
	if c.MaxAgeSec < 0 || c.MaxAgeSec > math.MaxInt64/int64(time.Second) {
		return fmt.Errorf("%w: maxAgeSec=%d", ErrInvalidConfig, c.MaxAgeSec)
	}
	for i, pair := range c.Pairs {
		a, b, err := normalizeBookPair(pair.TokenA, pair.TokenB)
		if err != nil {
			return fmt.Errorf("%w: pairs[%d]: %v", ErrInvalidConfig, i, err)
		}
		if sameGraphToken(a, b, c.ChainID) {
			return fmt.Errorf("%w: pairs[%d] connects a native token to its wrapper", ErrInvalidConfig, i)
		}
	}
	return nil
}

func (c *Config) maxLevelsPerSide() uint64 {
	if c.MaxLevelsPerSide == 0 {
		return DefaultMaxLevelsPerSide
	}
	return c.MaxLevelsPerSide
}

// normalizeBookPair converts raw config token strings into strictly sorted on-chain Ekubo book addresses
// (where native currency is represented as address(0)).
func normalizeBookPair(tokenA, tokenB string) (common.Address, common.Address, error) {
	a, err := parseBookToken(tokenA)
	if err != nil {
		return common.Address{}, common.Address{}, err
	}
	b, err := parseBookToken(tokenB)
	if err != nil {
		return common.Address{}, common.Address{}, err
	}
	if a == b {
		return common.Address{}, common.Address{}, fmt.Errorf("identical tokens %s", hexutil.Encode(a[:]))
	}
	if compareAddress(a, b) > 0 {
		a, b = b, a
	}
	return a, b, nil
}

func parseBookToken(raw string) (common.Address, error) {
	if !common.IsHexAddress(raw) {
		return common.Address{}, fmt.Errorf("invalid address %q", raw)
	}
	if valueobject.IsNativeOrZero(raw) {
		return common.Address{}, nil
	}
	return common.HexToAddress(raw), nil
}

func compareAddress(a, b common.Address) int {
	return bytes.Compare(a[:], b[:])
}

func sameGraphToken(a, b common.Address, chain valueobject.ChainID) bool {
	return a == (common.Address{}) && b == common.HexToAddress(valueobject.WrappedNativeMap[chain])
}

func maxAgeSeconds(seconds int64) int64 {
	if seconds == 0 {
		return int64(orderbook.MaxAge / time.Second)
	}
	return seconds
}
