package spireprop

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/KyberNetwork/ethrpc"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/ethereum/go-ethereum/core/types"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/goccy/go-json"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	poollist "github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool/list"
)

type PoolsListUpdater struct {
	config Config
	client *ethrpc.Client
}

var (
	_                        = poollist.RegisterFactoryCE1(DexType, NewPoolsListUpdater)
	_ pool.IPoolsListUpdater = (*PoolsListUpdater)(nil)
)

func NewPoolsListUpdater(config *Config, client *ethrpc.Client) (*PoolsListUpdater, error) {
	if config == nil {
		return nil, fmt.Errorf("%w: config required", ErrInvalidState)
	}
	if err := config.validate(); err != nil {
		return nil, err
	}
	return &PoolsListUpdater{config: *config, client: client}, nil
}

// GetNewPools enumerates factory vaults, keeps the approved ones, and emits a pool
// for every listed base. Swaps call router.swapVault(vault, ...), which accepts any
// factory vault, so router registration is not required.
func (u *PoolsListUpdater) GetNewPools(ctx context.Context, metadata []byte) ([]entity.Pool, []byte, error) {
	known := make(map[string]bool)
	if len(metadata) != 0 {
		if err := json.Unmarshal(metadata, &known); err != nil {
			return nil, metadata, err
		}
		if known == nil {
			return nil, metadata, ErrInvalidState
		}
	}

	header, err := u.client.GetETHClient().HeaderByNumber(ctx, nil)
	if err != nil {
		return nil, metadata, err
	}
	factory := strings.ToLower(u.config.Factory)
	var vaults []common.Address
	req := u.client.NewRequest().SetContext(ctx).SetBlockHash(header.Hash())
	req.AddCall(&ethrpc.Call{ABI: factoryABI, Target: factory, Method: "vaults"}, []any{&vaults})
	if err := aggregateAt(req, header); err != nil {
		return nil, metadata, err
	}
	if len(vaults) == 0 {
		return nil, metadata, nil
	}

	approved := make([]bool, len(vaults))
	bases := make([][]common.Address, len(vaults))
	quotes := make([]common.Address, len(vaults))
	req = u.client.NewRequest().SetContext(ctx).SetBlockHash(header.Hash())
	for i, vault := range vaults {
		target := hexutil.Encode(vault[:])
		req.AddCall(&ethrpc.Call{ABI: factoryABI, Target: factory, Method: "isApprovedVault", Params: []any{vault}}, []any{&approved[i]})
		req.AddCall(&ethrpc.Call{ABI: vaultABI, Target: target, Method: "listedBases"}, []any{&bases[i]})
		req.AddCall(&ethrpc.Call{ABI: vaultABI, Target: target, Method: "QUOTE_TOKEN"}, []any{&quotes[i]})
	}
	if err := aggregateAt(req, header); err != nil {
		return nil, metadata, err
	}

	var pools []entity.Pool
	now := time.Now().Unix()
	entrypoint := strings.ToLower(u.config.Entrypoint)
	for i, vault := range vaults {
		if !approved[i] {
			continue
		}
		if quotes[i] == (common.Address{}) {
			return nil, metadata, ErrInvalidToken
		}
		quote := hexutil.Encode(quotes[i][:])
		static, err := json.Marshal(StaticExtra{Entrypoint: entrypoint, Vault: hexutil.Encode(vault[:])})
		if err != nil {
			return nil, metadata, err
		}
		for _, base := range bases[i] {
			if base == (common.Address{}) || base == quotes[i] {
				return nil, metadata, ErrInvalidToken
			}
			address := pairAddress(vault, base)
			if known[address] {
				continue
			}
			pools = append(pools, entity.Pool{
				Address: address, Exchange: u.config.DexID, Type: DexType, Timestamp: now, Extra: "{}", StaticExtra: string(static),
				Reserves: entity.PoolReserves{"0", "0"},
				Tokens: []*entity.PoolToken{
					{Address: hexutil.Encode(base[:]), Swappable: true},
					{Address: quote, Swappable: true},
				},
			})
			known[address] = true
		}
	}
	if len(pools) == 0 {
		return nil, metadata, nil
	}
	next, err := json.Marshal(known)
	if err != nil {
		return nil, metadata, err
	}
	return pools, next, nil
}

func aggregateAt(req *ethrpc.Request, header *types.Header) error {
	response, err := req.Aggregate()
	if err != nil {
		return err
	}
	if response.BlockNumber == nil || response.BlockNumber.Cmp(header.Number) != 0 {
		return ErrInvalidState
	}
	return nil
}

func pairAddress(vault, base common.Address) string {
	return hexutil.Encode(crypto.Keccak256(vault[:], base[:])[12:])
}
