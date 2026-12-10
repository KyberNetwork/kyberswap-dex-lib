package gateway

import (
	"context"
	"fmt"
	"math/big"
	"time"

	"github.com/KyberNetwork/ethrpc"
	"github.com/KyberNetwork/logger"
	"github.com/ethereum/go-ethereum/accounts/abi"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/goccy/go-json"
	"github.com/holiman/uint256"
	"github.com/samber/lo"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	pooltrack "github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool/tracker"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/big256"
	utileth "github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/eth"
)

var _ = pooltrack.RegisterFactoryCE0(DexType, NewPoolTracker)

type PoolTracker struct {
	config       *Config
	ethrpcClient *ethrpc.Client
}

type bucket struct {
	Index       uint32     `json:"index"`
	TotalSupply *big.Int   `json:"totalSupply"`
	BucketData  bucketData `json:"bucketData"`
}
type bucketData struct {
	ShareToken         common.Address `json:"shareToken"`
	TotalReceiptTokens *big.Int       `json:"totalReceiptTokens"`
	Multiplier         *big.Int       `json:"multiplier"`
}

func NewPoolTracker(config *Config, ethrpcClient *ethrpc.Client) *PoolTracker {
	return &PoolTracker{
		config:       config,
		ethrpcClient: ethrpcClient,
	}
}

func (t *PoolTracker) GetNewPoolState(ctx context.Context, p entity.Pool,
	_ pool.GetNewPoolStateParams) (entity.Pool, error) {
	return getPoolState(ctx, t.ethrpcClient, t.config, &p)
}

