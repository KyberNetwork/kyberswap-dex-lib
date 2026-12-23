package nativeob

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
	"math/big"
	"slices"
	"time"

	"github.com/KyberNetwork/ethrpc"
	"github.com/ethereum/go-ethereum"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/core/types"
	"github.com/goccy/go-json"
	"github.com/holiman/uint256"

	"github.com/KyberNetwork/logger"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	poolpkg "github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	pooltrack "github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool/tracker"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/big256"
)

type PoolTracker struct {
	config       *Config
	ethrpcClient *ethrpc.Client
}

var _ = pooltrack.RegisterFactoryCE(DexType, NewPoolTracker)

func NewPoolTracker(config *Config, ethrpcClient *ethrpc.Client) (*PoolTracker, error) {
	if err := config.validate(); err != nil {
		return nil, err
	}
	if config.StartBlock == 0 {
		return nil, errors.New("native-ob: startBlock is required")
	}
	return &PoolTracker{config: config, ethrpcClient: ethrpcClient}, nil
}

// GetNewPoolState reads every known order onchain at one block. The contract cannot enumerate orders, so their
// positions come from its logs, read from the deploy block on. Until they reach the head the book is withheld.
func (t *PoolTracker) GetNewPoolState(ctx context.Context, p entity.Pool,
	params poolpkg.GetNewPoolStateParams) (entity.Pool, error) {
	var staticExtra StaticExtra
	if err := json.Unmarshal([]byte(p.StaticExtra), &staticExtra); err != nil {
		return p, err
	}
	var prev Extra
	if p.Extra != "" {
		if err := json.Unmarshal([]byte(p.Extra), &prev); err != nil {
			return p, err
		}
	}

	var config *big.Int
	resp, err := t.ethrpcClient.NewRequest().SetContext(ctx).AddCall(&ethrpc.Call{
		ABI: oloABI, Target: staticExtra.Core, Method: "configOf", Params: []any{staticExtra.MarketID},
	}, []any{&config}).TryBlockAndAggregate()
	if err != nil {
		return p, err
	}
	head := resp.BlockNumber.Uint64()

	keys := knownKeys(prev)
	// the logs that triggered this refresh, which an RPC node behind the head may not serve yet
	if err = addKeys(keys, staticExtra, params.Logs); err != nil {
		return p, err
	}
	scanned, err := t.scanLogs(ctx, keys, staticExtra, prev.Synced, head)
	if err != nil {
		return p, err
	}

	orders, err := t.readOrders(ctx, staticExtra.Core, config, keys, resp.BlockNumber)
	if err != nil {
		return p, err
	}

	state := nextExtra(prev.Synced, head, scanned, keys, orders)
	state.Config = uint256.MustFromBig(config)
	extra, err := json.Marshal(state)
	if err != nil {
		return p, err
	}
	p.Extra = string(extra)
	p.Reserves = reserves(state.Orders)
	p.Timestamp = time.Now().Unix()
	p.BlockNumber = head
	return p, nil
}

// knownKeys maps every order the state names to the block it was found gone at, 0 while it is not.
func knownKeys(e Extra) map[orderKey]uint64 {
	keys := make(map[orderKey]uint64)
	for _, side := range e.Orders {
		for _, o := range side {
			keys[keyOf(o.Pos, o.Maker, o.Slot)] = 0
		}
	}
	for _, o := range e.Idle {
		keys[keyOf(o.Pos, o.Maker, o.Slot)] = o.Gone
	}
	return keys
}

func keyOf(pos uint32, maker *common.Address, slot uint16) orderKey {
	if maker == nil {
		return orderKey{pos: pos}
	}
	return orderKey{maker: *maker, slot: slot}
}

