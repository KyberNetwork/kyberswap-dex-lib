package euclideanhub

import (
	"context"
	"math/big"
	"strings"
	"time"

	"github.com/KyberNetwork/ethrpc"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/ethclient/gethclient"
	"github.com/goccy/go-json"
	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	pooltrack "github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool/tracker"
)

type PoolTracker struct {
	config       *Config
	ethrpcClient *ethrpc.Client
}

var _ = pooltrack.RegisterFactoryCE(DexType, NewPoolTracker)

func NewPoolTracker(cfg *Config, client *ethrpc.Client) (*PoolTracker, error) {
	return &PoolTracker{
		config:       cfg,
		ethrpcClient: client,
	}, nil
}

func (t *PoolTracker) GetNewPoolState(
	ctx context.Context,
	p entity.Pool,
	_ pool.GetNewPoolStateParams,
) (entity.Pool, error) {
	return t.getNewPoolState(ctx, p, nil)
}

func (t *PoolTracker) GetNewPoolStateWithOverrides(
	ctx context.Context,
	p entity.Pool,
	params pool.GetNewPoolStateWithOverridesParams,
) (entity.Pool, error) {
	return t.getNewPoolState(ctx, p, params.Overrides)
}

func (t *PoolTracker) getNewPoolState(
	ctx context.Context,
	p entity.Pool,
	overrides map[common.Address]gethclient.OverrideAccount,
) (entity.Pool, error) {
	var staticExtra StaticExtra
	if len(p.StaticExtra) > 0 {
		_ = json.Unmarshal([]byte(p.StaticExtra), &staticExtra)
	}
	lensAddr := staticExtra.LensAddress
	if lensAddr == "" && t.config != nil {
		lensAddr = t.config.LensAddress
	}
	if !common.IsHexAddress(lensAddr) {
		return p, ErrMissingConfig
	}

	snap, err := fetchHubSnapshot(ctx, t.ethrpcClient, lensAddr, p.Address, overrides)
	if err != nil {
		return p, err
	}

	tokens, reserves, extra := convertSnapshot(snap)
	extraBytes, err := json.Marshal(extra)
	if err != nil {
		return p, err
	}

	p.Tokens = tokens
	p.Reserves = reserves
	p.Extra = string(extraBytes)
	p.BlockNumber = extra.BlockNumber
	p.Timestamp = time.Now().Unix()
	return p, nil
}

func fetchHubSnapshot(
	ctx context.Context,
	client *ethrpc.Client,
	lensAddr string,
	hubAddr string,
	overrides map[common.Address]gethclient.OverrideAccount,
) (*lensHubSnapshot, error) {
	var out struct {
		Snap lensHubSnapshot
	}
	req := client.NewRequest().SetContext(ctx).AddCall(&ethrpc.Call{
		ABI:    lensABI,
		Target: lensAddr,
		Method: methodGetFullHubSnapshot,
		Params: []any{common.HexToAddress(hubAddr)},
	}, []any{&out})
	if len(overrides) > 0 {
		req.SetOverrides(overrides)
	}
	if _, err := req.Call(); err != nil {
		return nil, err
	}
	return &out.Snap, nil
}

func bigToU256(v *big.Int) *uint256.Int {
	if v == nil || v.Sign() <= 0 {
		return new(uint256.Int)
	}
	u, overflow := uint256.FromBig(v)
	if overflow {
		return new(uint256.Int)
	}
	return u
}

func convertSnapshot(snap *lensHubSnapshot) ([]*entity.PoolToken, entity.PoolReserves, Extra) {
	tokens := make([]*entity.PoolToken, 0, len(snap.Assets))
	reserves := make(entity.PoolReserves, 0, len(snap.Assets))
	assets := make([]*AssetState, 0, len(snap.Assets))

	for _, a := range snap.Assets {
		addr := strings.ToLower(a.Token.Hex())
		hot := bigToU256(a.HotReserve)
		lastVault := bigToU256(a.LastVaultAssets)
		total := new(uint256.Int).Add(hot, lastVault)

		tokens = append(tokens, &entity.PoolToken{
			Address:   addr,
			Decimals:  a.Decimals,
			Swappable: a.Active,
		})
		reserves = append(reserves, total.Dec())
		assets = append(assets, &AssetState{
			Token:              addr,
			IsQuote:            a.IsQuote,
			Active:             a.Active,
			Decimals:           a.Decimals,
			HotReserve:         hot,
			LastVaultAssets:    lastVault,
			LastSpotMidWad:     bigToU256(a.LastSpotMidWad),
			LastUpdateTs:       a.LastUpdateTs,
			EwmaJumpPpm:        a.EwmaJumpPpm,
			EwmaBasisPpm:       a.EwmaBasisPpm,
			LastSwapBlock:      a.LastSwapBlock,
			BlockInFlowPpm:     a.BlockInFlowPpm,
			BlockOutFlowPpm:    a.BlockOutFlowPpm,
			TargetWeightBps:    a.TargetWeightBps,
			BaseHalfSpreadBps:  a.BaseHalfSpreadBps,
			SkewBps:            a.SkewBps,
			SizeImpactBps:      a.SizeImpactBps,
			MaxOracleSpreadBps: a.MaxOracleSpreadBps,
			SpotMidWad:         bigToU256(a.SpotMidWad),
			L1SpreadBps:        bigToU256(a.L1SpreadBps).Uint64(),
			PerpMidWad:         bigToU256(a.PerpMidWad),
			OracleHealthy:      a.OracleHealthy,
		})
	}

	extra := Extra{
		BlockNumber:         bigToU256(snap.BlockNumber).Uint64(),
		BlockTimestamp:      bigToU256(snap.BlockTimestamp).Uint64(),
		QuoteToken:          strings.ToLower(snap.QuoteToken.Hex()),
		SwapsPaused:         snap.SwapsPaused,
		RebalFloorBps:       snap.RebalFloorBps,
		MaxHalfSpreadBps:    snap.MaxHalfSpreadBps,
		ProtocolFeeShareBps: snap.ProtocolFeeShareBps,
		Assets:              assets,
	}
	return tokens, reserves, extra
}
