package gmxglp

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/KyberNetwork/ethrpc"
	"github.com/KyberNetwork/logger"
	"github.com/goccy/go-json"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	pooltrack "github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool/tracker"
)

type PoolTracker struct {
	config       *Config
	ethrpcClient *ethrpc.Client
}

var _ = pooltrack.RegisterFactoryCE(DexTypeGmxGlp, NewPoolTracker)

func NewPoolTracker(
	cfg *Config,
	ethrpcClient *ethrpc.Client,
) (*PoolTracker, error) {
	return &PoolTracker{
		config:       cfg,
		ethrpcClient: ethrpcClient,
	}, nil
}

func (d *PoolTracker) GetNewPoolState(
	ctx context.Context,
	p entity.Pool,
	_ pool.GetNewPoolStateParams,
) (entity.Pool, error) {
	log := logger.WithFields(logger.Fields{
		"liquiditySource": DexTypeGmxGlp,
		"poolAddress":     p.Address,
	})
	log.Info("Start getting new state of pool")

	vault, err := NewVaultScanner(d.config, d.ethrpcClient).getVault(ctx, d.config.VaultAddress)
	if err != nil {
		log.Errorf("get vault failed: %v", err)
		return entity.Pool{}, fmt.Errorf("get vault failed, pool: %s, err: %v", p.Address, err)
	}
	glpManager, err := NewGlpManagerScanner(d.config, d.ethrpcClient).getGlpManager(ctx, d.config.GlpManagerAddress)
	if err != nil {
		log.Errorf("get glpManager failed: %v", err)
		return entity.Pool{}, fmt.Errorf("get glpManager failed, pool: %s, err: %v", d.config.GlpManagerAddress, err)
	}
	yearnTokenVault, err := NewYearnTokenVaultScanner(d.config, d.ethrpcClient).getYearnTokenVaultScanner(ctx, d.config.YearnTokenVaultAddress)
	if err != nil {
		return entity.Pool{}, fmt.Errorf("get yearnTokenVault failed, pool: %s, err: %v", d.config.YearnTokenVaultAddress, err)
	}

	poolTokens := make([]*entity.PoolToken, 0, len(vault.WhitelistedTokens))
	reserves := make(entity.PoolReserves, 0, len(vault.WhitelistedTokens))
	for _, token := range vault.WhitelistedTokens {
		poolTokens = append(poolTokens, &entity.PoolToken{
			Address:   token,
			Swappable: true,
		})
		reserve := "0"
		if amount := vault.PoolAmounts[token]; amount != nil {
			reserve = amount.String()
		}
		reserves = append(reserves, reserve)
	}
	// Add glpToken
	poolTokens = append(poolTokens, &entity.PoolToken{
		Address:   strings.ToLower(yearnTokenVault.Address),
		Swappable: true,
	})
	totalSupply := "0"
	if yearnTokenVault.TotalSupply != nil {
		totalSupply = yearnTokenVault.TotalSupply.String()
	}
	reserves = append(reserves, totalSupply)

	extra := Extra{
		Vault:           vault,
		GlpManager:      glpManager,
		YearnTokenVault: yearnTokenVault,
	}

	extraBytes, err := json.Marshal(extra)
	if err != nil {
		log.Errorf("marshal extra failed: %v", err)
		return entity.Pool{}, err
	}

	p.Extra = string(extraBytes)
	if vault.BlockNumber != nil {
		p.BlockNumber = vault.BlockNumber.Uint64()
	}
	p.Reserves = reserves
	p.Tokens = poolTokens
	p.Timestamp = time.Now().Unix()

	log.Info("Finish getting new state")

	return p, nil
}
