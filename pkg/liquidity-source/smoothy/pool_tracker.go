package smoothy

import (
	"context"
	"strings"
	"time"

	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/big256"

	"github.com/KyberNetwork/ethrpc"
	"github.com/KyberNetwork/logger"
	"github.com/ethereum/go-ethereum/common"
	"github.com/goccy/go-json"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	pooltrack "github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool/tracker"
)

var addressMask = big256.New("1461501637330902918203684832716283019655932542975") // 2^160 -1

var _ = pooltrack.RegisterFactoryCE0(DexType, NewPoolTracker)

const (
	decimalMultiplierOffset = 160 + 41
	decimalMultiplierMask   = 0x1F
)

func getDecimalMultiplier(info *uint256.Int) uint8 {
	shifted := new(uint256.Int).Rsh(info, decimalMultiplierOffset)
	return uint8(shifted.Uint64() & decimalMultiplierMask)
}

type PoolTracker struct {
	config       *Config
	ethrpcClient *ethrpc.Client
}

func NewPoolTracker(config *Config, ethrpcClient *ethrpc.Client) *PoolTracker {
	return &PoolTracker{
		config:       config,
		ethrpcClient: ethrpcClient,
	}
}

type TokenStats struct {
	SoftWeight *uint256.Int
	HardWeight *uint256.Int
	Balance    *uint256.Int
	Decimals   *uint256.Int
}

func (t *PoolTracker) GetNewPoolState(
	ctx context.Context,
	p entity.Pool,
	_ pool.GetNewPoolStateParams,
) (entity.Pool, error) {
	logger.Infof("getting new pool state for %s", p.Address)
	defer logger.Infof("finished getting pool state for %s", p.Address)

	var (
		swapFee      *uint256.Int
		adminFeePct  *uint256.Int
		totalBalance *uint256.Int
		nTokens      *uint256.Int
	)

	req := t.ethrpcClient.R().SetContext(ctx)
	req.AddCall(&ethrpc.Call{
		ABI:    smoothyV1ABI,
		Target: p.Address,
		Method: "_swapFee",
	}, []any{&swapFee}).AddCall(&ethrpc.Call{
		ABI:    smoothyV1ABI,
		Target: p.Address,
		Method: "_adminFeePct",
	}, []any{&adminFeePct}).AddCall(&ethrpc.Call{
		ABI:    smoothyV1ABI,
		Target: p.Address,
		Method: "_totalBalance",
	}, []any{&totalBalance}).AddCall(&ethrpc.Call{
		ABI:    smoothyV1ABI,
		Target: p.Address,
		Method: "_ntokens",
	}, []any{&nTokens})
	resp, err := req.Aggregate()
	if err != nil {
		logger.Errorf("failed to get pool parameters: %v", err)
		return p, err
	}

	numTokens := int(nTokens.Uint64())
	tokenStats := make([]TokenStats, numTokens)
	packedInfos := make([]*uint256.Int, numTokens)
	req = t.ethrpcClient.R().SetContext(ctx).SetBlockNumber(resp.BlockNumber)
	for i := range numTokens {
		req.AddCall(&ethrpc.Call{
			ABI:    smoothyV1ABI,
			Target: p.Address,
			Method: "getTokenStats",
			Params: []any{uint256.NewInt(uint64(i))},
		}, []any{&tokenStats[i]}).AddCall(&ethrpc.Call{
			ABI:    smoothyV1ABI,
			Target: p.Address,
			Method: "_tokenInfos",
			Params: []any{uint256.NewInt(uint64(i))},
		}, []any{&packedInfos[i]})
	}
	_, err = req.Aggregate()
	if err != nil {
		logger.Errorf("failed to get token stats: %v", err)
		return p, err
	}

	tokenInfos := make([]TokenInfo, numTokens)
	reserves := make(entity.PoolReserves, numTokens)
	tokens := make([]*entity.PoolToken, numTokens)

	for i := range numTokens {
		stats := tokenStats[i]
		decimals := uint8(stats.Decimals.Uint64())
		decimalMultiplier := getDecimalMultiplier(packedInfos[i])

		tokenAddress := strings.ToLower(common.Address(new(uint256.Int).And(packedInfos[i], addressMask).Bytes20()).Hex())

		tokenInfos[i] = TokenInfo{
			SoftWeight:         stats.SoftWeight,
			HardWeight:         stats.HardWeight,
			DecimalMulitiplier: decimalMultiplier,
			Balance:            stats.Balance,
		}

		tokens[i] = &entity.PoolToken{
			Address:   tokenAddress,
			Decimals:  decimals,
			Swappable: true,
		}

		reserves[i] = stats.Balance.String()
	}

	extra := Extra{
		SwapFee:      swapFee,
		AdminFeePct:  adminFeePct,
		TotalBalance: totalBalance,
		TokenInfos:   tokenInfos,
	}
	extraBytes, err := json.Marshal(extra)
	if err != nil {
		return p, err
	}

	p.Extra = string(extraBytes)
	p.Reserves = reserves
	p.Tokens = tokens
	p.Timestamp = time.Now().Unix()
	p.BlockNumber = resp.BlockNumber.Uint64()

	return p, nil
}
