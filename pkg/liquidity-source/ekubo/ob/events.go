package ekuboob

import (
	"fmt"
	"slices"

	"github.com/ethereum/go-ethereum/common"
	"github.com/holiman/uint256"
)

type LogKind uint8

const (
	LogKindTake LogKind = iota + 1
	LogKindSetBatch
)

type ParsedTakeLog struct {
	Token0           common.Address
	Token1           common.Address
	AmountMag        uint256.Int
	IsExactOut       bool
	ConsumeAll       bool
	IsToken1         bool
	StartLevel       int32
	LimitLevel       int32
	BookSideIsToken1 bool
	FilledTotal      uint256.Int
	Delta0Neg        bool
	Delta0Mag        uint256.Int
	Delta1Neg        bool
	Delta1Mag        uint256.Int
}

type ParsedSetOperation struct {
	Salt          [32]byte
	IsToken1      bool
	Level         int32
	Size          uint256.Int
	Placed        bool
	PreviousLevel int32
	Removed       uint256.Int
	Filled        uint256.Int
}

type ParsedSetBatchLog struct {
	Owner      common.Address
	Token0     common.Address
	Token1     common.Address
	Operations []ParsedSetOperation
	HasPlaced  bool
	Delta0Neg  bool
	Delta0Mag  uint256.Int
	Delta1Neg  bool
	Delta1Mag  uint256.Int
}

type ParsedLog struct {
	Kind     LogKind
	Token0   common.Address
	Token1   common.Address
	Take     *ParsedTakeLog
	SetBatch *ParsedSetBatchLog
}

// ParseLimitOrdersLog decodes an anonymous (LOG0) event payload emitted by Ekubo's LimitOrders contract.
// Take logs are 104 bytes; SetBatch logs are 92 + 96*n bytes for n >= 1.
func ParseLimitOrdersLog(data []byte) (*ParsedLog, error) {
	if len(data) == takeLogBytes {
		take, err := parseTakeLog(data)
		if err != nil {
			return nil, err
		}
		return &ParsedLog{
			Kind:   LogKindTake,
			Token0: take.Token0,
			Token1: take.Token1,
			Take:   take,
		}, nil
	}

	if len(data) >= setBatchBaseBytes+setBatchOperationBytes &&
		(len(data)-setBatchBaseBytes)%setBatchOperationBytes == 0 {
		opCount := (len(data) - setBatchBaseBytes) / setBatchOperationBytes
		batch, err := parseSetBatchLog(data, opCount)
		if err != nil {
			return nil, err
		}
		return &ParsedLog{
			Kind:     LogKindSetBatch,
			Token0:   batch.Token0,
			Token1:   batch.Token1,
			SetBatch: batch,
		}, nil
	}

	return nil, fmt.Errorf("%w: unexpected byte length %d", ErrInvalidLog, len(data))
}