// addKeys adds the orders the market's logs may have rested. A reverted log counts too: reading its order is harmless.
func addKeys(keys map[orderKey]uint64, staticExtra StaticExtra, logs []types.Log) error {
	core := common.HexToAddress(staticExtra.Core)
	for _, log := range logs {
		if log.Address != core {
			continue
		}
		events, err := decodeLog(log)
		if err != nil {
			return fmt.Errorf("native-ob: log %d of block %d: %w", log.Index, log.BlockNumber, err)
		}
		for _, ev := range events {
			if ev.hasKey && ev.marketID == staticExtra.MarketID {
				if _, known := keys[ev.key]; !known {
					keys[ev.key] = 0
				}
			}
		}
	}
	return nil
}

// scanLogs adds the keys of the logs past synced, and returns the block it read up to: head once caught up.
func (t *PoolTracker) scanLogs(ctx context.Context, keys map[orderKey]uint64, staticExtra StaticExtra,
	synced, head uint64) (uint64, error) {
	logRange := cmp.Or(t.config.LogRange, defaultLogRange)
	from := max(synced+1, t.config.StartBlock)
	for i := 0; from <= head && i < logWindows; i++ {
		to := min(from+logRange-1, head)
		logs, err := t.ethrpcClient.GetETHClient().FilterLogs(ctx, ethereum.FilterQuery{
			FromBlock: new(big.Int).SetUint64(from),
			ToBlock:   new(big.Int).SetUint64(to),
			Addresses: []common.Address{common.HexToAddress(staticExtra.Core)},
			Topics:    [][]common.Hash{keyTopics},
		})
		if err != nil {
			if i > 0 { // keep the windows already read
				logger.Warnf("native-ob: getLogs [%d,%d]: %v", from, to, err)
				break
			}
			return 0, fmt.Errorf("native-ob: getLogs [%d,%d]: %w", from, to, err)
		}
		if err = addKeys(keys, staticExtra, logs); err != nil {
			return 0, err
		}
		from = to + 1
	}
	return from - 1, nil
}

// nextExtra splits the keys read at head into the quoted book and the idle ones, and moves the cursor. The cursor
// stays reorgDepth behind the head, and moves in steps so an unchanged market keeps an unchanged Extra.
func nextExtra(synced, head, scanned uint64, keys map[orderKey]uint64, orders [2][]Order) Extra {
	caughtUp := scanned >= head
	if next := min(scanned, head-min(head, reorgDepth)); !caughtUp || next >= synced+reorgDepth {
		synced = max(synced, next)
	}

	live := make(map[orderKey]bool)
	for _, side := range orders {
		for _, o := range side {
			live[keyOf(o.Pos, o.Maker, o.Slot)] = true
		}
	}
	e := Extra{Synced: synced}
	if caughtUp {
		e.Orders = orders
	}
	for _, key := range sortedKeys(keys) {
		gone := keys[key]
		if live[key] {
			if caughtUp {
				continue
			}
			gone = 0
		} else {
			gone = cmp.Or(gone, head)
			if gone <= synced { // no log read again can bring it back
				continue
			}
		}
		idle := IdleOrder{Pos: key.pos, Slot: key.slot, Gone: gone}
		if key.maker != (common.Address{}) {
			maker := key.maker
			idle.Maker = &maker
		}
		e.Idle = append(e.Idle, idle)
	}
	return e
}

// a stable order keeps equal ticks, and so the state, the same between refreshes
func sortedKeys(keys map[orderKey]uint64) []orderKey {
	return slices.SortedFunc(maps.Keys(keys), func(a, b orderKey) int {
		return cmp.Or(a.maker.Cmp(b.maker), cmp.Compare(a.slot, b.slot), cmp.Compare(a.pos, b.pos))
	})
}

// marketKey is the config word's top 48 bits: id << 16 | version.
func marketKey(c *uint256.Int) uint64 {
	var t uint256.Int
	return t.Rsh(c, 208).Uint64()
}

