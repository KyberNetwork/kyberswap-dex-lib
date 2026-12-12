package liquistatefun

import (
	"strings"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/ethereum/go-ethereum/core/types"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool/poolfactory"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/valueobject"
)

var _ = poolfactory.RegisterFactoryC(DexType, NewPoolFactoryDecoder)

// PoolFactoryDecoder turns the factory's CoinCreated into a pool from the log alone. Every coin
// has its own BondingCurve contract, which is the pool: it is what buy() and sell() are called on
// and what emits Buy, Sell and Graduated, so pool-service routes those logs to it by address.
type PoolFactoryDecoder struct {
	config *Config
}

func NewPoolFactoryDecoder(cfg *Config) *PoolFactoryDecoder {
	return &PoolFactoryDecoder{config: cfg}
}

func (d *PoolFactoryDecoder) IsEventSupported(hash common.Hash) bool {
	return hash == coinCreatedEvent.ID
}

func (d *PoolFactoryDecoder) SupportedEventTopics() []common.Hash {
	return []common.Hash{coinCreatedEvent.ID}
}

// DecodePoolCreated decodes CoinCreated(address indexed creator, address indexed coin,
// address indexed curve, uint8 quoteType, address quoteToken, uint16 taxBps, uint256 bundledTokens).
// Curves quoted in anything but ETH are skipped.
func (d *PoolFactoryDecoder) DecodePoolCreated(event types.Log) (*entity.Pool, error) {
	if d.config.validate() != nil || !strings.EqualFold(event.Address.Hex(), d.config.Factory) {
		return nil, nil
	}
	if len(event.Topics) != 4 || event.Topics[0] != coinCreatedEvent.ID {
		return nil, ErrMalformedLog
	}
	values, err := coinCreatedEvent.Inputs.NonIndexed().Unpack(event.Data)
	if err != nil {
		return nil, err
	}
	if len(values) != 4 {
		return nil, ErrMalformedLog
	}
	quoteType, ok := values[0].(uint8)
	if !ok {
		return nil, ErrMalformedLog
	}
	if quoteType != quoteTypeETH {
		return nil, nil
	}
	coin := common.BytesToAddress(event.Topics[2].Bytes())
	curve := common.BytesToAddress(event.Topics[3].Bytes())
	return newPool(d.config, curve, coin, event.BlockNumber), nil
}

// newPool is a freshly discovered curve: reserves are placeholders and the tracker fills the
// state on its first pass. An ETH-quoted curve takes and pays native ETH; it is listed under the
// wrapped native so the router can wrap and unwrap around it.
func newPool(cfg *Config, curve, coin common.Address, block uint64) *entity.Pool {
	return &entity.Pool{
		Address:   hexutil.Encode(curve[:]),
		Exchange:  cfg.DexID,
		Type:      DexType,
		Timestamp: time.Now().Unix(),
		Reserves:  entity.PoolReserves{"0", "0"},
		Tokens: []*entity.PoolToken{
			{Address: valueobject.LowerWrapped(cfg.ChainID), Swappable: true},
			{Address: hexutil.Encode(coin[:]), Swappable: true},
		},
		BlockNumber: block,
	}
}
