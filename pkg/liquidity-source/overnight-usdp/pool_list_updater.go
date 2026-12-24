package overnightusdp

import (
	"context"
	"strings"
	"time"

	"github.com/KyberNetwork/ethrpc"
	"github.com/KyberNetwork/logger"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/goccy/go-json"
	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	poollist "github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool/list"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/valueobject"
)

type PoolsListUpdater struct {
	config         *Config
	ethrpcClient   *ethrpc.Client
	hasInitialized bool
}

var _ = poollist.RegisterFactoryCE(DexType, NewPoolsListUpdater)

func NewPoolsListUpdater(
	cfg *Config,
	ethrpcClient *ethrpc.Client,
) *PoolsListUpdater {
	return &PoolsListUpdater{
		config:       cfg,
		ethrpcClient: ethrpcClient,
	}
}

func (u *PoolsListUpdater) GetNewPools(ctx context.Context, metadataBytes []byte) ([]entity.Pool, []byte, error) {
	if u.hasInitialized || metadataBytes != nil {
		return nil, nil, nil
	}

	startTime := time.Now()
	u.hasInitialized = true

	logger.WithFields(logger.Fields{"dex_id": u.config.DexID}).Debug("Start getting new pools")

	usdcAddress, usdPlusAddress, usdcDecimals, usdPlusDecimals, buyFee, reedeemFee, isPaused, blockNumber, err := u.queryPoolInfo(ctx)
	if err != nil {
		return nil, nil, err
	}

	extraBytes, err := json.Marshal(&Extra{
		IsPaused:  isPaused,
		BuyFee:    buyFee,
		RedeemFee: reedeemFee,
	})
	if err != nil {
		return nil, nil, err
	}

	staticExtraBytes, err := json.Marshal(&StaticExtra{
		AssetDecimals:   int64(usdcDecimals),
		UsdPlusDecimals: int64(usdPlusDecimals),
	})
	if err != nil {
		return nil, nil, err
	}

	logger.
		WithFields(
			logger.Fields{
				"dex_id":      DexType,
				"duration_ms": time.Since(startTime).Milliseconds(),
			},
		).
		Info("Finished getting new pools")

	return []entity.Pool{
		{
			Address:   strings.ToLower(u.config.Exchange),
			Reserves:  []string{defaultReserves, defaultReserves},
			Exchange:  u.config.DexID,
			Type:      DexType,
			Timestamp: time.Now().Unix(),
			Tokens: []*entity.PoolToken{
				{
					Address:   hexutil.Encode(usdcAddress[:]),
					Swappable: true,
				},
				{
					Address:   hexutil.Encode(usdPlusAddress[:]),
					Swappable: true,
				},
			},
			BlockNumber: blockNumber,
			Extra:       string(extraBytes),
			StaticExtra: string(staticExtraBytes),
		},
	}, nil, nil
}

func (u *PoolsListUpdater) queryPoolInfo(ctx context.Context) (
	usdcAddress, usdPlusAddress common.Address,
	usdcDecimals, usdPlusDecimals uint8,
	buyFee, redeemFee *uint256.Int,
	isPaused bool,
	blockNumber uint64,
	err error,
) {
	req := u.ethrpcClient.NewRequest().SetContext(ctx)
	if u.config.Usdc == valueobject.AddrZero {
		req.AddCall(&ethrpc.Call{
			ABI:    exchangeABI,
			Target: u.config.Exchange,
			Method: exchangeMethodUsdc,
		}, []any{&usdcAddress})
	} else {
		usdcAddress = u.config.Usdc
	}
	if u.config.UsdPlus == valueobject.AddrZero {
		req.AddCall(&ethrpc.Call{
			ABI:    exchangeABI,
			Target: u.config.Exchange,
			Method: exchangeMethodUsdPlus,
		}, []any{&usdPlusAddress})
	} else {
		usdPlusAddress = u.config.UsdPlus
	}
	req.AddCall(&ethrpc.Call{
		ABI:    exchangeABI,
		Target: u.config.Exchange,
		Method: exchangeMethodPaused,
	}, []any{&isPaused})
	req.AddCall(&ethrpc.Call{
		ABI:    exchangeABI,
		Target: u.config.Exchange,
		Method: exchangeMethodBuyFee,
	}, []any{&buyFee})
	req.AddCall(&ethrpc.Call{
		ABI:    exchangeABI,
		Target: u.config.Exchange,
		Method: exchangeMethodRedeemFee,
	}, []any{&redeemFee})

	var resp *ethrpc.Response
	resp, err = req.Aggregate()
	if err != nil {
		return
	}

	blockNumber = resp.BlockNumber.Uint64()

	req = u.ethrpcClient.NewRequest().SetContext(ctx)
	req.AddCall(&ethrpc.Call{
		ABI:    erc20ABI,
		Target: usdcAddress.Hex(),
		Method: erc20MethodDecimals,
	}, []any{&usdcDecimals})
	req.AddCall(&ethrpc.Call{
		ABI:    erc20ABI,
		Target: usdPlusAddress.Hex(),
		Method: erc20MethodDecimals,
	}, []any{&usdPlusDecimals})

	_, err = req.Aggregate()

	return
}
