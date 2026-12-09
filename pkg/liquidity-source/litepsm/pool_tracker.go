package litepsm

import (
	"context"
	"math/big"
	"strings"
	"time"

	"github.com/KyberNetwork/ethrpc"
	"github.com/KyberNetwork/logger"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/ethereum/go-ethereum/ethclient/gethclient"
	"github.com/goccy/go-json"
	"github.com/samber/lo"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	sourcePool "github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	pooltrack "github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool/tracker"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/abi"
	big256 "github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/big256"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/bignumber"
)

type PoolTracker struct {
	cfg          *Config
	ethrpcClient *ethrpc.Client
}

var _ = pooltrack.RegisterFactoryCE0(DexTypeLitePSM, NewPoolTracker)

func NewPoolTracker(cfg *Config, ethrpcClient *ethrpc.Client) *PoolTracker {
	return &PoolTracker{
		cfg:          cfg,
		ethrpcClient: ethrpcClient,
	}
}

func (t *PoolTracker) GetNewPoolState(
	ctx context.Context,
	p entity.Pool,
	params sourcePool.GetNewPoolStateParams,
) (entity.Pool, error) {
	return t.getNewPoolState(ctx, p, params, nil)
}

func (t *PoolTracker) GetNewPoolStateWithOverrides(
	ctx context.Context,
	p entity.Pool,
	params sourcePool.GetNewPoolStateWithOverridesParams,
) (entity.Pool, error) {
	return t.getNewPoolState(ctx, p, sourcePool.GetNewPoolStateParams{Logs: params.Logs}, params.Overrides)
}

func (t *PoolTracker) getNewPoolState(
	ctx context.Context,
	pool entity.Pool,
	_ sourcePool.GetNewPoolStateParams,
	overrides map[common.Address]gethclient.OverrideAccount,
) (entity.Pool, error) {
	defer func(startTime time.Time) {
		logger.
			WithFields(logger.Fields{
				"exchange": pool.Exchange,
				"address":  pool.Address,
				"duration": time.Since(startTime).Milliseconds(),
			}).
			Info("finished GetNewPoolState")
	}(time.Now())

	reserves, extra, blockNumber, err := t.fetchRPCData(ctx, &pool, overrides)
	if err != nil {
		logger.WithFields(logger.Fields{
			"exchange": pool.Exchange,
			"error":    err,
		}).Error("get psm error")
		return entity.Pool{}, err
	}

	extraBytes, err := json.Marshal(extra)
	if err != nil {
		logger.WithFields(logger.Fields{
			"exchange": pool.Exchange,
			"error":    err,
		}).Error("can not marshal extra")
		return entity.Pool{}, err
	}

	pool.Reserves = []string{reserves[0].String(), reserves[1].String()}
	pool.Extra = string(extraBytes)
	pool.Timestamp = time.Now().Unix()
	// Stamp the block the state was read at. PSM wrapper pools emit no swap event under
	// their own address, so the log-driven update path never sets BlockNumber for them;
	// without this an interval refresh would leave BlockNumber at 0 and downstream
	// staleness guards would treat the pool as inactive. When this update IS log-driven,
	// the caller overwrites BlockNumber with the triggering log's block, which is finer.
	if blockNumber > 0 {
		pool.BlockNumber = blockNumber
	}
	return pool, nil
}