// getPoolState fetches all necessary state from the blockchain
func getPoolState(ctx context.Context, ethrpcClient *ethrpc.Client, cfg *Config, p *entity.Pool) (entity.Pool, error) {
	logger.WithFields(logger.Fields{
		"gateway": p.Address,
	}).Infof("fetching new pool state")
	var extra Extra
	err := json.Unmarshal([]byte(p.Extra), &extra)
	if err != nil {
		logger.WithFields(logger.Fields{
			"error": err,
		}).Errorf("failed to unmarshal extra data")
		return entity.Pool{}, err
	}

	var (
		liusdBuckets     []bucket
		isPaused         bool
		iusdSupply       *big.Int
		siusdTotalAssets *big.Int
		siusdSupply      *big.Int
		enabledBuckets   []uint32
		redeemController common.Address
	)

	// Build batched RPC request
	req := ethrpcClient.NewRequest().SetContext(ctx)

	// Check if gateway is paused
	req.AddCall(&ethrpc.Call{
		ABI:    gatewayABI,
		Target: cfg.Gateway,
		Method: coreControlledPausedMethod,
	}, []any{&isPaused})

	// Get iUSD total supply
	req.AddCall(&ethrpc.Call{
		ABI:    erc20ABI,
		Target: cfg.IUSD,
		Method: erc20TotalSupplyMethod,
	}, []any{&iusdSupply})

	// Get siUSD vault info (ERC4626)
	req.AddCall(&ethrpc.Call{
		ABI:    erc4626ABI,
		Target: cfg.SIUSD,
		Method: erc4626TotalAssetsMethod,
	}, []any{&siusdTotalAssets})

	req.AddCall(&ethrpc.Call{
		ABI:    erc20ABI,
		Target: cfg.SIUSD,
		Method: erc20TotalSupplyMethod,
	}, []any{&siusdSupply})

	req.AddCall(&ethrpc.Call{
		ABI:    lockingControllerABI,
		Target: cfg.LockingController,
		Method: "getEnabledBuckets",
	}, []any{&enabledBuckets})

	// Redeem path: the controller is resolved from the gateway, the rest hangs off it
	req.AddCall(&ethrpc.Call{
		ABI:    gatewayABI,
		Target: cfg.Gateway,
		Method: gatewayGetAddressMethod,
		Params: []any{redeemControllerName},
	}, []any{&redeemController})
	if len(extra.LIUSDBuckets) > 0 {
		// Prepare slices for liUSD bucket data
		liusdBuckets = extra.LIUSDBuckets
		ReqLiusdSupplies(req, cfg, liusdBuckets)
		ReqLiusdBuckets(req, cfg, liusdBuckets)
	}

	// Execute batched call
	resp, err := req.Aggregate()
	if err != nil {
		logger.WithFields(logger.Fields{
			"gateway": cfg.Gateway,
			"error":   err,
		}).Errorf("failed to aggregate RPC calls")
		return entity.Pool{}, err
	}

	currentBuckets := lo.Map(extra.LIUSDBuckets, func(bucket bucket, _ int) uint32 { return bucket.Index })
	if len(enabledBuckets) != len(currentBuckets) || !lo.Every(enabledBuckets, currentBuckets) {
		newBucketIndexes, _ := lo.Difference(enabledBuckets, currentBuckets)
		newLiusdBuckets := lo.Map(newBucketIndexes, func(index uint32, _ int) bucket { return bucket{Index: index} })
		req := ethrpcClient.NewRequest().SetContext(ctx)
		ReqLiusdBuckets(req, cfg, newLiusdBuckets)
		if _, err := req.Aggregate(); err != nil {
			return entity.Pool{}, err
		}
		req = ethrpcClient.NewRequest().SetContext(ctx)
		ReqLiusdSupplies(req, cfg, newLiusdBuckets)
		if _, err := req.Aggregate(); err != nil {
			return entity.Pool{}, err
		}
		p.Tokens = append(p.Tokens, lo.Map(newLiusdBuckets, func(bucket bucket, _ int) *entity.PoolToken {
			return &entity.PoolToken{
				Address:   hexutil.Encode(bucket.BucketData.ShareToken[:]),
				Swappable: true,
			}
		})...)
		liusdBuckets = append(liusdBuckets, newLiusdBuckets...)
	}

	// Update block number
	if resp.BlockNumber != nil {
		p.BlockNumber = resp.BlockNumber.Uint64()
	}

	// A redeem state that cannot be read, as when the controller's hook is replaced by a contract
	// this tracker does not know, leaves only the redeem paths unquoted: the others keep updating.
	if extra.Redeem, err = fetchRedeemState(ctx, ethrpcClient, redeemController, resp.BlockNumber); err != nil {
		logger.WithFields(logger.Fields{
			"gateway":    p.Address,
			"controller": redeemController.Hex(),
			"error":      err,
		}).Warn("failed to read the redeem state; redeems are not quoted until it is read")
		extra.Redeem = newRedeemState(redeemController)
		extra.Redeem.Unreadable = true
	}
	extra.IsPaused = isPaused
	extra.IUSDSupply = iusdSupply
	extra.SIUSDTotalAssets = siusdTotalAssets
	extra.SIUSDSupply = siusdSupply
	extra.LIUSDBuckets = liusdBuckets

	extraBytes, err := json.Marshal(extra)
	if err != nil {
		logger.WithFields(logger.Fields{
			"error": err,
		}).Errorf("failed to marshal extra data")
		return entity.Pool{}, err
	}

	p.Extra = string(extraBytes)

	// Update reserves (for display/informational purposes)
	// Format: [siUSD total assets, siUSD shares, liUSD1 supply, liUSD2 supply, ...]
	reserves := []string{
		defaultReserves,
		siusdTotalAssets.String(),
		siusdSupply.String(),
	}
	reserves = append(reserves, lo.Map(liusdBuckets, func(bucket bucket, _ int) string {
		return bucket.TotalSupply.String()
	})...)
	p.Reserves = reserves

	p.Timestamp = time.Now().Unix()

	logger.WithFields(logger.Fields{
		"gateway":     p.Address,
		"blockNumber": p.BlockNumber,
		"paused":      isPaused,
	}).Infof("successfully fetched pool state")

	return *p, nil
}

func ReqLiusdBuckets(req *ethrpc.Request, cfg *Config, liusdBuckets []bucket) {
	for i, bucket := range liusdBuckets {
		req.AddCall(&ethrpc.Call{
			ABI:    lockingControllerABI,
			Target: cfg.LockingController,
			Method: lockingControllerBucketsMethod,
			Params: []any{bucket.Index},
		}, []any{&liusdBuckets[i].BucketData})
	}
}

func ReqLiusdSupplies(req *ethrpc.Request, cfg *Config, liusdBuckets []bucket) {
	for i, bucket := range liusdBuckets {
		req.AddCall(&ethrpc.Call{
			ABI:    erc20ABI,
			Target: bucket.BucketData.ShareToken.Hex(),
			Method: erc20TotalSupplyMethod,
		}, []any{&liusdBuckets[i].TotalSupply})
	}
}

