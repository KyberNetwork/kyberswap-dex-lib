package tracker

import (
	"encoding/hex"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/unipool/v3/internal/unipoolv3"
)

// Hash is a 32-byte block hash, transaction hash, log topic or codehash.
type Hash [32]byte

// String is the lowercase 0x-hex spelling.
func (h Hash) String() string { return "0x" + hex.EncodeToString(h[:]) }

// BlockRef is one block as the tracker pins it: every read of a snapshot or a refresh names Hash (EIP-1898's
// {"blockHash": …, "requireCanonical": true}), Number and Timestamp become the State's ReadAt, ParentHash links it
// to the block before (a reorg breaks the link).
type BlockRef struct {
	Number     uint64
	Hash       Hash
	ParentHash Hash
	Timestamp  uint64
}

// BlockID selects the block a snapshot is read at: exactly one of a number, a hash or a tag ("finalized", "safe",
// "latest"). It is resolved to a BlockRef by one header read; everything after names that BlockRef's hash.
type BlockID struct {
	Number uint64
	Hash   Hash
	Tag    string
}

// AtNumber, AtHash and AtTag build a BlockID.
func AtNumber(n uint64) BlockID { return BlockID{Number: n} }
func AtHash(h Hash) BlockID     { return BlockID{Hash: h} }
func AtTag(tag string) BlockID  { return BlockID{Tag: tag} }

// Log is one log as eth_getLogs returns it.
type Log struct {
	Address     unipoolv3.Address
	Topics      []Hash
	Data        []byte
	BlockNumber uint64
	BlockHash   Hash
	TxHash      Hash
	TxIndex     uint64
	LogIndex    uint64
	// Removed is set on a log a reorg took back (eth_subscribe and go-ethereum's filters deliver those).
	Removed bool
}

// PairRef names a pair and where its history starts: the block of its PairCreated log (the snapshot reads the
// candidate ticks from the pair's logs since then).
type PairRef struct {
	Address       unipoolv3.Address
	CreationBlock uint64
}

// PairInfo is one PairCreated log of the factory, with the pins the lister checked at the
// block it read.
type PairInfo struct {
	Pair       unipoolv3.Address
	Token0     unipoolv3.Address // in the creator's order, as the pair stores it (not sorted)
	Token1     unipoolv3.Address
	Tier       uint32 // uint24
	Salt       uint256.Int
	TotalPairs uint64
	Block      uint64
	BlockHash  Hash
	TxHash     Hash
	// Implementation is the beacon's implementation at the block the lister checked; Supported says whether it is
	// one of Config.Implementations (a pair on another one is listed, never simulated).
	Implementation unipoolv3.Address
	Supported      bool
}

// Ref is the PairRef of a listed pair.
func (p PairInfo) Ref() PairRef { return PairRef{Address: p.Pair, CreationBlock: p.Block} }

// Snapshot is one pair's exact State at one block, with what proves where it comes from. It holds no pointer into
// the tracker: copying it (State.Clone for the slices) is a deep copy, the unit an integrator stores and hands to a
// simulator.
type Snapshot struct {
	ChainID        uint64
	Pair           PairRef
	Block          BlockRef
	Implementation Implementation
	// State is the pair's state at Block: State.ReadAt is {Block.Number, Block.Timestamp}, State.Tx is empty.
	State unipoolv3.State
	// Scan is what the read learnt from the pair's logs up to Block: handed to the next ReadSince, it spares that
	// read the logs it covers.
	Scan LogScan
}

// Clone returns a deep copy.
func (s *Snapshot) Clone() *Snapshot {
	c := *s
	c.State = s.State.Clone()
	c.Scan.Ticks = slices.Clone(s.Scan.Ticks)
	return &c
}

// LogScan is what a read learnt from the pair's tick-naming logs: Ticks are every tick those logs name from the
// pair's creation block up to block Block, whose hash is Hash, ascending, each once.
type LogScan struct {
	Block uint64
	Hash  Hash
	Ticks []int32
}

// Stats counts what a read cost: JSON-RPC calls (each call of a batch counts one, as providers bill them), the
// BatchCall rounds (sequential: each needs the answers of the one before), and the storage slots read.
type Stats struct {
	Calls  int
	Rounds int
	Slots  int
	Logs   int
	// LogsFrom is the first block the candidate query covered: the pair's creation block when the read covered its
	// whole history.
	LogsFrom uint64
}

