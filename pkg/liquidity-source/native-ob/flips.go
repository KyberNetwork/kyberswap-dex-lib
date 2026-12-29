package nativeob

import (
	"cmp"
	"context"
	"math/big"
	"slices"

	"github.com/KyberNetwork/ethrpc"
	"github.com/ethereum/go-ethereum/common"
	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/big256"
)

// A Flip to Make pair (FlipStrategy) is a bid and an ask of one maker. A leg's fills wait in it until someone flips the
// pair, which rests them as the other leg; OloRouter.swapRoute flips before its take. Those orders are on no book.

type pairState struct {
	strategy       common.Address
	id             uint32
	bidPos, askPos uint32
}

type pairResult struct {
	Pair struct{ BidPos, AskPos, BidTick, AskTick uint32 }
	Live bool
}

// readFlips returns, per book side, the orders a flip would grow, as it would leave them.
func (t *PoolTracker) readFlips(ctx context.Context, core string, config *uint256.Int,
	filled map[orderKey]common.Address, block *big.Int) ([2][]Order, error) {
	var flips [2][]Order
	if t.config.FlipFactory == "" || len(filled) == 0 {
		return flips, nil
	}
	pairs, err := t.readPairs(ctx, config, filled, block)
	if err != nil || len(pairs) == 0 {
		return flips, err
	}

	// one call, so the legs read after the flips see what they did: the legs, the flips, the legs again. A pair that
	// cannot flip (disabled, paused, nothing eligible) fails or moves nothing.
	before, after := make([]*uint256.Int, 2*len(pairs)), make([]*uint256.Int, 2*len(pairs))
	req := t.ethrpcClient.NewRequest().SetContext(ctx).SetBlockNumber(block)
	readLegs := func(words []*uint256.Int) {
		for i, pair := range pairs {
			for j, pos := range [2]uint32{pair.bidPos, pair.askPos} {
				req.AddCall(&ethrpc.Call{ABI: oloABI, Target: core, Method: "orderWord",
					Params: []any{config, pos}}, []any{&words[2*i+j]})
			}
		}
	}
	readLegs(before)
	for _, pair := range pairs {
		var res struct{ Rest, Stored *uint256.Int }
		req.AddCall(&ethrpc.Call{ABI: oloABI, Target: pair.strategy.Hex(), Method: "flip",
			Params: []any{config, uint256.NewInt(uint64(pair.id)), uint32(0), uint8(flipProbes)}}, []any{&res})
	}
	readLegs(after)
	if _, err = req.TryAggregate(); err != nil {
		return flips, err
	}

	for i, pair := range pairs {
		for j, pos := range [2]uint32{pair.bidPos, pair.askPos} {
			// side j is the leg's own: a bid leg rests on side 0
			if o, ok := grown(pos, j, before[2*i+j], after[2*i+j]); ok {
				o.Flip = &Flip{Strategy: pair.strategy, Pair: pair.id}
				flips[j] = append(flips[j], o)
			}
		}
	}
	sortBook(&flips)
	return flips, nil
}

// grown is the order at pos after a flip, when the flip added to what rests there on side.
func grown(pos uint32, side int, before, after *uint256.Int) (Order, bool) {
	if before == nil || after == nil {
		return Order{}, false
	}
	o, afterSide := poolOrder(pos, after)
	if o.Units == 0 || afterSide != side {
		return o, false
	}
	owner := ownerOf(after)
	prev, prevSide := poolOrder(pos, before)
	if prev.Units == 0 || prevSide != side || ownerOf(before) != owner {
		return o, true
	}
	var amount, prevAmount uint256.Int
	amount.Mul(amount.SetUint64(uint64(o.Units)), big256.TenPow(o.Q))
	prevAmount.Mul(prevAmount.SetUint64(uint64(prev.Units)), big256.TenPow(prev.Q))
	return o, amount.Gt(&prevAmount)
}

// readPairs finds the live pairs with a leg among the filled orders.
func (t *PoolTracker) readPairs(ctx context.Context, config *uint256.Int, filled map[orderKey]common.Address,
	block *big.Int) ([]pairState, error) {
	keys := slices.SortedFunc(func(yield func(orderKey) bool) {
		for key := range filled {
			if !yield(key) {
				return
			}
		}
	}, func(a, b orderKey) int { return cmp.Compare(a.pos, b.pos) })

	strategies := make(map[common.Address]*common.Address)
	req := t.ethrpcClient.NewRequest().SetContext(ctx).SetBlockNumber(block)
	for _, key := range keys {
		if owner := filled[key]; strategies[owner] == nil {
			strategies[owner] = new(common.Address)
			req.AddCall(&ethrpc.Call{ABI: oloABI, Target: t.config.FlipFactory, Method: "strategyOf",
				Params: []any{owner}}, []any{strategies[owner]})
		}
	}
	if _, err := req.Aggregate(); err != nil {
		return nil, err
	}

	type binding struct {
		Bound  bool
		PairId uint32
	}
	bindings := make([]binding, len(keys))
	req = t.ethrpcClient.NewRequest().SetContext(ctx).SetBlockNumber(block)
	for i, key := range keys {
		if strategy := *strategies[filled[key]]; strategy != (common.Address{}) {
			req.AddCall(&ethrpc.Call{ABI: oloABI, Target: strategy.Hex(), Method: "legPairOf",
				Params: []any{config, key.pos}}, []any{&bindings[i]})
		}
	}
	if len(req.Calls) == 0 {
		return nil, nil
	}
	if _, err := req.Aggregate(); err != nil {
		return nil, err
	}

	var pairs []pairState
	seen := make(map[pairState]bool)
	for i, key := range keys {
		if bindings[i].Bound {
			pair := pairState{strategy: *strategies[filled[key]], id: bindings[i].PairId}
			if !seen[pair] {
				seen[pair] = true
				pairs = append(pairs, pair)
			}
		}
	}
	if len(pairs) == 0 {
		return nil, nil
	}

	results := make([]pairResult, len(pairs))
	req = t.ethrpcClient.NewRequest().SetContext(ctx).SetBlockNumber(block)
	for i, pair := range pairs {
		req.AddCall(&ethrpc.Call{ABI: oloABI, Target: pair.strategy.Hex(), Method: "pairOf",
			Params: []any{config, pair.id}}, []any{&results[i]})
	}
	if _, err := req.Aggregate(); err != nil {
		return nil, err
	}
	live := pairs[:0]
	for i, pair := range pairs {
		if results[i].Live {
			pair.bidPos, pair.askPos = results[i].Pair.BidPos, results[i].Pair.AskPos
			live = append(live, pair)
		}
	}
	return live, nil
}

// withFlips is the book once every pending flip has run.
func withFlips(orders, flips [2][]Order) [2][]Order {
	if len(flips[0]) == 0 && len(flips[1]) == 0 {
		return orders
	}
	for side := range orders {
		merged := slices.Clone(orders[side])
		for _, flip := range flips[side] {
			if i := slices.IndexFunc(merged, func(o Order) bool { return o.Maker == nil && o.Pos == flip.Pos }); i >= 0 {
				merged[i] = flip
			} else {
				merged = append(merged, flip)
			}
		}
		orders[side] = merged
	}
	sortBook(&orders)
	return orders
}