func (t *PoolTracker) fetchRPCData(
	ctx context.Context,
	pool *entity.Pool,
	overrides map[common.Address]gethclient.OverrideAccount,
) ([]*big.Int, *Extra, uint64, error) {
	var staticExtra StaticExtra
	if err := json.Unmarshal([]byte(pool.StaticExtra), &staticExtra); err != nil {
		logger.WithFields(logger.Fields{
			"exchange": pool.Exchange,
			"error":    err,
		}).Error("can not unmarshal static extra")
		return nil, nil, 0, err
	}

	psm := common.HexToAddress(pool.Address)
	var tIn, tOut *big.Int
	reserves := make([]*big.Int, 2)
	req := t.ethrpcClient.NewRequest().SetContext(ctx).SetOverrides(overrides).AddCall(&ethrpc.Call{
		ABI:    LitePSMABI,
		Target: pool.Address,
		Method: litePSMMethodTIn,
	}, []any{&tIn}).AddCall(&ethrpc.Call{
		ABI:    LitePSMABI,
		Target: pool.Address,
		Method: litePSMMethodTOut,
	}, []any{&tOut}).AddCall(&ethrpc.Call{
		ABI:    abi.Erc20ABI,
		Target: pool.Tokens[1].Address,
		Method: abi.Erc20BalanceOfMethod,
		Params: []any{*lo.CoalesceOrEmpty(staticExtra.Pocket, staticExtra.GemJoin, &psm)},
	}, []any{&reserves[1]})
	if !staticExtra.IsMint {
		innerDai := pool.Tokens[0].Address
		if staticExtra.Dai != nil {
			innerDai = hexutil.Encode(staticExtra.Dai[:])
		}
		req = req.AddCall(&ethrpc.Call{
			ABI:    abi.Erc20ABI,
			Target: innerDai,
			Method: abi.Erc20BalanceOfMethod,
			Params: []any{*lo.CoalesceOrEmpty(staticExtra.GemJoin, staticExtra.InnerPsm, &psm)},
		}, []any{&reserves[0]})
	}
	var usddPsm *usddPsmCalls
	if t.isUsddPsm(pool.Address) {
		usddPsm, req = addUsddPsmCalls(req, psm, staticExtra)
	}
	resp, err := req.Aggregate()
	if err != nil {
		logger.WithFields(logger.Fields{
			"dexID": DexTypeLitePSM,
			"error": err,
		}).Error("[fetchRPCData] eth rpc call error")
		return nil, nil, 0, err
	}

	var blockNumber uint64
	if resp.BlockNumber != nil {
		blockNumber = resp.BlockNumber.Uint64()
	}

	if staticExtra.IsMint {
		reserves[0] = bignumber.TenPowInt(9 + pool.Tokens[0].Decimals)
	}

	var extra Extra
	if tIn.Sign() > 0 {
		extra.TIn = big256.FromBig(tIn)
	}
	if tOut.Sign() > 0 {
		extra.TOut = big256.FromBig(tOut)
	}
	if usddPsm != nil {
		if extra.Vat, err = t.fetchVatState(ctx, psm, usddPsm, overrides, resp.BlockNumber); err != nil {
			return nil, nil, 0, err
		}
	}
	return reserves, &extra, blockNumber, nil
}

// isUsddPsm tells whether the psm's config says it is vat-based. The key is matched case-insensitively: the pool
// address is stored lowercased, and a psm keyed in checksummed case must not silently skip its Vat reads.
func (t *PoolTracker) isUsddPsm(psm string) bool {
	for addr, cfg := range t.cfg.PSMs {
		if strings.EqualFold(addr, psm) {
			return cfg.IsUsddPsm
		}
	}
	return false
}

// usddPsmCalls holds what a vat-based psm and its joins expose. The Vat reads need the ilk, vat and usddJoin
// returned here, so they are a second request. A nil gemLive means the psm joins itself.
type usddPsmCalls struct {
	sellEnabled, buyEnabled *big.Int
	gemLive                 *big.Int
	ilk                     [32]byte
	usddJoin, vat           common.Address
}

// addUsddPsmCalls queues the views of a vat-based psm that need no address or ilk of the same round.
func addUsddPsmCalls(req *ethrpc.Request, psm common.Address, staticExtra StaticExtra) (*usddPsmCalls, *ethrpc.Request) {
	c := &usddPsmCalls{sellEnabled: new(big.Int), buyEnabled: new(big.Int)}
	req = req.AddCall(&ethrpc.Call{
		ABI: LitePSMABI, Target: hexutil.Encode(psm[:]), Method: litePSMMethodSellEnabled,
	}, []any{&c.sellEnabled}).AddCall(&ethrpc.Call{
		ABI: LitePSMABI, Target: hexutil.Encode(psm[:]), Method: litePSMMethodBuyEnabled,
	}, []any{&c.buyEnabled}).AddCall(&ethrpc.Call{
		ABI: LitePSMABI, Target: hexutil.Encode(psm[:]), Method: litePSMMethodUsddJoin,
	}, []any{&c.usddJoin}).AddCall(&ethrpc.Call{
		ABI: LitePSMABI, Target: hexutil.Encode(psm[:]), Method: litePSMMethodVat,
	}, []any{&c.vat}).AddCall(&ethrpc.Call{
		ABI: LitePSMABI, Target: hexutil.Encode(psm[:]), Method: litePSMMethodIlk,
	}, []any{&c.ilk})
	if staticExtra.GemJoin != nil {
		c.gemLive = new(big.Int)
		req = req.AddCall(&ethrpc.Call{
			ABI: LitePSMABI, Target: hexutil.Encode(staticExtra.GemJoin[:]), Method: litePSMMethodLive,
		}, []any{&c.gemLive})
	}
	return c, req
}

