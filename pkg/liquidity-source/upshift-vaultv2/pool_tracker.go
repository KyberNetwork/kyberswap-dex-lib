package upshiftvaultv2

import (
	"context"
	"math"
	"math/big"
	"slices"
	"time"

	"github.com/KyberNetwork/ethrpc"
	"github.com/KyberNetwork/logger"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/ethereum/go-ethereum/ethclient/gethclient"
	"github.com/goccy/go-json"
	"github.com/holiman/uint256"
	"github.com/samber/lo"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	pooltrack "github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool/tracker"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/big256"
)

type PoolTracker struct {
	config       *Config
	ethrpcClient *ethrpc.Client
}

var _ = pooltrack.RegisterFactoryCE(DexType, NewPoolTracker)

func NewPoolTracker(config *Config, ethrpcClient *ethrpc.Client) (*PoolTracker, error) {
	return &PoolTracker{config: config, ethrpcClient: ethrpcClient}, nil
}

func (t *PoolTracker) GetNewPoolState(
	ctx context.Context,
	p entity.Pool,
	_ pool.GetNewPoolStateParams,
) (entity.Pool, error) {
	return t.getNewPoolState(ctx, p, nil)
}

func (t *PoolTracker) GetNewPoolStateWithOverrides(
	ctx context.Context,
	p entity.Pool,
	params pool.GetNewPoolStateWithOverridesParams,
) (entity.Pool, error) {
	return t.getNewPoolState(ctx, p, params.Overrides)
}

func (t *PoolTracker) getNewPoolState(
	ctx context.Context,
	p entity.Pool,
	overrides map[common.Address]gethclient.OverrideAccount,
) (entity.Pool, error) {
	startTime := time.Now()
	logger.WithFields(logger.Fields{"dex_id": t.config.DexID, "pool_id": p.Address}).Info("Start getting new pool state")

	extra, assets, blockNumber, err := t.fetchExtra(ctx, p, overrides)
	if err != nil {
		logger.WithFields(logger.Fields{"dex_id": t.config.DexID, "pool_id": p.Address, "error": err}).
			Error("failed to get pool state")
		return p, err
	}
	extraBytes, err := json.Marshal(extra)
	if err != nil {
		return p, err
	}

	p.Tokens = withAssetTokens(p.Tokens, assets)
	p.Reserves = lo.Map(extra.Reserves(), func(r uint256.Int, _ int) string { return r.String() })
	p.Extra = string(extraBytes)
	p.BlockNumber = blockNumber
	p.Timestamp = time.Now().Unix()

	logger.WithFields(logger.Fields{
		"dex_id": t.config.DexID, "pool_id": p.Address, "duration_ms": time.Since(startTime).Milliseconds(),
	}).Info("Finished getting new pool state")
	return p, nil
}

