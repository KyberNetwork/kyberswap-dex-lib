package unipoolv3

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/KyberNetwork/ethrpc"
	"github.com/KyberNetwork/logger"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/goccy/go-json"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	sdk "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/unipool/v3/internal/unipoolv3"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/unipool/v3/internal/unipoolv3/tracker"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	pooltrack "github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool/tracker"
)

type PoolTracker struct {
	config *Config
	reader *tracker.Reader
}

var _ = pooltrack.RegisterFactoryCE(DexType, NewPoolTracker)

var (
	_ pool.IPoolTracker             = (*PoolTracker)(nil)
	_ pool.IPoolTrackerWithSchedule = (*PoolTracker)(nil)
)

func NewPoolTracker(config *Config, ethrpcClient *ethrpc.Client) (*PoolTracker, error) {
	if err := config.validate(); err != nil {
		return nil, err
	}
	if ethrpcClient == nil || ethrpcClient.GetETHClient() == nil {
		return nil, errors.New("unipool-v3: missing RPC client")
	}
	return &PoolTracker{
		config: config,
		reader: tracker.NewReader(ethrpcClient.GetETHClient().Client(), common.HexToAddress(config.BeaconAddress),
			common.HexToHash(sdk.ImplementationCodehash), common.HexToHash(sdk.ProxyCodehash)),
	}, nil
}

// GetNewPoolState reads the pair's whole swap state at the node's latest block, resuming from the pool's last read. A
// pair whose own code is not the beacon proxy, or whose beacon serves code this source does not port, loses its state,
// and is not quoted until a later read finds the ported code again.
func (t *PoolTracker) GetNewPoolState(ctx context.Context, p entity.Pool, _ pool.GetNewPoolStateParams) (entity.Pool,
	error) {
	lg := logger.WithFields(logger.Fields{"dexId": t.config.DexID, "pool": p.Address})
	start := time.Now()
	var static StaticExtra
	if err := json.Unmarshal([]byte(p.StaticExtra), &static); err != nil {
		return p, err
	}
	var extra Extra
	if err := json.Unmarshal([]byte(p.Extra), &extra); err != nil {
		return p, err
	}
	var last *tracker.Snapshot
	if extra.State != nil && extra.Codehash == sdk.ImplementationCodehash {
		last = &tracker.Snapshot{State: *extra.State, BlockHash: extra.BlockHash}
	}

	snap, err := t.reader.Read(ctx, tracker.Pair{Address: common.HexToAddress(p.Address),
		CreationBlock: static.CreationBlock}, last)
	if errors.Is(err, tracker.ErrBehind) {
		lg.WithFields(logger.Fields{"err": err}).Info("skip update")
		return p, nil
	} else if errors.Is(err, tracker.ErrImplementation) {
		lg.WithFields(logger.Fields{"err": err}).Warn("pair not quoted")
		extra, p.Reserves = Extra{}, entity.PoolReserves{"0", "0"}
	} else if err != nil {
		return p, err
	} else {
		for i := range snap.State.Token {
			token := snap.State.Token[i].TokenAddress
			if len(p.Tokens) != 2 || !strings.EqualFold(p.Tokens[i].Address, hexutil.Encode(token[:])) {
				return p, fmt.Errorf("%w: token%d is %s", ErrInvalidToken, i, token)
			}
		}
		extra = Extra{State: &snap.State, BlockHash: snap.BlockHash, Codehash: sdk.ImplementationCodehash,
			TokenGasSkew: t.config.pairGasSkew(p.Tokens)}
		p.Reserves = entity.PoolReserves{snap.State.Token[0].BalanceOf.Dec(), snap.State.Token[1].BalanceOf.Dec()}
		p.BlockNumber = snap.State.ReadAt.Number
	}
	extraBytes, err := json.Marshal(extra)
	if err != nil {
		return p, err
	}
	p.Extra = string(extraBytes)
	p.Timestamp = time.Now().Unix()
	lg.WithFields(logger.Fields{"block": p.BlockNumber, "duration_ms": time.Since(start).Milliseconds()}).
		Info("Finished getting new pool state")
	return p, nil
}

// NextUpdateAt asks for a re-read refreshSeconds after the last one, with or without a log of the pair.
func (t *PoolTracker) NextUpdateAt(p entity.Pool) int64 { return p.Timestamp + refreshSeconds }
