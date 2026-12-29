package erc7575

import (
	"context"
	"fmt"
	"math/big"
	"time"

	"github.com/KyberNetwork/ethrpc"
	"github.com/KyberNetwork/int256"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/ethereum/go-ethereum/ethclient/gethclient"
	"github.com/goccy/go-json"
	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/erc4626"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/abi"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/big256"
)

var fraxMintRedeemerABI = abi.MustParseABI(`[
	{"type":"function","name":"asset","inputs":[],"outputs":[{"type":"address"}]},
	{"type":"function","name":"vaultTkn","inputs":[],"outputs":[{"type":"address"}]},
	{"type":"function","name":"getLatestUnderlyingPriceE18","inputs":[],"outputs":[{"type":"int256"}]},
	{"type":"function","name":"getLatestVaultTknPriceE18","inputs":[],"outputs":[{"type":"int256"}]},
	{"type":"function","name":"fee","inputs":[],"outputs":[{"type":"uint256"}]}
]`)

func (u *PoolsListUpdater) getFraxPool(ctx context.Context, address string, cfg erc4626.VaultCfg) (*entity.Pool, error) {
	var asset, share common.Address
	resp, err := u.ethrpcClient.R().SetContext(ctx).
		AddCall(&ethrpc.Call{ABI: fraxMintRedeemerABI, Target: address, Method: "asset"}, []any{&asset}).
		AddCall(&ethrpc.Call{ABI: fraxMintRedeemerABI, Target: address, Method: "vaultTkn"}, []any{&share}).Aggregate()
	if err != nil {
		return nil, err
	}
	if asset == (common.Address{}) || share == (common.Address{}) || asset == share {
		return nil, fmt.Errorf("invalid tokens for Frax vault %s", address)
	}
	p := entity.Pool{Address: address, Exchange: u.cfg.DexId, Type: DexType,
		Tokens: []*entity.PoolToken{
			{Address: hexutil.Encode(share[:]), Swappable: true},
			{Address: hexutil.Encode(asset[:]), Swappable: true},
		},
	}
	req, apply := fraxPoolRequest(ctx, u.ethrpcClient, p, cfg, nil)
	result, err := req.SetBlockNumber(resp.BlockNumber).Aggregate()
	if err != nil {
		return nil, err
	}
	p, err = apply(result.BlockNumber)
	return &p, err
}

func fraxPoolRequest(ctx context.Context, client *ethrpc.Client, p entity.Pool, cfg erc4626.VaultCfg,
	overrides map[common.Address]gethclient.OverrideAccount,
) (*pool.LazyRequest, func(*big.Int) (entity.Pool, error)) {
	req := &pool.LazyRequest{Request: client.R().SetContext(ctx).SetOverrides(overrides)}
	var assetPrice, sharePrice *int256.Int
	var fee *uint256.Int
	req.AddCall(&ethrpc.Call{ABI: fraxMintRedeemerABI, Target: p.Address, Method: "getLatestUnderlyingPriceE18"}, []any{&assetPrice})
	req.AddCall(&ethrpc.Call{ABI: fraxMintRedeemerABI, Target: p.Address, Method: "getLatestVaultTknPriceE18"}, []any{&sharePrice})
	req.AddCall(&ethrpc.Call{ABI: fraxMintRedeemerABI, Target: p.Address, Method: "fee"}, []any{&fee})
	var reserves [2]*uint256.Int
	for i, token := range p.Tokens {
		req.AddCall(&ethrpc.Call{ABI: abi.Erc20ABI, Target: token.Address, Method: abi.Erc20BalanceOfMethod,
			Params: []any{common.HexToAddress(p.Address)}}, []any{&reserves[i]})
	}
	return req, func(block *big.Int) (entity.Pool, error) {
		if assetPrice == nil || sharePrice == nil || fee == nil || assetPrice.Sign() <= 0 || sharePrice.Sign() <= 0 ||
			!fee.Lt(big256.BONE) || reserves[0] == nil || reserves[1] == nil || block == nil {
			return p, fmt.Errorf("invalid tracked state for Frax vault %s", p.Address)
		}
		var f uint256.Int
		f.Sub(big256.BONE, fee)
		extra, err := json.Marshal(erc4626.Extra{
			Gas: erc4626.Gas(cfg.Gas), MaxAge: cfg.MaxAge,
			FraxConversion: &erc4626.FraxConversion{AssetPrice: uint256.Int(*assetPrice), SharePrice: uint256.Int(*sharePrice), FeeFactor: f},
		})
		if err != nil {
			return p, err
		}
		p.BlockNumber, p.Timestamp = block.Uint64(), time.Now().Unix()
		p.Extra = string(extra)
		p.Reserves = []string{reserves[0].Dec(), reserves[1].Dec()}
		return p, nil
	}
}
