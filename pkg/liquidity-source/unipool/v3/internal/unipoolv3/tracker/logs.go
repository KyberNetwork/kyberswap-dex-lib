package tracker

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/unipool/v3/internal/unipoolv3"
)

// rpcLog is one log as a node spells it.
type rpcLog struct {
	Address          string   `json:"address"`
	Topics           []string `json:"topics"`
	Data             string   `json:"data"`
	BlockNumber      string   `json:"blockNumber"`
	BlockHash        string   `json:"blockHash"`
	TransactionHash  string   `json:"transactionHash"`
	TransactionIndex string   `json:"transactionIndex"`
	LogIndex         string   `json:"logIndex"`
	Removed          bool     `json:"removed"`
}

// ParseLogs reads an eth_getLogs result.
func ParseLogs(raw json.RawMessage) ([]Log, error) {
	var in []rpcLog
	if err := json.Unmarshal(raw, &in); err != nil {
		return nil, err
	}
	out := make([]Log, len(in))
	for i, l := range in {
		var err error
		if out[i].Address, err = ParseAddress(l.Address); err != nil {
			return nil, err
		}
		for _, t := range l.Topics {
			h, err := parseHash(strings.ToLower(t))
			if err != nil {
				return nil, err
			}
			out[i].Topics = append(out[i].Topics, h)
		}
		if out[i].Data, err = parseBytes(l.Data); err != nil {
			return nil, err
		}
		if out[i].BlockNumber, err = parseQuantity(l.BlockNumber); err != nil {
			return nil, err
		}
		if out[i].BlockHash, err = parseHash(strings.ToLower(l.BlockHash)); err != nil {
			return nil, err
		}
		if out[i].TxHash, err = parseHash(strings.ToLower(l.TransactionHash)); err != nil {
			return nil, err
		}
		if out[i].TxIndex, err = parseQuantity(l.TransactionIndex); err != nil {
			return nil, err
		}
		if out[i].LogIndex, err = parseQuantity(l.LogIndex); err != nil {
			return nil, err
		}
		out[i].Removed = l.Removed
	}
	return out, nil
}

// TicksOfLogs is every tick the pair's tick-naming logs among logs name,
// sorted, each once. Logs of other addresses and pair logs naming no tick are skipped.
func TicksOfLogs(pair unipoolv3.Address, logs []Log) ([]int32, error) {
	var ticks []int32
	for _, l := range logs {
		if l.Address != pair || len(l.Topics) == 0 {
			continue
		}
		for _, s := range tickSources {
			if s.topic0 != l.Topics[0] {
				continue
			}
			var w uint256.Int
			if s.topic > 0 {
				if len(l.Topics) <= s.topic {
					return nil, fmt.Errorf("%s log with %d topics", s.event, len(l.Topics))
				}
				w.SetBytes32(l.Topics[s.topic][:])
			} else {
				if len(l.Data) < 32*(s.word+1) {
					return nil, fmt.Errorf("%s log with %d data bytes", s.event, len(l.Data))
				}
				w.SetBytes(l.Data[32*s.word : 32*s.word+32])
			}
			if s.tickID {
				w.Rsh(&w, 232)
			}
			v := w.Uint64() & 0xffffff
			ticks = append(ticks, int32(int64(v<<40)>>40))
		}
	}
	return union(ticks), nil
}

// EventName is the pair event a topic0 names, "" if none (the deployed ABI's 80 events, events_gen.go).
func EventName(topic0 Hash) string {
	for _, e := range pairEvents {
		if e.topic0 == topic0 {
			return e.name
		}
	}
	return ""
}

// ScalarSlots are the pair's slots of every scalar the State carries: IUniPoolPairCore.Storage's (pairSlots) and
// both TokenStorage's (tokenSlots), sorted as listed.
func ScalarSlots() []uint256.Int {
	var out []uint256.Int
	for _, k := range pairSlots {
		out = append(out, add(storageMain, k))
	}
	for side := 0; side < 2; side++ {
		tb := tokenBase(side)
		for _, k := range tokenSlots {
			out = append(out, add(&tb, k))
		}
	}
	return out
}

// TickSlots are the slots tick t occupies in a snapshot, on both sides: its exec version word, both buckets at the
// versions the State holds for it (0 when the grid does not hold it), its loan version and TickData at its loan
// version, its cell, and the four bitmaps' map, mid and top words its bit sits in.
func (s *Snapshot) TickSlots(t int32) []uint256.Int {
	var out []uint256.Int
	for side := 0; side < 2; side++ {
		var lv, dv, v uint64
		for _, et := range s.State.Exec[side].Ticks {
			if et.Tick == t {
				lv, dv = et.Lent.Version, et.Dead.Version
			}
		}
		for _, lt := range s.State.Loans[side].Ticks {
			if lt.Tick == t {
				v = lt.Version
			}
		}
		out = append(out, execVersionsSlot(side, t))
		for _, b := range []uint256.Int{execBucketSlot(side, true, t, lv), execBucketSlot(side, false, t, dv)} {
			for k := uint64(0); k < bucketWords; k++ {
				out = append(out, add(&b, k))
			}
		}
		out = append(out, tickVersionSlot(side, t))
		d := tickDataSlot(side, t, v)
		for k := uint64(0); k < tickDataWords; k++ {
			out = append(out, add(&d, k))
		}
		i := bitmapIndex(t)
		for _, exec := range []bool{true, false} {
			base := bitmapBase(side, exec)
			out = append(out, bitmapMapSlot(&base, i>>8), bitmapMidSlot(&base, i>>16), bitmapTopSlot(&base))
		}
	}
	c := flipCellSlot(t)
	for k := uint64(0); k < cellWords; k++ {
		out = append(out, add(&c, k))
	}
	return out
}
