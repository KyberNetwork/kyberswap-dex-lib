package boltprop

import (
	"context"
	"math/big"
	"strings"
	"time"

	"github.com/KyberNetwork/ethrpc"
	"github.com/ethereum/go-ethereum/common"
	"github.com/goccy/go-json"
	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/ladder"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	pooltrack "github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool/tracker"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/big256"
)

// anyRecipient is simulateSwap's recipient. Bolt can discount the dynamic fee per recipient and a
// route's recipient is unknown here, so quote the undiscounted fee.
var anyRecipient common.Address

type PoolTracker struct {
	cfg          *Config
	ethrpcClient *ethrpc.Client
}

var _ = pooltrack.RegisterFactoryCE0(DexType, NewPoolTracker)

func NewPoolTracker(cfg *Config, ethrpcClient *ethrpc.Client) *PoolTracker {
	return &PoolTracker{cfg: cfg, ethrpcClient: ethrpcClient}
}

// GetNewPoolState probes simulateSwap into one quote -> base ladder per direction. The oracle price
// is only readable through simulateSwap and expires within seconds, so it is re-probed every cycle.
// Step 1 reads each pool's base reserve and a coarse decimals sweep at one block; the largest
// successful sweep amount gives the rate, which sizes the largest sellable quote amount
// (reserve / rate). Step 2 probes a geometric grid up to it at the same block.
// A failed probe (PriceStale, ExposureNotFound, InsufficientBase) is dropped; no point
// means an empty ladder, so a stale or inactive route never quotes and recovers by itself.
func (t *PoolTracker) GetNewPoolState(ctx context.Context, p entity.Pool, _ pool.GetNewPoolStateParams) (
	entity.Pool, error) {
	if len(p.Tokens) != 2 {
		return p, ErrInvalidToken
	}
	var staticExtra StaticExtra
	if err := json.Unmarshal([]byte(p.StaticExtra), &staticExtra); err != nil {
		return p, err
	}
	// An entity of the former one-pool-per-route layout: empty it until it is purged.
	if staticExtra.Pools == [2]string{} {
		p.Extra, p.Reserves, p.Timestamp = "{}", entity.PoolReserves{"0", "0"}, time.Now().Unix()
		return p, nil
	}
	if staticExtra.Pools[0] == "" || staticExtra.Pools[1] == "" {
		if err := t.refreshPools(ctx, &p, &staticExtra); err != nil {
			return p, err
		}
	}

	var reserves [2]*big.Int
	var anchors [2][]*big.Int
	var anchorOut [2][]swapResult
	req := t.ethrpcClient.NewRequest().SetContext(ctx)
	for dir, venue := range staticExtra.Pools {
		if venue == "" {
			continue
		}
		quote := common.HexToAddress(p.Tokens[dir].Address)
		anchors[dir] = ladder.BuildDecimalsSweepN(p.Tokens[dir].Decimals, anchorCount)
		anchorOut[dir] = make([]swapResult, len(anchors[dir]))
		req.AddCall(&ethrpc.Call{ABI: boltABI, Target: venue, Method: "getBaseReserve"}, []any{&reserves[dir]})
		for i, a := range anchors[dir] {
			req.AddCall(&ethrpc.Call{ABI: boltABI, Target: venue, Method: "simulateSwap",
				Params: []any{quote, a, anyRecipient}}, []any{&anchorOut[dir][i]})
		}
	}
	resp, err := req.TryBlockAndAggregate()
	if err != nil {
		return p, err
	}
	if resp.BlockNumber == nil {
		return p, ErrNoBlockNumber
	}

	var points [2][]*big.Int
	var outs [2][]swapResult
	req = t.ethrpcClient.NewRequest().SetContext(ctx).SetBlockNumber(resp.BlockNumber)
	for dir, venue := range staticExtra.Pools {
		if reserves[dir] == nil {
			reserves[dir] = new(big.Int)
		}
		maxIn := maxQuoteIn(reserves[dir], anchors[dir], anchorOut[dir])
		if maxIn == nil {
			continue
		}
		quote := common.HexToAddress(p.Tokens[dir].Address)
		points[dir] = ladder.BuildSamplePointsN(maxIn, ladder.SampleSize)
		outs[dir] = make([]swapResult, len(points[dir]))
		for i, pt := range points[dir] {
			req.AddCall(&ethrpc.Call{ABI: boltABI, Target: venue, Method: "simulateSwap",
				Params: []any{quote, pt, anyRecipient}}, []any{&outs[dir][i]})
		}
	}
	if len(req.Calls) > 0 {
		if _, err := req.TryAggregate(); err != nil {
			return p, err
		}
	}

	var ladders [2][]ladder.Point
	for dir := range ladders {
		results := make([]*big.Int, len(outs[dir]))
		for i := range outs[dir] {
			results[i] = outs[dir][i].BaseOut
		}
		ladders[dir] = ladder.CollectLadder(points[dir], results)
	}

	extra, err := json.Marshal(ladder.Extra{Ladders: ladders})
	if err != nil {
		return p, err
	}
	p.Extra = string(extra)
	// The pool of direction dir sells Tokens[1-dir], so its base reserve is that token's reserve.
	p.Reserves = ladder.ZeroUnquotedReserves(
		entity.PoolReserves{reserves[1].String(), reserves[0].String()}, ladders)
	p.BlockNumber = resp.BlockNumber.Uint64()
	p.Timestamp = time.Now().Unix()
	return p, nil
}

// refreshPools relists a one-direction entity: the lister skips known ids, so only the tracker can
// pick up an opposite route that Bolt adds later.
func (t *PoolTracker) refreshPools(ctx context.Context, p *entity.Pool, staticExtra *StaticExtra) error {
	listed, _, err := NewPoolsListUpdater(t.cfg, t.ethrpcClient).GetNewPools(ctx, nil)
	if err != nil {
		return err
	}
	for _, l := range listed {
		if strings.EqualFold(l.Address, p.Address) {
			p.StaticExtra = l.StaticExtra
			return json.Unmarshal([]byte(l.StaticExtra), staticExtra)
		}
	}
	return nil
}

// maxQuoteIn returns reserve * in / out for the largest anchor that quoted, or nil when none
// did. The anchor's out is after fees, so this slightly overshoots the real cap; the grid's
// top point is 99% of it and reverting points are dropped.
func maxQuoteIn(reserve *big.Int, anchors []*big.Int, outs []swapResult) *big.Int {
	if reserve.Sign() <= 0 {
		return nil
	}
	for i := len(anchors) - 1; i >= 0; i-- {
		out := outs[i].BaseOut
		if out == nil || out.Sign() <= 0 {
			continue
		}
		var r, in, o uint256.Int
		if r.SetFromBig(reserve) || in.SetFromBig(anchors[i]) || o.SetFromBig(out) {
			return nil
		}
		return big256.MulDiv(&r, &in, &o).ToBig()
	}
	return nil
}
