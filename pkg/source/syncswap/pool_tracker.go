package syncswap

import (
	"context"
	"fmt"
	"time"

	"github.com/KyberNetwork/ethrpc"
	"github.com/KyberNetwork/logger"
	"github.com/ethereum/go-ethereum/common"
	"github.com/goccy/go-json"
	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	pooltrack "github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool/tracker"
)

type PoolTracker struct {
	config       *Config
	ethrpcClient *ethrpc.Client
}

type Vault struct {
	VaultAddress string `json:"vaultAddress"`
}

var _ = pooltrack.RegisterFactoryCE0(DexTypeSyncSwap, NewPoolTracker)

func NewPoolTracker(
	config *Config,
	ethrpcClient *ethrpc.Client,
) *PoolTracker {
	return &PoolTracker{
		config:       config,
		ethrpcClient: ethrpcClient,
	}
}

func (d *PoolTracker) GetNewPoolState(
	ctx context.Context,
	p entity.Pool,
	_ pool.GetNewPoolStateParams,
) (entity.Pool, error) {
	var extra Vault
	var getVaultBalances func(calls *ethrpc.Request, v *vaultBalances) bool
	if err := json.Unmarshal([]byte(p.Extra), &extra); err != nil {
		logger.WithFields(logger.Fields{
			"error": err,
		}).Errorf("failed to unmarshal extra data")
		return entity.Pool{}, err
	}
	if extra.VaultAddress != "" {
		getVaultBalances = d.getVaultBalances(extra.VaultAddress, p)
	} else {
		getVaultBalances = func(*ethrpc.Request, *vaultBalances) bool { return false }
	}
	switch p.Type {
	case PoolTypeSyncSwapClassic:
		return d.getClassicPoolState(ctx, p, getVaultBalances)
	case PoolTypeSyncSwapStable:
		return d.getStablePoolState(ctx, p, getVaultBalances)
	default:
		err := fmt.Errorf("can not get new pool state of address %s with type %s", p.Address, p.Type)
		logger.Errorf(err.Error())

		return entity.Pool{}, err
	}
}

// vaultBalances holds what the vault can pay out. It keeps WETH as native ETH, so its WETH balance is zero.
type vaultBalances struct {
	tokens [2]*uint256.Int
	wETH   common.Address
	native *uint256.Int
}

func (v *vaultBalances) of(p entity.Pool, i int) *uint256.Int {
	if common.HexToAddress(p.Tokens[i].Address) == v.wETH {
		return v.native
	}
	return v.tokens[i]
}

func (d *PoolTracker) getVaultBalances(vault string, p entity.Pool) func(calls *ethrpc.Request, v *vaultBalances) bool {
	return func(calls *ethrpc.Request, v *vaultBalances) bool {
		calls.AddCall(&ethrpc.Call{
			ABI:    classicPoolABI,
			Target: p.Tokens[0].Address,
			Method: poolMethodBalanceOf,
			Params: []any{
				common.HexToAddress(vault),
			},
		}, []any{&v.tokens[0]})

		calls.AddCall(&ethrpc.Call{
			ABI:    classicPoolABI,
			Target: p.Tokens[1].Address,
			Method: poolMethodBalanceOf,
			Params: []any{
				common.HexToAddress(vault),
			},
		}, []any{&v.tokens[1]})

		calls.AddCall(&ethrpc.Call{ABI: vaultABI, Target: vault, Method: vaultMethodWETH}, []any{&v.wETH})
		calls.AddCall(&ethrpc.Call{ABI: vaultABI, Target: vault, Method: vaultMethodReserves,
			Params: []any{common.Address{}}}, []any{&v.native})
		return true
	}
}

