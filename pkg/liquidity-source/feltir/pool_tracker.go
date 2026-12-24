package feltir

import (
	"context"
	"math/big"
	"time"

	"github.com/KyberNetwork/ethrpc"
	"github.com/KyberNetwork/logger"
	"github.com/ethereum/go-ethereum/common"
	"github.com/goccy/go-json"
	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	pooltrack "github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool/tracker"
	utilabi "github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/abi"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/big256"
)

type PoolTracker struct {
	cfg          *Config
	ethrpcClient *ethrpc.Client
}

var _ = pooltrack.RegisterFactoryCE0(DexType, NewPoolTracker)

func NewPoolTracker(cfg *Config, ethrpcClient *ethrpc.Client) *PoolTracker {
	return &PoolTracker{cfg: cfg, ethrpcClient: ethrpcClient}
}

func (t *PoolTracker) GetNewPoolState(
	ctx context.Context,
	p entity.Pool,
	_ pool.GetNewPoolStateParams,
) (entity.Pool, error) {
	log := logger.WithFields(logger.Fields{"dexId": t.cfg.DexID, "pool": p.Address})

	reserves, blockNumber, err := t.fetchReserves(ctx, p)
	if err != nil {
		log.Errorf("feltir: fetchReserves failed: %v", err)
		return p, err
	}

	samples, err := t.fetchQuotes(ctx, p, reserves, blockNumber)
	if err != nil {
		log.Errorf("feltir: fetchQuotes failed: %v", err)
		return p, err
	}

	samples = filterSamples(samples, reserves)

	extraBytes, err := json.Marshal(Extra{Samples: samples})
	if err != nil {
		return p, err
	}

	p.Extra = string(extraBytes)
	p.Reserves = entity.PoolReserves{reserves[0].Dec(), reserves[1].Dec()}
	p.Timestamp = time.Now().Unix()
	p.BlockNumber = blockNumber.Uint64()

	return p, nil
}

func (t *PoolTracker) fetchReserves(ctx context.Context, p entity.Pool) ([2]*uint256.Int, *big.Int, error) {
	req := t.ethrpcClient.NewRequest().SetContext(ctx)

	var reserves [2]*uint256.Int
	vaultAddr := common.HexToAddress(t.cfg.MakerAddress)
	for i, tok := range p.Tokens {
		reserves[i] = new(uint256.Int)
		req.AddCall(&ethrpc.Call{
			ABI:    utilabi.Erc20ABI,
			Target: tok.Address,
			Method: utilabi.Erc20BalanceOfMethod,
			Params: []any{vaultAddr},
		}, []any{&reserves[i]})
	}

	res, err := req.TryBlockAndAggregate()
	if err != nil {
		return [2]*uint256.Int{}, nil, err
	}

	return reserves, res.BlockNumber, nil
}

func (t *PoolTracker) fetchQuotes(ctx context.Context, p entity.Pool, reserves [2]*uint256.Int, blockNumber *big.Int) ([2][][2]*uint256.Int, error) {
	req := t.ethrpcClient.NewRequest().SetContext(ctx).SetBlockNumber(blockNumber)

	var samples [2][][2]*uint256.Int

	for i := range p.Tokens {
		tokenIn := common.HexToAddress(p.Tokens[i].Address)
		tokenOut := common.HexToAddress(p.Tokens[1-i].Address)

		points := make([]*uint256.Int, 0, sampleSize+len(reserveSampleBps))

		dec := int(p.Tokens[i].Decimals)
		start := max(0, dec-sampleSize/2)
		for idx, k := 0, start; idx < sampleSize; idx, k = idx+1, k+1 {
			points = append(points, big256.TenPow(k))
		}

		if reserves[i] != nil && !reserves[i].IsZero() {
			for _, bps := range reserveSampleBps {
				pt := new(uint256.Int)
				big256.MulDivDown(pt, reserves[i], uint256.NewInt(uint64(bps)), big256.UBasisPoint)
				if !pt.IsZero() {
					points = append(points, pt)
				}
			}
		}

		sortAndDedup(&points)

		samples[i] = make([][2]*uint256.Int, len(points))
		for j, pt := range points {
			samples[i][j] = [2]*uint256.Int{pt.Clone(), new(uint256.Int)}
			req.AddCall(&ethrpc.Call{
				ABI:    feltirABI,
				Target: t.cfg.FeltirAddress,
				Method: "getAmountOut",
				Params: []any{tokenIn, tokenOut, samples[i][j][0]},
			}, []any{&samples[i][j][1]})
		}
	}

	if _, err := req.TryBlockAndAggregate(); err != nil {
		return [2][][2]*uint256.Int{}, err
	}

	return samples, nil
}

func sortAndDedup(points *[]*uint256.Int) {
	s := *points
	if len(s) <= 1 {
		return
	}

	for i := 1; i < len(s); i++ {
		for j := i; j > 0 && s[j].Lt(s[j-1]); j-- {
			s[j], s[j-1] = s[j-1], s[j]
		}
	}

	result := s[:1]
	for _, v := range s[1:] {
		if !v.Eq(result[len(result)-1]) {
			result = append(result, v)
		}
	}

	*points = result
}

func filterSamples(samples [2][][2]*uint256.Int, reserves [2]*uint256.Int) [2][][2]*uint256.Int {
	for dir := range samples {
		outReserve := reserves[1-dir]
		var plateau *uint256.Int
		if outReserve != nil && !outReserve.IsZero() {
			plateau = new(uint256.Int).SubUint64(outReserve, 1) // no wrap: outReserve > 0
		}

		valid := samples[dir][:0]
		plateauSeen := false
		for _, s := range samples[dir] {
			if s[0] == nil || s[1] == nil || s[1].IsZero() {
				continue
			}

			if plateau != nil && !s[1].Lt(plateau) {
				if plateauSeen {
					continue
				}
				plateauSeen = true
			}
			valid = append(valid, s)
		}
		samples[dir] = valid
	}
	return samples
}
