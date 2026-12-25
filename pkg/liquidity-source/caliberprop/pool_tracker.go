package caliberprop

import (
	"context"
	"math/big"
	"time"

	"github.com/KyberNetwork/ethrpc"
	"github.com/ethereum/go-ethereum/common"
	"github.com/goccy/go-json"
	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/ladder"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	pooltrack "github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool/tracker"
)

type PoolTracker struct {
	config       *Config
	ethrpcClient *ethrpc.Client
}

var _ = pooltrack.RegisterFactoryCE(DexType, NewPoolTracker)

func NewPoolTracker(cfg *Config, client *ethrpc.Client) (*PoolTracker, error) {
	return &PoolTracker{config: cfg, ethrpcClient: client}, nil
}

func (t *PoolTracker) GetNewPoolState(
	ctx context.Context,
	p entity.Pool,
	_ pool.GetNewPoolStateParams,
) (entity.Pool, error) {
	var staticExtra StaticExtra
	if err := json.Unmarshal([]byte(p.StaticExtra), &staticExtra); err != nil {
		return p, err
	}
	token0, token1 := common.HexToAddress(p.Tokens[0].Address), common.HexToAddress(p.Tokens[1].Address)

	var balances struct {
		ReserveX, ReserveY *uint256.Int
	}
	address, pairID := staticExtra.Address, common.HexToHash(p.Address)
	for i, xor := range common.HexToAddress(address) {
		pairID[i] ^= xor
	}
	resp, err := t.ethrpcClient.NewRequest().SetContext(ctx).AddCall(&ethrpc.Call{
		ABI:    caliberABI,
		Target: address,
		Method: methodGetPoolBalances,
		Params: []any{pairID},
	}, []any{&balances}).Aggregate()
	if err != nil {
		return p, err
	}
	blockNumber := resp.BlockNumber

	if balances.ReserveX == nil || balances.ReserveY == nil {
		return p, ErrNoBalances
	}
	// An unscalable grid is empty, so that direction quotes nothing.
	points0, _ := ladder.SamplePointsU256(p, 0, balances.ReserveX, balances.ReserveY)
	points1, _ := ladder.SamplePointsU256(p, 1, balances.ReserveY, balances.ReserveX)
	ladders, err := t.probeQuotes(ctx, address, pairID, token0, token1, points0, points1, blockNumber)
	if err != nil {
		return p, err
	}
	extra := ladder.Extra{Ladders: ladders}
	return t.persist(p, extra, balances.ReserveX, balances.ReserveY, blockNumber), nil
}

func (t *PoolTracker) probeQuotes(
	ctx context.Context,
	contract string,
	pairID common.Hash,
	token0, token1 common.Address,
	grid0, grid1 []*uint256.Int,
	blockNumber *big.Int,
) ([2][]ladder.Point, error) {
	requests := make([]quoteCallArg, 0, len(grid0)+len(grid1))
	for _, amt := range grid0 {
		requests = append(requests, quoteCallArg{PairId: pairID, TokenIn: token0, TokenOut: token1, AmountIn: amt})
	}
	for _, amt := range grid1 {
		requests = append(requests, quoteCallArg{PairId: pairID, TokenIn: token1, TokenOut: token0, AmountIn: amt})
	}
	if len(requests) == 0 {
		return [2][]ladder.Point{}, nil
	}

	var results []quoteCallResult
	if _, err := t.ethrpcClient.NewRequest().SetContext(ctx).SetBlockNumber(blockNumber).AddCall(&ethrpc.Call{
		ABI:    caliberABI,
		Target: contract,
		Method: methodBatchQuote,
		Params: []any{requests},
	}, []any{&results}).TryAggregate(); err != nil {
		return [2][]ladder.Point{}, err
	}

	if len(results) != len(requests) { // batchQuote itself reverted
		return [2][]ladder.Point{}, ErrNoQuotes
	}
	ladder0, ladder1 := collectLadder(grid0, results), collectLadder(grid1, results[len(grid0):])
	return [2][]ladder.Point{ladder0, ladder1}, nil
}

func collectLadder(grid []*uint256.Int, results []quoteCallResult) []ladder.Point {
	outputs := make([]*uint256.Int, len(results))
	for i, res := range results {
		if res.Success {
			outputs[i] = res.AmountOut
		}
	}
	return ladder.CollectLadderU256(grid, outputs)
}

func (t *PoolTracker) persist(p entity.Pool, extra ladder.Extra, r0, r1 *uint256.Int, blockNumber *big.Int) entity.Pool {
	extraBytes, _ := json.Marshal(extra)
	p.Extra = string(extraBytes)
	p.Reserves = ladder.ZeroUnquotedReserves(entity.PoolReserves{r0.Dec(), r1.Dec()}, extra.Ladders)
	if blockNumber != nil {
		p.BlockNumber = blockNumber.Uint64()
	}
	p.Timestamp = time.Now().Unix()
	return p
}
