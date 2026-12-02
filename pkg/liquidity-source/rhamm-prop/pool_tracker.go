package rhammprop

import (
	"context"
	"math/big"
	"time"

	"github.com/KyberNetwork/ethrpc"
	"github.com/ethereum/go-ethereum/common"
	"github.com/goccy/go-json"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/ladder"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	pooltrack "github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool/tracker"
)

type PoolTracker struct {
	ethrpcClient *ethrpc.Client
}

var _ = pooltrack.RegisterFactoryE0(DexType, NewPoolTracker)

func NewPoolTracker(ethrpcClient *ethrpc.Client) *PoolTracker {
	return &PoolTracker{ethrpcClient: ethrpcClient}
}

// GetNewPoolState probes quote(assetId, buy, amountIn, 0) in both directions. The fee is not
// part of the ladder: the alpha fee is applied at execution by the RFQ. quote reverts during
// the warm-up and after a price goes stale, so a reverting probe is an empty ladder.
func (t *PoolTracker) GetNewPoolState(ctx context.Context, p entity.Pool, _ pool.GetNewPoolStateParams) (entity.Pool, error) {
	if len(p.Tokens) != 2 || p.Tokens[0] == nil || p.Tokens[1] == nil {
		return p, ErrInvalidToken
	}
	var static StaticExtra
	if err := json.Unmarshal([]byte(p.StaticExtra), &static); err != nil {
		return p, err
	}
	vault := common.HexToAddress(static.Vault)
	paused, err := t.paused(ctx, vault, static.AssetID)
	if err != nil {
		return p, err
	}

	var balances [2]*big.Int
	req := t.ethrpcClient.NewRequest().SetContext(ctx)
	req.AddCall(&ethrpc.Call{ABI: vaultABI, Target: vault.Hex(), Method: "bestand",
		Params: []any{common.HexToAddress(p.Tokens[0].Address)}}, []any{&balances[0]})
	req.AddCall(&ethrpc.Call{ABI: vaultABI, Target: vault.Hex(), Method: "bestand",
		Params: []any{common.HexToAddress(p.Tokens[1].Address)}}, []any{&balances[1]})
	resp, err := req.TryBlockAndAggregate()
	if err != nil {
		return p, err
	}
	if resp.BlockNumber == nil {
		return p, ErrNoBlockNumber
	}

	points := [2][]*big.Int{
		ladder.SamplePoints(p, 0, balances[0], balances[1]),
		ladder.SamplePoints(p, 1, balances[1], balances[0]),
	}
	outputs, err := t.probeQuotes(ctx, vault, static.AssetID, points, resp.BlockNumber)
	if err != nil {
		return p, err
	}
	ladders := [2][]ladder.Point{
		ladder.CollectLadder(points[0], outputs[0]),
		ladder.CollectLadder(points[1], outputs[1]),
	}
	if paused {
		ladders = [2][]ladder.Point{}
	}

	extraBytes, err := json.Marshal(ladder.Extra{Ladders: ladders})
	if err != nil {
		return p, err
	}
	p.Extra = string(extraBytes)
	p.Reserves = ladder.ZeroUnquotedReserves(
		entity.PoolReserves{balStr(balances[0]), balStr(balances[1])}, ladders)
	p.BlockNumber = resp.BlockNumber.Uint64()
	p.Timestamp = time.Now().Unix()
	return p, nil
}

func (t *PoolTracker) paused(ctx context.Context, vault common.Address, assetID uint8) (bool, error) {
	var all, one bool
	req := t.ethrpcClient.NewRequest().SetContext(ctx)
	req.AddCall(&ethrpc.Call{ABI: vaultABI, Target: vault.Hex(), Method: "allesPausiert"}, []any{&all})
	req.AddCall(&ethrpc.Call{ABI: vaultABI, Target: vault.Hex(), Method: "pausiert", Params: []any{assetID}}, []any{&one})
	if _, err := req.TryAggregate(); err != nil {
		return false, err
	}
	return all || one, nil
}

// probeQuotes pins every probe to one block: a ladder built from two different prices mixes
// two curves.
func (t *PoolTracker) probeQuotes(ctx context.Context, vault common.Address, assetID uint8,
	points [2][]*big.Int, blockNumber *big.Int) ([2][]*big.Int, error) {
	var outputs [2][]*big.Int
	req := t.ethrpcClient.NewRequest().SetContext(ctx).SetBlockNumber(blockNumber)
	callCount := 0
	for dir := range points {
		// buy = true when the taker pays USDG (dir 1) and receives the asset.
		buy := dir == 1
		outputs[dir] = make([]*big.Int, len(points[dir]))
		for i, pt := range points[dir] {
			outputs[dir][i] = new(big.Int)
			req.AddCall(&ethrpc.Call{ABI: vaultABI, Target: vault.Hex(), Method: "quote",
				Params: []any{assetID, buy, pt, uint32(0)}}, []any{&outputs[dir][i]})
			callCount++
		}
	}
	if callCount == 0 {
		return outputs, nil
	}
	if _, err := req.TryAggregate(); err != nil {
		return outputs, err
	}
	return outputs, nil
}

func balStr(v *big.Int) string {
	if v == nil {
		return "0"
	}
	return v.String()
}
