package nativeob

import (
	"cmp"
	"context"
	"fmt"
	"math/big"
	"slices"
	"strconv"
	"time"

	"github.com/KyberNetwork/ethrpc"
	"github.com/ethereum/go-ethereum/common"
	"github.com/go-resty/resty/v2"
	"github.com/goccy/go-json"
	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	poolpkg "github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	pooltrack "github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool/tracker"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/big256"
)

type PoolTracker struct {
	config       *Config
	ethrpcClient *ethrpc.Client
	client       *resty.Client
}

var _ = pooltrack.RegisterFactoryCE(DexType, NewPoolTracker)

func NewPoolTracker(config *Config, ethrpcClient *ethrpc.Client) (*PoolTracker, error) {
	if err := config.validate(); err != nil {
		return nil, err
	}
	if config.HTTPConfig.BaseURL == "" {
		return nil, fmt.Errorf("native-ob: http base_url is required")
	}
	return &PoolTracker{
		config:       config,
		ethrpcClient: ethrpcClient,
		client: resty.New().SetBaseURL(config.HTTPConfig.BaseURL).
			SetTimeout(cmp.Or(config.HTTPConfig.Timeout.Duration, 5*time.Second)),
	}, nil
}

// orderKey is a pool position, or a batch slot when maker is set.
type orderKey struct {
	pos   uint32
	maker common.Address
	slot  uint16
}

type depthOrder struct {
	Kind  string         `json:"kind"`
	Pos   uint32         `json:"pos"`
	Slot  uint16         `json:"slot"`
	Maker common.Address `json:"maker"`
}

type depthResponse struct {
	// each level is [price, tick, baseAmount, orders]
	Bids [][]json.RawMessage `json:"bids"`
	Asks [][]json.RawMessage `json:"asks"`
}

// GetNewPoolState reads every known order onchain at one block. The contract cannot enumerate orders, so their
// positions come from the previous state and the hosted API's book.
func (t *PoolTracker) GetNewPoolState(ctx context.Context, p entity.Pool,
	_ poolpkg.GetNewPoolStateParams) (entity.Pool, error) {
	var staticExtra StaticExtra
	if err := json.Unmarshal([]byte(p.StaticExtra), &staticExtra); err != nil {
		return p, err
	}
	var prev Extra
	_ = json.Unmarshal([]byte(p.Extra), &prev)

	var config *big.Int
	resp, err := t.ethrpcClient.NewRequest().SetContext(ctx).AddCall(&ethrpc.Call{
		ABI: oloABI, Target: staticExtra.Core, Method: "configOf", Params: []any{staticExtra.MarketID},
	}, []any{&config}).TryBlockAndAggregate()
	if err != nil {
		return p, err
	}
	c := uint256.MustFromBig(config)

	keys := make(map[orderKey]struct{})
	for _, side := range prev.Orders {
		for _, o := range side {
			if o.Maker == nil {
				keys[orderKey{pos: o.Pos}] = struct{}{}
			} else {
				keys[orderKey{maker: *o.Maker, slot: o.Slot}] = struct{}{}
			}
		}
	}
	if err = t.addAPIKeys(ctx, keys, staticExtra.MarketID, marketKey(c)&0xffff); err != nil {
		return p, err
	}

	orders, err := t.readOrders(ctx, staticExtra.Core, config, keys, resp.BlockNumber)
	if err != nil {
		return p, err
	}

	extra, err := json.Marshal(Extra{Config: c, Orders: orders})
	if err != nil {
		return p, err
	}
	p.Extra = string(extra)
	p.Reserves = reserves(orders)
	p.Timestamp = time.Now().Unix()
	p.BlockNumber = resp.BlockNumber.Uint64()
	return p, nil
}

// marketKey is the config word's top 48 bits: id << 16 | version.
func marketKey(c *uint256.Int) uint64 {
	var t uint256.Int
	return t.Rsh(c, 208).Uint64()
}

func (t *PoolTracker) addAPIKeys(ctx context.Context, keys map[orderKey]struct{}, marketID uint32,
	version uint64) error {
	var depth depthResponse
	resp, err := t.client.R().SetContext(ctx).SetResult(&depth).
		SetQueryParams(map[string]string{
			"marketId": strconv.FormatUint(uint64(marketID), 10),
			"version":  strconv.FormatUint(version, 10),
			"orders":   "true",
			"crossing": "true",
			"limit":    "1000",
		}).Get(fmt.Sprintf("/%d/depth", t.config.ChainID))
	if err != nil {
		return err
	}
	if !resp.IsSuccess() {
		return fmt.Errorf("native-ob: depth %s: %s", resp.Status(), resp.String())
	}

	var orders []depthOrder
	for _, level := range slices.Concat(depth.Bids, depth.Asks) {
		if len(level) < 4 {
			return fmt.Errorf("native-ob: depth level without orders")
		}
		if err := json.Unmarshal(level[3], &orders); err != nil {
			return err
		}
		for _, o := range orders {
			if o.Kind == "batch" {
				keys[orderKey{maker: o.Maker, slot: o.Slot}] = struct{}{}
			} else {
				keys[orderKey{pos: o.Pos}] = struct{}{}
			}
		}
	}
	return nil
}

func (t *PoolTracker) readOrders(ctx context.Context, core string, config *big.Int, keys map[orderKey]struct{},
	block *big.Int) ([2][]Order, error) {
	var orders [2][]Order
	list := make([]orderKey, 0, len(keys))
	for key := range keys {
		list = append(list, key)
	}
	// a stable order keeps equal ticks, and so the state, the same between refreshes
	slices.SortFunc(list, func(a, b orderKey) int {
		return cmp.Or(a.maker.Cmp(b.maker), cmp.Compare(a.slot, b.slot), cmp.Compare(a.pos, b.pos))
	})

	for chunk := range slices.Chunk(list, callBatch) {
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