// Errors the tracker returns (wrapped with context; errors.Is matches them).
var (
	// ErrImplementation: the pair's beacon serves an implementation that is not in Config.Implementations, or its
	// code is not the pinned codehash. Its state is never handed to the simulator.
	ErrImplementation = errors.New("tracker: implementation not supported")
	// ErrProxy: the address is not a pair proxy of the configured beacon (its runtime codehash is not
	// Config.ProxyCodehash, or its ERC-1967 beacon slot names another beacon).
	ErrProxy = errors.New("tracker: not a pair proxy of the configured beacon")

	// ErrIncomplete: a tick holds storage that neither a bitmap, a cell nor a log of the pair names: the candidates are incomplete, so the State would be.
	ErrIncomplete = errors.New("tracker: candidate ticks incomplete")
	// ErrBitmap: a bitmap's three levels break UniPoolBitmap's invariant (top bit ⟺ mid word ≠ 0 outside HOME,
	// mid bit ⟺ map word ≠ 0, HOME never in top).
	ErrBitmap = errors.New("tracker: bitmap invariant broken")
	// ErrReorg: the block a refresh starts from is no longer canonical (a header's ParentHash or a
	// requireCanonical read says so).
	ErrReorg = errors.New("tracker: reorg")
	// ErrBehindScan: the block a ReadSince resolves is below the block its log scan ends at (the node is behind the
	// one the scan was read from); no storage is read.
	ErrBehindScan = errors.New("tracker: block below the log scan's")
	// ErrRange: a stored field does not fit its State field (a tickVersion past 2^64).
	ErrRange = errors.New("tracker: value out of range")
	// ErrNotBuilt marks an API declared and not built yet.
	ErrNotBuilt = errors.New("tracker: not built yet")
)

// --- hex and quantity helpers ---

func hexQuantity(n uint64) string { return "0x" + strconv.FormatUint(n, 16) }

func hexSlot(s *uint256.Int) string {
	b := s.Bytes32()
	return "0x" + hex.EncodeToString(b[:])
}

func hexAddress(a unipoolv3.Address) string { return "0x" + hex.EncodeToString(a[:]) }

func parseQuantity(s string) (uint64, error) {
	if !strings.HasPrefix(s, "0x") {
		return 0, fmt.Errorf("quantity %q: no 0x", s)
	}
	return strconv.ParseUint(s[2:], 16, 64)
}

func parseWord(s string) (uint256.Int, error) {
	var w uint256.Int
	if !strings.HasPrefix(s, "0x") {
		return w, fmt.Errorf("word %q: no 0x", s)
	}
	h := strings.TrimLeft(s[2:], "0")
	if h == "" {
		return w, nil
	}
	if len(h) > 64 {
		return w, fmt.Errorf("word %q: more than 32 bytes", s)
	}
	if len(h)%2 == 1 {
		h = "0" + h
	}
	b, err := hex.DecodeString(h)
	if err != nil {
		return w, fmt.Errorf("word %q: %w", s, err)
	}
	w.SetBytes(b)
	return w, nil
}

func parseHash(s string) (Hash, error) {
	var h Hash
	if len(s) != 66 || !strings.HasPrefix(s, "0x") {
		return h, fmt.Errorf("hash %q", s)
	}
	_, err := hex.Decode(h[:], []byte(s[2:]))
	return h, err
}

func parseBytes(s string) ([]byte, error) {
	if !strings.HasPrefix(s, "0x") {
		return nil, fmt.Errorf("data %q: no 0x", s)
	}
	return hex.DecodeString(s[2:])
}

// ParseAddress reads a 0x-hex address, either case.
func ParseAddress(s string) (unipoolv3.Address, error) {
	var a unipoolv3.Address
	if len(s) != 42 || !strings.HasPrefix(s, "0x") {
		return a, fmt.Errorf("address %q", s)
	}
	_, err := hex.Decode(a[:], []byte(strings.ToLower(s[2:])))
	return a, err
}

// MustAddress is ParseAddress for constants.
func MustAddress(s string) unipoolv3.Address {
	a, err := ParseAddress(s)
	if err != nil {
		panic(err)
	}
	return a
}

// MustHash reads a 0x-hex 32-byte value for constants.
func MustHash(s string) Hash {
	h, err := parseHash(strings.ToLower(s))
	if err != nil {
		panic(err)
	}
	return h
}
