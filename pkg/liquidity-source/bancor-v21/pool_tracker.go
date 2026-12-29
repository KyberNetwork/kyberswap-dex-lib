package bancorv21

import (
	"context"
	"fmt"
	"math/big"
	"sort"
	"strings"
	"time"

	"github.com/KyberNetwork/ethrpc"
	"github.com/KyberNetwork/logger"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/goccy/go-json"
	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	pooltrack "github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool/tracker"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/valueobject"
)

const filterConverterBatchSize = 100

type (
	PoolTracker struct {
		config       *Config
		ethrpcClient *ethrpc.Client
	}
)

var _ = pooltrack.RegisterFactoryCE(DexType, NewPoolTracker)

func NewPoolTracker(
	config *Config,
	ethrpcClient *ethrpc.Client,
) (*PoolTracker, error) {
	return &PoolTracker{
		config:       config,
		ethrpcClient: ethrpcClient,
	}, nil
}

func (d *PoolTracker) GetNewPoolState(
	ctx context.Context,
	p entity.Pool,
	params pool.GetNewPoolStateParams,
) (entity.Pool, error) {
	startTime := time.Now()

	logger.WithFields(logger.Fields{"pool_id": p.Address}).Info("Started getting new pool state")

	// 1. update anchors map and convertible tokens anchor state
	allPairsLength, err := getAllPairsLength(ctx, d.ethrpcClient, d.config.ConverterRegistry)
	if err != nil {
		logger.
			WithFields(logger.Fields{"dex_id": d.config.DexID}).
			Error("getAllPairsLength failed")
		return p, err
	}
	latestPoolAddresses, latestAnchors, err := listPairAddresses(ctx, d.ethrpcClient, d.config.ConverterRegistry, allPairsLength)
	if err != nil {
		logger.
			WithFields(logger.Fields{"dex_id": d.config.DexID, "err": err}).
			Error("listPairAddresses failed")
		return p, err
	}
	innerPools, tokensByAnchor, err := initInnerPools(ctx, d.ethrpcClient, latestPoolAddresses, latestAnchors)
	if err != nil {
		logger.
			WithFields(logger.Fields{"dex_id": d.config.DexID, "err": err}).
			Error("initInnerPools failed")
		return p, err
	}

	// Only StandardPoolConverter (type=3, active, 50/50 weights) matches the single-fee
	// constant-product math in PoolSimulator. Legacy converters (e.g. v0.9/v14-v27) charge
	// conversionFee twice or use different weights and would over-quote on-chain.
	innerPools, latestAnchors, err = d.filterStandardPoolConverters(ctx, innerPools, latestAnchors)
	if err != nil {
		logger.
			WithFields(logger.Fields{"dex_id": d.config.DexID, "err": err}).
			Error("filterStandardPoolConverters failed")
		return p, err
	}

	if allPairsLength > 0 && len(innerPools) == 0 {
		return p, fmt.Errorf("no valid StandardPoolConverter found out of %d pairs", allPairsLength)
	}

	reservesData, blockNumber, err := d.getReservesFromRPCNode(ctx, innerPools)
	if err != nil {
		return p, err
	}

	if blockNumber != nil && p.BlockNumber > blockNumber.Uint64() {
		logger.
			WithFields(
				logger.Fields{
					"pool_id":           p.Address,
					"pool_block_number": p.BlockNumber,
					"data_block_number": blockNumber.Uint64(),
				},
			).
			Info("skip update: data block number is less than current pool block number")
		return p, nil
	}

	fees, feeOk, err := d.getFee(ctx, innerPools)
	if err != nil {
		return p, err
	}

	rawConvertibleTokenAnchors, err := getConvertibleTokensAnchorState(ctx, d.ethrpcClient, d.config.ConverterRegistry)
	if err != nil {
		logger.
			WithFields(logger.Fields{"dex_id": d.config.DexID, "err": err}).
			Error("getConvertibleTokensAnchorState failed")
		return p, err
	}

	defer func() {
		logger.
			WithFields(
				logger.Fields{
					"pool_id":          p.Address,
					"old_block_number": p.BlockNumber,
					"new_block_number": blockNumber,
					"duration_ms":      time.Since(startTime).Milliseconds(),
				},
			).
			Info("Finished getting new pool state")
	}()

	return d.buildUpdatedPool(p, innerPools, latestAnchors, reservesData, fees, feeOk, blockNumber, tokensByAnchor, rawConvertibleTokenAnchors)
}

