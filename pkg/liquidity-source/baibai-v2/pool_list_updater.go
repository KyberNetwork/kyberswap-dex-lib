package baibaiv2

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
	if config.Router != "" {
		if !validAddress(config.Router) || len(config.Bases) == 0 {
			return nil, fmt.Errorf("%w: router address and bases required", ErrInvalidState)
		}
		for _, base := range config.Bases {
			if !validAddress(base) {
				return nil, fmt.Errorf("%w: configured base address", ErrInvalidToken)
			}
		}
	} else if !validAddress(config.Factory) {
		return nil, fmt.Errorf("%w: factory address", ErrInvalidState)
	}
	return &PoolsListUpdater{config: *config, client: client}, nil
}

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
	listings, err := u.curatedListings(ctx, header)
	if err != nil {
		return nil, metadata, err
	}
	if len(listings) == 0 {
		return nil, metadata, nil
	}

	req := u.client.NewRequest().SetContext(ctx).SetBlockHash(header.Hash())
	for i := range listings {
		list := &listings[i]
		if list.vault == (common.Address{}) {
			return nil, metadata, fmt.Errorf("%w: zero curated vault", ErrInvalidState)
		}
		target := hexutil.Encode(list.vault[:])
		if u.config.Router == "" {
			req.AddCall(&ethrpc.Call{ABI: vaultABI, Target: target, Method: "listedBases"}, []any{&list.bases})
		}
		req.AddCall(&ethrpc.Call{ABI: vaultABI, Target: target, Method: "QUOTE_TOKEN"}, []any{&list.quote})
	}
	if err := aggregateAt(req, header); err != nil {
		return nil, metadata, err
	}

	var pools []entity.Pool
	now := time.Now().Unix()
	for _, list := range listings {
		vault := list.vault
		if list.quote == (common.Address{}) {
			return nil, metadata, ErrInvalidToken
		}
		quote := hexutil.Encode(list.quote[:])
		static, err := json.Marshal(StaticExtra{Vault: hexutil.Encode(vault[:])})
		if err != nil {
			return nil, metadata, err
		}
		for _, base := range list.bases {
			if base == (common.Address{}) || base == list.quote {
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

type vaultListing struct {
	vault common.Address
	bases []common.Address
	quote common.Address
}

func (u *PoolsListUpdater) curatedListings(ctx context.Context, header *types.Header) ([]vaultListing, error) {
	if u.config.Router == "" {
		return u.approvedFactoryListings(ctx, header)
	}
	if !validAddress(u.config.Router) || len(u.config.Bases) == 0 {
		return nil, fmt.Errorf("%w: router address and bases required", ErrInvalidState)
	}

	req := u.client.NewRequest().SetContext(ctx).SetBlockHash(header.Hash())
	router := strings.ToLower(u.config.Router)
	bases := make([]common.Address, len(u.config.Bases))
	vaultsByBase := make([][]common.Address, len(bases))
	for i, base := range u.config.Bases {
		if !validAddress(base) {
			return nil, fmt.Errorf("%w: configured base address", ErrInvalidToken)
		}
		bases[i] = common.HexToAddress(base)
		req.AddCall(&ethrpc.Call{ABI: routerABI, Target: router, Method: "vaultsFor", Params: []any{bases[i]}}, []any{&vaultsByBase[i]})
	}
	if err := aggregateAt(req, header); err != nil {
		return nil, err
	}

	// The registry approves each (vault, base) pair independently.
	var listings []vaultListing
	indices := make(map[common.Address]int)
	for i, vaults := range vaultsByBase {
		for _, vault := range vaults {
			index, exists := indices[vault]
			if !exists {
				index = len(listings)
				indices[vault] = index
				listings = append(listings, vaultListing{vault: vault})
			}
			listings[index].bases = append(listings[index].bases, bases[i])
		}
	}
	return listings, nil
}

func (u *PoolsListUpdater) approvedFactoryListings(ctx context.Context, header *types.Header) ([]vaultListing, error) {
	if !validAddress(u.config.Factory) {
		return nil, fmt.Errorf("%w: factory address", ErrInvalidState)
	}
	factory := strings.ToLower(u.config.Factory)
	var vaults []common.Address
	req := u.client.NewRequest().SetContext(ctx).SetBlockHash(header.Hash())
	req.AddCall(&ethrpc.Call{ABI: factoryABI, Target: factory, Method: "vaults"}, []any{&vaults})
	if _, err := req.Call(); err != nil || len(vaults) == 0 {
		return nil, err
	}

	req = u.client.NewRequest().SetContext(ctx).SetBlockHash(header.Hash())
	approved := make([]bool, len(vaults))
	for i, vault := range vaults {
		req.AddCall(&ethrpc.Call{ABI: factoryABI, Target: factory, Method: "isApprovedVault", Params: []any{vault}}, []any{&approved[i]})
	}
	if err := aggregateAt(req, header); err != nil {
		return nil, err
	}
	var listings []vaultListing
	for i, vault := range vaults {
		if approved[i] {
			listings = append(listings, vaultListing{vault: vault})
		}
	}
	return listings, nil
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