func (d *PoolTracker) getClassicPoolState(ctx context.Context, p entity.Pool, getVaultBalances func(calls *ethrpc.Request, v *vaultBalances) bool) (entity.Pool, error) {
	logger.WithFields(logger.Fields{
		"address": p.Address,
	}).Infof("[%s] Start getting new state of pool", p.Type)

	var (
		swapFee0To1, swapFee1To0 *uint256.Int
		reserves                 = make([]*uint256.Int, len(p.Tokens))
		vaultAddress             common.Address
		balances                 vaultBalances
	)

	calls := d.ethrpcClient.NewRequest().SetContext(ctx)

	calls.AddCall(&ethrpc.Call{
		ABI:    classicPoolABI,
		Target: p.Address,
		Method: poolMethodGetSwapFee,
		Params: []any{
			common.HexToAddress(addressZero),
			common.HexToAddress(p.Tokens[0].Address),
			common.HexToAddress(p.Tokens[1].Address),
			[]byte{},
		},
	}, []any{&swapFee0To1})

	calls.AddCall(&ethrpc.Call{
		ABI:    classicPoolABI,
		Target: p.Address,
		Method: poolMethodGetSwapFee,
		Params: []any{
			common.HexToAddress(addressZero),
			common.HexToAddress(p.Tokens[1].Address),
			common.HexToAddress(p.Tokens[0].Address),
			[]byte{},
		},
	}, []any{&swapFee1To0})

	calls.AddCall(&ethrpc.Call{
		ABI:    classicPoolABI,
		Target: p.Address,
		Method: poolMethodGetReserves,
		Params: nil,
	}, []any{&reserves})

	calls.AddCall(&ethrpc.Call{
		ABI:    classicPoolABI,
		Target: p.Address,
		Method: poolMethodVault,
		Params: nil,
	}, []any{&vaultAddress})

	ok := getVaultBalances(calls, &balances)

	resp, err := calls.Aggregate()
	if err != nil {
		logger.WithFields(logger.Fields{
			"address": p.Address,
			"error":   err,
		}).Errorf("failed to get state of the pool")
		return entity.Pool{}, err
	}
	if resp != nil && resp.BlockNumber != nil {
		p.BlockNumber = resp.BlockNumber.Uint64()
	}

	if !ok {
		calls = d.ethrpcClient.NewRequest().SetContext(ctx)
		if resp != nil && resp.BlockNumber != nil {
			calls.SetBlockNumber(resp.BlockNumber)
		}
		d.getVaultBalances(vaultAddress.Hex(), p)(calls, &balances)
		if _, err := calls.Aggregate(); err != nil {
			logger.WithFields(logger.Fields{
				"address": p.Address,
				"error":   err,
			}).Errorf("failed to get state of the pool")
			return entity.Pool{}, err
		}
		// Without a block from the first aggregate, the two latest reads cannot
		// be proven to share a snapshot. Keep the prior block instead.
	}

	extraBytes, err := json.Marshal(ExtraClassicPool{
		SwapFee0To1:   swapFee0To1,
		SwapFee1To0:   swapFee1To0,
		VaultAddress:  vaultAddress.Hex(),
		VaultBalance0: balances.of(p, 0),
		VaultBalance1: balances.of(p, 1),
	})
	if err != nil {
		logger.WithFields(logger.Fields{
			"address": p.Address,
			"error":   err,
		}).Errorf("failed to marshal extra data")

		return entity.Pool{}, err
	}

	p.Reserves = entity.PoolReserves{reserves[0].String(), reserves[1].String()}
	p.Extra = string(extraBytes)
	p.Timestamp = time.Now().Unix()

	logger.WithFields(logger.Fields{
		"address": p.Address,
	}).Infof("[%s] Finish getting new state of pool", p.Type)

	return p, nil
}

