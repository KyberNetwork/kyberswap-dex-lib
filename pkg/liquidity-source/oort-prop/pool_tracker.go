package oortprop

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"slices"

	"github.com/KyberNetwork/ethrpc"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/ethereum/go-ethereum/core/types"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	pooltrack "github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool/tracker"
)

var _ = pooltrack.RegisterFactoryCE(DexType, NewPoolTracker)
var _ pool.IPoolTrackerWithDependencies = (*PoolTracker)(nil)

type PoolTracker struct {
	client *ethrpc.Client
	config policyConfig
}

func NewPoolTracker(cfg *Config, c *ethrpc.Client) (*PoolTracker, error) {
	if cfg == nil || len(cfg.Executors) == 0 {
		return nil, fmt.Errorf("oort: missing executors")
	}
	config := policyConfig{MinPriorityFeeCapWei: cmp.Or(cfg.MinPriorityFeeCapWei, defaultMinPriorityFeeCapWei)}
	for _, raw := range cfg.Executors {
		if !common.IsHexAddress(raw) || common.HexToAddress(raw) == (common.Address{}) {
			return nil, fmt.Errorf("oort: invalid executor")
		}
		config.Executors = append(config.Executors, common.HexToAddress(raw))
	}
	slices.SortFunc(config.Executors, common.Address.Cmp)
	config.Executors = slices.Compact(config.Executors)
	return &PoolTracker{client: c, config: config}, nil
}

type Extra struct {
	quoteState
	replayState
}

// Keep the simulator projection independent of the potentially large LP history.
type quoteState struct {
	PolicyVersion     uint8        `json:"policyVersion"`
	PolicyConfig      policyConfig `json:"policyConfig"`
	AllPriorityExempt bool         `json:"allPriorityExempt"`
	AllMevExempt      bool         `json:"allMevExempt"`
	Snapshot          Snapshot     `json:"snapshot"`
	ExpiresAtMs       int64        `json:"expiresAtMs"`
	PriorityFeeCapOK  bool         `json:"priorityFeeCapOk"`
	MevTaxed          bool         `json:"mevTaxed"`
	Oracle            oracleState  `json:"oracle"`
	AnchorBlock       uint64       `json:"anchorBlock"`
	AnchorMs          int64        `json:"anchorMs"`
	BlockHash         common.Hash  `json:"blockHash"`
}

// One-based config IDs index Rates at id-1. Positions contains live entries only.
type replayState struct {
	Rates              []uint16             `json:"rates"`
	PositionCount      uint64               `json:"positionCount"`
	Positions          map[uint64]*position `json:"positions"`
	DependenciesStored bool                 `json:"dependenciesStored"`
}

// An omitted or null flag is unknown. In particular a missing mevTaxed
// must never silently become false. Leave legacy dependencies readable.
type quoteWire struct {
	quoteState
	AllPriorityExempt *bool `json:"allPriorityExempt"`
	AllMevExempt      *bool `json:"allMevExempt"`
	PriorityFeeCapOK  *bool `json:"priorityFeeCapOk"`
	MevTaxed          *bool `json:"mevTaxed"`
}

func (w *quoteWire) state() quoteState {
	s := w.quoteState
	if w.AllPriorityExempt == nil || w.AllMevExempt == nil || w.PriorityFeeCapOK == nil || w.MevTaxed == nil {
		s.PolicyVersion = 0
		return s
	}
	s.AllPriorityExempt, s.AllMevExempt = *w.AllPriorityExempt, *w.AllMevExempt
	s.PriorityFeeCapOK, s.MevTaxed = *w.PriorityFeeCapOK, *w.MevTaxed
	return s
}

func (e *Extra) UnmarshalJSON(data []byte) error {
	var w struct {
		quoteWire
		replayState
	}
	if err := json.Unmarshal(data, &w); err != nil {
		return err
	}
	e.quoteState, e.replayState = w.state(), w.replayState
	return nil
}

func (t *PoolTracker) GetDependencies(_ context.Context, p entity.Pool) ([]string, bool, error) {
	var e Extra
	if p.Extra != "" {
		if err := json.Unmarshal([]byte(p.Extra), &e); err != nil {
			return nil, false, err
		}
	}
	if e.Oracle.Address == (common.Address{}) {
		return nil, false, nil
	}
	return []string{hexutil.Encode(e.Oracle.Address[:])}, e.DependenciesStored, nil
}

func (t *PoolTracker) SetDependenciesStored(p *entity.Pool, stored bool) error {
	var e Extra
	if err := json.Unmarshal([]byte(p.Extra), &e); err != nil {
		return err
	}
	e.DependenciesStored = stored
	return e.store(p)
}

