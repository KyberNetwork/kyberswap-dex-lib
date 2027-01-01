package dollarstore

import (
	"context"
	"math/big"
	"time"

	"github.com/KyberNetwork/ethrpc"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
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

var _ = pooltrack.RegisterFactoryCE(DexType, NewPoolTracker)

func NewPoolTracker(config *Config, ethrpcClient *ethrpc.Client) (*PoolTracker, error) {
	return &PoolTracker{config: config, ethrpcClient: ethrpcClient}, nil
}

func (t *PoolTracker) GetNewPoolState(
	ctx context.Context, p entity.Pool, _ pool.GetNewPoolStateParams,
) (entity.Pool, error) {
	state, err := fetchState(ctx, t.ethrpcClient, p.Address)
	if err != nil {
		return p, err
	}
	if err := state.apply(&p); err != nil {
		return p, err
	}
	p.Timestamp = time.Now().Unix()
	return p, nil
}

type state struct {
	tokens      []*entity.PoolToken
	reserves    entity.PoolReserves
	extra       Extra
	blockNumber uint64
}

func (s *state) apply(p *entity.Pool) error {
	extraBytes, err := json.Marshal(s.extra)
	if err != nil {
		return err
	}
	p.Tokens, p.Reserves, p.Extra, p.BlockNumber = s.tokens, s.reserves, string(extraBytes), s.blockNumber
	return nil
}

// fetchState reads the listed assets, their balances and every direction's limit at one block.
func fetchState(ctx context.Context, client *ethrpc.Client, address string) (*state, error) {
	call := func(method string, params ...any) *ethrpc.Call {
		return &ethrpc.Call{ABI: dollarStoreABI, Target: address, Method: method, Params: params}
	}

	var poolCount *big.Int
	resp, err := client.NewRequest().SetContext(ctx).
		AddCall(call(methodPoolCount), []any{&poolCount}).Aggregate()
	if err != nil {
		return nil, err
	}
	block := resp.BlockNumber
	newRequest := func() *ethrpc.Request {
		return client.NewRequest().SetContext(ctx).SetBlockNumber(block)
	}

	poolAssets := make([][]common.Address, poolCount.Uint64())
	req := newRequest()
	for i := range poolAssets {
		req.AddCall(call(methodGetPoolAssets, uint16(i)), []any{&poolAssets[i]})
	}
	if _, err = req.Aggregate(); err != nil {
		return nil, err
	}

	type asset struct {
		address common.Address
		listed  bool
		spoke   uint16
		poolID  uint16
		scale   uint64
		reserve *big.Int
	}
	var assets []*asset
	req = newRequest()
	for i, addresses := range poolAssets {
		for _, a := range addresses {
			x := &asset{address: a, spoke: uint16(i)}
			assets = append(assets, x)
			req.AddCall(call(methodIsAssetListed, a), []any{&x.listed})
			req.AddCall(call(methodAssetPoolID, a), []any{&x.poolID})
			req.AddCall(call(methodAssetScalingFactor, a), []any{&x.scale})
			req.AddCall(call(methodGetReserve, x.spoke, a), []any{&x.reserve})
		}
	}
	if _, err = req.Aggregate(); err != nil {
		return nil, err
	}

	// a removed spoke keeps its asset array, and the asset may be listed again elsewhere
	n := 0
	for _, a := range assets {
		if a.listed && a.poolID == a.spoke {
			assets[n] = a
			n++
		}
	}
	if assets = assets[:n]; n < 2 {
		return nil, ErrInvalidState
	}

	quotes, depths := make([][]*big.Int, n), make([][]*big.Int, n)
	req = newRequest()
	for i := range assets {
		quotes[i], depths[i] = make([]*big.Int, n), make([]*big.Int, n)
		for j := range assets {
			if i != j {
				req.AddCall(call(methodGetSwapQuote, assets[i].address, assets[j].address, maxQuoteAmount),
					[]any{&quotes[i][j]})
				req.AddCall(call(methodGetQueueDepth, assets[i].address, assets[j].address), []any{&depths[i][j]})
			}
		}
	}
	if _, err = req.Aggregate(); err != nil {
		return nil, err
	}

	s := &state{
		tokens:   make([]*entity.PoolToken, n),
		reserves: make(entity.PoolReserves, n),
		extra: Extra{
			Scales: make([]uint64, n),
			Spokes: make([]uint16, n),
			Limits: make([][]uint256.Int, n),
			Queues: make([][]uint256.Int, n),
		},
	}
	if block != nil {
		s.blockNumber = block.Uint64()
	}
	for i, a := range assets {
		s.tokens[i] = &entity.PoolToken{Address: hexutil.Encode(a.address[:]), Swappable: true}
		var reserve, scale uint256.Int
		reserve.SetFromBig(a.reserve)
		s.reserves[i] = reserve.Mul(&reserve, scale.SetUint64(a.scale)).Dec()
		s.extra.Scales[i], s.extra.Spokes[i] = a.scale, a.spoke
		s.extra.Limits[i], s.extra.Queues[i] = make([]uint256.Int, n), make([]uint256.Int, n)
		for j, q := range quotes[i] {
			if q != nil {
				s.extra.Queues[i][j].SetFromBig(depths[i][j])
				limit := &s.extra.Limits[i][j]
				limit.SetFromBig(q)
				limit.Div(limit, scale.SetUint64(assets[j].scale)) // quotes are in the output token
			}
		}
	}
	return s, nil
}
