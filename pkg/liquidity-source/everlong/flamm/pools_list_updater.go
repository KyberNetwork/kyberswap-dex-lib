package everlongflamm

import (
	"context"
	"math/big"
	"slices"
	"time"

	"github.com/KyberNetwork/ethrpc"
	"github.com/KyberNetwork/logger"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/goccy/go-json"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	poollist "github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool/list"
)

// callsPerAggregate bounds one multicall of the lister; each discovered pool reads tokenCount, hooks and lane.
const (
	callsPerAggregate = 200
	poolsPerAggregate = callsPerAggregate / 3
)

// PoolsListUpdater lists one entity.Pool per automated-hook pool of every configured Factory, read on chain: the
// Factory's `pools()`, each pool's `tokenCount()`, `hooks()` and `lane()`, and — for pools whose swap hook is a
// configured automated hook family (not a front, cheap lane off) — each pool's tokens in its own order (token 0 the
// pool asset). A pool whose swap hook is anything else (a front included), or whose hook/lane/code check fails, is not
// listed.
type PoolsListUpdater struct {
	cfg          *Config
	ethrpcClient *ethrpc.Client
}

// discoveredPool is what one batched lister read learns of a Factory pool.
type discoveredPool struct {
	addr       common.Address
	count      int
	hook       common.Address
	hookOK     bool
	laneConfig *big.Int
	laneOK     bool
}

var _ = poollist.RegisterFactoryCE(DexType, NewPoolsListUpdater)

func NewPoolsListUpdater(cfg *Config, ethrpcClient *ethrpc.Client) *PoolsListUpdater {
	return &PoolsListUpdater{cfg: cfg, ethrpcClient: ethrpcClient}
}

func (u *PoolsListUpdater) GetNewPools(ctx context.Context, metadataBytes []byte) ([]entity.Pool, []byte, error) {
	var md Metadata
	if len(metadataBytes) != 0 && json.Unmarshal(metadataBytes, &md) != nil {
		logger.WithFields(logger.Fields{"dexId": u.cfg.DexID}).Warn("unreadable lister cursor: listing afresh")
	}
	if md.Pools == nil {
		md.Pools = map[string]int{}
	}

	var out []entity.Pool
	for _, f := range u.cfg.Factories {
		factory := common.HexToAddress(f)
		factoryHex := hexutil.Encode(factory[:])
		all, err := u.pools(ctx, factory)
		if err != nil { // the other Factories still list; this one again on the next run
			logger.WithFields(logger.Fields{"dexId": u.cfg.DexID, "factory": f, "error": err}).
				Warn("a Factory whose pools did not read")
			continue
		}
		hookCache := map[common.Address]bool{}
		for _, d := range all {
			addr, n := hexutil.Encode(d.addr[:]), d.count
			if n <= md.Pools[addr] && (n != 0 || md.Pools[addr] != 0) { // n 0: a first-build pool is tried again
				continue
			}
			if n == 0 && !d.hookOK && !d.laneOK { // no tokenCount/hooks/lane: a first-build pool, if it reads as one
				if tokens, err := u.legacyTokens(ctx, addr); err == nil {
					p, err := newEntity(u.cfg, factoryHex, addr, tokens)
					if err != nil {
						return nil, metadataBytes, err
					}
					p.StaticExtra = legacyStaticExtra(p.StaticExtra)
					out = append(out, p)
					md.Pools[addr] = 2
					continue
				}
			}
			if n < 2 || n > maxTokens {
				logger.WithFields(logger.Fields{"dexId": u.cfg.DexID, "pool": addr, "tokens": n}).
					Warn("skipping a pool whose token count this source does not route")
				continue
			}
			if !d.hookOK || !d.laneOK {
				logger.WithFields(logger.Fields{"dexId": u.cfg.DexID, "pool": addr,
					"hookOk": d.hookOK, "laneOk": d.laneOK}).
					Warn("skipping a pool whose hook or lane did not read, until the next run")
				continue
			}
			if d.hook == (common.Address{}) || laneVersion(d.laneConfig) != 0 {
				continue
			}
			ok, err := u.automatedHook(ctx, factoryHex, d.hook, hookCache)
			if err != nil {
				logger.WithFields(logger.Fields{"dexId": u.cfg.DexID, "pool": addr,
					"hook": hexutil.Encode(d.hook[:]), "error": err}).
					Warn("skipping a pool whose swap hook did not verify, until the next run")
				continue
			}
			if !ok {
				continue
			}
			tokens, err := u.tokens(ctx, addr, n)
			if err != nil {
				logger.WithFields(logger.Fields{"dexId": u.cfg.DexID, "pool": addr, "error": err}).
					Warn("skipping a pool whose tokens did not read, until the next run")
				continue
			}
			p, err := newEntity(u.cfg, factoryHex, addr, tokens)
			if err != nil {
				return nil, metadataBytes, err
			}
			out = append(out, p)
			md.Pools[addr] = n
		}
	}
	b, err := json.Marshal(md)
	if err != nil {
		return nil, metadataBytes, err
	}
	return out, b, nil
}