func parseTakeLog(data []byte) (*ParsedTakeLog, error) {
	token0 := common.BytesToAddress(data[0:20])
	token1 := common.BytesToAddress(data[20:40])
	if compareAddress(token0, token1) >= 0 {
		return nil, fmt.Errorf("%w: unsorted take tokens", ErrInvalidLog)
	}

	params := data[40:72]
	// Reserved bits [50..127] must be zero: bytes [16..24] == 0 and params[25] &^ 0x03 == 0.
	for i := 16; i <= 24; i++ {
		if params[i] != 0 {
			return nil, fmt.Errorf("%w: dirty TakeParameters reserved bits", ErrInvalidLog)
		}
	}
	if params[25]&^0x03 != 0 {
		return nil, fmt.Errorf("%w: dirty TakeParameters flag bits", ErrInvalidLog)
	}

	amountNeg, amountMag := decodeInt128(params[0:16])
	consumeAll := (params[25] & 0x02) != 0
	isToken1 := (params[25] & 0x01) != 0
	startLevel := decodeInt24(params[26:29])
	limitLevel := decodeInt24(params[29:32])
	if !IsValidLevel(startLevel) || !IsValidLevel(limitLevel) {
		return nil, fmt.Errorf("%w: invalid take level window [%d, %d]", ErrInvalidLog, startLevel, limitLevel)
	}

	delta0Neg, delta0Mag := decodeInt128(data[72:88])
	delta1Neg, delta1Mag := decodeInt128(data[88:104])
	if delta0Mag.IsZero() && delta1Mag.IsZero() {
		return nil, fmt.Errorf("%w: take log carries zero balance update", ErrInvalidLog)
	}

	increasing := amountNeg != isToken1
	bookSideIsToken1 := !increasing

	var filledTotal uint256.Int
	if bookSideIsToken1 {
		// Taker receives token1 (delta1 <= 0).
		if !delta1Neg && !delta1Mag.IsZero() {
			return nil, fmt.Errorf("%w: positive delta1 on bid take", ErrInvalidLog)
		}
		filledTotal = delta1Mag
	} else {
		// Taker receives token0 (delta0 <= 0).
		if !delta0Neg && !delta0Mag.IsZero() {
			return nil, fmt.Errorf("%w: positive delta0 on ask take", ErrInvalidLog)
		}
		filledTotal = delta0Mag
	}

	emptyWindow := (increasing && startLevel > limitLevel) || (!increasing && startLevel < limitLevel)
	if !filledTotal.IsZero() && emptyWindow {
		return nil, fmt.Errorf("%w: non-zero fill across empty window [%d, %d]", ErrInvalidLog, startLevel, limitLevel)
	}

	return &ParsedTakeLog{
		Token0:           token0,
		Token1:           token1,
		AmountMag:        amountMag,
		IsExactOut:       amountNeg,
		ConsumeAll:       consumeAll,
		IsToken1:         isToken1,
		StartLevel:       startLevel,
		LimitLevel:       limitLevel,
		BookSideIsToken1: bookSideIsToken1,
		FilledTotal:      filledTotal,
		Delta0Neg:        delta0Neg,
		Delta0Mag:        delta0Mag,
		Delta1Neg:        delta1Neg,
		Delta1Mag:        delta1Mag,
	}, nil
}

func parseSetBatchLog(data []byte, opCount int) (*ParsedSetBatchLog, error) {
	owner := common.BytesToAddress(data[0:20])
	token0 := common.BytesToAddress(data[20:40])
	token1 := common.BytesToAddress(data[40:60])
	if compareAddress(token0, token1) >= 0 {
		return nil, fmt.Errorf("%w: unsorted set_batch tokens", ErrInvalidLog)
	}

	ops := make([]ParsedSetOperation, opCount)
	hasPlaced := false
	for i := range opCount {
		offset := setBatchHeaderBytes + setBatchOperationBytes*i
		op, err := parseSetOperation(data[offset : offset+setBatchOperationBytes])
		if err != nil {
			return nil, err
		}
		if op.Placed {
			hasPlaced = true
		}
		ops[i] = op
	}

	footerOffset := setBatchHeaderBytes + setBatchOperationBytes*opCount
	delta0Neg, delta0Mag := decodeInt128(data[footerOffset : footerOffset+16])
	delta1Neg, delta1Mag := decodeInt128(data[footerOffset+16 : footerOffset+32])

	return &ParsedSetBatchLog{
		Owner:      owner,
		Token0:     token0,
		Token1:     token1,
		Operations: ops,
		HasPlaced:  hasPlaced,
		Delta0Neg:  delta0Neg,
		Delta0Mag:  delta0Mag,
		Delta1Neg:  delta1Neg,
		Delta1Mag:  delta1Mag,
	}, nil
}

