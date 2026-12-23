package nativeob

import (
	"context"
	"math/big"
	"strconv"
	"time"

	"github.com/KyberNetwork/ethrpc"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/goccy/go-json"
	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	poollist "github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool/list"
)

type PoolsListUpdater struct {
	config       *Config
	ethrpcClient *ethrpc.Client
}

var _ = poollist.RegisterFactoryCE(DexType, NewPoolsListUpdater)

func NewPoolsListUpdater(config *Config, ethrpcClient *ethrpc.Client) *PoolsListUpdater {
	return &PoolsListUpdater{config: config, ethrpcClient: ethrpcClient}
}

// poolAddress names a market: every market lives in the one core contract.
func poolAddress(core string, marketID uint32) string {
	return hexutil.Encode(common.HexToAddress(core).Bytes()) + "-" + strconv.FormatUint(uint64(marketID), 10)
}

// GetNewPools lists the markets past the last listed id. Proprietary markets are skipped: they admit only the
// takers their policy names.
func (u *PoolsListUpdater) GetNewPools(ctx context.Context, metadataBytes []byte) ([]entity.Pool, []byte, error) {
	if err := u.config.validate(); err != nil {
		return nil, metadataBytes, err
	}
	var metadata Metadata
	if len(metadataBytes) > 0 {
		if err := json.Unmarshal(metadataBytes, &metadata); err != nil {
			return nil, metadataBytes, err
		}
	}

	var count uint32
	if _, err := u.ethrpcClient.NewRequest().SetContext(ctx).AddCall(&ethrpc.Call{
		ABI: oloABI, Target: u.config.Core, Method: "marketCount",
	}, []any{&count}).Call(); err != nil {
		return nil, metadataBytes, err
	}
	n := int(min(count-min(count, metadata.Offset), listBatch))
	if n == 0 {
		return nil, metadataBytes, nil
	}

	configs := make([]*big.Int, n)
	req := u.ethrpcClient.NewRequest().SetContext(ctx)
	for i := range n {
		req.AddCall(&ethrpc.Call{ABI: oloABI, Target: u.config.Core, Method: "configOf",
			Params: []any{metadata.Offset + uint32(i) + 1}}, []any{&configs[i]})
	}
	if _, err := req.Aggregate(); err != nil {
		return nil, metadataBytes, err
	}

	tokens := make([]common.Address, 2*n)
	req = u.ethrpcClient.NewRequest().SetContext(ctx)
	for i := range n {
		c := uint256.MustFromBig(configs[i])
		var t uint256.Int
		for j := range 2 { // base id in bits 0-31, quote id in 32-63
			id := t.Rsh(c, uint(32*j)).Uint64() & 0xffffffff
			req.AddCall(&ethrpc.Call{ABI: oloABI, Target: u.config.Core, Method: "tokenAddr",
				Params: []any{new(big.Int).SetUint64(id)}}, []any{&tokens[2*i+j]})
		}
	}
	if _, err := req.Aggregate(); err != nil {
		return nil, metadataBytes, err
	}

	pools := make([]entity.Pool, 0, n)
	for i := range n {
		if configs[i].Bit(170) != 0 {
			continue
		}
		marketID := metadata.Offset + uint32(i) + 1
		staticExtra, err := json.Marshal(StaticExtra{
			MarketID: marketID,
			Core:     hexutil.Encode(common.HexToAddress(u.config.Core).Bytes()),
			Router:   hexutil.Encode(common.HexToAddress(u.config.Router).Bytes()),
		})
		if err != nil {
			return nil, metadataBytes, err
		}
		pools = append(pools, entity.Pool{
			Address:   poolAddress(u.config.Core, marketID),
			Exchange:  u.config.DexID,
			Type:      DexType,
			Timestamp: time.Now().Unix(),
			Reserves:  entity.PoolReserves{"0", "0"},
			Tokens: []*entity.PoolToken{
				{Address: hexutil.Encode(tokens[2*i][:]), Swappable: true},
				{Address: hexutil.Encode(tokens[2*i+1][:]), Swappable: true},
			},
			Extra:       "{}",
			StaticExtra: string(staticExtra),
		})
	}

	metadata.Offset += uint32(n)
	metadataBytes, err := json.Marshal(metadata)
	return pools, metadataBytes, err
}
