package fraxswap

import (
	"context"
	"math/big"
	"time"

	"github.com/KyberNetwork/ethrpc"
	"github.com/KyberNetwork/logger"
	"github.com/ethereum/go-ethereum/common"
	"github.com/goccy/go-json"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	pooltrack "github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool/tracker"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/abi"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/bignumber"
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
		Reserve0: big.NewInt(0),
		Reserve1: big.NewInt(0),
	}

	var feeOutput = FeeOutput{
		Fee: big.NewInt(0),
	}

	var balances [2]*big.Int

	calls := d.ethrpcClient.NewRequest().SetContext(ctx)

	calls.AddCall(&ethrpc.Call{
		ABI:    pairABI,
		Target: p.Address,
		Method: poolMethodGetReserveAfterTwamm,
		Params: []any{big.NewInt(time.Now().Unix())},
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
		balances[0].Cmp(reserveAfterTwammOutput.Reserve0) < 0 || balances[1].Cmp(reserveAfterTwammOutput.Reserve1) < 0 {
		reserveAfterTwammOutput.Reserve0, reserveAfterTwammOutput.Reserve1 = bignumber.ZeroBI, bignumber.ZeroBI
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

	p.Reserves = entity.PoolReserves{extra.Reserve0.String(), extra.Reserve1.String()}
	p.Timestamp = time.Now().Unix()
	p.Extra = string(extraBytes)
	p.BlockNumber = resp.BlockNumber.Uint64()

	log.Infof("[Fraxswap] Finish getting new state of pool")

	return p, nil
}