// fetchExtra reads the vault in one multicall, then the whitelist valuation pinned to the same
// block. The valuation is an eth_call from the vault: it reads msg.sender's balances.
func (t *PoolTracker) fetchExtra(
	ctx context.Context,
	p entity.Pool,
	overrides map[common.Address]gethclient.OverrideAccount,
) (Extra, []string, uint64, error) {
	var (
		paused                                                   bool
		sendersWL, assetsWL                                      common.Address
		externalAssets, maxDeposit, depositCap, sup, totalAssets *big.Int
		withdrawalsPaused, keepFee                               bool
		redeemFee, maxWithdrawal, idle                           *big.Int
	)
	vaultCall := func(method string) *ethrpc.Call {
		return &ethrpc.Call{ABI: vaultABI, Target: p.Address, Method: method}
	}
	req := t.ethrpcClient.NewRequest().SetContext(ctx).SetOverrides(overrides).
		AddCall(vaultCall(vaultMethodDepositsPaused), []any{&paused}).
		AddCall(vaultCall(vaultMethodSendersWL), []any{&sendersWL}).
		AddCall(vaultCall(vaultMethodAssetsWL), []any{&assetsWL}).
		AddCall(vaultCall(vaultMethodExternalAssets), []any{&externalAssets}).
		AddCall(vaultCall(vaultMethodMaxDeposit), []any{&maxDeposit}).
		AddCall(vaultCall(vaultMethodDepositCap), []any{&depositCap}).
		AddCall(vaultCall(vaultMethodTotalAssets), []any{&totalAssets}).
		AddCall(&ethrpc.Call{ABI: erc20ABI, Target: p.Tokens[1].Address, Method: erc20MethodTotalSupply}, []any{&sup})
	if t.config.InstantRedeem {
		req.AddCall(vaultCall(vaultMethodWithdrawalsPaused), []any{&withdrawalsPaused}).
			AddCall(vaultCall(vaultMethodKeepFee), []any{&keepFee}).
			AddCall(vaultCall(vaultMethodRedemptionFee), []any{&redeemFee}).
			AddCall(vaultCall(vaultMethodMaxWithdrawal), []any{&maxWithdrawal}).
			AddCall(&ethrpc.Call{
				ABI: erc20ABI, Target: p.Tokens[0].Address, Method: erc20MethodBalanceOf,
				Params: []any{common.HexToAddress(p.Address)},
			}, []any{&idle})
	}
	resp, err := req.Aggregate()
	if err != nil {
		return Extra{}, nil, 0, err
	}
	if resp.BlockNumber == nil {
		return Extra{}, nil, 0, ErrInvalidExtra
	}

	var valuation *big.Int
	if _, err = t.ethrpcClient.NewRequest().SetContext(ctx).SetOverrides(overrides).
		SetBlockNumber(resp.BlockNumber).SetFrom(common.HexToAddress(p.Address)).
		AddCall(&ethrpc.Call{
			ABI: assetsWhitelistABI, Target: hexutil.Encode(assetsWL[:]), Method: wlMethodValuation, Params: []any{externalAssets},
		}, []any{&valuation}).
		Call(); err != nil {
		return Extra{}, nil, 0, err
	}

	gated := sendersWL != (common.Address{})
	if gated && t.config.Executor != "" {
		var listed bool
		if _, err = t.ethrpcClient.NewRequest().SetContext(ctx).SetOverrides(overrides).
			SetBlockNumber(resp.BlockNumber).
			AddCall(&ethrpc.Call{
				ABI: sendersWhitelistABI, Target: hexutil.Encode(sendersWL[:]), Method: wlMethodIsWhitelisted,
				Params: []any{common.HexToAddress(t.config.Executor)},
			}, []any{&listed}).
			Call(); err != nil {
			return Extra{}, nil, 0, err
		}
		gated = !listed
	}

	extra := Extra{
		DepositsPaused: paused,
		SenderGated:    gated,
		Supply:         big256.FromBig(sup),
		Valuation:      big256.FromBig(valuation),
		TotalAssets:    big256.FromBig(totalAssets),
		MaxDeposit:     big256.FromBig(maxDeposit),
		DepositCap:     big256.FromBig(depositCap),
	}
	if t.config.InstantRedeem {
		extra.Redeem = &Redeem{
			Paused:    withdrawalsPaused,
			KeepFee:   keepFee,
			FeeBps:    big256.FromBig(redeemFee),
			MaxAmount: big256.FromBig(maxWithdrawal),
			Idle:      big256.FromBig(idle),
		}
	}
	assets, err := t.fetchAssets(ctx, p, assetsWL, resp.BlockNumber, overrides, &extra)
	if err != nil {
		return Extra{}, nil, 0, err
	}
	return extra, assets, resp.BlockNumber.Uint64(), nil
}

