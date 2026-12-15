package lunarbasev2

import (
	"slices"
	"strings"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/valueobject"
)

type LaneConfig struct {
	ID      uint64 `json:"id"`
	Asset   string `json:"asset"`
	Enabled bool   `json:"enabled"`
}

type Config struct {
	ChainID valueobject.ChainID `json:"chainID"`
	DexID   string              `json:"dexID"`
	Core    string              `json:"core"`
	Cash    string              `json:"cash"`
	Router  string              `json:"router"` // immediate caller of the Core
	Origin  string              `json:"origin"` // tx.origin used for fee policy
	Lanes   []LaneConfig        `json:"lanes"`
}

func normalize(c *Config) (Config, error) {
	if c == nil || c.ChainID != valueobject.ChainIDBSC || len(c.Lanes) == 0 {
		return Config{}, errInvalidPool
	}
	cfg := *c
	cfg.Lanes = slices.Clone(c.Lanes)
	if cfg.DexID == "" {
		cfg.DexID = DexType
	}
	for _, addr := range []*string{&cfg.Core, &cfg.Cash, &cfg.Router, &cfg.Origin} {
		if !validAddress(*addr) || valueobject.IsNative(*addr) {
			return Config{}, errInvalidPool
		}
		*addr = strings.ToLower(*addr)
	}
	ids := make(map[uint64]bool)
	assets := map[string]bool{cfg.Cash: true, cfg.Core: true}
	for i, lane := range cfg.Lanes {
		token := valueobject.WrapNativeLower(lane.Asset, c.ChainID)
		if ids[lane.ID] || !validAddress(lane.Asset) || assets[token] {
			return Config{}, errInvalidPool
		}
		ids[lane.ID], assets[token] = true, true
		cfg.Lanes[i].Asset = strings.ToLower(lane.Asset)
	}
	return cfg, nil
}

func (c *Config) market(l LaneConfig) StaticExtra {
	return StaticExtra{Core: c.Core, Cash: c.Cash, Base: l.Asset, LaneID: l.ID}
}
