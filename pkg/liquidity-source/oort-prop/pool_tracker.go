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
	client    *ethrpc.Client
	executors []common.Address
	minCapWei uint64
}

func NewPoolTracker(cfg *Config, c *ethrpc.Client) (*PoolTracker, error) {
	if cfg == nil || len(cfg.Executors) == 0 {
		return nil, fmt.Errorf("oort: missing executors")
	}
	t := &PoolTracker{client: c, minCapWei: cmp.Or(cfg.MinPriorityFeeCapWei, defaultMinPriorityFeeCapWei)}
	for _, raw := range cfg.Executors {
		if !common.IsHexAddress(raw) || common.HexToAddress(raw) == (common.Address{}) {
			return nil, fmt.Errorf("oort: invalid executor %q", raw)
		}
		t.executors = append(t.executors, common.HexToAddress(raw))
	}
	return t, nil
}

// The simulator needs only Snapshot, ExpiresAtMs, MevTaxed and the two tip flags.
// One-based config IDs index Rates at id-1. Positions contains live entries only.
type Extra struct {
	Snapshot           Snapshot             `json:"snapshot"`
	ExpiresAtMs        int64                `json:"expiresAtMs"`
	ExecutorExempt     bool                 `json:"executorExempt"`
	PriorityFeeCapOK   bool                 `json:"priorityFeeCapOk"`
	MevTaxed           bool                 `json:"mevTaxed"`
	Oracle             oracleState          `json:"oracle"`
	AnchorBlock        uint64               `json:"anchorBlock"`
	AnchorMs           int64                `json:"anchorMs"`
	BlockHash          common.Hash          `json:"blockHash"`
	Rates              []uint16             `json:"rates"`
	PositionCount      uint64               `json:"positionCount"`
	Positions          map[uint64]*position `json:"positions"`
	DependenciesStored bool                 `json:"dependenciesStored"`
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

func (e *Extra) complete(p entity.Pool) bool {
	if e.AnchorBlock == 0 || e.AnchorBlock > p.BlockNumber || p.BlockNumber >= 1<<48 || e.AnchorMs <= 0 ||
		e.Oracle.Address == (common.Address{}) || !e.Oracle.valid(p.BlockNumber) ||
		e.Rates == nil || e.Positions == nil || e.Snapshot.validate() != nil ||
		e.Snapshot.Oracle != e.Oracle.quote(p.BlockNumber) || len(p.Reserves) != 2 ||
		p.Reserves[0] != e.Snapshot.Reserve0.Dec() || p.Reserves[1] != e.Snapshot.Reserve1.Dec() {
		return false
	}
	if e.Oracle.Price != 0 && e.ExpiresAtMs != e.timeAt(e.Oracle.UpdatedBlock+e.Oracle.Delay-1) {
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
	reload := json.Unmarshal([]byte(p.Extra), &e) != nil || !e.complete(p)
	minimum := p.BlockNumber
	logs := make([]types.Log, 0, len(params.Logs))
	hasEvent := false
	for _, log := range params.Logs {
		if log.Removed {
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
		if header := params.BlockHeaders[log.BlockNumber]; header.Hash != "" {
			hash := common.HexToHash(header.Hash)
			if conflicting(hash, log.BlockHash) {
				reload = true
			}
			if log.BlockHash == (common.Hash{}) {
				log.BlockHash = hash
			}
		}
		if log.BlockNumber == 0 || (log.BlockNumber == p.BlockNumber && conflicting(log.BlockHash, e.BlockHash)) {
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
		fresh, err := r.load(ctx, pair, t.executors)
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
	e.PriorityFeeCapOK = e.Oracle.PriorityFeeCapWei >= t.minCapWei
	if err := e.store(&p); err != nil {
		return p, err
	}
	p.Reserves = entity.PoolReserves{e.Snapshot.Reserve0.Dec(), e.Snapshot.Reserve1.Dec()}
	p.BlockNumber = height
	p.Timestamp = e.timeAt(height) / 1000
	return p, nil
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