func (r *RedeemState) apply(read *redeemControllerRead, farmLiquidity []*big.Int) {
	r.Liquidity = big256.FromBig(read.liquidity)
	r.Ratio = big256.FromBig(read.ratio)
	r.QueueLength = big256.FromBig(read.queueLength)
	r.MinAmount = big256.FromBig(read.minAmount)
	for i, liquidity := range farmLiquidity {
		r.Farms[i].Liquidity = big256.FromBig(liquidity)
	}
}

func newRedeemState(controller common.Address) *RedeemState {
	return &RedeemState{
		Controller:  controller,
		Ratio:       new(uint256.Int),
		Liquidity:   new(uint256.Int),
		QueueLength: new(uint256.Int),
		MinAmount:   new(uint256.Int),
	}
}

type redeemControllerRead struct {
	liquidity, ratio, queueLength, minAmount *big.Int
}

// fetchRedeemState reads the state RedeemController.redeem depends on, every round pinned to block
// so the capacities belong to one snapshot: the controller's hook, then the hook's rebalancer, farm
// registry and farm list, then the controller, the pause flags and the farms.
func fetchRedeemState(ctx context.Context, ethrpcClient *ethrpc.Client, controller common.Address,
	block *big.Int,
) (*RedeemState, error) {
	if controller == (common.Address{}) {
		return nil, nil
	}
	rs := newRedeemState(controller)
	req := ethrpcClient.NewRequest().SetContext(ctx).SetBlockNumber(block)
	req.AddCall(&ethrpc.Call{
		ABI:    redeemControllerABI,
		Target: hexutil.Encode(controller[:]),
		Method: redeemControllerBeforeRedeemHookMethod,
	}, []any{&rs.Hook})
	if _, err := req.Aggregate(); err != nil {
		return nil, err
	}

	if rs.Hook != (common.Address{}) {
		hook := hexutil.Encode(rs.Hook[:])
		req = ethrpcClient.NewRequest().SetContext(ctx).SetBlockNumber(block)
		req.AddCall(&ethrpc.Call{ABI: beforeRedeemHookABI, Target: hook, Method: hookManualRebalancerMethod},
			[]any{&rs.Rebalancer})
		req.AddCall(&ethrpc.Call{ABI: beforeRedeemHookABI, Target: hook, Method: hookFarmRegistryMethod},
			[]any{&rs.FarmRegistry})
		if _, err := req.Aggregate(); err != nil {
			return nil, err
		}

		farms, err := readHookFarms(ctx, ethrpcClient, rs.Hook, block)
		if err != nil {
			return nil, err
		}
		for _, farm := range farms {
			rs.Farms = append(rs.Farms, RedeemFarm{Address: farm, Liquidity: new(uint256.Int)})
		}
	}
	read, farmLiquidity, err := redeemRound(ctx, ethrpcClient, block, rs)
	if err != nil {
		return nil, err
	}
	rs.apply(read, farmLiquidity)
	return rs, nil
}

// redeemRound reads the controller, the pause flags and the farm liquidities of an already resolved state.
func redeemRound(ctx context.Context, ethrpcClient *ethrpc.Client, block *big.Int, rs *RedeemState,
) (*redeemControllerRead, []*big.Int, error) {
	req := ethrpcClient.NewRequest().SetContext(ctx).SetBlockNumber(block)
	read := addRedeemControllerCalls(req, rs)
	addRedeemPausedCalls(req, rs)
	farmLiquidity := make([]*big.Int, len(rs.Farms))
	for i := range rs.Farms {
		target := hexutil.Encode(rs.Farms[i].Address[:])
		addRedeemUint256Call(req, farmABI, target, farmLiquidityMethod, &farmLiquidity[i])
		req.AddCall(&ethrpc.Call{ABI: farmABI, Target: target, Method: coreControlledPausedMethod},
			[]any{&rs.Farms[i].Paused})
		req.AddCall(&ethrpc.Call{
			ABI:    farmRegistryABI,
			Target: hexutil.Encode(rs.FarmRegistry[:]),
			Method: farmRegistryIsFarmMethod,
			Params: []any{rs.Farms[i].Address},
		}, []any{&rs.Farms[i].IsFarm})
	}
	if _, err := req.Aggregate(); err != nil {
		return nil, nil, err
	}
	return read, farmLiquidity, nil
}