func (d *PoolTracker) filterStandardPoolConverters(
	ctx context.Context,
	innerPools []entity.Pool,
	anchors []common.Address,
) ([]entity.Pool, []common.Address, error) {
	type candidate struct {
		idx     int
		ctype   uint16
		active  bool
		weight0 uint32
		weight1 uint32
	}
	candidates := make([]candidate, 0, len(innerPools))
	for i, p := range innerPools {
		if len(p.Tokens) != 2 {
			continue
		}
		candidates = append(candidates, candidate{idx: i})
	}
	if len(candidates) == 0 {
		return nil, nil, nil
	}

	filteredPools := make([]entity.Pool, 0, len(candidates))
	filteredAnchors := make([]common.Address, 0, len(candidates))

	for start := 0; start < len(candidates); start += filterConverterBatchSize {
		end := min(start+filterConverterBatchSize, len(candidates))
		batch := candidates[start:end]
		req := d.ethrpcClient.NewRequest().SetContext(ctx)
		for i := range batch {
			p := innerPools[batch[i].idx]
			req.AddCall(&ethrpc.Call{
				ABI:    standardPoolConverterABI,
				Target: p.Address,
				Method: converterGetType,
			}, []any{&batch[i].ctype})
			req.AddCall(&ethrpc.Call{
				ABI:    standardPoolConverterABI,
				Target: p.Address,
				Method: converterIsActive,
			}, []any{&batch[i].active})
			req.AddCall(&ethrpc.Call{
				ABI:    standardPoolConverterABI,
				Target: p.Address,
				Method: converterReserveWeight,
				Params: []any{common.HexToAddress(p.Tokens[0].Address)},
			}, []any{&batch[i].weight0})
			req.AddCall(&ethrpc.Call{
				ABI:    standardPoolConverterABI,
				Target: p.Address,
				Method: converterReserveWeight,
				Params: []any{common.HexToAddress(p.Tokens[1].Address)},
			}, []any{&batch[i].weight1})
		}

		resp, err := req.TryAggregate()
		if err != nil {
			return nil, nil, err
		}

		for i, c := range batch {
			base := i * 4
			if base+3 >= len(resp.Result) {
				break
			}
			if !resp.Result[base] || !resp.Result[base+1] || !resp.Result[base+2] || !resp.Result[base+3] {
				continue
			}
			if c.ctype != StandardPoolConverterType || !c.active ||
				c.weight0 != StandardPoolReserveWeight || c.weight1 != StandardPoolReserveWeight {
				continue
			}
			filteredPools = append(filteredPools, innerPools[c.idx])
			filteredAnchors = append(filteredAnchors, anchors[c.idx])
		}
	}

	return filteredPools, filteredAnchors, nil
}

// getAnchorCount gets the number of anchors
// nolint: unused
func (d *PoolTracker) getAnchorCount(ctx context.Context) (int, error) {
	anchorCount := new(uint256.Int)
	if _, err := d.ethrpcClient.NewRequest().SetContext(ctx).AddCall(&ethrpc.Call{
		ABI:    converterRegistryABI,
		Target: d.config.ConverterRegistry,
		Method: getAnchorCount,
		Params: nil,
	}, []any{&anchorCount}).Aggregate(); err != nil {
		return 0, err
	}
	return int(anchorCount.Uint64()), nil
}

