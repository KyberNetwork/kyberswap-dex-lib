package unipoolv3

import (
	"fmt"
	"strings"

	"github.com/ethereum/go-ethereum/common"

	sdk "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/unipool/v3/internal/unipoolv3"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/unipool/v3/internal/unipoolv3/tracker"
)

// Config holds every contract address the source needs; none has a default, so a deployment is wired by the
// consumer's properties only.
type Config struct {
	DexID string `json:"dexID"`
	// FactoryAddress emits PairCreated for every pair.
	FactoryAddress string `json:"factoryAddress"`
	// BeaconAddress is the UpgradeableBeacon every pair proxies through.
	BeaconAddress string `json:"beaconAddress"`
	// ImplementationAddress is the pair implementation the beacon must serve: a pair whose beacon serves another
	// one, or whose implementation's code is not the one this source ports, is not quoted.
	ImplementationAddress string `json:"implementationAddress"`
	// PairProxyCodehash is the runtime code hash of a pair proxy of the beacon (the beacon address is an immutable
	// of the proxy's code): an address with other code is not a pair.
	PairProxyCodehash string `json:"pairProxyCodehash"`
	// MaxLogRange caps the block span of one eth_getLogs the tracker sends (0: the whole span, split in halves when
	// the node refuses it).
	MaxLogRange uint64 `json:"maxLogRange"`
}

// validate checks that every address and the code hash are set and well formed, and lowercases them.
func (c *Config) validate() error {
	for name, addr := range map[string]*string{
		"factoryAddress":        &c.FactoryAddress,
		"beaconAddress":         &c.BeaconAddress,
		"implementationAddress": &c.ImplementationAddress,
	} {
		if !common.IsHexAddress(*addr) || common.HexToAddress(*addr) == (common.Address{}) {
			return fmt.Errorf("%w: %s=%q", ErrInvalidConfig, name, *addr)
		}
		*addr = strings.ToLower(*addr)
	}
	h := strings.ToLower(c.PairProxyCodehash)
	if len(h) != 66 || !strings.HasPrefix(h, "0x") || common.HexToHash(h) == (common.Hash{}) ||
		strings.Trim(h[2:], "0123456789abcdef") != "" {
		return fmt.Errorf("%w: pairProxyCodehash=%q", ErrInvalidConfig, c.PairProxyCodehash)
	}
	c.PairProxyCodehash = h
	return nil
}

// trackerConfig is the state reader's configuration: the configured addresses, and the implementation pinned to
// the code hash the vendored math ports.
func (c *Config) trackerConfig() (*tracker.Config, error) {
	if err := c.validate(); err != nil {
		return nil, err
	}
	factory, err := tracker.ParseAddress(c.FactoryAddress)
	if err != nil {
		return nil, err
	}
	beacon, err := tracker.ParseAddress(c.BeaconAddress)
	if err != nil {
		return nil, err
	}
	impl, err := tracker.ParseAddress(c.ImplementationAddress)
	if err != nil {
		return nil, err
	}
	return &tracker.Config{
		Factory:         factory,
		Beacon:          beacon,
		ProxyCodehash:   tracker.MustHash(c.PairProxyCodehash),
		Implementations: []tracker.Implementation{{Address: impl, Codehash: tracker.MustHash(sdk.ImplementationCodehash)}},
		Method:          tracker.ReadStorageAt,
		MaxLogRange:     c.MaxLogRange,
		LogOverlap:      logOverlapBlocks,
	}, nil
}
