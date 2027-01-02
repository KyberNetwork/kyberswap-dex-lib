package oortprop

import (
	"context"
	"fmt"
	"math/big"
	"slices"

	"github.com/KyberNetwork/int256"
	"github.com/ethereum/go-ethereum/accounts/abi"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/ethereum/go-ethereum/rpc"
	"github.com/holiman/uint256"
)

type header struct {
	Number      hexutil.Uint64 `json:"number"`
	Hash        common.Hash    `json:"hash"`
	ParentHash  common.Hash    `json:"parentHash"`
	Timestamp   hexutil.Uint64 `json:"timestamp"`
	TimestampMs hexutil.Uint64 `json:"timestampMs"`
}

type pinnedReader struct {
	client *rpc.Client
	header
}

func pin(ctx context.Context, client *rpc.Client, minimum uint64) (*pinnedReader, error) {
	r := &pinnedReader{client: client}
	if err := client.CallContext(ctx, &r.header, "eth_getBlockByNumber", "latest", false); err != nil {
		return nil, err
	}
	if r.Hash == (common.Hash{}) || r.Number == 0 || uint64(r.Number) < minimum || r.Number >= 1<<48 || r.Timestamp == 0 || r.Timestamp >= 1<<48 {
		return nil, fmt.Errorf("oort: invalid latest block %d (need at least %d)", r.Number, minimum)
	}
	if r.TimestampMs == 0 {
		r.TimestampMs = r.Timestamp * 1000
	}
	if r.TimestampMs/1000 != r.Timestamp {
		return nil, errInvalidSnapshot
	}
	return r, nil
}

// Follow parent links from this exact pin. Independent block-number reads
// can come from another fork behind a load balancer.
func (r *pinnedReader) ancestors(ctx context.Context, oldest uint64) (map[uint64]common.Hash, error) {
	const maxDepth = 32
	height := uint64(r.Number)
	if oldest > height || height-oldest > maxDepth {
		return nil, errInvalidSnapshot
	}
	branch := map[uint64]common.Hash{height: r.Hash}
	parent := r.ParentHash
	for height > oldest {
		height--
		if parent == (common.Hash{}) {
			return nil, errInvalidSnapshot
		}
		branch[height] = parent
		if height == oldest {
			break
		}
		var h header
		if err := r.client.CallContext(ctx, &h, "eth_getBlockByHash", parent, false); err != nil {
			return nil, err
		}
		if h.Hash != parent || uint64(h.Number) != height {
			return nil, errInvalidSnapshot
		}
		parent = h.ParentHash
	}
	return branch, nil
}

type getter struct {
	method string
	param  any
}

// Use the canonical hash for every eth_call and eth_getStorageAt, even
// across LP pages. Missing, reverted and malformed results fail the read.
func (r *pinnedReader) batch(ctx context.Context, target common.Address, contract *abi.ABI, calls []getter) ([]words, error) {
	pin := rpc.BlockNumberOrHashWithHash(r.Hash, true)
	batch := make([]rpc.BatchElem, len(calls))
	raw := make([]hexutil.Bytes, len(calls))
	for i, c := range calls {
		if c.method == "slot3" {
			batch[i] = rpc.BatchElem{Method: "eth_getStorageAt", Args: []any{target, "0x3", pin}, Result: &raw[i]}
			continue
		}
		var args []any
		if c.param != nil {
			args = []any{c.param}
		}
		data, err := contract.Pack(c.method, args...)
		if err != nil {
			return nil, err
		}
		msg := map[string]any{"to": target, "data": hexutil.Bytes(data)}
		batch[i] = rpc.BatchElem{Method: "eth_call", Args: []any{msg, pin}, Result: &raw[i]}
	}
	if err := r.client.BatchCallContext(ctx, batch); err != nil {
		return nil, err
	}
	results := make([]words, len(batch))
	for i, b := range batch {
		name := calls[i].method
		if b.Error != nil {
			return nil, fmt.Errorf("oort: %s: %w", name, b.Error)
		}
		if name == "slot3" {
			if len(raw[i]) != 32 {
				return nil, errInvalidSnapshot
			}
			results[i] = words{*new(uint256.Int).SetBytes32(raw[i])}
			continue
		}
		values, err := decodeWords(contract.Methods[name].Outputs, raw[i])
		if err != nil {
			return nil, fmt.Errorf("oort: %s: %w", name, err)
		}
		results[i] = values
	}
	return results, nil
}

func (r *pinnedReader) eachID(ctx context.Context, pair common.Address, method string, count uint64, apply func(uint64, words) error) error {
	for start := uint64(0); start < count; {
		calls := make([]getter, min(32, count-start))
		for i := range calls {
			calls[i] = getter{method, new(big.Int).SetUint64(start + uint64(i) + 1)}
		}
		page, err := r.batch(ctx, pair, &pairABI, calls)
		if err != nil {
			return err
		}
		for i, values := range page {
			if err := apply(start+uint64(i)+1, values); err != nil {
				return err
			}
		}
		start += uint64(len(page))
	}
	return nil
}