func (t *PoolTracker) readOrders(ctx context.Context, core string, config *big.Int, keys map[orderKey]uint64,
	block *big.Int) ([2][]Order, error) {
	var orders [2][]Order
	for chunk := range slices.Chunk(sortedKeys(keys), callBatch) {
		words := make([]*big.Int, len(chunk))
		batches := make([]struct{ Word, Set *big.Int }, len(chunk))
		req := t.ethrpcClient.NewRequest().SetContext(ctx).SetBlockNumber(block)
		for i, key := range chunk {
			if key.maker == (common.Address{}) {
				req.AddCall(&ethrpc.Call{ABI: oloABI, Target: core, Method: "orderWord",
					Params: []any{config, key.pos}}, []any{&words[i]})
			} else {
				req.AddCall(&ethrpc.Call{ABI: oloABI, Target: core, Method: "batchOf",
					Params: []any{config, key.maker, key.slot}}, []any{&batches[i]})
			}
		}
		if _, err := req.Aggregate(); err != nil {
			return orders, err
		}
		for i, key := range chunk {
			if key.maker == (common.Address{}) {
				addPoolOrder(&orders, key.pos, uint256.MustFromBig(words[i]))
			} else {
				addBatchOrders(&orders, key.maker, key.slot, uint256.MustFromBig(batches[i].Word))
			}
		}
	}

	slices.SortStableFunc(orders[0], func(a, b Order) int { return cmp.Compare(b.Tick, a.Tick) })
	slices.SortStableFunc(orders[1], func(a, b Order) int { return cmp.Compare(a.Tick, b.Tick) })
	return orders, nil
}

// addPoolOrder decodes a pool word: tick 0-25 | q 26-32 | open units 33-62 | filled 63-92 | bid 93.
func addPoolOrder(orders *[2][]Order, pos uint32, word *uint256.Int) {
	var t uint256.Int
	units := uint32(t.Rsh(word, 33).Uint64() & 0x3fffffff)
	if units == 0 {
		return
	}
	side := 1
	if t.Rsh(word, 93).Uint64()&1 == 1 {
		side = 0
	}
	orders[side] = append(orders[side], Order{
		Pos:   pos,
		Tick:  uint32(word.Uint64() & 0x3ffffff),
		Q:     uint8(word.Uint64() >> 26 & 0x7f),
		Units: units,
	})
}

// addBatchOrders decodes a batch word: four 61-bit sub-orders from bit 2 (tick 0-25 | q 26-30 | open 31-60),
// and their bid flags at bits 246-249.
func addBatchOrders(orders *[2][]Order, maker common.Address, slot uint16, word *uint256.Int) {
	var t uint256.Int
	for i := range 4 {
		sub := t.Rsh(word, uint(2+61*i)).Uint64() & (1<<61 - 1)
		units := uint32(sub >> 31)
		if units == 0 {
			continue
		}
		side := 1
		if t.Rsh(word, uint(246+i)).Uint64()&1 == 1 {
			side = 0
		}
		orders[side] = append(orders[side], Order{
			Maker: &maker,
			Slot:  slot,
			Sub:   uint8(i),
			Tick:  uint32(sub & 0x3ffffff),
			Q:     uint8(sub >> 26 & 0x1f),
			Units: units,
		})
	}
}

// reserves are what each side can pay out: the asks' base, and the bids' quote.
func reserves(orders [2][]Order) entity.PoolReserves {
	var base, quote, amount, t uint256.Int
	for _, o := range orders[1] {
		base.Add(&base, amount.Mul(amount.SetUint64(uint64(o.Units)), big256.TenPow(o.Q)))
	}
	for _, o := range orders[0] {
		amount.Mul(amount.SetUint64(uint64(o.Units)), big256.TenPow(o.Q))
		amount.Mul(&amount, t.SetUint64(uint64(mantissaBase+o.Tick%perDecade)))
		if decade := o.Tick / perDecade; decade >= expOffset {
			amount.Mul(&amount, big256.TenPow(decade-expOffset))
		} else {
			amount.Div(&amount, big256.TenPow(expOffset-decade))
		}
		quote.Add(&quote, &amount)
	}
	return entity.PoolReserves{base.String(), quote.String()}
}
