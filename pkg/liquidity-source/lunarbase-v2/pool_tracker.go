package lunarbasev2

import (
	"context"
	"fmt"

	"github.com/KyberNetwork/ethrpc"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/ethereum/go-ethereum/rpc"
	"github.com/goccy/go-json"
	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	pooltrack "github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool/tracker"
)

type PoolTracker struct {
	config Config
	client *rpc.Client
}

var _ = pooltrack.RegisterFactoryCE(DexType, NewPoolTracker)

func NewPoolTracker(config *Config, client *ethrpc.Client) (*PoolTracker, error) {
	cfg, err := normalize(config)
	if err != nil {
		return nil, err
	}
	if client == nil || client.GetETHClient() == nil {
		return nil, errInvalidPool
	}
	return &PoolTracker{config: cfg, client: client.GetETHClient().Client()}, nil
}

// A refresh reads one complete state at an EIP-1898 block hash. The pair
// storage word, balances, APR and partner settings are not reconstructed
// from logs. Recheck canonicality after the batch, including on discovery.
func (t *PoolTracker) latest(ctx context.Context, minimum uint64) (head, error) {
	h, err := getHead(ctx, t.client, "latest")
	if err != nil {
		return h, err
	}
	if uint64(h.Number) < minimum {
		return h, fmt.Errorf("lunarbase-v2: RPC head %d below %d", h.Number, minimum)
	}
	var chain hexutil.Uint64
	if err = t.client.CallContext(ctx, &chain, "eth_chainId"); err != nil {
		return h, err
	}
	if uint64(chain) != uint64(t.config.ChainID) {
		return h, errInvalidPool
	}
	return h, nil
}

func (t *PoolTracker) verify(ctx context.Context, h head) error {
	canonical, err := getHead(ctx, t.client, h.Number.String())
	if err != nil {
		return err
	}
	if canonical != h {
		return fmt.Errorf("lunarbase-v2: noncanonical block %d", h.Number)
	}
	return nil
}

func (t *PoolTracker) readLane(ctx context.Context, h head, l LaneConfig) (p entity.Pool, err error) {
	defer catchDomain(&err)
	cfg := &t.config
	b := batch{core: cfg.Core, block: rpc.BlockNumberOrHashWithHash(h.Hash, true)}
	version := b.call("laneStorageVersion()")
	cash := b.call("cash()")
	paused := b.call("paused()")
	multiplier := b.call("blacklistFeeMultiplier()")
	blacklisted := b.call("isBlacklisted(address)", cfg.Origin)
	membership := b.storage(mappingSlot("lunarbase.storage.partners", common.HexToHash(cfg.Router)))
	laneID := b.call("laneId(address)", l.Asset)
	lane := b.call("lane(address)", l.Asset)
	curve := b.call("laneCurveConfig(address)", l.Asset)
	pair := b.storage(mappingSlot("lunarbase.storage.lanes", uint256.NewInt(l.ID/2).Bytes32()))
	tax := b.call("mevTaxParams()")
	pancake := b.call("pancakeGuardConfig(address)", l.Asset)
	moolah := b.call("moolahGuardEnabled(address)", l.Asset)
	baseAsset, cashAsset := b.asset(l.Asset, cfg.Router), b.asset(cfg.Cash, cfg.Router)
	if err = b.run(ctx, t.client); err != nil {
		return p, err
	}
	if decode(version, 1).u(0, 64) != 5 {
		return p, fmt.Errorf("unsupported lane storage version")
	}
	// lane() returns eight config fields and a quote pair (update block + two 9-word lanes).
	config := decode(lane, 27)
	packed := decode(pair, 1)[0]
	if config.u(8, 40) != packed.Uint64()&((1<<40)-1) || config.u(8, 40) > uint64(h.Number) {
		return p, errInvalidPool
	}
	if decode(cash, 1)[0].Bytes32() != common.HexToHash(cfg.Cash) || decode(laneID, 1).u(0, 64) != l.ID ||
		!config.flag(5) || config[0].IsZero() || config.u(0, 64)-1 != l.ID {
		return p, errInvalidPool
	}
	oracle, err := decodeOracle(packed, l.ID, int16(config.signed(7, 16)), uint8(config.u(2, 8)))
	if err != nil {
		return p, err
	}
	c := decode(curve, 6)
	s := Snapshot{
		Oracle: oracle, PrincipalTargetBps: uint32(config.u(1, 32)), LanePaused: config.flag(6),
		CorePaused: decode(paused, 1).flag(0), FeeMultiplier: decode(multiplier, 1)[0],
		Curve: CurveConfig{
			GEqPpm: uint32(c.u(0, 32)), GImbPpm: uint32(c.u(1, 32)), QMaxBps: uint32(c.u(2, 32)),
			SMaxBps: uint32(c.u(3, 32)), DMinBps: uint32(c.u(4, 32)), DMaxBps: int32(c.signed(5, 32)),
		},
	}
	s.Base, s.BasePartner, _ = baseAsset.parse()
	s.Cash, s.CashPartner, s.PrincipalCash = cashAsset.parse()
	ex := Extra{
		Snapshot: s, BlockHash: h.Hash.Hex(), Timestamp: uint64(h.Timestamp), Router: cfg.Router, Origin: cfg.Origin,
		Whitelisted: !decode(blacklisted, 1).flag(0) && !decode(membership, 1)[0].IsZero(),
		Enabled:     l.Enabled,
		Unsupported: decode(tax, 2).u(1, 64) != 0 || !decode(pancake, 6)[1].IsZero() || decode(moolah, 1).flag(0),
	}
	return buildEntity(cfg.DexID, cfg.market(l), ex, uint64(h.Number))
}

func (t *PoolTracker) GetNewPoolState(ctx context.Context, p entity.Pool, params pool.GetNewPoolStateParams) (entity.Pool, error) {
	minimum := p.BlockNumber
	for _, log := range params.Logs {
		if !log.Removed && log.Address == common.HexToAddress(t.config.Core) {
			minimum = max(minimum, log.BlockNumber)
		}
	}
	for n := range params.BlockHeaders {
		minimum = max(minimum, n)
	}
	for _, lane := range t.config.Lanes {
		if p.Address != t.config.market(lane).id() {
			continue
		}
		var meta StaticExtra
		if json.Unmarshal([]byte(p.StaticExtra), &meta) != nil || meta != t.config.market(lane) ||
			len(p.Tokens) != 2 || p.Tokens[0] == nil || p.Tokens[1] == nil || p.Tokens[0].Address != meta.token() || p.Tokens[1].Address != meta.Cash {
			return p, errInvalidPool
		}
		h, err := t.latest(ctx, minimum)
		if err != nil {
			return p, err
		}
		result, err := t.readLane(ctx, h, lane)
		if err != nil {
			return p, fmt.Errorf("lunarbase-v2: lane %d: %w", lane.ID, err)
		}
		if err = t.verify(ctx, h); err != nil {
			return p, err
		}
		p.Extra, p.Reserves = result.Extra, result.Reserves
		p.BlockNumber, p.Timestamp = result.BlockNumber, result.Timestamp
		return p, nil
	}
	return p, errInvalidPool
}
