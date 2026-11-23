package monolith

import (
	"context"
	"math/big"
	"time"

	"github.com/KyberNetwork/ethrpc"
	"github.com/ethereum/go-ethereum/common"
	"github.com/goccy/go-json"
	"github.com/holiman/uint256"
	"github.com/samber/lo"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	poolpkg "github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	pooltrack "github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool/tracker"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/abi"
)

var _ = pooltrack.RegisterFactoryCE0(DexType, NewPoolTracker)

type PoolTracker struct {
	cfg          *Config
	ethrpcClient *ethrpc.Client
}

func NewPoolTracker(cfg *Config, ethrpcClient *ethrpc.Client) *PoolTracker {
	return &PoolTracker{cfg: cfg, ethrpcClient: ethrpcClient}
}

func (t *PoolTracker) GetNewPoolState(ctx context.Context, p entity.Pool,
	_ poolpkg.GetNewPoolStateParams) (entity.Pool, error) {
	var static StaticExtra
	if err := json.Unmarshal([]byte(p.StaticExtra), &static); err != nil {
		return p, err
	}

	var (
		free, deadline, coinSupply   *big.Int
		chi, ssr, vaultSupply, share *big.Int
		rho                          uint64
		tin, tout, psmDai, pocket    *big.Int
	)
	req := t.ethrpcClient.NewRequest().SetContext(ctx).
		AddCall(&ethrpc.Call{ABI: lenderABI, Target: p.Address, Method: lenderMethodFreePsmAssets}, []any{&free}).
		AddCall(&ethrpc.Call{ABI: lenderABI, Target: p.Address, Method: lenderMethodImmutabilityDeadline}, []any{&deadline}).
		AddCall(&ethrpc.Call{ABI: abi.Erc20ABI, Target: p.Tokens[0].Address, Method: abi.Erc20TotalSupplyMethod},
			[]any{&coinSupply})
	if static.Vault != "" {
		// sUSDS rates come from the vault itself, or from the sUSDS a Spark vault holds.
		rates := lo.Ternary(static.SUsds != "", static.SUsds, static.Vault)
		req.
			AddCall(&ethrpc.Call{ABI: sUsdsABI, Target: rates, Method: vaultMethodChi}, []any{&chi}).
			AddCall(&ethrpc.Call{ABI: sUsdsABI, Target: rates, Method: vaultMethodRho}, []any{&rho}).
			AddCall(&ethrpc.Call{ABI: sUsdsABI, Target: rates, Method: vaultMethodSsr}, []any{&ssr}).
			AddCall(&ethrpc.Call{ABI: sUsdsABI, Target: static.Vault, Method: vaultMethodTotalSupply},
				[]any{&vaultSupply}).
			AddCall(&ethrpc.Call{ABI: sUsdsABI, Target: static.Vault, Method: vaultMethodBalanceOf,
				Params: []any{common.HexToAddress(p.Address)}}, []any{&share})
	}
	if static.SUsds != "" {
		req.
			AddCall(&ethrpc.Call{ABI: sparkABI, Target: static.Vault, Method: vaultMethodTin}, []any{&tin}).
			AddCall(&ethrpc.Call{ABI: sparkABI, Target: static.Vault, Method: vaultMethodTout}, []any{&tout}).
			AddCall(&ethrpc.Call{ABI: abi.Erc20ABI, Target: static.Dai, Method: abi.Erc20BalanceOfMethod,
				Params: []any{common.HexToAddress(static.LitePsm)}}, []any{&psmDai}).
			AddCall(&ethrpc.Call{ABI: abi.Erc20ABI, Target: p.Tokens[1].Address, Method: abi.Erc20BalanceOfMethod,
				Params: []any{common.HexToAddress(static.Pocket)}}, []any{&pocket})
	}
	resp, err := req.Aggregate()
	if err != nil {
		return p, err
	}

	extra := Extra{FreePsmAssets: uint256.MustFromBig(free), Deadline: deadline.Uint64()}
	if static.Vault != "" {
		extra.Chi, extra.Rho, extra.Ssr = uint256.MustFromBig(chi), rho, uint256.MustFromBig(ssr)
		extra.VaultTotalSupply, extra.LenderShares = uint256.MustFromBig(vaultSupply), uint256.MustFromBig(share)
	}
	if static.SUsds != "" {
		extra.Tin, extra.Tout = uint256.MustFromBig(tin), uint256.MustFromBig(tout)
		extra.PsmDai, extra.PsmPocket = uint256.MustFromBig(psmDai), uint256.MustFromBig(pocket)
	}
	extraBytes, err := json.Marshal(extra)
	if err != nil {
		return p, err
	}

	// The coin is minted on demand, so its reserve is the current supply.
	p.Reserves = []string{coinSupply.String(), free.String()}
	p.Extra = string(extraBytes)
	p.Timestamp = time.Now().Unix()
	if resp.BlockNumber != nil {
		p.BlockNumber = resp.BlockNumber.Uint64()
	}

	return p, nil
}
