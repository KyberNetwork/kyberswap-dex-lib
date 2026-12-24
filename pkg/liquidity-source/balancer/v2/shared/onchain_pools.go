package shared

import (
	"context"
	"fmt"

	"github.com/holiman/uint256"

	"github.com/KyberNetwork/ethrpc"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/goccy/go-json"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/abi"
)

var discoveryABI = abi.MustParseABI(`[
	{"type":"function","name":"getPoolId","inputs":[],"outputs":[{"type":"bytes32"}]},
	{"type":"function","name":"getNormalizedWeights","inputs":[],"outputs":[{"type":"uint256[]"}]}
]`)

func (u *PoolsListUpdater) listOnchainPools(ctx context.Context, metadata []byte) ([]*SubgraphPool, []byte, error) {
	listed := make(map[string]bool)
	if len(metadata) > 0 {
		if err := json.Unmarshal(metadata, &listed); err != nil {
			return nil, metadata, err
		}
	}
	if u.ethrpcClient == nil || !common.IsHexAddress(u.config.Vault) || len(u.config.SubgraphPoolTypes) != 1 {
		return nil, metadata, fmt.Errorf("on-chain pool listing requires a vault address and a single pool type")
	}
	pools := make([]*SubgraphPool, 0, len(u.config.OnchainPools))
	for address, version := range u.config.OnchainPools {
		if !common.IsHexAddress(address) || version <= 0 {
			return nil, metadata, fmt.Errorf("invalid on-chain pool %q or version %d", address, version)
		}
		addr := common.HexToAddress(address)
		address = hexutil.Encode(addr[:])
		if listed[address] {
			continue
		}
		p, err := u.readOnchainPool(ctx, address, version)
		if err != nil {
			return nil, metadata, fmt.Errorf("read Balancer pool %s: %w", address, err)
		}
		pools = append(pools, p)
		listed[address] = true
	}
	if len(pools) == 0 {
		return nil, metadata, nil
	}
	result, err := json.Marshal(listed)
	return pools, result, err
}

func (u *PoolsListUpdater) readOnchainPool(ctx context.Context, address string, version int) (*SubgraphPool, error) {
	var id common.Hash
	resp, err := u.ethrpcClient.R().SetContext(ctx).AddCall(&ethrpc.Call{
		ABI: discoveryABI, Target: address, Method: "getPoolId",
	}, []any{&id}).Aggregate()
	if err != nil {
		return nil, err
	}
	var poolTokens struct {
		Tokens          []common.Address
		Balances        []*uint256.Int
		LastChangeBlock *uint256.Int
	}
	var weights []*uint256.Int
	poolType := u.config.SubgraphPoolTypes[0]
	req := u.ethrpcClient.R().SetContext(ctx).SetBlockNumber(resp.BlockNumber)
	req.AddCall(&ethrpc.Call{
		ABI: VaultABI, Target: u.config.Vault, Method: VaultMethodGetPoolTokens, Params: []any{id},
	}, []any{&poolTokens})
	weighted := poolType == "WEIGHTED" || poolType == "Weighted"
	if weighted {
		req.AddCall(&ethrpc.Call{
			ABI: discoveryABI, Target: address, Method: "getNormalizedWeights",
		}, []any{&weights})
	}
	if _, err := req.Aggregate(); err != nil {
		return nil, err
	}
	tokens := poolTokens.Tokens
	if len(tokens) < 2 || weighted && len(weights) != len(tokens) {
		return nil, fmt.Errorf("invalid token or weight count")
	}
	decimals := make([]uint8, len(tokens))
	req = u.ethrpcClient.R().SetContext(ctx).SetBlockNumber(resp.BlockNumber)
	for i, token := range tokens {
		req.AddCall(&ethrpc.Call{
			ABI: abi.Erc20ABI, Target: hexutil.Encode(token[:]), Method: abi.Erc20DecimalsMethod,
		}, []any{&decimals[i]})
	}
	if _, err := req.Aggregate(); err != nil {
		return nil, err
	}
	p := &SubgraphPool{ID: hexutil.Encode(id[:]), Address: address, Type: poolType, Version: version,
		PoolTokens: make([]PoolToken, len(tokens))}
	for i, token := range tokens {
		if decimals[i] > 18 {
			return nil, fmt.Errorf("unsupported token decimals: %d", decimals[i])
		}
		p.PoolTokens[i] = PoolToken{Address: hexutil.Encode(token[:]), IsAllowed: true, Decimals: int(decimals[i])}
		if weighted {
			p.PoolTokens[i].NormalizedWeight = weights[i]
		}
	}
	return p, nil
}
