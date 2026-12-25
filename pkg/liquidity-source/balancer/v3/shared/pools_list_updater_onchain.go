package shared

import (
	"context"
	"maps"
	"strings"

	"github.com/KyberNetwork/ethrpc"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/goccy/go-json"
	"github.com/holiman/uint256"
	"github.com/samber/lo"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/valueobject"
)

// HookTypeUnknown marks a pool whose hook contract is not supported, so the tracker disables it.
const HookTypeUnknown HookType = "UNKNOWN"

// getNewPoolsOnchain lists pools from config.Factories for deployments without a subgraph, then feeds them
// through initPools like subgraph pools. GetNewPools resets the offsets periodically to relist.
func (u *PoolsListUpdater) getNewPoolsOnchain(ctx context.Context, metadata Metadata, oldMetadata []byte) ([]entity.Pool, []byte, error) {
	factoryPools, offsets, err := ListFactoryPools(ctx, u.ethrpcClient, u.config.Factories, metadata.Offsets,
		u.config.NewPoolLimit)
	if err != nil {
		return nil, nil, err
	}
	addrs := lo.Flatten(factoryPools)
	if len(addrs) == 0 {
		return nil, oldMetadata, nil
	}
	metadata.Offsets = offsets

	subgraphPools, err := u.queryVault(ctx, addrs)
	if err != nil {
		return nil, nil, err
	}
	pools, err := u.initPools(ctx, subgraphPools)
	if err != nil {
		return nil, nil, err
	}
	metadataBytes, err := json.Marshal(metadata)
	return pools, metadataBytes, err
}

// ListFactoryPools returns, per factory, the pools added since offsets (getPoolCount + getPoolsInRange, at most
// limit per factory when limit > 0), and the advanced offsets. A factory's pool list is append-only, so the
// cursor only advances; callers relist by passing nil offsets. offsets is keyed by lowercased factory address and
// not mutated.
func ListFactoryPools(ctx context.Context, client *ethrpc.Client, factories []string, offsets map[string]int,
	limit int) ([][]common.Address, map[string]int, error) {
	keys := make([]string, len(factories))
	counts := make([]*uint256.Int, len(factories))
	req := client.R().SetContext(ctx)
	for i, factory := range factories {
		keys[i] = strings.ToLower(factory)
		req.AddCall(&ethrpc.Call{ABI: PoolFactoryABI, Target: factory, Method: "getPoolCount"}, []any{&counts[i]})
	}
	if _, err := req.Aggregate(); err != nil {
		return nil, nil, err
	}

	newOffsets := maps.Clone(offsets)
	if newOffsets == nil {
		newOffsets = make(map[string]int, len(factories))
	}
	starts := make([]int, len(factories))
	factoryPools := make([][]common.Address, len(factories))
	req = client.R().SetContext(ctx)
	var hasNew bool
	for i, factory := range factories {
		starts[i] = newOffsets[keys[i]]
		n := int(counts[i].Uint64()) - starts[i]
		if limit > 0 {
			n = min(n, limit)
		}
		if n <= 0 {
			continue
		}
		hasNew = true
		req.AddCall(&ethrpc.Call{ABI: PoolFactoryABI, Target: factory, Method: "getPoolsInRange",
			Params: []any{uint256.NewInt(uint64(starts[i])), uint256.NewInt(uint64(n))}}, []any{&factoryPools[i]})
	}
	if !hasNew {
		return factoryPools, newOffsets, nil
	}
	if _, err := req.Aggregate(); err != nil {
		return nil, nil, err
	}
	for i, pools := range factoryPools {
		newOffsets[keys[i]] = starts[i] + len(pools)
	}
	return factoryPools, newOffsets, nil
}

// queryVault reads tokens, hook and buffer (ERC4626 wrapper) info that the subgraph would otherwise provide.
func (u *PoolsListUpdater) queryVault(ctx context.Context, addrs []common.Address) ([]*SubgraphPool, error) {
	vault := hexutil.Encode(Vault(u.config.ChainID, u.config.DexID).Bytes())
	// getPoolTokenInfo also returns each token's rate provider, which the rate provider
	// allowlist (RequireReviewedRateProvider) checks.
	infos := make([]poolTokenInfo, len(addrs))
	hooks := make([]HooksConfigRPC, len(addrs))
	req := u.ethrpcClient.R().SetContext(ctx)
	for i, addr := range addrs {
		params := []any{addr}
		req.AddCall(&ethrpc.Call{ABI: VaultExplorerABI, Target: vault, Method: "getPoolTokenInfo", Params: params},
			[]any{&infos[i]})
		req.AddCall(&ethrpc.Call{ABI: VaultExplorerABI, Target: vault, Method: VaultMethodGetHooksConfig, Params: params},
			[]any{&hooks[i]})
	}
	if _, err := req.Aggregate(); err != nil {
		return nil, err
	}

	// A token with a buffer is an ERC4626 wrapper; getBufferAsset returns its underlying, or zero.
	allTokens := lo.Uniq(lo.FlatMap(infos, func(info poolTokenInfo, _ int) []common.Address { return info.Tokens }))
	assets := make([]common.Address, len(allTokens))
	req = u.ethrpcClient.R().SetContext(ctx)
	for i, token := range allTokens {
		req.AddCall(&ethrpc.Call{ABI: VaultExplorerABI, Target: vault, Method: VaultMethodGetBufferAsset,
			Params: []any{token}}, []any{&assets[i]})
	}
	if _, err := req.Aggregate(); err != nil {
		return nil, err
	}
	assetOf := make(map[common.Address]common.Address, len(allTokens))
	for i, token := range allTokens {
		assetOf[token] = assets[i]
	}

	pools := make([]*SubgraphPool, len(addrs))
	for i, addr := range addrs {
		pool := &SubgraphPool{Address: hexutil.Encode(addr[:])}
		if hook := hooks[i].HooksConfigData.HooksContract; hook != valueobject.AddrZero {
			pool.Hook.Address = hexutil.Encode(hook[:])
			// Only the pool itself (reCLAMM) is a supported hook contract here.
			pool.Hook.Type = lo.Ternary(hook == addr, ReClammHookType, HookTypeUnknown)
		}
		for j, token := range infos[i].Tokens {
			t := SubgraphToken{Address: hexutil.Encode(token[:])}
			if j < len(infos[i].TokenInfo) {
				t.PriceRateProvider = hexutil.Encode(infos[i].TokenInfo[j].RateProvider[:])
			}
			if asset := assetOf[token]; asset != valueobject.AddrZero {
				t.CanUseBufferForSwaps = true
				t.UnderlyingToken.Address = hexutil.Encode(asset[:])
			}
			pool.PoolTokens = append(pool.PoolTokens, t)
		}
		pools[i] = pool
	}
	return pools, nil
}

// poolTokenInfo is the output of Vault.getPoolTokenInfo.
type poolTokenInfo struct {
	Tokens                   []common.Address
	TokenInfo                []TokenInfo
	BalancesRaw              []*uint256.Int
	LastBalancesLiveScaled18 []*uint256.Int
}
