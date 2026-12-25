package fxsave

import (
	"context"
	"errors"
	"time"

	"github.com/KyberNetwork/ethrpc"
	"github.com/goccy/go-json"
	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	pooltrack "github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool/tracker"
)

type PoolTracker struct {
	ethrpcClient *ethrpc.Client
}

var _ = pooltrack.RegisterFactoryCE0(DexType, NewPoolTracker)

func NewPoolTracker(_ *Config, ethrpcClient *ethrpc.Client) *PoolTracker {
	return &PoolTracker{ethrpcClient: ethrpcClient}
}

func (t *PoolTracker) GetNewPoolState(
	ctx context.Context,
	p entity.Pool,
	_ pool.GetNewPoolStateParams,
) (entity.Pool, error) {
	fxBase, fxSave := p.Address, p.Tokens[idxFxSave].Address

	var baseSupply, yield, depegPrice, price, scaledPrice, saveSupply, saveAssets *uint256.Int
	req := t.ethrpcClient.NewRequest().SetContext(ctx)
	for _, c := range []struct {
		target, method string
		out            **uint256.Int
	}{
		{fxBase, "totalSupply", &baseSupply},
		{fxBase, "totalYieldToken", &yield},
		{fxBase, "stableDepegPrice", &depegPrice},
		{fxSave, "totalSupply", &saveSupply},
		{fxSave, "totalAssets", &saveAssets},
		// the oracle reverts on an expired Chainlink answer, so these two may fail
		{fxBase, "getStableTokenPrice", &price},
		{fxBase, "getStableTokenPriceWithScale", &scaledPrice},
	} {
		req.AddCall(&ethrpc.Call{ABI: fxABI, Target: c.target, Method: c.method}, []any{c.out})
	}
	resp, err := req.TryBlockAndAggregate()
	if err != nil {
		return p, err
	}
	for _, ok := range resp.Result[:5] {
		if !ok {
			return p, errors.New("fxsave: state call failed")
		}
	}

	// previewRedeem(totalSupply) returns exactly (yield, live stable balance incl. strategy)
	var redeemed [2]*uint256.Int
	if _, err := t.ethrpcClient.NewRequest().SetContext(ctx).SetBlockNumber(resp.BlockNumber).AddCall(&ethrpc.Call{
		ABI: fxABI, Target: fxBase, Method: "previewRedeem", Params: []any{baseSupply},
	}, []any{&redeemed}).Aggregate(); err != nil {
		return p, err
	}

	extra := Extra{
		StablePrice:   new(uint256.Int),
		YieldBalance:  yield,
		StableBalance: redeemed[1],
		BaseSupply:    baseSupply,
		SaveSupply:    saveSupply,
		SaveAssets:    saveAssets,
	}
	if resp.Result[5] && resp.Result[6] && !price.Lt(depegPrice) {
		extra.StablePrice.Set(scaledPrice)
	}

	extraBytes, err := json.Marshal(extra)
	if err != nil {
		return p, err
	}

	p.Extra = string(extraBytes)
	p.Reserves = entity.PoolReserves{
		extra.YieldBalance.Dec(),
		extra.StableBalance.Dec(),
		extra.SaveSupply.Dec(),
	}
	p.BlockNumber = resp.BlockNumber.Uint64()
	p.Timestamp = time.Now().Unix()

	return p, nil
}
