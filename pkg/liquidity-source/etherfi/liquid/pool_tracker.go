package liquid

import (
	"context"
	"math/big"
	"time"

	"github.com/holiman/uint256"

	"github.com/KyberNetwork/ethrpc"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/ethclient/gethclient"
	"github.com/goccy/go-json"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	pooltrack "github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool/tracker"
)

type PoolTracker struct {
	ethrpcClient *ethrpc.Client
}

var _ = pooltrack.RegisterFactoryE0(DexType, NewPoolTracker)

func NewPoolTracker(ethrpcClient *ethrpc.Client) *PoolTracker {
	return &PoolTracker{
		ethrpcClient: ethrpcClient,
	}
}

func (t *PoolTracker) GetNewPoolState(
	ctx context.Context,
	p entity.Pool,
	params pool.GetNewPoolStateParams,
) (entity.Pool, error) {
	return t.getNewPoolState(ctx, p, params, nil)
}

func (t *PoolTracker) GetNewPoolStateWithOverrides(
	ctx context.Context,
	p entity.Pool,
	params pool.GetNewPoolStateWithOverridesParams,
) (entity.Pool, error) {
	return t.getNewPoolState(ctx, p, pool.GetNewPoolStateParams{Logs: params.Logs}, params.Overrides)
}

func (t *PoolTracker) getNewPoolState(
	ctx context.Context,
	p entity.Pool,
	_ pool.GetNewPoolStateParams,
	overrides map[common.Address]gethclient.OverrideAccount,
) (entity.Pool, error) {
	var staticExtra StaticExtra
	if err := json.Unmarshal([]byte(p.StaticExtra), &staticExtra); err != nil {
		return p, err
	}

	req := t.ethrpcClient.NewRequest().SetContext(ctx)
	if overrides != nil {
		req.SetOverrides(overrides)
	}

	// Fetch teller related data
	var (
		accountant     common.Address
		assetData      = make([]Asset, len(p.Tokens)-1)
		isTellerPaused bool
		shareLock      uint64
	)

	req.AddCall(&ethrpc.Call{
		ABI:    tellerABI,
		Target: staticExtra.Teller.String(),
		Method: "accountant",
		Params: []any{},
	}, []any{&accountant})

	req.AddCall(&ethrpc.Call{
		ABI:    tellerABI,
		Target: staticExtra.Teller.String(),
		Method: "isPaused",
		Params: []any{},
	}, []any{&isTellerPaused})

	if staticExtra.SimpleTeller {
		req.AddCall(&ethrpc.Call{
			ABI:    tellerABI,
			Target: staticExtra.Teller.String(),
			Method: "shareLockPeriod",
		}, []any{&shareLock})
	}

	for i, token := range p.Tokens[1:] {
		if staticExtra.SimpleTeller {
			// No assetData on this teller; a supported asset is depositable, with no share premium.
			req.AddCall(&ethrpc.Call{
				ABI:    tellerABI,
				Target: staticExtra.Teller.String(),
				Method: "isSupported",
				Params: []any{common.HexToAddress(token.Address)},
			}, []any{&assetData[i].AllowDeposits})
			continue
		}
		req.AddCall(&ethrpc.Call{
			ABI:    tellerABI,
			Target: staticExtra.Teller.String(),
			Method: "assetData",
			Params: []any{common.HexToAddress(token.Address)},
		}, []any{&assetData[i]})
	}

	firstResp, err := req.TryBlockAndAggregate()
	if err != nil {
		return p, err
	}

	// Fetch accountant related data
	var rateInQuote = make([]*uint256.Int, len(p.Tokens)-1)

	req = t.ethrpcClient.NewRequest().SetContext(ctx)
	if overrides != nil {
		req.SetOverrides(overrides)
	}

	for i, token := range p.Tokens[1:] {
		req.AddCall(&ethrpc.Call{
			ABI:    accountantABI,
			Target: accountant.String(),
			Method: "getRateInQuoteSafe",
			Params: []any{common.HexToAddress(token.Address)},
		}, []any{&rateInQuote[i]})
	}

	// Keep both batches at the same block so the accountant data matches the
	// teller data returned by the first batch.
	req.SetBlockNumber(firstResp.BlockNumber)
	secondResp, err := req.TryBlockAndAggregate()
	if err != nil {
		return p, err
	}

	// Update pool extra data
	extra := Extra{
		IsTellerPaused:  isTellerPaused,
		ShareLockPeriod: shareLock,
		AssetData:       assetData,
		RateInQuote:     rateInQuote,
	}
	extraBytes, err := json.Marshal(extra)
	if err != nil {
		return p, err
	}

	p.Extra = string(extraBytes)
	p.BlockNumber = finalBlockNumber(firstResp.BlockNumber, secondResp.BlockNumber)
	p.Timestamp = time.Now().Unix()

	return p, nil
}

func finalBlockNumber(first, second *big.Int) uint64 {
	if second != nil {
		return second.Uint64()
	}
	if first != nil {
		return first.Uint64()
	}
	return 0
}
