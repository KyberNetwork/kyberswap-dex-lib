package clearv2

import (
	"context"
	"strings"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/ethereum/go-ethereum/core/types"
	"github.com/goccy/go-json"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool/poolfactory"
)

// PoolFactoryDecoder turns a NewClearReserve log into a pool with no RPC call. The log carries
// the reserve type and its tokens: a base reserve's assets, or a meta reserve's [bLP, native]
// where bLP is the base reserve itself.
type PoolFactoryDecoder struct {
	config *Config
}

var _ = poolfactory.RegisterFactoryC(DexType, NewPoolFactoryDecoder)

func NewPoolFactoryDecoder(cfg *Config) *PoolFactoryDecoder { return &PoolFactoryDecoder{config: cfg} }

func (d *PoolFactoryDecoder) IsEventSupported(hash common.Hash) bool {
	return hash == newReserveEventHash
}

func (d *PoolFactoryDecoder) SupportedEventTopics() []common.Hash {
	return []common.Hash{newReserveEventHash}
}

func (d *PoolFactoryDecoder) DecodePoolCreated(event types.Log) (*entity.Pool, error) {
	if !strings.EqualFold(event.Address.Hex(), d.config.Factory) || len(event.Topics) == 0 ||
		event.Topics[0] != newReserveEventHash {
		return nil, nil
	}
	var ev struct {
		ReserveType uint8
		Reserve     common.Address
		Name        string
		Symbol      string
		Tokens      []common.Address
	}
	if err := clearABI.UnpackIntoInterface(&ev, "NewClearReserve", event.Data); err != nil {
		return nil, err
	} else if len(ev.Tokens) < 2 {
		return nil, ErrInvalidToken
	}

	p := &entity.Pool{
		Address:   hexutil.Encode(ev.Reserve[:]),
		Exchange:  d.config.DexID,
		Type:      DexType,
		Timestamp: time.Now().Unix(),
		Reserves:  make([]string, len(ev.Tokens)),
	}
	for i, t := range ev.Tokens {
		p.Reserves[i] = "0"
		p.Tokens = append(p.Tokens, &entity.PoolToken{Address: hexutil.Encode(t[:]), Swappable: true})
	}
	if ev.ReserveType == reserveTypeMeta {
		b, _ := json.Marshal(StaticExtra{BasePool: p.Tokens[0].Address})
		p.StaticExtra = string(b)
	}
	return p, nil
}

// DecodePoolAddressesFromFactoryLog: the factory emits no state-change logs.
func (d *PoolFactoryDecoder) DecodePoolAddressesFromFactoryLog(_ context.Context, _ types.Log) ([]string, error) {
	return nil, nil
}
