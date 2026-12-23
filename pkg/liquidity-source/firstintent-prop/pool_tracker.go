package firstintentprop

import (
	"context"
	"math/big"
	"slices"
	"time"

	"github.com/KyberNetwork/ethrpc"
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

// snapshot is what one multicall reads of a pair.
type snapshot struct {
	price     rpcPriceResult
	taken     rpcTaken
	caller    rpcCaller
	room      [2]*big.Int
	inventory [2]*big.Int
	// feature is the zero value for a pair that names no router registry.
	feature rpcFeature
}

var _ = pooltrack.RegisterFactoryCE(DexType, NewPoolTracker)

func NewPoolTracker(cfg *Config, ethrpcClient *ethrpc.Client) (*PoolTracker, error) {
	if err := cfg.validate(); err != nil {
		return nil, err
	}
	return &PoolTracker{config: cfg, ethrpcClient: ethrpcClient}, nil
}

// GetNewPoolState reads the pair's price, what it has taken, whether it admits the executor and what
// it may pay, in one multicall at one block.
func (t *PoolTracker) GetNewPoolState(
	ctx context.Context,
	p entity.Pool,
	_ pool.GetNewPoolStateParams,
) (entity.Pool, error) {
	if len(p.Tokens) != 2 || p.Tokens[0] == nil || p.Tokens[1] == nil {
		return entity.Pool{}, ErrInvalidPool
	}
	var static StaticExtra
	if err := json.Unmarshal([]byte(p.StaticExtra), &static); err != nil {
		return entity.Pool{}, err
	}
	if static.LotSize == nil || static.Vault == "" {
		return entity.Pool{}, ErrInvalidPool
	}

	var s snapshot
	pair, executor := common.HexToAddress(p.Address), common.HexToAddress(t.config.KyberExecutor)
	req := t.ethrpcClient.NewRequest().SetContext(ctx).
		AddCall(&ethrpc.Call{ABI: priceSourceABI, Target: t.config.PriceSource, Method: "priceOf",
			Params: []any{pair}}, []any{&s.price}).
		AddCall(&ethrpc.Call{ABI: pairABI, Target: p.Address, Method: "taken"}, []any{&s.taken}).
		AddCall(&ethrpc.Call{ABI: pairABI, Target: p.Address, Method: "callerOf", Params: []any{executor}},
			[]any{&s.caller})
	for i, token := range p.Tokens {
		address := common.HexToAddress(token.Address)
		req.AddCall(&ethrpc.Call{ABI: vaultABI, Target: static.Vault, Method: "payoutRoom",
			Params: []any{pair, address}}, []any{&s.room[i]}).
			AddCall(&ethrpc.Call{ABI: vaultABI, Target: static.Vault, Method: "reserveOf",
				Params: []any{address}}, []any{&s.inventory[i]})
	}
	required := len(req.Calls)
	if static.RouterRegistry != "" {
		req.AddCall(&ethrpc.Call{ABI: routerRegistryABI, Target: static.RouterRegistry, Method: "getFeature",
			Params: []any{static.RouterFeature.ToBig()}}, []any{&s.feature})
	}
	// On an Arbitrum chain the multicall answers the parent chain's block number, so ArbSys is asked
	// for the chain's own beside the state, in the same block.
	var own *big.Int
	arbitrum := arbitrumChains[t.config.ChainID]
	if arbitrum {
		req.AddCall(&ethrpc.Call{ABI: arbSysABI, Target: arbSys, Method: "arbBlockNumber"}, []any{&own})
	}
	resp, err := req.TryBlockAndAggregate()
	if err != nil {
		return entity.Pool{}, err
	}
	if resp.BlockNumber == nil || len(resp.Result) != len(req.Calls) ||
		slices.Contains(resp.Result[:required], false) {
		return entity.Pool{}, ErrInvalidState
	}
	block := resp.BlockNumber
	if arbitrum {
		if !resp.Result[len(resp.Result)-1] || own == nil {
			return entity.Pool{}, ErrInvalidState
		}
		block = own
	}

	// The pair admits nobody while the registry it names is paused or cannot be read.
	callable := s.caller.Allowed
	if static.RouterRegistry != "" {
		callable = resp.Result[required] && !s.feature.Paused &&
			(callable || executor == s.feature.Current || executor == s.feature.Next)
	}
	extra, err := newExtra(&s, static.LotSize, callable)
	if err != nil {
		return entity.Pool{}, err
	}
	extraBytes, err := json.Marshal(extra)
	if err != nil {
		return entity.Pool{}, err
	}
	reserves := extra.reserves()
	p.Extra = string(extraBytes)
	p.Reserves = entity.PoolReserves{reserves[0].Dec(), reserves[1].Dec()}
	p.BlockNumber = block.Uint64()
	p.Timestamp = time.Now().Unix()
	return p, nil
}

func newExtra(s *snapshot, lotSize *uint256.Int, callable bool) (*Extra, error) {
	price := &s.price.Price
	extra := &Extra{
		WrittenAt: price.WrittenAt.Int64(),
		TTL:       int64(price.Ttl),
		Widen:     uint64(price.Widen),
		Markup:    uint64(s.caller.Markup),
		Live:      price.Live,
		Callable:  callable,
	}
	overflow := extra.Mid.SetFromBig(price.Mid)
	for i := range s.room {
		overflow = extra.Room[i].SetFromBig(s.room[i]) || overflow
		overflow = extra.Inventory[i].SetFromBig(s.inventory[i]) || overflow
	}
	if overflow {
		return nil, ErrInvalidState
	}
	for in, side := range [2]struct {
		levels      [maxLevels]rpcLevel
		taken, seen *big.Int
	}{
		{price.Bids, s.taken.Bid, price.SeenBid},
		{price.Asks, s.taken.Ask, price.SeenAsk},
	} {
		// The levels are what the writer offered beyond the fills it had seen. A writer that saw more
		// than the pair took offers nothing.
		unseen, underflow := new(uint256.Int).SubOverflow(uint256.MustFromBig(side.taken), uint256.MustFromBig(side.seen))
		if underflow {
			continue
		}
		for i, level := range side.levels {
			extra.Levels[in][i].Offset = uint64(level.Offset)
			extra.Levels[in][i].Size.Mul(uint256.MustFromBig(level.Lots), lotSize)
		}
		extra.take(in, unseen)
	}
	return extra, nil
}

// reserves is the inventory of each token the pair pays out now. It is zero for a token the pair has
// no level for, or when a swap would revert, so that route finding skips the pair.
func (e *Extra) reserves() (reserves [2]uint256.Int) {
	if !e.Live || !e.Callable {
		return reserves
	}
	for in := range e.Levels {
		for i := range e.Levels[in] {
			if !e.Levels[in][i].Size.IsZero() {
				reserves[1-in] = e.Inventory[1-in]
				break
			}
		}
	}
	return reserves
}
