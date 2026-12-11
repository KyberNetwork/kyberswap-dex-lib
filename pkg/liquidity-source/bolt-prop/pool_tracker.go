package boltprop

import (
	"context"
	"math/big"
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
	ethrpcClient *ethrpc.Client
}

var _ = pooltrack.RegisterFactoryCE0(DexType, NewPoolTracker)

func NewPoolTracker(_ *Config, ethrpcClient *ethrpc.Client) *PoolTracker {
	return &PoolTracker{ethrpcClient: ethrpcClient}
}

// GetNewPoolState probes simulateSwap into a quote -> base ladder. The oracle price is only
// readable through simulateSwap and expires within seconds, so it is re-probed every cycle.
// Step 1 reads the base reserve and a coarse decimals sweep at one block; the largest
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
	venue := common.HexToAddress(staticExtra.Pool)
	quote := common.HexToAddress(p.Tokens[0].Address)

	var reserve *big.Int
	anchors := ladder.BuildDecimalsSweepN(p.Tokens[0].Decimals, anchorCount)
	anchorOut := make([]swapResult, len(anchors))
	req := t.ethrpcClient.NewRequest().SetContext(ctx).
		AddCall(&ethrpc.Call{ABI: boltABI, Target: venue.Hex(), Method: "getBaseReserve"}, []any{&reserve})
	for i, a := range anchors {
		req.AddCall(&ethrpc.Call{ABI: boltABI, Target: venue.Hex(), Method: "simulateSwap",
			Params: []any{quote, a, anyRecipient}}, []any{&anchorOut[i]})
	}
	resp, err := req.TryBlockAndAggregate()
	if err != nil {
		return p, err
	}
	if resp.BlockNumber == nil {
		return p, ErrNoBlockNumber
	}
	if reserve == nil {
		reserve = new(big.Int)
	}

	var ladders [2][]ladder.Point
	if maxIn := maxQuoteIn(reserve, anchors, anchorOut); maxIn != nil {
		points := ladder.BuildSamplePointsN(maxIn, ladder.SampleSize)
		outs := make([]swapResult, len(points))
		req := t.ethrpcClient.NewRequest().SetContext(ctx).SetBlockNumber(resp.BlockNumber)
		for i, pt := range points {
			req.AddCall(&ethrpc.Call{ABI: boltABI, Target: venue.Hex(), Method: "simulateSwap",
				Params: []any{quote, pt, anyRecipient}}, []any{&outs[i]})
		}
		if _, err := req.TryAggregate(); err != nil {
			return p, err
		}
		results := make([]*big.Int, len(outs))
		for i := range outs {
			results[i] = outs[i].BaseOut
		}
		ladders[0] = ladder.CollectLadder(points, results)
	}

	extra, err := json.Marshal(ladder.Extra{Ladders: ladders})
	if err != nil {
		return p, err
	}
	p.Extra = string(extra)
	p.Reserves = ladder.ZeroUnquotedReserves(entity.PoolReserves{"0", reserve.String()}, ladders)
	p.BlockNumber = resp.BlockNumber.Uint64()
	p.Timestamp = time.Now().Unix()
	return p, nil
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