// fetchVatState reads what UsddPsm.sellGem/buyGem check in the Vat, at the block the first round was read at.
func (t *PoolTracker) fetchVatState(
	ctx context.Context,
	psm common.Address,
	c *usddPsmCalls,
	overrides map[common.Address]gethclient.OverrideAccount,
	blockNumber *big.Int,
) (*VatState, error) {
	usddJoin, vat := hexutil.Encode(c.usddJoin[:]), hexutil.Encode(c.vat[:])
	joinBal, psmBal, usddLive, vatLive, debt, vatLine :=
		new(big.Int), new(big.Int), new(big.Int), new(big.Int), new(big.Int), new(big.Int)
	urn := &vatUrn{Ink: new(big.Int), Art: new(big.Int)}
	ilk := &vatIlk{Art: new(big.Int), Rate: new(big.Int), Spot: new(big.Int), Line: new(big.Int), Dust: new(big.Int)}
	req := t.ethrpcClient.NewRequest().SetContext(ctx).SetOverrides(overrides).SetBlockNumber(blockNumber).
		AddCall(&ethrpc.Call{
			ABI: LitePSMABI, Target: usddJoin, Method: litePSMMethodLive,
		}, []any{&usddLive}).
		AddCall(&ethrpc.Call{
			ABI: LitePSMABI, Target: vat, Method: litePSMMethodLive,
		}, []any{&vatLive}).
		AddCall(&ethrpc.Call{
			ABI: LitePSMABI, Target: vat, Method: litePSMMethodUsdd, Params: []any{c.usddJoin},
		}, []any{&joinBal}).
		AddCall(&ethrpc.Call{
			ABI: LitePSMABI, Target: vat, Method: litePSMMethodUsdd, Params: []any{psm},
		}, []any{&psmBal}).
		AddCall(&ethrpc.Call{
			ABI: LitePSMABI, Target: vat, Method: litePSMMethodUrns, Params: []any{c.ilk, psm},
		}, []any{urn}).
		AddCall(&ethrpc.Call{
			ABI: LitePSMABI, Target: vat, Method: litePSMMethodIlks, Params: []any{c.ilk},
		}, []any{ilk}).
		AddCall(&ethrpc.Call{
			ABI: LitePSMABI, Target: vat, Method: litePSMMethodDebt,
		}, []any{&debt}).
		AddCall(&ethrpc.Call{
			ABI: LitePSMABI, Target: vat, Method: litePSMMethodLine,
		}, []any{&vatLine})
	if _, err := req.Aggregate(); err != nil {
		logger.WithFields(logger.Fields{
			"dexID": DexTypeLitePSM,
			"error": err,
		}).Error("[fetchVatState] eth rpc call error")
		return nil, err
	}

	return &VatState{
		JoinBal: big256.FromBig(joinBal),
		PsmBal:  big256.FromBig(psmBal),
		UrnInk:  big256.FromBig(urn.Ink),
		UrnArt:  big256.FromBig(urn.Art),
		IlkArt:  big256.FromBig(ilk.Art),
		Rate:    big256.FromBig(ilk.Rate),
		Spot:    big256.FromBig(ilk.Spot),
		IlkLine: big256.FromBig(ilk.Line),
		Dust:    big256.FromBig(ilk.Dust),
		Debt:    big256.FromBig(debt),
		VatLine: big256.FromBig(vatLine),

		SellEnabled: c.sellEnabled.Sign() > 0,
		BuyEnabled:  c.buyEnabled.Sign() > 0,
		GemLive:     c.gemLive == nil || c.gemLive.Sign() > 0,
		UsddLive:    usddLive.Sign() > 0,
		VatLive:     vatLive.Sign() > 0,
	}, nil
}

// vatUrn and vatIlk are the tuple outputs of vat.urns and vat.ilks; ethrpc unpacks a call's return into its first output.
type vatUrn struct {
	Ink *big.Int
	Art *big.Int
}

type vatIlk struct {
	Art  *big.Int
	Rate *big.Int
	Spot *big.Int
	Line *big.Int
	Dust *big.Int
}