// fetchAssets reads the whitelist's non-reference assets into extra and returns their addresses.
// An oracle that reverts or fails the whitelist's checks leaves Expiry 0.
func (t *PoolTracker) fetchAssets(
	ctx context.Context,
	p entity.Pool,
	assetsWL common.Address,
	blockNumber *big.Int,
	overrides map[common.Address]gethclient.OverrideAccount,
	extra *Extra,
) ([]string, error) {
	newRequest := func() *ethrpc.Request {
		return t.ethrpcClient.NewRequest().SetContext(ctx).SetOverrides(overrides).SetBlockNumber(blockNumber)
	}
	wlCall := func(method string, params ...any) *ethrpc.Call {
		return &ethrpc.Call{ABI: assetsWhitelistABI, Target: hexutil.Encode(assetsWL[:]), Method: method, Params: params}
	}
	var listed []common.Address
	var refDecimals uint8
	if _, err := newRequest().AddCall(wlCall(wlMethodAssets), []any{&listed}).
		AddCall(wlCall(wlMethodRefDecimals), []any{&refDecimals}).Aggregate(); err != nil {
		return nil, err
	}

	var assets []string
	var addresses []common.Address
	for _, addr := range listed {
		// ponytail: 8-decimal references use per-whitelist formulas; no indexed vault has one.
		if a := hexutil.Encode(addr[:]); refDecimals != 8 && a != p.Tokens[0].Address && a != p.Tokens[1].Address {
			assets, addresses = append(assets, a), append(addresses, addr)
		}
	}
	if len(assets) == 0 {
		return nil, nil
	}

	n := len(assets)
	oracles, maxAges, balances, decimals := make([]common.Address, n), make([]*big.Int, n), make([]*big.Int, n), make([]uint8, n)
	req := newRequest()
	for i, a := range assets {
		req.AddCall(wlCall(wlMethodOracle, addresses[i]), []any{&oracles[i]}).
			AddCall(wlCall(wlMethodMaxOracleAge, addresses[i]), []any{&maxAges[i]}).
			AddCall(&ethrpc.Call{ABI: erc20ABI, Target: a, Method: erc20MethodDecimals}, []any{&decimals[i]}).
			AddCall(&ethrpc.Call{ABI: erc20ABI, Target: a, Method: erc20MethodBalanceOf,
				Params: []any{common.HexToAddress(p.Address)}}, []any{&balances[i]})
	}
	if _, err := req.Aggregate(); err != nil {
		return nil, err
	}

	rounds, oracleDecimals := make([]roundData, n), make([]uint8, n)
	req = newRequest()
	for i := range assets {
		oracle := hexutil.Encode(oracles[i][:])
		req.AddCall(&ethrpc.Call{ABI: oracleABI, Target: oracle, Method: oracleMethodLatestRound}, []any{&rounds[i]}).
			AddCall(&ethrpc.Call{ABI: erc20ABI, Target: oracle, Method: erc20MethodDecimals}, []any{&oracleDecimals[i]})
	}
	resp, err := req.TryAggregate()
	if err != nil {
		return nil, err
	}

	extra.RefDecimals = refDecimals
	extra.Assets = make([]Asset, n)
	for i := range assets {
		a := &extra.Assets[i]
		*a = Asset{Rate: new(uint256.Int), Balance: big256.FromBig(balances[i]), Decimals: decimals[i]}
		r := &rounds[i]
		if resp.Result[2*i] && resp.Result[2*i+1] && r.Answer.Sign() > 0 && r.UpdatedAt.Sign() > 0 &&
			r.AnsweredInRound.Cmp(r.RoundId) >= 0 {
			a.Rate, a.OracleDecimals = big256.FromBig(r.Answer), oracleDecimals[i]
			var expiry big.Int
			if expiry.Add(r.UpdatedAt, maxAges[i]).IsInt64() {
				a.Expiry = expiry.Int64()
			} else {
				a.Expiry = math.MaxInt64
			}
		}
	}
	return assets, nil
}

type roundData struct {
	RoundId         *big.Int
	Answer          *big.Int
	StartedAt       *big.Int
	UpdatedAt       *big.Int
	AnsweredInRound *big.Int
}

// withAssetTokens keeps [asset, LP token] and appends the other assets, preserving known tokens.
func withAssetTokens(tokens []*entity.PoolToken, assets []string) []*entity.PoolToken {
	out := slices.Clip(tokens[:2])
	for _, asset := range assets {
		if i := slices.IndexFunc(tokens, func(t *entity.PoolToken) bool { return t.Address == asset }); i >= 0 {
			out = append(out, tokens[i])
		} else {
			out = append(out, &entity.PoolToken{Address: asset, Swappable: true})
		}
	}
	return out
}
