package unipoolv3

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/KyberNetwork/ethrpc"
	"github.com/KyberNetwork/logger"
	"github.com/goccy/go-json"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/unipool/v3/internal/unipoolv3/tracker"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	pooltrack "github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool/tracker"
)

type PoolTracker struct {
	config  *Config
	reader  *tracker.Config
	newRPC  func() tracker.RPC
	nowUnix func() int64
}

var _ = pooltrack.RegisterFactoryCE(DexType, NewPoolTracker)

var (
	_ pool.IPoolTracker             = (*PoolTracker)(nil)
	_ pool.IPoolTrackerWithSchedule = (*PoolTracker)(nil)
)

func NewPoolTracker(config *Config, ethrpcClient *ethrpc.Client) (*PoolTracker, error) {
	reader, err := config.trackerConfig()
	if err != nil {
		return nil, err
	}
	return &PoolTracker{
		config:  config,
		reader:  reader,
		newRPC:  func() tracker.RPC { return batchRPC{client: ethrpcClient.GetETHClient().Client()} },
		nowUnix: func() int64 { return time.Now().Unix() },
	}, nil
}

// GetNewPoolState reads the pair's exact state at the node's latest block: every read names that block's hash,
// so the state is one block's storage. The pins are checked first: the address must be a pair proxy of the
// configured beacon, the beacon must serve the configured implementation, and that implementation's code must be
// the code this source ports. A pair failing a pin keeps no state (it is not quoted) until a later read passes.
func (t *PoolTracker) GetNewPoolState(ctx context.Context, p entity.Pool, _ pool.GetNewPoolStateParams) (entity.Pool,
	error) {
	start := time.Now()
	var static StaticExtra
	if err := json.Unmarshal([]byte(p.StaticExtra), &static); err != nil {
		return p, fmt.Errorf("static extra: %w", err)
	}
	pair, err := tracker.ParseAddress(p.Address)
	if err != nil {
		return p, err
	}
	snap, stats, err := tracker.Read(ctx, t.newRPC(), t.reader,
		tracker.PairRef{Address: pair, CreationBlock: static.CreationBlock}, tracker.AtTag("latest"))
	if errors.Is(err, tracker.ErrImplementation) || errors.Is(err, tracker.ErrProxy) {
		logger.WithFields(logger.Fields{"pool_id": p.Address, "err": err}).Warn("pair refused: not quoted")
		return t.refused(p)
	}
	if err != nil {
		return p, err
	}
	if p.BlockNumber > snap.Block.Number {
		logger.WithFields(logger.Fields{"pool_id": p.Address, "pool_block_number": p.BlockNumber,
			"data_block_number": snap.Block.Number}).Info("skip update: data block number is less than current pool block number")
		return p, nil
	}
	if len(p.Tokens) != 2 {
		return p, ErrInvalidToken
	}
	for i := range 2 {
		if got := addrStr(snap.State.Token[i].TokenAddress); !strings.EqualFold(got, p.Tokens[i].Address) {
			return p, fmt.Errorf("%w: token%d is %s, the pool lists %s", ErrInvalidToken, i, got, p.Tokens[i].Address)
		}
	}

	extraBytes, err := json.Marshal(Extra{State: docOf(&snap.State), Codehash: snap.Implementation.Codehash.String()})
	if err != nil {
		return p, err
	}
	p.Extra = string(extraBytes)
	p.Reserves = entity.PoolReserves{snap.State.Token[0].BalanceOf.Dec(), snap.State.Token[1].BalanceOf.Dec()}
	p.BlockNumber = snap.Block.Number
	p.Timestamp = t.nowUnix()

	logger.WithFields(logger.Fields{
		"pool_id":     p.Address,
		"block":       snap.Block.Number,
		"rpc_calls":   stats.Calls,
		"slots":       stats.Slots,
		"duration_ms": time.Since(start).Milliseconds(),
	}).Info("Finished getting new pool state")
	return p, nil
}

// refused drops the pool's state: a pair the tracker cannot vouch for is never quoted from an older read.
func (t *PoolTracker) refused(p entity.Pool) (entity.Pool, error) {
	extraBytes, err := json.Marshal(Extra{})
	if err != nil {
		return p, err
	}
	p.Extra = string(extraBytes)
	p.Reserves = entity.PoolReserves{"0", "0"}
	p.Timestamp = t.nowUnix()
	return p, nil
}

// NextUpdateAt asks for a re-read refreshSeconds after the last one, with or without a log of the pair: a token
// transfer to the pair and a beacon upgrade change what a swap does without one.
func (t *PoolTracker) NextUpdateAt(p entity.Pool) int64 { return p.Timestamp + refreshSeconds }
