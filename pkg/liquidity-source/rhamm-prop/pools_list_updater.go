package rhammprop

import (
	"context"
	"strings"
	"time"

	"github.com/KyberNetwork/ethrpc"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/goccy/go-json"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	poollist "github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool/list"
)

type PoolsListUpdater struct {
	cfg          *Config
	ethrpcClient *ethrpc.Client
}

var _ = poollist.RegisterFactoryCE(DexType, NewPoolsListUpdater)

func NewPoolsListUpdater(cfg *Config, ethrpcClient *ethrpc.Client) *PoolsListUpdater {
	return &PoolsListUpdater{cfg: cfg, ethrpcClient: ethrpcClient}
}

// GetNewPools probes token(assetId) for every assetId from 1 to 255 and lists one pool per
// registered asset against the vault's USDG. The vault keeps no asset list, and setzeAsset rejects
// id 0, so unregistered ids return the zero address and are skipped.
func (u *PoolsListUpdater) GetNewPools(ctx context.Context, metadataBytes []byte) ([]entity.Pool, []byte, error) {
	var usdg common.Address
	if _, err := u.ethrpcClient.NewRequest().SetContext(ctx).
		AddCall(&ethrpc.Call{ABI: vaultABI, Target: u.cfg.Vault, Method: "usdg"}, []any{&usdg}).
		Aggregate(); err != nil {
		return nil, metadataBytes, err
	}
	if usdg == (common.Address{}) {
		return nil, metadataBytes, ErrNoUSDG
	}

	tokens := make([]common.Address, maxAssetID)
	req := u.ethrpcClient.NewRequest().SetContext(ctx)
	for i := range tokens {
		req.AddCall(&ethrpc.Call{ABI: vaultABI, Target: u.cfg.Vault, Method: "token", Params: []any{uint8(i + 1)}},
			[]any{&tokens[i]})
	}
	if _, err := req.Aggregate(); err != nil {
		return nil, metadataBytes, err
	}

	pools, err := u.buildPools(usdg, tokens, time.Now().Unix())
	return pools, metadataBytes, err
}

func (u *PoolsListUpdater) buildPools(usdg common.Address, tokens []common.Address, now int64) ([]entity.Pool, error) {
	quote := hexutil.Encode(usdg[:])
	pools := make([]entity.Pool, 0, len(tokens))
	for i, token := range tokens {
		if token == (common.Address{}) {
			continue
		}
		tokenAddr := hexutil.Encode(token[:])
		staticExtra, err := json.Marshal(StaticExtra{
			Vault:   strings.ToLower(u.cfg.Vault),
			AssetID: uint8(i + 1),
		})
		if err != nil {
			return nil, err
		}
		pools = append(pools, entity.Pool{
			Address:   syntheticPoolAddress(u.cfg.DexID, tokenAddr, quote),
			Exchange:  u.cfg.DexID,
			Type:      DexType,
			Timestamp: now,
			Reserves:  entity.PoolReserves{"0", "0"},
			Tokens: []*entity.PoolToken{
				{Address: tokenAddr, Swappable: true},
				{Address: quote, Swappable: true},
			},
			Extra:       "{}",
			StaticExtra: string(staticExtra),
		})
	}
	return pools, nil
}

func syntheticPoolAddress(dexID, token, quote string) string {
	return strings.ToLower(dexID) + "_" + token + "_" + quote
}
