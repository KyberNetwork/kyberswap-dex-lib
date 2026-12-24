package nativeob

import (
	"context"
	"errors"
	"fmt"
	"math/big"
	"slices"
	"strconv"
	"strings"

	"github.com/KyberNetwork/ethrpc"
	"github.com/ethereum/go-ethereum/common"
	"github.com/goccy/go-json"
	"github.com/holiman/uint256"
)

// The hosted API names the positions of a new pool once, sparing the backfill from the deploy block. Every order is
// still read onchain, so a position it wrongly names is harmless; one it omits stays unknown until it logs again.

// depthLimit is the most levels the API returns in one list; a list that long may be truncated.
const depthLimit = 1000

type depthResponse struct {
	Bids []depthLevel `json:"bids"`
	Asks []depthLevel `json:"asks"`
	// what pending Flip to Make pairs would rest once flipped
	JitBids []depthLevel `json:"jitBids"`
	JitAsks []depthLevel `json:"jitAsks"`
	View    struct {
		Block uint64 `json:"block"`
	} `json:"view"`
}

// depthLevel is [price, tick, amount, orders].
type depthLevel struct {
	amount string
	orders []depthOrder
}

type depthOrder struct {
	Kind        string         `json:"kind"`
	Pos         uint32         `json:"pos"`
	Slot        uint16         `json:"slot"`
	Maker       common.Address `json:"maker"`
	Quantity    string         `json:"quantity"`
	OrderListID string         `json:"orderListId"` // JIT only: maker:pairId
}

func (l *depthLevel) UnmarshalJSON(data []byte) error {
	var fields []json.RawMessage
	if err := json.Unmarshal(data, &fields); err != nil {
		return err
	}
	if len(fields) < 4 {
		return errors.New("level without orders")
	}
	if err := json.Unmarshal(fields[2], &l.amount); err != nil {
		return err
	}
	return json.Unmarshal(fields[3], &l.orders)
}

// complete checks that the level's orders add up to its amount, so none is missing.
func (l *depthLevel) complete() bool {
	var amount, sum, quantity uint256.Int
	for _, o := range l.orders {
		if quantity.SetFromDecimal(o.Quantity) != nil {
			return false
		}
		sum.Add(&sum, &quantity)
	}
	return amount.SetFromDecimal(l.amount) == nil && amount.Eq(&sum)
}

type jitPair struct {
	maker common.Address
	id    uint32
}

// parseDepth returns the order keys of the resting book and the pairs behind the JIT one, or an error if any of it
// is truncated or malformed.
func parseDepth(data []byte) ([]orderKey, []jitPair, uint64, error) {
	var depth depthResponse
	if err := json.Unmarshal(data, &depth); err != nil {
		return nil, nil, 0, err
	}
	if depth.View.Block == 0 {
		return nil, nil, 0, errors.New("no view block")
	}
	for _, list := range [][]depthLevel{depth.Bids, depth.Asks, depth.JitBids, depth.JitAsks} {
		if len(list) >= depthLimit {
			return nil, nil, 0, errors.New("book truncated")
		}
		for i := range list {
			if !list[i].complete() {
				return nil, nil, 0, errors.New("level with missing orders")
			}
		}
	}

	var keys []orderKey
	for _, level := range slices.Concat(depth.Bids, depth.Asks) {
		for _, o := range level.orders {
			switch o.Kind {
			case "pool":
				keys = append(keys, orderKey{pos: o.Pos})
			case "batch":
				keys = append(keys, orderKey{maker: o.Maker, slot: o.Slot})
			default:
				return nil, nil, 0, fmt.Errorf("unknown order kind %q", o.Kind)
			}
		}
	}
	var pairs []jitPair
	for _, level := range slices.Concat(depth.JitBids, depth.JitAsks) {
		for _, o := range level.orders {
			_, suffix, _ := strings.Cut(o.OrderListID, ":")
			id, err := strconv.ParseUint(suffix, 10, 32)
			if err != nil {
				return nil, nil, 0, fmt.Errorf("orderListId %q: %w", o.OrderListID, err)
			}
			pairs = append(pairs, jitPair{maker: o.Maker, id: uint32(id)})
		}
	}
	return keys, pairs, depth.View.Block, nil
}

// seedKeys adds the positions of the API's book, and returns the block the book is of.
func (t *PoolTracker) seedKeys(ctx context.Context, keys map[orderKey]uint64, staticExtra StaticExtra,
	config *uint256.Int, block *big.Int) (uint64, error) {
	resp, err := t.client.R().SetContext(ctx).SetQueryParams(map[string]string{
		"marketId": strconv.FormatUint(uint64(staticExtra.MarketID), 10),
		"version":  strconv.FormatUint(new(uint256.Int).Rsh(config, 208).Uint64()&0xffff, 10),
		"orders":   "true",
		"crossing": "true",
		"limit":    strconv.Itoa(depthLimit),
	}).Get(fmt.Sprintf("/%d/depth", t.config.ChainID))
	if err != nil {
		return 0, err
	}
	if !resp.IsSuccess() {
		return 0, fmt.Errorf("depth %s: %s", resp.Status(), resp.String())
	}
	resting, pairs, apiBlock, err := parseDepth(resp.Body())
	if err != nil {
		return 0, err
	}
	// a filled leg is on neither book: the pair names both its positions
	if t.config.FlipFactory != "" && len(pairs) > 0 {
		legs, err := t.readLegs(ctx, config, pairs, block)
		if err != nil {
			return 0, err
		}
		resting = append(resting, legs...)
	}
	for _, key := range resting {
		if _, known := keys[key]; !known {
			keys[key] = 0
		}
	}
	return apiBlock, nil
}

// readLegs returns both positions of each live pair.
func (t *PoolTracker) readLegs(ctx context.Context, config *uint256.Int, pairs []jitPair,
	block *big.Int) ([]orderKey, error) {
	strategies := make(map[common.Address]*common.Address)
	req := t.ethrpcClient.NewRequest().SetContext(ctx).SetBlockNumber(block)
	for _, pair := range pairs {
		if strategies[pair.maker] == nil {
			strategies[pair.maker] = new(common.Address)
			req.AddCall(&ethrpc.Call{ABI: oloABI, Target: t.config.FlipFactory, Method: "strategyOf",
				Params: []any{pair.maker}}, []any{strategies[pair.maker]})
		}
	}
	if _, err := req.Aggregate(); err != nil {
		return nil, err
	}

	results := make([]pairResult, len(pairs))
	req = t.ethrpcClient.NewRequest().SetContext(ctx).SetBlockNumber(block)
	for i, pair := range pairs {
		if strategy := *strategies[pair.maker]; strategy != (common.Address{}) {
			req.AddCall(&ethrpc.Call{ABI: oloABI, Target: strategy.Hex(), Method: "pairOf",
				Params: []any{config, pair.id}}, []any{&results[i]})
		}
	}
	if len(req.Calls) == 0 {
		return nil, nil
	}
	if _, err := req.Aggregate(); err != nil {
		return nil, err
	}

	var legs []orderKey
	for _, res := range results {
		if res.Live {
			legs = append(legs, orderKey{pos: res.Pair.BidPos}, orderKey{pos: res.Pair.AskPos})
		}
	}
	return legs, nil
}
