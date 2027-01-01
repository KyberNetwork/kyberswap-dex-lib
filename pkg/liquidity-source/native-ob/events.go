package nativeob

import (
	"encoding/binary"
	"errors"
	"slices"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/core/types"
	"github.com/holiman/uint256"
)

// orderKey is a pool position, or a batch slot when maker is set.
type orderKey struct {
	pos   uint32
	maker common.Address
	slot  uint16
}

// marketEvent is one log's reference to a market, and the order it may have put on the book (key, when hasKey).
type marketEvent struct {
	marketID uint32
	key      orderKey
	hasKey   bool
}

// The multicall op stream (IOloBook.multicall): a header of market words, then ops of a fixed length, but TAKE.
const (
	opPlace  = 1
	opModify = 4
	opTake   = 7

	placePosAt    = 21
	modifyPosAt   = 2
	takeListLenAt = 27
	takeHeadLen   = 29
)

var (
	opLengths = [...]int{1: 25, 2: 6, 3: 6, 4: 24, 5: 21, 6: 21}

	errBadLog = errors.New("native-ob: malformed log")
)

// bookTopics are the events that change a book.
var bookTopics = func() []common.Hash {
	names := []string{"Placed", "Modified", "Cancelled", "Claimed", "Ops", "BatchUpdated", "Take", "MarketConfigSet"}
	topics := make([]common.Hash, len(names))
	for i, name := range names {
		topics[i] = oloABI.Events[name].ID
	}
	return topics
}()

// keyTopics are those that can put an order on the book, which is all the tracker needs: it reads the order itself.
var keyTopics = []common.Hash{
	oloABI.Events["Placed"].ID,
	oloABI.Events["Modified"].ID,
	oloABI.Events["Ops"].ID,
	oloABI.Events["BatchUpdated"].ID,
}

// decodeLog lists the markets a core log touches, with the order keys of those that can rest an order.
func decodeLog(log types.Log) ([]marketEvent, error) {
	if len(log.Topics) == 0 || !slices.Contains(bookTopics, log.Topics[0]) {
		return nil, nil
	}
	var word uint256.Int
	switch log.Topics[0] {
	case oloABI.Events["Placed"].ID, oloABI.Events["Modified"].ID,
		oloABI.Events["Cancelled"].ID, oloABI.Events["Claimed"].ID:
		if len(log.Data) < 32 {
			return nil, errBadLog
		}
		word.SetBytes32(log.Data)
		ev := marketEvent{marketID: uint32(bits(&word, 192))}
		if log.Topics[0] == oloABI.Events["Placed"].ID || log.Topics[0] == oloABI.Events["Modified"].ID {
			ev.key, ev.hasKey = orderKey{pos: uint32(bits(&word, 144))}, true
		}
		return []marketEvent{ev}, nil
	case oloABI.Events["BatchUpdated"].ID:
		if len(log.Data) < 32 || len(log.Topics) < 2 {
			return nil, errBadLog
		}
		word.SetBytes32(log.Data)
		return []marketEvent{{marketID: uint32(bits(&word, 160)), hasKey: true, key: orderKey{
			maker: common.BytesToAddress(log.Topics[1][:]), slot: uint16(bits(&word, 128))}}}, nil
	case oloABI.Events["Take"].ID, oloABI.Events["MarketConfigSet"].ID:
		if len(log.Topics) < 2 {
			return nil, errBadLog
		}
		word.SetBytes32(log.Topics[1][:])
		if log.Topics[0] == oloABI.Events["Take"].ID { // the market key is the id << 16 | the version
			return []marketEvent{{marketID: uint32(bits(&word, 16))}}, nil
		}
		return []marketEvent{{marketID: uint32(bits(&word, 0))}}, nil
	default: // Ops
		values, err := oloABI.Events["Ops"].Inputs.NonIndexed().Unpack(log.Data)
		if err != nil {
			return nil, err
		}
		ops, ok := values[0].([]byte)
		if !ok {
			return nil, errBadLog
		}
		return decodeOps(ops)
	}
}

func bits(word *uint256.Int, shift uint) uint64 {
	var t uint256.Int
	return t.Rsh(word, shift).Uint64()
}

// decodeOps walks a multicall's stream. Its PLACE and MODIFY ops log no event of their own.
func decodeOps(data []byte) ([]marketEvent, error) {
	if len(data) == 0 {
		return nil, errBadLog
	}
	markets := int(data[0])
	at := 1 + 32*markets
	if at > len(data) {
		return nil, errBadLog
	}
	var events []marketEvent
	for at < len(data) {
		op := data[at:]
		code, length := int(op[0]), 0
		switch {
		case code == opTake && len(op) >= takeHeadLen:
			length = takeHeadLen + int(binary.BigEndian.Uint16(op[takeListLenAt:]))
		case code < len(opLengths):
			length = opLengths[code]
		}
		if length == 0 || length > len(op) {
			return nil, errBadLog
		}
		at += length
		if code > opModify && code != opTake { // DEPOSIT and WITHDRAW name a token, not a market
			continue
		}
		i := int(op[1])
		if i >= markets {
			return nil, errBadLog
		}
		// the header word's top 32 bits are the market id
		ev := marketEvent{marketID: binary.BigEndian.Uint32(data[1+32*i:])}
		switch code {
		case opPlace:
			ev.key, ev.hasKey = orderKey{pos: binary.BigEndian.Uint32(op[placePosAt:])}, true
		case opModify:
			ev.key, ev.hasKey = orderKey{pos: binary.BigEndian.Uint32(op[modifyPosAt:])}, true
		}
		events = append(events, ev)
	}
	return events, nil
}
