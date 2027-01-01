package spirehypercoreprop

import (
	"context"
	"time"

	"github.com/KyberNetwork/ethrpc"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/ethclient/gethclient"
	"github.com/goccy/go-json"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	pooltrack "github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool/tracker"
)

var _ = pooltrack.RegisterFactoryCE0(DexType, NewPoolTracker)

type PoolTracker struct {
	client *ethrpc.Client
}

func NewPoolTracker(_ *Config, client *ethrpc.Client) *PoolTracker {
	return &PoolTracker{client: client}
}

func (t *PoolTracker) GetNewPoolState(
	ctx context.Context, p entity.Pool, _ pool.GetNewPoolStateParams,
) (entity.Pool, error) {
	return t.track(ctx, p, nil)
}

func (t *PoolTracker) GetNewPoolStateWithOverrides(
	ctx context.Context, p entity.Pool, params pool.GetNewPoolStateWithOverridesParams,
) (entity.Pool, error) {
	return t.track(ctx, p, params.Overrides)
}

func (t *PoolTracker) track(
	ctx context.Context, p entity.Pool, overrides map[common.Address]gethclient.OverrideAccount,
) (entity.Pool, error) {
	var (
		bbo      bboRes
		reserves reservesRes
		params   paramsRes
		spotPx   uint64
		static   StaticExtra
	)
	if err := json.Unmarshal([]byte(p.StaticExtra), &static); err != nil {
		return p, err
	}

	req := t.client.R().SetContext(ctx).SetOverrides(overrides)
	req.AddCall(&ethrpc.Call{ABI: poolABI, Target: p.Address, Method: "coreBbo"}, []any{&bbo})
	req.AddCall(&ethrpc.Call{ABI: poolABI, Target: p.Address, Method: "getReserves"}, []any{&reserves})
	req.AddCall(&ethrpc.Call{ABI: poolABI, Target: p.Address, Method: "params"}, []any{&params})
	req.AddCall(&ethrpc.Call{ABI: spotPxABI, Target: spotPxPrecompile, Params: []any{static.SpotIndex}},
		[]any{&spotPx})

	resp, err := req.TryBlockAndAggregate()
	if err != nil {
		return p, err
	}
	if len(resp.Result) != 4 || !resp.Result[0] || !resp.Result[1] || !resp.Result[2] || !resp.Result[3] {
		return p, ErrInvalidState
	}
	if bbo.Bid == nil || bbo.Ask == nil || reserves.Reserve0 == nil || reserves.Reserve1 == nil {
		return p, ErrInvalidState
	}
	if !bbo.Bid.IsUint64() || !bbo.Ask.IsUint64() || bbo.Bid.Sign() <= 0 || bbo.Bid.Cmp(bbo.Ask) >= 0 {
		return p, ErrInvalidState
	}

	extra, err := json.Marshal(Extra{
		Bid:            bbo.Bid.Uint64(),
		Ask:            bbo.Ask.Uint64(),
		BaseHalfSpread: params.BaseHalfSpread,
		SkewMax:        params.SkewMax,
		ImpactSlope:    params.ImpactSlope,
		Paused:         params.Paused,
		SpotPx:         spotPx,
		MaxDev:         params.MaxDev,
		SkipSpotCheck:  params.SkipSpotCheck,
	})
	if err != nil {
		return p, err
	}

	p.Extra = string(extra)
	if params.Paused {
		p.Reserves = entity.PoolReserves{"0", "0"}
	} else {
		p.Reserves = entity.PoolReserves{reserves.Reserve0.String(), reserves.Reserve1.String()}
	}
	if resp.BlockNumber != nil {
		p.BlockNumber = resp.BlockNumber.Uint64()
	}
	p.Timestamp = time.Now().Unix()
	return p, nil
}
