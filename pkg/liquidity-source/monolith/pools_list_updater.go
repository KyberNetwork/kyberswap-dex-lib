package monolith

import (
	"context"
	"math/big"
	"strings"
	"time"

	"github.com/KyberNetwork/ethrpc"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/goccy/go-json"
	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	poollist "github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool/list"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/eth"
)

var _ = poollist.RegisterFactoryCE(DexType, NewPoolsListUpdater)

type PoolsListUpdater struct {
	cfg          *Config
	ethrpcClient *ethrpc.Client

	initialized bool
}

func NewPoolsListUpdater(cfg *Config, ethrpcClient *ethrpc.Client) *PoolsListUpdater {
	return &PoolsListUpdater{cfg: cfg, ethrpcClient: ethrpcClient}
}

func (u *PoolsListUpdater) GetNewPools(ctx context.Context, metadataBytes []byte) ([]entity.Pool, []byte, error) {
	if u.initialized {
		return nil, metadataBytes, nil
	}

	pools := make([]entity.Pool, 0, len(u.cfg.Lenders))
	for _, lender := range u.cfg.Lenders {
		p, err := u.getNewPool(ctx, lender)
		if err != nil {
			return nil, nil, err
		}
		pools = append(pools, *p)
	}
	u.initialized = true

	return pools, metadataBytes, nil
}

func (u *PoolsListUpdater) getNewPool(ctx context.Context, lender string) (*entity.Pool, error) {
	var (
		coin, psmAsset, psmVault common.Address
		decimals, minSupply      *big.Int
		deployTs                 *big.Int
	)
	req := u.ethrpcClient.NewRequest().SetContext(ctx)
	for _, c := range []struct {
		method string
		out    any
	}{
		{lenderMethodCoin, &coin},
		{lenderMethodPsmAsset, &psmAsset},
		{lenderMethodPsmVault, &psmVault},
		{lenderMethodPsmAssetDecimals, &decimals},
		{lenderMethodPsmVaultMinTotalSupply, &minSupply},
		{lenderMethodDeployTimestamp, &deployTs},
	} {
		req.AddCall(&ethrpc.Call{ABI: lenderABI, Target: lender, Method: c.method}, []any{c.out})
	}
	if _, err := req.Aggregate(); err != nil {
		return nil, err
	}
	if eth.IsZeroAddress(psmAsset) {
		return nil, ErrInvalidToken
	}

	static := StaticExtra{AssetDecimals: uint8(decimals.Uint64()), DeployTimestamp: deployTs.Uint64()}
	if !eth.IsZeroAddress(psmVault) {
		// Fail early on a PSM vault that is not sUSDS-style.
		var chi *big.Int
		if _, err := u.ethrpcClient.NewRequest().SetContext(ctx).AddCall(&ethrpc.Call{
			ABI: sUsdsABI, Target: psmVault.Hex(), Method: vaultMethodChi,
		}, []any{&chi}).Call(); err != nil {
			return nil, err
		}
		static.Vault = hexutil.Encode(psmVault[:])
		static.VaultMinTotalSupply = uint256.MustFromBig(minSupply)
	}
	staticBytes, err := json.Marshal(static)
	if err != nil {
		return nil, err
	}

	return &entity.Pool{
		Address:   strings.ToLower(lender),
		Exchange:  u.cfg.DexId,
		Type:      DexType,
		Reserves:  []string{"0", "0"},
		Timestamp: time.Now().Unix(),
		Tokens: []*entity.PoolToken{
			{Address: hexutil.Encode(coin[:]), Swappable: true},
			{Address: hexutil.Encode(psmAsset[:]), Swappable: true},
		},
		StaticExtra: string(staticBytes),
	}, nil
}