func parseSetOperation(opBytes []byte) (ParsedSetOperation, error) {
	var salt [32]byte
	copy(salt[:], opBytes[0:32])

	params := opBytes[32:64]
	// SetParameters: reserved bits [137..255] must be zero (bytes [0..13] == 0 and params[14] &^ 0x01 == 0).
	for i := range 14 {
		if params[i] != 0 {
			return ParsedSetOperation{}, fmt.Errorf("%w: dirty SetParameters reserved bits", ErrInvalidLog)
		}
	}
	if params[14]&^0x01 != 0 {
		return ParsedSetOperation{}, fmt.Errorf("%w: dirty SetParameters side bit", ErrInvalidLog)
	}
	isToken1 := (params[14] & 0x01) != 0
	level := decodeInt24(params[15:18])
	var size uint256.Int
	size.SetBytes(params[18:32])

	result := opBytes[64:96]
	// SetResult: reserved bits [249..255] must be zero (result[0] &^ 0x01 == 0).
	if result[0]&^0x01 != 0 {
		return ParsedSetOperation{}, fmt.Errorf("%w: dirty SetResult reserved bits", ErrInvalidLog)
	}
	placed := (result[0] & 0x01) != 0
	previousLevel := decodeInt24(result[1:4])
	var removed, filled uint256.Int
	removed.SetBytes(result[4:18])
	filled.SetBytes(result[18:32])

	if !IsValidLevel(previousLevel) {
		return ParsedSetOperation{}, fmt.Errorf("%w: invalid SetResult previousLevel %d", ErrInvalidLog, previousLevel)
	}
	if placed {
		if size.IsZero() {
			return ParsedSetOperation{}, fmt.Errorf("%w: SetResult placed with zero size", ErrInvalidLog)
		}
		if !IsValidLevel(level) {
			return ParsedSetOperation{}, fmt.Errorf("%w: invalid SetParameters placed level %d", ErrInvalidLog, level)
		}
	}

	return ParsedSetOperation{
		Salt:          salt,
		IsToken1:      isToken1,
		Level:         level,
		Size:          size,
		Placed:        placed,
		PreviousLevel: previousLevel,
		Removed:       removed,
		Filled:        filled,
	}, nil
}

// ApplyParsedLog mutates extra's resting level depths to reflect a LimitOrders event on (token0, token1).
// Changes past the tail of a truncated side are skipped. Any drift (missing level depth, unconsumed take fill, or a
// truncated side left without levels) returns an error so PoolTracker can immediately fall back to a full pinned RPC snapshot.
func ApplyParsedLog(extra *Extra, token0, token1 common.Address, parsed *ParsedLog) error {
	if extra == nil || !extra.Tracked {
		return ErrUntrackedState
	}
	if parsed.Token0 != token0 || parsed.Token1 != token1 {
		return nil
	}

	switch parsed.Kind {
	case LogKindSetBatch:
		for i := range parsed.SetBatch.Operations {
			op := &parsed.SetBatch.Operations[i]
			if !op.Removed.IsZero() {
				if err := subLevelDepth(extra, op.IsToken1, op.PreviousLevel, &op.Removed); err != nil {
					return err
				}
			}
			if op.Placed {
				if err := addLevelDepth(extra, op.IsToken1, op.Level, &op.Size); err != nil {
					return err
				}
			}
		}
		return nil

	case LogKindTake:
		return drainTakeLevels(extra, parsed.Take)

	default:
		return ErrInvalidLog
	}
}

func addLevelDepth(extra *Extra, isToken1 bool, level int32, delta *uint256.Int) error {
	levels, truncated := sideRef(extra, isToken1)
	if *truncated {
		if len(*levels) == 0 {
			return ErrTruncatedBook
		}
		if beyondTruncatedTail(isToken1, level, (*levels)[len(*levels)-1].Level) {
			return nil // The tracked levels stay the best ones of the book.
		}
	}

	idx, found := findLevelIndex(*levels, isToken1, level)
	if found {
		cur := (*levels)[idx].Depth
		if cur == nil {
			cur = new(uint256.Int)
		}
		next := new(uint256.Int).Add(cur, delta)
		if next.Gt(maxLevelDepth) {
			return ErrBookStateDrift
		}
		(*levels)[idx].Depth = next
		return nil
	}

	if delta.Gt(maxLevelDepth) {
		return ErrBookStateDrift
	}
	*levels = slices.Insert(*levels, idx, Level{
		Level: level,
		Depth: delta.Clone(),
	})
	return nil
}

