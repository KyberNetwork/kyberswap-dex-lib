package uniswapv4

import (
	"context"
	"time"

	ethrpcabi "github.com/KyberNetwork/ethrpc/abi"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	ethtypes "github.com/ethereum/go-ethereum/core/types"
	"github.com/goccy/go-json"
	"github.com/samber/lo"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	uniswapv3 "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/uniswap/v3"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool/poolfactory"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/valueobject"
)

var _ = poolfactory.RegisterFactoryC(DexType, NewPoolFactory)

type PoolFactory struct {
	cfg                 *Config
	poolCreatedEventIds map[common.Hash]struct{}
}

func NewPoolFactory(config *Config) *PoolFactory {
	return &PoolFactory{
		cfg: config,
		poolCreatedEventIds: map[common.Hash]struct{}{
			poolManagerABI.Events["Initialize"].ID: {},
		},
	}
}

func (f *PoolFactory) DecodePoolCreated(event ethtypes.Log) (*entity.Pool, error) {
	if len(event.Data) == 0 { // UnpackLog skips empty data, which would leave the integers zero
		return nil, uniswapv3.ErrMalformedLog
	}
	var p initializeEvent
	if err := ethrpcabi.UnpackLog(&poolManagerABI, &p, "Initialize", &event); err != nil {
		return nil, err
	}

	return f.newPool(&p, event.BlockNumber)
}

func (f *PoolFactory) IsEventSupported(event common.Hash) bool {
	_, ok := f.poolCreatedEventIds[event]
	return ok
}

func (f *PoolFactory) DecodePoolAddressesFromFactoryLog(_ context.Context, log ethtypes.Log) ([]string, error) {
	if len(log.Topics) == 0 || valueobject.IsZeroAddress(log.Address) {
		return nil, nil
	}

	switch log.Topics[0] {
	case poolManagerABI.Events["Initialize"].ID,
		poolManagerABI.Events["Donate"].ID,
		poolManagerABI.Events["ModifyLiquidity"].ID,
		poolManagerABI.Events["ProtocolFeeUpdated"].ID,
		poolManagerABI.Events["Swap"].ID: // these events have the pool address in topic1
		if len(log.Topics) < 2 {
			break
		}
		return []string{hexutil.Encode(log.Topics[1][:])}, nil
	}

	return nil, nil
}

func (f *PoolFactory) newPool(p *initializeEvent, blockNbr uint64) (*entity.Pool, error) {
	chainId := f.cfg.ChainID
	hook, _ := GetHook(p.Hooks, &HookParam{
		Cfg: f.cfg,
	})

	poolAddress := hexutil.Encode(p.Id[:])

	swapFee := float64(p.Fee)
	extraBytes, _ := json.Marshal(Extra{
		Extra: &uniswapv3.Extra{
			SqrtPriceX96: p.SqrtPriceX96,
			TickSpacing:  uint64(max(p.TickSpacing, -p.TickSpacing)),
			Tick:         lo.ToPtr(int(p.Tick)),
		},
	})
	staticExtra := StaticExtra{
		IsNative:               [2]bool{valueobject.IsZeroAddress(p.Currency0), valueobject.IsZeroAddress(p.Currency1)},
		Fee:                    p.Fee,
		TickSpacing:            p.TickSpacing,
		HooksAddress:           p.Hooks,
		UniversalRouterAddress: common.HexToAddress(f.cfg.UniversalRouterAddress),
		Permit2Address:         common.HexToAddress(f.cfg.Permit2Address),
		Multicall3Address:      common.HexToAddress(f.cfg.Multicall3Address),
		PoolManager:            f.cfg.poolManager(),
	}
	staticExtraBytes, _ := json.Marshal(staticExtra)

	return &entity.Pool{
		Address:   poolAddress,
		SwapFee:   swapFee,
		Type:      DexType,
		Exchange:  ForkExchange(hook.GetExchange(), f.cfg.DexID),
		Timestamp: time.Now().Unix(),
		Reserves:  entity.PoolReserves{"0", "0"},
		Tokens: []*entity.PoolToken{
			{Address: valueobject.ZeroToWrappedLower(p.Currency0.Hex(), chainId), Swappable: true},
			{Address: valueobject.ZeroToWrappedLower(p.Currency1.Hex(), chainId), Swappable: true},
		},
		Extra:       string(extraBytes),
		StaticExtra: string(staticExtraBytes),
		BlockNumber: blockNbr,
	}, nil
}