func (d *PoolTracker) buildUpdatedPool(
	pool entity.Pool,
	innerPools []entity.Pool,
	anchors []common.Address,
	reserveData [][]*uint256.Int,
	fees []uint64,
	feeOk []bool,
	blockNumber *big.Int,
	tokensByAnchor map[string][]string,
	rawConvertibleTokenAnchors map[string][]string,
) (entity.Pool, error) {
	now := time.Now().Unix()
	var blockNum uint64
	if blockNumber != nil {
		blockNum = blockNumber.Uint64()
	}

	// 1. update inner pools fee and reserves, retaining only non-zero reserve pools
	entityPoolByAnchor := make(map[string]*entity.Pool, len(innerPools))
	filteredTokensByAnchor := make(map[string][]string, len(innerPools))
	rawReserveByToken := make(map[string]*uint256.Int)

	for i, innerPool := range innerPools {
		if i >= len(feeOk) || !feeOk[i] {
			continue
		}
		if len(reserveData[i]) != len(innerPool.Tokens) || len(innerPool.Tokens) != 2 {
			continue
		}
		if reserveData[i][0] == nil || reserveData[i][1] == nil ||
			reserveData[i][0].IsZero() || reserveData[i][1].IsZero() {
			continue
		}

		currentExtraInner := ExtraInner{}
		if err := json.Unmarshal([]byte(innerPool.Extra), &currentExtraInner); err != nil {
			return pool, err
		}
		currentExtraInner.ConversionFee = fees[i]

		extraBytes, err := json.Marshal(currentExtraInner)
		if err != nil {
			return pool, err
		}

		innerPool.Reserves = entity.PoolReserves{
			reserveData[i][0].String(),
			reserveData[i][1].String(),
		}
		innerPool.Extra = string(extraBytes)
		innerPool.BlockNumber = blockNum
		innerPool.Timestamp = now
		innerPool.SwapFee = float64(fees[i])

		anchorHex := hexutil.Encode(anchors[i][:])
		pCopy := innerPool
		entityPoolByAnchor[anchorHex] = &pCopy
		if toks, ok := tokensByAnchor[anchorHex]; ok {
			filteredTokensByAnchor[anchorHex] = toks
		} else {
			filteredTokensByAnchor[anchorHex] = []string{innerPool.Tokens[0].Address, innerPool.Tokens[1].Address}
		}

		for j, tok := range innerPool.Tokens {
			addr := strings.ToLower(tok.Address)
			if prev, ok := rawReserveByToken[addr]; ok {
				rawReserveByToken[addr] = new(uint256.Int).Add(prev, reserveData[i][j])
			} else {
				rawReserveByToken[addr] = reserveData[i][j].Clone()
			}
		}
	}

	// 2. prune convertibleTokenAnchors to surviving inner pools
	convertibleTokenAnchors := make(map[string][]string, len(rawConvertibleTokenAnchors))
	for tok, ancs := range rawConvertibleTokenAnchors {
		tokLc := strings.ToLower(tok)
		kept := make([]string, 0, len(ancs))
		for _, anc := range ancs {
			ancLc := strings.ToLower(anc)
			if _, ok := entityPoolByAnchor[ancLc]; ok {
				kept = append(kept, ancLc)
			}
		}
		if len(kept) > 0 {
			convertibleTokenAnchors[tokLc] = kept
		}
	}

	// 3. restrict advertised outer Tokens to tokens that are reachable from BNT via surviving anchors
	reachable := computeReachableTokens(BancorTokenAddress, convertibleTokenAnchors, filteredTokensByAnchor)
	nativeAddr := strings.ToLower(valueobject.NativeAddress)
	wrappedNative := strings.ToLower(valueobject.WrappedNativeMap[valueobject.ChainIDEthereum])

	exposedReserveByToken := make(map[string]*uint256.Int, len(reachable))
	for tok := range reachable {
		res := rawReserveByToken[tok]
		if res == nil || res.IsZero() {
			continue
		}
		if tok == nativeAddr {
			// Match PoolSimulator.toBancorToken: expose WETH with the higher of native ETH vs WETH reserve.
			if prev, ok := exposedReserveByToken[wrappedNative]; !ok || res.Cmp(prev) > 0 {
				exposedReserveByToken[wrappedNative] = res.Clone()
			}
			continue
		}
		if tok == wrappedNative {
			if prev, ok := exposedReserveByToken[wrappedNative]; !ok || res.Cmp(prev) > 0 {
				exposedReserveByToken[wrappedNative] = res.Clone()
			}
			continue
		}
		exposedReserveByToken[tok] = res.Clone()
	}

	tokenAddrs := make([]string, 0, len(exposedReserveByToken))
	for addr := range exposedReserveByToken {
		tokenAddrs = append(tokenAddrs, addr)
	}
	sort.Strings(tokenAddrs)

	currentExtra := Extra{
		InnerPoolByAnchor:         entityPoolByAnchor,
		AnchorsByConvertibleToken: convertibleTokenAnchors,
		TokensByLpAddress:         filteredTokensByAnchor,
	}

	extraBytes, err := json.Marshal(currentExtra)
	if err != nil {
		logger.
			WithFields(logger.Fields{"dex_id": d.config.DexID, "err": err}).
			Error("marshal extra failed")

		return pool, err
	}

	pool.BlockNumber = blockNum
	pool.Timestamp = now
	pool.Tokens = make([]*entity.PoolToken, 0, len(tokenAddrs))
	pool.Reserves = make(entity.PoolReserves, 0, len(tokenAddrs))
	for _, addr := range tokenAddrs {
		pool.Tokens = append(pool.Tokens, &entity.PoolToken{
			Address:   addr,
			Swappable: true,
		})
		pool.Reserves = append(pool.Reserves, exposedReserveByToken[addr].String())
	}
	pool.Extra = string(extraBytes)

	return pool, nil
}

