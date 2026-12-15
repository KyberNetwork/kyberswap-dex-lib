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
		static.Vault = hexutil.Encode(psmVault[:])
		static.VaultMinTotalSupply = uint256.MustFromBig(minSupply)
		if err := u.setVaultKind(ctx, &static, psmVault); err != nil {
			return nil, err
		}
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

// setVaultKind detects a Spark UsdcVault (has susds()) or an sUSDS-style vault (has chi()), and
// errors on any other vault, which the simulator cannot model.
func (u *PoolsListUpdater) setVaultKind(ctx context.Context, static *StaticExtra, vault common.Address) error {
	var susds, wrapper common.Address
	if _, err := u.ethrpcClient.NewRequest().SetContext(ctx).
		AddCall(&ethrpc.Call{ABI: sparkABI, Target: vault.Hex(), Method: vaultMethodSUsds}, []any{&susds}).
		Call(); err != nil {
		// Not a Spark vault: it must be an sUSDS-style vault.
		var chi *big.Int
		_, err = u.ethrpcClient.NewRequest().SetContext(ctx).AddCall(&ethrpc.Call{
			ABI: sUsdsABI, Target: vault.Hex(), Method: vaultMethodChi}, []any{&chi}).Call()
		return err
	}

	var lite, pocket, dai common.Address
	if _, err := u.ethrpcClient.NewRequest().SetContext(ctx).
		AddCall(&ethrpc.Call{ABI: sparkABI, Target: vault.Hex(), Method: psmMethodPsm}, []any{&wrapper}).
		Call(); err != nil {
		return err
	}
	if _, err := u.ethrpcClient.NewRequest().SetContext(ctx).
		AddCall(&ethrpc.Call{ABI: psmABI, Target: wrapper.Hex(), Method: psmMethodPsm}, []any{&lite}).
		Call(); err != nil {
		return err
	}
	if _, err := u.ethrpcClient.NewRequest().SetContext(ctx).
		AddCall(&ethrpc.Call{ABI: psmABI, Target: lite.Hex(), Method: psmMethodPocket}, []any{&pocket}).
		AddCall(&ethrpc.Call{ABI: psmABI, Target: lite.Hex(), Method: psmMethodDai}, []any{&dai}).
		Aggregate(); err != nil {
		return err
	}
	static.SUsds, static.LitePsm = hexutil.Encode(susds[:]), hexutil.Encode(lite[:])
	static.Pocket, static.Dai = hexutil.Encode(pocket[:]), hexutil.Encode(dai[:])
	return nil
}