func subLevelDepth(extra *Extra, isToken1 bool, level int32, delta *uint256.Int) error {
	levels, truncated := sideRef(extra, isToken1)
	if *truncated {
		if len(*levels) == 0 {
			return ErrTruncatedBook
		}
		if beyondTruncatedTail(isToken1, level, (*levels)[len(*levels)-1].Level) {
			return nil // The tracked levels stay the best ones of the book.
		}
	}

	idx, found := findLevelIndex(*levels, isToken1, level)
	if !found || (*levels)[idx].Depth == nil || (*levels)[idx].Depth.Lt(delta) {
		return ErrBookStateDrift
	}

	next := new(uint256.Int).Sub((*levels)[idx].Depth, delta)
	if next.IsZero() {
		*levels = slices.Delete(*levels, idx, idx+1)
		if *truncated && len(*levels) == 0 {
			return ErrTruncatedBook
		}
		return nil
	}

	(*levels)[idx].Depth = next
	return nil
}

func drainTakeLevels(extra *Extra, take *ParsedTakeLog) error {
	if take.FilledTotal.IsZero() {
		return nil
	}
	levels, truncated := sideRef(extra, take.BookSideIsToken1)
	if *truncated && len(*levels) == 0 {
		return ErrTruncatedBook
	}

	var remaining uint256.Int
	remaining.Set(&take.FilledTotal)

	src := *levels
	dst := make([]Level, 0, len(src))
	for _, entry := range src {
		if entry.Depth == nil || entry.Depth.IsZero() {
			continue
		}
		if !remaining.IsZero() && inTakeWindow(take.BookSideIsToken1, entry.Level, take.StartLevel, take.LimitLevel) {
			if !entry.Depth.Gt(&remaining) {
				remaining.Sub(&remaining, entry.Depth)
				continue
			}
			left := new(uint256.Int).Sub(entry.Depth, &remaining)
			remaining.Clear()
			dst = append(dst, Level{Level: entry.Level, Depth: left})
			continue
		}
		dst = append(dst, entry)
	}

	if !remaining.IsZero() {
		if *truncated {
			return ErrTruncatedBook
		}
		return ErrBookStateDrift
	}
	if *truncated && len(dst) == 0 {
		return ErrTruncatedBook
	}

	*levels = dst
	return nil
}

func sideRef(extra *Extra, isToken1 bool) (*[]Level, *bool) {
	if isToken1 {
		return &extra.Bids, &extra.BidsTruncated
	}
	return &extra.Asks, &extra.AsksTruncated
}

func beyondTruncatedTail(isToken1 bool, level, tailLevel int32) bool {
	if isToken1 {
		return level < tailLevel
	}
	return level > tailLevel
}

func inTakeWindow(bookSideIsToken1 bool, level, startLevel, limitLevel int32) bool {
	if bookSideIsToken1 {
		return level <= startLevel && level >= limitLevel
	}
	return level >= startLevel && level <= limitLevel
}

// findLevelIndex binary-searches levels in price order (ascending for asks, descending for bids).
func findLevelIndex(levels []Level, isToken1 bool, target int32) (int, bool) {
	return slices.BinarySearchFunc(levels, target, func(e Level, t int32) int {
		if isToken1 {
			switch {
			case e.Level > t:
				return -1
			case e.Level < t:
				return 1
			default:
				return 0
			}
		}
		switch {
		case e.Level < t:
			return -1
		case e.Level > t:
			return 1
		default:
			return 0
		}
	})
}

func decodeInt24(b []byte) int32 {
	raw := uint32(b[0])<<16 | uint32(b[1])<<8 | uint32(b[2])
	if raw&0x80_0000 != 0 {
		return int32(raw | 0xff00_0000)
	}
	return int32(raw)
}

func decodeInt128(b []byte) (neg bool, mag uint256.Int) {
	mag.SetBytes(b)
	if b[0]&0x80 == 0 {
		return false, mag
	}
	// Two's-complement 128-bit magnitude: (~x + 1) & ((1 << 128) - 1).
	mag[0] = ^mag[0]
	mag[1] = ^mag[1]
	mag[2] = 0
	mag[3] = 0
	var carry uint256.Int
	carry.AddUint64(&mag, 1)
	if carry[2] != 0 {
		// int128.min (-2^127) has magnitude 2^127, which fits in mag[1] bit 63 (no carry into limb 2).
		carry[2] = 0
	}
	return true, carry
}
