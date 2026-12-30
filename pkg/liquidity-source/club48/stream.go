// Package club48 reads the live maker quotes of the 48club builder (BSC) as conditional state.
// 48club only pushes: a WebSocket subscription sends a full snapshot every ~100ms (the one-shot
// pamm_getPammStateOverrides is not served), so one Stream per URL and key keeps the last frames.
package club48

import (
	"context"
	"math/big"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/KyberNetwork/logger"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/ethclient/gethclient"
	"github.com/ethereum/go-ethereum/rpc"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/conditional"
)

// DefaultMaxAge is how old a frame may be and still be used; frames arrive every ~100ms.
const DefaultMaxAge = 2 * time.Second

// Config is the builder WebSocket endpoint and the API key sent as x-48-api-key.
type Config struct {
	URL    string `json:"url"`
	APIKey string `json:"apiKey,omitempty"`
}

type frame struct {
	BlockNumber uint64 `json:"blockNumber"`
	Venues      []struct {
		Overrides map[common.Address]map[common.Hash]common.Hash `json:"overrides"`
	} `json:"venues"`
}

type snapshot struct {
	state conditional.State
	at    time.Time
}

// keptBlocks is how many block numbers a Stream keeps the last frame of: a node that shows its head late still finds
// the frame for the block after it.
const keptBlocks = 3

// Stream keeps the latest frame of each of the last keptBlocks block numbers of one subscription, the newest first.
type Stream struct {
	cfg  Config
	last atomic.Pointer[[]snapshot]
}

var (
	streamsMu sync.Mutex
	streams   = map[Config]*Stream{}
)

// Shared returns the Stream of cfg, starting it on first use. It lives as long as the process
// and reconnects with backoff. An empty URL returns nil.
func Shared(cfg Config) *Stream {
	if cfg.URL == "" {
		return nil
	}
	streamsMu.Lock()
	defer streamsMu.Unlock()
	s := streams[cfg]
	if s == nil {
		s = &Stream{cfg: cfg}
		streams[cfg] = s
		go s.run()
	}
	return s
}

// State returns the latest frame, or an empty State when none arrived within maxAge. Overrides of
// all routers are merged; the freshest quote per slot is already resolved by the builder.
func (s *Stream) State(maxAge time.Duration) conditional.State {
	if frames := s.Frames(maxAge); len(frames) > 0 {
		return frames[0]
	}
	return conditional.State{}
}

// Frames returns the latest frame of each block number kept that arrived within maxAge, the newest first.
func (s *Stream) Frames(maxAge time.Duration) (frames []conditional.State) {
	if s == nil {
		return nil
	}
	if kept := s.last.Load(); kept != nil {
		for _, snap := range *kept {
			if time.Since(snap.at) <= maxAge {
				frames = append(frames, snap.state)
			}
		}
	}
	return frames
}

// keep takes f in place of the frame kept for its block number. A late frame of an older block goes behind the newer
// ones, and one past DefaultMaxAge holds no place. Only serve calls it.
func (s *Stream) keep(f frame) {
	kept := []snapshot{{state: toState(f), at: time.Now()}}
	if last := s.last.Load(); last != nil {
		for _, snap := range *last {
			if snap.state.BlockNumber.Uint64() != f.BlockNumber && time.Since(snap.at) <= DefaultMaxAge {
				kept = append(kept, snap)
			}
		}
	}
	slices.SortFunc(kept, func(a, b snapshot) int { return b.state.BlockNumber.Cmp(a.state.BlockNumber) })
	kept = kept[:min(len(kept), keptBlocks)]
	s.last.Store(&kept)
}

func (s *Stream) run() {
	backoff := time.Second
	for {
		if s.serve() {
			backoff = time.Second
		}
		time.Sleep(backoff)
		backoff = min(backoff*2, 30*time.Second)
	}
}

// serve runs one connection until it fails; it reports whether any frame arrived.
func (s *Stream) serve() (gotFrame bool) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var opts []rpc.ClientOption
	if s.cfg.APIKey != "" {
		opts = append(opts, rpc.WithHeader("x-48-api-key", s.cfg.APIKey))
	}
	client, err := rpc.DialOptions(ctx, s.cfg.URL, opts...)
	if err != nil {
		logger.WithFields(logger.Fields{"error": err.Error()}).Warn("club48: dial failed")
		return false
	}
	defer client.Close()
	ch := make(chan frame, 16)
	sub, err := client.Subscribe(ctx, "pamm", ch, "subscribeNewQuotesV1",
		struct {
			Routers []string `json:"routers"`
		}{}) // empty = every router
	if err != nil {
		logger.WithFields(logger.Fields{"error": err.Error()}).Warn("club48: subscribe failed")
		return false
	}
	defer sub.Unsubscribe()
	for {
		select {
		case f := <-ch:
			s.keep(f)
			gotFrame = true
		case err := <-sub.Err():
			if err != nil {
				logger.WithFields(logger.Fields{"error": err.Error()}).Warn("club48: stream closed")
			}
			return gotFrame
		}
	}
}

func toState(f frame) conditional.State {
	overrides := make(map[common.Address]gethclient.OverrideAccount)
	for _, v := range f.Venues {
		for addr, slots := range v.Overrides {
			acct, ok := overrides[addr]
			if !ok {
				acct.StateDiff = make(map[common.Hash]common.Hash, len(slots))
			}
			for k, val := range slots {
				acct.StateDiff[k] = val
			}
			overrides[addr] = acct
		}
	}
	return conditional.State{Overrides: overrides, BlockNumber: new(big.Int).SetUint64(f.BlockNumber), PinNumber: true}
}