// pools reads the Factory's pools and each one's token count, swap hook and cheap-lane state in batched multicalls.
func (u *PoolsListUpdater) pools(ctx context.Context, factory common.Address) ([]discoveredPool, error) {
	var addrs []common.Address
	if _, err := u.ethrpcClient.NewRequest().SetContext(ctx).AddCall(&ethrpc.Call{
		ABI: factoryABI, Target: hexutil.Encode(factory[:]), Method: "pools",
	}, []any{&addrs}).Call(); err != nil {
		return nil, err
	}
	out := make([]discoveredPool, len(addrs))
	for lo := 0; lo < len(addrs); lo += poolsPerAggregate {
		chunk := addrs[lo:min(lo+poolsPerAggregate, len(addrs))]
		ns := make([]*big.Int, len(chunk))
		hooks := make([]hooksResult, len(chunk))
		lanes := make([]laneResult, len(chunk))
		req := u.ethrpcClient.NewRequest().SetContext(ctx)
		for k, a := range chunk {
			target := hexutil.Encode(a[:])
			req.AddCall(&ethrpc.Call{ABI: poolABI, Target: target, Method: "tokenCount"}, []any{&ns[k]}).
				AddCall(&ethrpc.Call{ABI: poolABI, Target: target, Method: "hooks"}, []any{&hooks[k]}).
				AddCall(&ethrpc.Call{ABI: poolABI, Target: target, Method: "lane"}, []any{&lanes[k]})
		}
		res, err := req.TryAggregate()
		if err != nil {
			return nil, err
		}
		if len(res.Result) != 3*len(chunk) {
			return nil, ErrRead
		}
		for k, a := range chunk {
			d := discoveredPool{addr: a}
			if res.Result[3*k] && ns[k] != nil && ns[k].IsInt64() {
				d.count = int(ns[k].Int64())
			}
			if res.Result[3*k+1] {
				d.hook, d.hookOK = hooks[k].Set.Hook, true
			}
			if res.Result[3*k+2] && lanes[k].LaneConfig != nil {
				d.laneConfig, d.laneOK = lanes[k].LaneConfig, true
			}
			out[lo+k] = d
		}
	}
	return out, nil
}

// automatedHook reports whether hook runs a supported automated hook family (by code hash, matching PoolTracker) and is
// not listed as a front by factory. Verified results are cached per factory for the duration of one GetNewPools poll;
// RPC errors fail closed without caching so a transient read failure retries on the next poll.
func (u *PoolsListUpdater) automatedHook(ctx context.Context, factory string, hook common.Address,
	seen map[common.Address]bool) (bool, error) {
	if ok, cached := seen[hook]; cached {
		return ok, nil
	}
	code, err := u.ethrpcClient.GetETHClient().CodeAt(ctx, hook, nil)
	if err != nil {
		return false, err
	}
	if !isAutomatedHookFamily(u.cfg.families(), code) {
		seen[hook] = false
		return false, nil
	}
	var listed bool
	if _, err := u.ethrpcClient.NewRequest().SetContext(ctx).AddCall(&ethrpc.Call{
		ABI: factoryABI, Target: factory, Method: "isListedFront", Params: []any{hook},
	}, []any{&listed}).Call(); err != nil {
		return false, err
	}
	ok := !listed
	seen[hook] = ok
	return ok, nil
}

// tokens reads the pool's token list in its own order.
func (u *PoolsListUpdater) tokens(ctx context.Context, pool string, n int) ([]*entity.PoolToken, error) {
	cfgs := make([]tokenConfigResult, n)
	req := u.ethrpcClient.NewRequest().SetContext(ctx)
	for t := range n {
		req.AddCall(&ethrpc.Call{ABI: poolABI, Target: pool, Method: "tokenConfig", Params: []any{uint8(t)}},
			[]any{&cfgs[t]})
	}
	if _, err := req.Aggregate(); err != nil {
		return nil, err
	}
	tokens := make([]*entity.PoolToken, n)
	for t, c := range cfgs {
		if c.Config.Token == (common.Address{}) || slices.ContainsFunc(tokens[:t], func(p *entity.PoolToken) bool {
			return p.Address == hexutil.Encode(c.Config.Token[:])
		}) {
			return nil, ErrInvalidToken
		}
		tokens[t] = &entity.PoolToken{Address: hexutil.Encode(c.Config.Token[:]), Swappable: true}
	}
	return tokens, nil
}

func newEntity(cfg *Config, factory, pool string, tokens []*entity.PoolToken) (entity.Pool, error) {
	se, err := json.Marshal(StaticExtra{Factory: factory})
	if err != nil {
		return entity.Pool{}, err
	}
	reserves := make(entity.PoolReserves, len(tokens))
	for k := range reserves {
		reserves[k] = "0"
	}
	return entity.Pool{
		Address:     pool,
		Exchange:    cfg.DexID,
		Type:        DexType,
		Timestamp:   time.Now().Unix(),
		Reserves:    reserves,
		Tokens:      tokens,
		StaticExtra: string(se),
	}, nil
}
