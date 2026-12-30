package liquistatefun

import (
	"context"
	"math/big"
	"slices"
	"strings"
	"time"

	"github.com/KyberNetwork/ethrpc"
	"github.com/KyberNetwork/logger"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/goccy/go-json"
	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	pooltrack "github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool/tracker"
)

var _ = pooltrack.RegisterFactoryCE(DexType, NewPoolTracker)

type PoolTracker struct {
	config       *Config
	ethrpcClient *ethrpc.Client
}

func NewPoolTracker(config *Config, ethrpcClient *ethrpc.Client) (*PoolTracker, error) {
	if err := config.validate(); err != nil {
		return nil, err
	}
	return &PoolTracker{config: config, ethrpcClient: ethrpcClient}, nil
}

type curveResp struct {
	Factory      common.Address
	Coin         common.Address
	QuoteType    uint8
	LaunchedAt   uint64
	VirtualQuote *big.Int
	LaunchSupply *big.Int
	GradMcapUsd  *big.Int
	RealQuote    *big.Int
	TokenReserve *big.Int
	FeeBps       uint16
	Graduated    bool
	Oracle       common.Address
}

// GetNewPoolState reads the whole curve, and the factory's oracle, at one block, then the oracle's
// ETH price pinned to that same block. It runs with or without logs: graduation depends on the
// oracle price as well as on trades.
func (t *PoolTracker) GetNewPoolState(ctx context.Context, p entity.Pool,
	_ pool.GetNewPoolStateParams) (entity.Pool, error) {
	l := logger.WithFields(logger.Fields{"dexId": t.config.DexID, "address": p.Address})

	var s curveResp
	req := t.ethrpcClient.NewRequest().SetContext(ctx)
	for _, c := range []struct {
		method string
		out    any
	}{
		{curveMethodFactory, &s.Factory},
		{curveMethodCoin, &s.Coin},
		{curveMethodQuoteType, &s.QuoteType},
		{curveMethodLaunchedAt, &s.LaunchedAt},
		{curveMethodVirtualQuote, &s.VirtualQuote},
		{curveMethodLaunchSupply, &s.LaunchSupply},
		{curveMethodGradMcapUsd, &s.GradMcapUsd},
		{curveMethodRealQuote, &s.RealQuote},
		{curveMethodTokenReserve, &s.TokenReserve},
		{curveMethodFeeBps, &s.FeeBps},
		{curveMethodGraduated, &s.Graduated},
	} {
		req.AddCall(&ethrpc.Call{ABI: CurveABI, Target: p.Address, Method: c.method}, []any{c.out})
	}
	req.AddCall(&ethrpc.Call{ABI: factoryABI, Target: t.config.Factory, Method: factoryMethodOracle},
		[]any{&s.Oracle})

	resp, err := req.TryBlockAndAggregate()
	if err != nil {
		l.WithFields(logger.Fields{"error": err}).Error("failed to fetch curve state")
		return p, err
	}
	if slices.Contains(resp.Result, false) || resp.BlockNumber == nil {
		return p, ErrFailedCall
	}
	if s.VirtualQuote == nil || s.LaunchSupply == nil || s.GradMcapUsd == nil || s.RealQuote == nil ||
		s.TokenReserve == nil {
		return p, ErrFailedCall
	}
	if !strings.EqualFold(s.Factory.Hex(), t.config.Factory) {
		return p, ErrWrongFactory
	}
	if s.QuoteType != quoteTypeETH {
		return p, ErrUnsupportedQuote
	}

	// ChainlinkOracle reverts on a stale or missing answer; buys then revert too, sells do not.
	var price *big.Int
	priceResp, err := t.ethrpcClient.NewRequest().SetContext(ctx).SetBlockNumber(resp.BlockNumber).
		AddCall(&ethrpc.Call{ABI: oracleABI, Target: s.Oracle.Hex(), Method: oracleMethodPriceUsd,
			Params: []any{common.Address{}}}, []any{&price}).TryAggregate()
	if err != nil {
		return p, err
	}
	priceU := new(uint256.Int)
	if len(priceResp.Result) == 1 && priceResp.Result[0] && price != nil {
		priceU = uint256.MustFromBig(price)
	}

	extra := Extra{
		RealQuote:    uint256.MustFromBig(s.RealQuote),
		TokenReserve: uint256.MustFromBig(s.TokenReserve),
		FeeBps:       uint64(s.FeeBps),
		Graduated:    s.Graduated,
		PriceUsd:     priceU,
	}
	extraBytes, err := json.Marshal(extra)
	if err != nil {
		return p, err
	}
	staticExtraBytes, err := json.Marshal(StaticExtra{
		Coin:         hexutil.Encode(s.Coin[:]),
		LaunchedAt:   s.LaunchedAt,
		VirtualQuote: uint256.MustFromBig(s.VirtualQuote),
		LaunchSupply: uint256.MustFromBig(s.LaunchSupply),
		GradMcapUsd:  uint256.MustFromBig(s.GradMcapUsd),
	})
	if err != nil {
		return p, err
	}

	p.Extra = string(extraBytes)
	p.StaticExtra = string(staticExtraBytes)
	p.SwapFee = float64(s.FeeBps)
	// What each side can still pay out: the real ETH the curve holds, and the coins it has left.
	p.Reserves = entity.PoolReserves{extra.RealQuote.Dec(), extra.TokenReserve.Dec()}
	p.BlockNumber = resp.BlockNumber.Uint64()
	if s.Graduated {
		// Done for good: the coin trades in its Uniswap v4 pool. Timestamp 1 (0 means always
		// active to pool-service) makes the curve maximally stale so it is archived.
		p.Timestamp = 1
	} else {
		p.Timestamp = time.Now().Unix()
	}
	return p, nil
}