// computeReachableTokens performs a BFS from rootToken over the surviving convertible-token graph.
func computeReachableTokens(
	rootToken string,
	anchorsByToken map[string][]string,
	tokensByAnchor map[string][]string,
) map[string]struct{} {
	reachable := make(map[string]struct{})
	if len(anchorsByToken[rootToken]) == 0 {
		return reachable
	}
	queue := []string{rootToken}
	reachable[rootToken] = struct{}{}
	for len(queue) > 0 {
		curr := queue[0]
		queue = queue[1:]
		for _, anc := range anchorsByToken[curr] {
			for _, next := range tokensByAnchor[anc] {
				if _, seen := reachable[next]; seen {
					continue
				}
				if len(anchorsByToken[next]) == 0 {
					continue
				}
				reachable[next] = struct{}{}
				queue = append(queue, next)
			}
		}
	}
	return reachable
}

func (d *PoolTracker) getFee(ctx context.Context, pools []entity.Pool) ([]uint64, []bool, error) {
	fees := make([]uint32, len(pools))
	getFeeRequest := d.ethrpcClient.NewRequest().SetContext(ctx)
	for i, pool := range pools {
		getFeeRequest.AddCall(&ethrpc.Call{
			ABI:    converterABI,
			Target: pool.Address,
			Method: converterGetFee,
			Params: nil,
		}, []any{&fees[i]})
	}

	resp, err := getFeeRequest.TryBlockAndAggregate()
	if err != nil {
		return nil, nil, err
	}

	results := make([]uint64, len(fees))
	okFlags := make([]bool, len(fees))
	for i, fee := range fees {
		if i < len(resp.Result) && resp.Result[i] {
			results[i] = uint64(fee)
			okFlags[i] = true
		}
	}
	return results, okFlags, nil
}

func (d *PoolTracker) getReservesFromRPCNode(ctx context.Context, pools []entity.Pool) ([][]*uint256.Int, *big.Int, error) {
	reserves := make([][]*uint256.Int, len(pools))
	getReservesRequest := d.ethrpcClient.NewRequest().SetContext(ctx)

	type resCall struct {
		poolIdx int
		tokIdx  int
	}
	var calls []resCall
	for i, pool := range pools {
		reserves[i] = make([]*uint256.Int, len(pool.Tokens))
		for j, token := range pool.Tokens {
			calls = append(calls, resCall{poolIdx: i, tokIdx: j})
			getReservesRequest.AddCall(&ethrpc.Call{
				ABI:    converterABI,
				Target: pool.Address,
				Method: converterGetReserve,
				Params: []any{common.HexToAddress(token.Address)},
			}, []any{&reserves[i][j]})
		}
	}

	resp, err := getReservesRequest.TryBlockAndAggregate()
	if err != nil {
		return nil, nil, err
	}
	for idx, c := range calls {
		if idx >= len(resp.Result) || !resp.Result[idx] {
			reserves[c.poolIdx][c.tokIdx] = nil
		}
	}

	return reserves, resp.BlockNumber, nil
}