func (e *Extra) store(p *entity.Pool) error {
	raw, err := json.Marshal(e)
	if err == nil {
		p.Extra = string(raw)
	}
	return err
}

func (e *Extra) validQuote(p entity.Pool) bool {
	if e.PolicyVersion != policyVersion || !e.PolicyConfig.valid() || e.BlockHash == (common.Hash{}) ||
		e.Oracle.PriorityFeeCapWei >= 1<<48 || e.PriorityFeeCapOK != (e.Oracle.PriorityFeeCapWei >= e.PolicyConfig.MinPriorityFeeCapWei) {
		return false
	}
	if e.AnchorBlock == 0 || e.AnchorBlock > p.BlockNumber || p.BlockNumber >= 1<<48 || e.AnchorMs <= 0 ||
		e.Oracle.Address == (common.Address{}) || !e.Oracle.valid(p.BlockNumber) ||
		e.Snapshot.Oracle != e.Oracle.quote(p.BlockNumber) || len(p.Reserves) != 2 ||
		p.Reserves[0] != e.Snapshot.Reserve0.Dec() || p.Reserves[1] != e.Snapshot.Reserve1.Dec() {
		return false
	}
	if e.Oracle.Price == 0 {
		return e.ExpiresAtMs == 0
	}
	return e.ExpiresAtMs == e.timeAt(e.Oracle.UpdatedBlock+e.Oracle.Delay-1)
}

func (e *Extra) complete(p entity.Pool) bool {
	if !e.validQuote(p) || e.Rates == nil || e.Positions == nil || e.Snapshot.validate() != nil {
		return false
	}
	totals, err := e.totals()
	return err == nil && totals == e.Snapshot.Fees
}

func (t *PoolTracker) GetNewPoolState(ctx context.Context, p entity.Pool, params pool.GetNewPoolStateParams) (entity.Pool, error) {
	pair := common.HexToAddress(p.Address)
	if !common.IsHexAddress(p.Address) || pair == (common.Address{}) {
		return p, errInvalidSnapshot
	}
	var e Extra
	reload := json.Unmarshal([]byte(p.Extra), &e) != nil || !e.PolicyConfig.equal(t.config) || !e.complete(p)
	forkHeight := ^uint64(0)
	// Even if all delivered logs are newer, the previous snapshot can
	// belong to a replaced block at the same height.
	if hash := params.BlockHeaders[p.BlockNumber].Hash; hash != "" && common.HexToHash(hash) != e.BlockHash {
		forkHeight = p.BlockNumber
		reload = true
	}
	minimum := p.BlockNumber
	logs := make([]types.Log, 0, len(params.Logs))
	hasEvent := false
	for _, log := range params.Logs {
		if log.Removed {
			forkHeight = min(forkHeight, log.BlockNumber)
			reload = true
		}
		// The service can send zero-value placeholders on a scheduled refresh.
		if log.Address == (common.Address{}) && len(log.Topics) == 0 {
			continue
		}
		hasEvent = true
		if log.Address != pair && log.Address != e.Oracle.Address {
			continue
		}
		minimum = max(minimum, log.BlockNumber)
		policy := log.Address == pair && !log.Removed && policyChange(log)
		if header := params.BlockHeaders[log.BlockNumber]; header.Hash != "" {
			hash := common.HexToHash(header.Hash)
			// Do not choose between conflicting live evidence at the
			// cached height or the block that changed policy.
			if (policy || log.BlockNumber == p.BlockNumber) && !log.Removed && conflicting(hash, log.BlockHash) {
				return p, errInvalidSnapshot
			}
			if hash == (common.Hash{}) || conflicting(hash, log.BlockHash) {
				forkHeight = min(forkHeight, log.BlockNumber)
				reload = true
			}
			if log.BlockHash == (common.Hash{}) {
				log.BlockHash = hash
			}
		}
		// Even without a detected fork, the RPC head must include the
		// policy change that triggered the refresh.
		if policy {
			if log.BlockNumber == 0 || log.BlockHash == (common.Hash{}) {
				return p, errInvalidSnapshot
			}
			forkHeight = min(forkHeight, log.BlockNumber)
		}
		if log.BlockNumber == p.BlockNumber && conflicting(log.BlockHash, e.BlockHash) {
			forkHeight = min(forkHeight, log.BlockNumber)
			reload = true
		}
		if log.BlockHash == (common.Hash{}) || log.BlockNumber == 0 {
			reload = true
		}
		if log.BlockNumber > p.BlockNumber {
			logs = append(logs, log)
		}
	}
	reload = reload || !hasEvent
	if !reload && len(logs) == 0 {
		return p, nil
	}
	height := minimum
	if reload || e.replay(pair, logs, params.BlockHeaders) != nil {
		if t.client == nil {
			return p, fmt.Errorf("oort: missing RPC client for reconciliation")
		}
		r, err := pin(ctx, t.client.GetETHClient().Client(), minimum)
		if err != nil {
			return p, err
		}
		if err := r.verifyBranch(ctx, forkHeight, params); err != nil {
			return p, err
		}
		fresh, err := r.load(ctx, pair, t.config)
		if err != nil {
			return p, fmt.Errorf("oort: read %s at %d: %w", p.Address, r.Number, err)
		}
		if fresh.Oracle.Address == e.Oracle.Address {
			fresh.DependenciesStored = e.DependenciesStored
		} else {
			// A replacement feed may also have emitted later in this task.
			for _, log := range params.Logs {
				if log.Address == fresh.Oracle.Address && log.BlockNumber > uint64(r.Number) {
					return p, fmt.Errorf("oort: node behind oracle publication at %d", log.BlockNumber)
				}
			}
		}
		e, height = fresh, uint64(r.Number)
	}
	e.PriorityFeeCapOK = e.Oracle.PriorityFeeCapWei >= t.config.MinPriorityFeeCapWei
	if err := e.store(&p); err != nil {
		return p, err
	}
	p.Reserves = entity.PoolReserves{e.Snapshot.Reserve0.Dec(), e.Snapshot.Reserve1.Dec()}
	p.BlockNumber = height
	p.Timestamp = e.timeAt(height) / 1000
	return p, nil
}