// addRedeemControllerCalls reads the payout inputs.
func addRedeemControllerCalls(req *ethrpc.Request, rs *RedeemState) *redeemControllerRead {
	target := hexutil.Encode(rs.Controller[:])
	read := &redeemControllerRead{}
	addRedeemUint256Call(req, redeemControllerABI, target, redeemControllerLiquidityMethod, &read.liquidity)
	// receiptToAsset(1e18) = 1e18 * ratio / 1e18: the exact receipt -> asset convert ratio
	addRedeemUint256Call(req, redeemControllerABI, target, redeemControllerReceiptToAssetMethod, &read.ratio, big.NewInt(1e18))
	addRedeemUint256Call(req, redeemControllerABI, target, redeemControllerQueueLengthMethod, &read.queueLength)
	addRedeemUint256Call(req, redeemControllerABI, target, redeemControllerMinRedemptionAmountMethod, &read.minAmount)
	req.AddCall(&ethrpc.Call{
		ABI:    redeemControllerABI,
		Target: target,
		Method: coreControlledPausedMethod,
	}, []any{&rs.Paused})
	return read
}

func addRedeemPausedCalls(req *ethrpc.Request, rs *RedeemState) {
	if rs.Hook != (common.Address{}) {
		req.AddCall(&ethrpc.Call{
			ABI:    beforeRedeemHookABI,
			Target: hexutil.Encode(rs.Hook[:]),
			Method: coreControlledPausedMethod,
		}, []any{&rs.HookPaused})
	}
	if rs.Rebalancer != (common.Address{}) {
		req.AddCall(&ethrpc.Call{
			ABI:    pausableABI,
			Target: hexutil.Encode(rs.Rebalancer[:]),
			Method: coreControlledPausedMethod,
		}, []any{&rs.RebalancerPaused})
	}
}

// addRedeemUint256Call adds a call decoding into out, which must be a nil *big.Int until the
// aggregate returns: the unpack assigns the pointer itself.
func addRedeemUint256Call(req *ethrpc.Request, abi abi.ABI, target, method string, out **big.Int, params ...any) {
	req.AddCall(&ethrpc.Call{ABI: abi, Target: target, Method: method, Params: params}, []any{out})
}

// BeforeRedeemHookPriority keeps `core` in slot 0 and `address[] farms` in slot 1.
const (
	hookFarmsSlot  = 1
	maxRedeemFarms = 32
)

// readHookFarms reads the hook's priority farm list: its length, then its elements.
func readHookFarms(ctx context.Context, ethrpcClient *ethrpc.Client, hook common.Address, block *big.Int,
) ([]common.Address, error) {
	client := ethrpcClient.GetETHClient().Client()
	reads := []utileth.StorageRead{{Slot: common.BigToHash(big.NewInt(hookFarmsSlot))}}
	if err := utileth.BatchGetStorageAtAtBlock(ctx, client, hook, reads, block, utileth.DefaultBatchRetry); err != nil {
		return nil, err
	}
	length := new(big.Int).SetBytes(reads[0].Result[:])
	if !length.IsInt64() || length.Int64() > maxRedeemFarms {
		return nil, fmt.Errorf("infinifi: hook %s has %s farms", hook.Hex(), length)
	}
	if length.Sign() == 0 {
		return nil, nil
	}
	reads = make([]utileth.StorageRead, length.Int64())
	for i := range reads {
		reads[i].Slot = hookFarmSlot(i)
	}
	if err := utileth.BatchGetStorageAtAtBlock(ctx, client, hook, reads, block, utileth.DefaultBatchRetry); err != nil {
		return nil, err
	}
	return hookFarmAddresses(reads), nil
}

func hookFarmSlot(i int) common.Hash {
	var slot uint256.Int
	slot.SetBytes32(crypto.Keccak256Hash(common.LeftPadBytes([]byte{hookFarmsSlot}, 32)).Bytes())
	slot.AddUint64(&slot, uint64(i))
	return slot.Bytes32()
}

func hookFarmAddresses(reads []utileth.StorageRead) []common.Address {
	farms := make([]common.Address, len(reads))
	for i, read := range reads {
		farms[i] = common.Address(read.Result[12:])
	}
	return farms
}
