package fraxswap

import (
	"context"
	"time"

	"github.com/KyberNetwork/ethrpc"
	"github.com/KyberNetwork/logger"
	"github.com/ethereum/go-ethereum/common"
	"github.com/goccy/go-json"
	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	pooltrack "github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool/tracker"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/abi"
	big256 "github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/big256"
)

type PoolTracker struct {
	ethrpcClient *ethrpc.Client
}

var _ = pooltrack.RegisterFactoryE0(DexTypeFraxswap, NewPoolTracker)

func NewPoolTracker(ethrpcClient *ethrpc.Client) *PoolTracker {
	return &PoolTracker{
		ethrpcClient: ethrpcClient,
	}
}

func (d *PoolTracker) GetNewPoolState(
	ctx context.Context,
	p entity.Pool,
	_ pool.GetNewPoolStateParams,
) (entity.Pool, error) {
	log := logger.WithFields(logger.Fields{
		"poolAddress": p.Address,
	})
	log.Infof("[Fraxswap] Start updating state ...")

	var reserveAfterTwammOutput = ReserveAfterTwammOutput{
		Reserve0: new(uint256.Int),
		Reserve1: new(uint256.Int),
	}

	var feeOutput = FeeOutput{
		Fee: new(uint256.Int),
	}

	var balances [2]*uint256.Int

	calls := d.ethrpcClient.NewRequest().SetContext(ctx)

	calls.AddCall(&ethrpc.Call{
		ABI:    pairABI,
		Target: p.Address,
		Method: poolMethodGetReserveAfterTwamm,
		Params: []any{uint256.NewInt(uint64(time.Now().Unix()))},
	}, []any{&reserveAfterTwammOutput})

	calls.AddCall(&ethrpc.Call{
		ABI:    pairABI,
		Target: p.Address,
		Method: poolMethodFee,
		Params: nil,
	}, []any{&feeOutput})

	for i := range balances {
		calls.AddCall(&ethrpc.Call{
			ABI:    abi.Erc20ABI,
			Target: p.Tokens[i].Address,
			Method: abi.Erc20BalanceOfMethod,
			Params: []any{common.HexToAddress(p.Address)},
		}, []any{&balances[i]})
	}

	resp, err := calls.TryBlockAndAggregate()
	if err != nil {
		log.WithFields(logger.Fields{
			"error": err,
		}).Errorf("[Fraxswap] failed to aggregate to get pool data")

		return entity.Pool{}, err
	}

	// A healthy pair holds its reserves plus TWAMM funds. A short one (or an unreadable balance) cannot swap:
	// fraxtal 0x70a28825… reports reserve0 = 2^112-2 and holds none of it.
	if balances[0] == nil || balances[1] == nil ||
		balances[0].Lt(reserveAfterTwammOutput.Reserve0) || balances[1].Lt(reserveAfterTwammOutput.Reserve1) {
		reserveAfterTwammOutput.Reserve0, reserveAfterTwammOutput.Reserve1 = big256.U0, big256.U0
	}

	extra := Extra{
		Reserve0: reserveAfterTwammOutput.Reserve0,
		Reserve1: reserveAfterTwammOutput.Reserve1,
		Fee:      feeOutput.Fee,
	}
	extraBytes, err := json.Marshal(extra)
	if err != nil {
		log.WithFields(logger.Fields{
			"error": err,
		}).Error("failed to marshal extra data")

		return entity.Pool{}, err
	}

	p.Reserves = entity.PoolReserves{extra.Reserve0.Dec(), extra.Reserve1.Dec()}
	p.Timestamp = time.Now().Unix()
	p.Extra = string(extraBytes)
	p.BlockNumber = resp.BlockNumber.Uint64()

	log.Infof("[Fraxswap] Finish getting new state of pool")

	return p, nil
}