// A higher head may still descend from a displaced block. Validate fork
// evidence at its own height before reading the new policy.
func (r *pinnedReader) verifyBranch(ctx context.Context, forkHeight uint64, params pool.GetNewPoolStateParams) error {
	branch, err := r.ancestors(ctx, min(forkHeight, uint64(r.Number)))
	if err != nil {
		return err
	}
	for height, hash := range branch {
		if supplied := params.BlockHeaders[height].Hash; supplied != "" && common.HexToHash(supplied) != hash {
			return errInvalidSnapshot
		}
	}
	for _, log := range params.Logs {
		hash, ok := branch[log.BlockNumber]
		if !ok {
			continue
		}
		if log.Removed {
			if log.BlockHash == (common.Hash{}) || log.BlockHash == hash {
				return errInvalidSnapshot
			}
			continue
		}
		// A linked historical header can supersede an obsolete event
		// during full reconciliation. The head itself must match all evidence.
		if conflicting(log.BlockHash, hash) && (log.BlockNumber == uint64(r.Number) || params.BlockHeaders[log.BlockNumber].Hash == "") {
			return errInvalidSnapshot
		}
	}
	return nil
}

func conflicting(a, b common.Hash) bool {
	return a != (common.Hash{}) && b != (common.Hash{}) && a != b
}

// Kyber sends a complete group for each observed block. Heights without
// events may be absent. Work on a private decode until the whole batch passes.
func (e *Extra) replay(pair common.Address, logs []types.Log, headers map[uint64]entity.BlockHeader) error {
	slices.SortFunc(logs, func(a, b types.Log) int {
		if d := cmp.Compare(a.BlockNumber, b.BlockNumber); d != 0 {
			return d
		}
		return cmp.Compare(a.Index, b.Index)
	})
	var events []event
	var prev types.Log
	for _, log := range logs {
		height := log.BlockNumber
		if height >= 1<<48 {
			return errInvalidSnapshot
		}
		sameTx := log.TxHash == prev.TxHash && log.TxIndex == prev.TxIndex
		if height != prev.BlockNumber || !sameTx {
			if err := e.transaction(events); err != nil {
				return err
			}
			events = events[:0]
		}
		if height != prev.BlockNumber || e.BlockHash == (common.Hash{}) {
			e.BlockHash = log.BlockHash
		} else if conflicting(e.BlockHash, log.BlockHash) {
			return errInvalidSnapshot
		}
		if height == prev.BlockNumber && prev.Index == log.Index {
			if !sameTx || prev.Address != log.Address || !slices.Equal(prev.Topics, log.Topics) || !bytes.Equal(prev.Data, log.Data) {
				return errInvalidSnapshot
			}
			continue
		}
		prev = log
		if log.Address == pair {
			ev, err := decodeEvent(&pairABI, log)
			if err != nil {
				return err
			}
			events = append(events, ev)
		} else {
			ev, err := decodeEvent(&oracleABI, log)
			if err != nil {
				return err
			}
			if err := e.applyOracle(ev, pair, height, headers[height].Timestamp); err != nil {
				return err
			}
		}
	}
	if err := e.transaction(events); err != nil {
		return err
	}
	e.Snapshot.Oracle = e.Oracle.quote(prev.BlockNumber)
	return e.Snapshot.validate()
}