func (d *PoolTracker) getStablePoolState(ctx context.Context, p entity.Pool, getVaultBalances func(calls *ethrpc.Request, v *vaultBalances) bool) (entity.Pool, error) {
	logger.WithFields(logger.Fields{
		"address": p.Address,
	}).Infof("[%s] Start getting new state of pool", p.Type)

	var (
		swapFee0To1, swapFee1To0                             *uint256.Int
		token0PrecisionMultiplier, token1PrecisionMultiplier *uint256.Int
		vaultAddress                                         common.Address
		reserves                                             = make([]*uint256.Int, len(p.Tokens))
		balances                                             vaultBalances
	)

	calls := d.ethrpcClient.NewRequest().SetContext(ctx)

	calls.AddCall(&ethrpc.Call{
		ABI:    stablePoolABI,
		Target: p.Address,
		Method: poolMethodGetSwapFee,
		Params: []any{
			common.HexToAddress(addressZero),
			common.HexToAddress(p.Tokens[0].Address),
			common.HexToAddress(p.Tokens[1].Address),
			[]byte{},
		},
	}, []any{&swapFee0To1})

	calls.AddCall(&ethrpc.Call{
		ABI:    stablePoolABI,
		Target: p.Address,
		Method: poolMethodGetSwapFee,
		Params: []any{
			common.HexToAddress(addressZero),
			common.HexToAddress(p.Tokens[1].Address),
			common.HexToAddress(p.Tokens[0].Address),
			[]byte{},
		},
	}, []any{&swapFee1To0})

	calls.AddCall(&ethrpc.Call{
		ABI:    stablePoolABI,
		Target: p.Address,
		Method: poolMethodGetReserves,
		Params: nil,
	}, []any{&reserves})

	calls.AddCall(&ethrpc.Call{
		ABI:    stablePoolABI,
		Target: p.Address,
		Method: poolMethodToken0PrecisionMultiplier,
		Params: nil,
	}, []any{&token0PrecisionMultiplier})

	calls.AddCall(&ethrpc.Call{
		ABI:    stablePoolABI,
		Target: p.Address,
		Method: poolMethodToken1PrecisionMultiplier,
		Params: nil,
	}, []any{&token1PrecisionMultiplier})

	calls.AddCall(&ethrpc.Call{
		ABI:    classicPoolABI,
		Target: p.Address,
		Method: poolMethodVault,
		Params: nil,
	}, []any{&vaultAddress})

	ok := getVaultBalances(calls, &balances)

	resp, err := calls.Aggregate()
	if err != nil {
		logger.WithFields(logger.Fields{
			"address": p.Address,
			"error":   err,
		}).Errorf("failed to get state of the pool")
		return entity.Pool{}, err
	}
	if resp != nil && resp.BlockNumber != nil {
		p.BlockNumber = resp.BlockNumber.Uint64()
	}
	if !ok {
		calls = d.ethrpcClient.NewRequest().SetContext(ctx)
		if resp != nil && resp.BlockNumber != nil {
			calls.SetBlockNumber(resp.BlockNumber)
		}
		d.getVaultBalances(vaultAddress.Hex(), p)(calls, &balances)
		if _, err := calls.Aggregate(); err != nil {
			logger.WithFields(logger.Fields{
				"address": p.Address,
				"error":   err,
			}).Errorf("failed to get state of the pool")
			return entity.Pool{}, err
		}
		// Without a block from the first aggregate, the two latest reads cannot
		// be proven to share a snapshot. Keep the prior block instead.
	}
	extraBytes, err := json.Marshal(ExtraStablePool{
		SwapFee0To1:               swapFee0To1,
		SwapFee1To0:               swapFee1To0,
		Token0PrecisionMultiplier: token0PrecisionMultiplier,
		Token1PrecisionMultiplier: token1PrecisionMultiplier,
		VaultAddress:              vaultAddress.Hex(),
		VaultBalance0:             balances.of(p, 0),
		VaultBalance1:             balances.of(p, 1),
	})
	if err != nil {
		logger.WithFields(logger.Fields{
			"address": p.Address,
			"error":   err,
		}).Errorf("failed to marshal extra data")

		return entity.Pool{}, err
	}

	p.Reserves = entity.PoolReserves{reserves[0].String(), reserves[1].String()}
	p.Extra = string(extraBytes)
	p.Timestamp = time.Now().Unix()

	logger.WithFields(logger.Fields{
		"address": p.Address,
	}).Infof("[%s] Finish getting new state of pool", p.Type)

	return p, nil
}