// Each page contains at most 32 calls. Read both permissions even after a
// negative answer so an incomplete policy never becomes a valid snapshot.
func (r *pinnedReader) exemptions(ctx context.Context, pair common.Address, executors []common.Address) (bool, bool, error) {
	if len(executors) == 0 {
		return false, false, errInvalidSnapshot
	}
	priority, mev := true, true
	for page := range slices.Chunk(executors, 16) {
		calls := make([]getter, 0, 2*len(page))
		for _, executor := range page {
			if executor == (common.Address{}) {
				return false, false, errInvalidSnapshot
			}
			calls = append(calls, getter{"isPriorityGuardExempt", executor}, getter{"isMevTaxExempt", executor})
		}
		flags, err := r.batch(ctx, pair, &pairABI, calls)
		if err != nil {
			return false, false, err
		}
		for i := range page {
			priority = priority && !flags[2*i][0].IsZero()
			mev = mev && !flags[2*i+1][0].IsZero()
		}
	}
	return priority, mev, nil
}

func (r *pinnedReader) load(ctx context.Context, pair common.Address, config policyConfig) (Extra, error) {
	methods := []string{
		"oracle", "decimals0", "decimals1", "reserves", "curve", "paused", "zeroForOnePaused", "oneForZeroPaused",
		"mevTaxConfig", "totalShares", "totalUnits", "protocolUnits", "protocolWeight", "feeGrowth", "configCount", "positionCount",
	}
	calls := make([]getter, len(methods))
	for i, name := range methods {
		calls[i].method = name
	}
	result, err := r.batch(ctx, pair, &pairABI, calls)
	if err != nil {
		return Extra{}, err
	}
	v := make(map[string]words, len(methods))
	for i, name := range methods {
		v[name] = result[i]
	}
	address := v["oracle"].address(0)
	if address == (common.Address{}) || address == pair || !v["configCount"][0].IsUint64() || !v["positionCount"][0].IsUint64() {
		return Extra{}, errInvalidSnapshot
	}
	// state() omits movementX8. Only the storage word restores the exact spread.
	feed, err := r.batch(ctx, address, &oracleABI, []getter{
		{"blockDelay", nil}, {"targetBlockMargin", nil}, {"spreadFactor", nil}, {"isReader", pair}, {"slot3", nil},
	})
	if err != nil {
		return Extra{}, err
	}
	priority, mev, err := r.exemptions(ctx, pair, config.Executors)
	if err != nil {
		return Extra{}, err
	}
	e := Extra{
		quoteState: quoteState{
			PolicyVersion: policyVersion, PolicyConfig: config,
			AllPriorityExempt: priority, AllMevExempt: mev,
			MevTaxed:  !v["mevTaxConfig"][2].IsZero(),
			BlockHash: r.Hash, AnchorBlock: uint64(r.Number), AnchorMs: int64(r.TimestampMs),
			Oracle: oracleState{
				Address: address, Delay: feed[0][0].Uint64(), Margin: uint8(feed[1][0].Uint64()),
				SpreadFactor: uint8(feed[2][0].Uint64()), Reader: feed[3][0].Uint64() == 1,
			},
			Snapshot: Snapshot{
				Reserve0: v["reserves"][0], Reserve1: v["reserves"][1],
				Decimals0: uint8(v["decimals0"][0].Uint64()), Decimals1: uint8(v["decimals1"][0].Uint64()),
				Parameters: v["curve"].curveParameters(),
				Pauses: Pauses{
					Paused:     !v["paused"][0].IsZero(),
					ZeroForOne: !v["zeroForOnePaused"][0].IsZero(),
					OneForZero: !v["oneForZeroPaused"][0].IsZero(),
				},
				Fees: FeeState{ProtocolUnits: v["protocolUnits"][0], FeeGrowth: int256.Int(v["feeGrowth"][0])},
			},
		},
		replayState: replayState{Rates: []uint16{}, Positions: make(map[uint64]*position), PositionCount: v["positionCount"][0].Uint64()},
	}
	if err := e.Oracle.restore(feed[4][0], uint64(r.Number), false); err != nil {
		return Extra{}, err
	}
	if err := r.eachID(ctx, pair, "lpConfigs", v["configCount"][0].Uint64(), func(_ uint64, w words) error {
		if w.address(0) == (common.Address{}) || w[1].Uint64() > 10000 {
			return errInvalidFees
		}
		e.Rates = append(e.Rates, uint16(w[1].Uint64()))
		return nil
	}); err != nil {
		return Extra{}, err
	}
	if !v["totalShares"][0].IsZero() {
		if err := r.eachID(ctx, pair, "positions", e.PositionCount, func(id uint64, w words) error {
			if !w[1].IsZero() {
				if !w[0].IsUint64() {
					return errInvalidFees
				}
				e.Positions[id] = &position{w[0].Uint64(), w[1], int256.Int(w[2])}
			}
			return nil
		}); err != nil {
			return Extra{}, err
		}
	}
	f, err := e.totals()
	if err != nil || f.TotalShares != v["totalShares"][0] || f.TotalUnits != v["totalUnits"][0] || f.ProtocolWeight != v["protocolWeight"][0] {
		return Extra{}, errInvalidFees
	}
	e.Snapshot.Fees = f
	e.updateDeadline()
	e.Snapshot.Oracle = e.Oracle.quote(uint64(r.Number))
	return e, e.Snapshot.validate()
}
