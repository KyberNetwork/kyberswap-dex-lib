package syntropiaprop

import (
	"bytes"
	"context"
	"fmt"
	"math"
	"slices"
	"sync/atomic"

	"github.com/KyberNetwork/ethrpc"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/goccy/go-json"
	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	orderbook "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/order-book"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	pooltrack "github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool/tracker"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/big256"
)

type PoolTracker struct {
	config       *Config
	ethrpcClient *ethrpc.Client
	contracts    atomic.Pointer[contracts]
}

var _ = pooltrack.RegisterFactoryCE(DexType, NewPoolTracker)

func NewPoolTracker(cfg *Config, ethrpcClient *ethrpc.Client) (*PoolTracker, error) {
	if err := cfg.validate(); err != nil {
		return nil, err
	}
	return &PoolTracker{config: cfg, ethrpcClient: ethrpcClient}, nil
}

// GetNewPoolState reads everything in one multicall, against the pricing and vault the pool
// named on the last track. When the pool names others in that same call, or on the first
// track, it reads again against them.
func (t *PoolTracker) GetNewPoolState(
	ctx context.Context,
	p entity.Pool,
	_ pool.GetNewPoolStateParams,
) (entity.Pool, error) {
	if len(p.Tokens) != 2 || p.Tokens[0] == nil || p.Tokens[1] == nil {
		return entity.Pool{}, ErrInvalidPool
	}
	base, quote := common.HexToAddress(p.Tokens[0].Address), common.HexToAddress(p.Tokens[1].Address)

	s, err := t.fetch(ctx, base, quote, t.contracts.Load())
	if err == nil && s.stale {
		current := s.contracts
		t.contracts.Store(&current)
		if s, err = t.fetch(ctx, base, quote, &current); err == nil && s.stale {
			err = fmt.Errorf("%w: pricing or vault replaced", ErrInvalidBook)
		}
	}
	if err != nil {
		return entity.Pool{}, err
	}
	book := s.book.Book
	bids, err := levelsToOrderbook(book.BidCumulativeLevels, p.Tokens[0].Decimals, p.Tokens[1].Decimals, t.config.Buffer)
	if err != nil {
		return entity.Pool{}, err
	}
	asks, err := levelsToOrderbook(book.AskCumulativeLevels, p.Tokens[1].Decimals, p.Tokens[0].Decimals, t.config.Buffer)
	if err != nil {
		return entity.Pool{}, err
	}
	extraBytes, err := json.Marshal(Extra{
		Extra:       orderbook.Extra{LevelsFrom: [2][]orderbook.Level{bids, asks}},
		Expiry:      int64(s.pairState.Expiry),
		DecayMax:    s.rules.DecayMax,
		DecayWindow: s.rules.DecayWindow,
	})
	if err != nil {
		return entity.Pool{}, err
	}

	p.Extra = string(extraBytes)
	p.Reserves = entity.PoolReserves{s.available[0].Dec(), s.available[1].Dec()}
	p.BlockNumber = s.blockNumber
	p.Timestamp = int64(s.book.BlockTimestamp.Uint64())
	return p, nil
}

// fetch reads the pair state from readFrom, and returns a stale snapshot when the pool names
// other contracts or readFrom is nil.
func (t *PoolTracker) fetch(ctx context.Context, base, quote common.Address, readFrom *contracts) (*snapshot, error) {
	var s snapshot
	req := t.ethrpcClient.NewRequest().SetContext(ctx).
		AddCall(&ethrpc.Call{ABI: lensABI, Target: t.config.Lens, Method: "getOrderbook", Params: []any{base, quote}},
			[]any{&s.book}).
		AddCall(&ethrpc.Call{ABI: poolABI, Target: t.config.Pool, Method: "pricing"}, []any{&s.contracts.Pricing}).
		AddCall(&ethrpc.Call{ABI: poolABI, Target: t.config.Pool, Method: "vault"}, []any{&s.contracts.Vault})
	if readFrom != nil {
		pricing, vault := hexutil.Encode(readFrom.Pricing[:]), hexutil.Encode(readFrom.Vault[:])
		req.AddCall(&ethrpc.Call{ABI: pricingABI, Target: pricing, Method: "getPairState",
			Params: []any{pairKey(base, quote)}}, []any{&s.pairState}).
			AddCall(&ethrpc.Call{ABI: pricingABI, Target: pricing, Method: "rules"}, []any{&s.rules}).
			AddCall(&ethrpc.Call{ABI: vaultABI, Target: vault, Method: "available", Params: []any{base}},
				[]any{&s.available[0]}).
			AddCall(&ethrpc.Call{ABI: vaultABI, Target: vault, Method: "available", Params: []any{quote}},
				[]any{&s.available[1]})
	}
	resp, err := req.TryBlockAndAggregate()
	if err != nil {
		return nil, err
	}

	if s.contracts.Pricing == (common.Address{}) || s.contracts.Vault == (common.Address{}) {
		return nil, fmt.Errorf("%w: no pricing or vault", ErrInvalidBook)
	}
	if s.stale = readFrom == nil || s.contracts != *readFrom; s.stale {
		return &s, nil
	}
	if slices.Contains(resp.Result, false) || s.available[0] == nil || s.available[1] == nil {
		return nil, fmt.Errorf("%w: a call reverted", ErrInvalidBook)
	}
	if s.book.Book.Base != base || s.book.Book.Quote != quote {
		return nil, fmt.Errorf("%w: pair %s/%s", ErrInvalidBook, s.book.Book.Base, s.book.Book.Quote)
	}
	if resp.BlockNumber == nil || s.book.BlockTimestamp == nil || !s.book.BlockTimestamp.IsUint64() ||
		s.book.BlockTimestamp.Uint64() > math.MaxInt64 || s.book.BlockTimestamp.IsZero() {
		return nil, fmt.Errorf("%w: block metadata", ErrInvalidBook)
	}
	s.blockNumber = resp.BlockNumber.Uint64()
	return &s, nil
}

func pairKey(a, b common.Address) [32]byte {
	if bytes.Compare(a[:], b[:]) > 0 {
		a, b = b, a
	}
	return crypto.Keccak256Hash(common.LeftPadBytes(a[:], 32), common.LeftPadBytes(b[:], 32))
}

// levelsToOrderbook turns cumulative probes into marginal levels at each stretch's average
// price, keeping `buffer` bps of every output. A leading zero-size level means no minimum trade.
func levelsToOrderbook(probes []Level, decimalsIn, decimalsOut uint8, buffer int64) ([]orderbook.Level, error) {
	levels := make([]orderbook.Level, 1, len(probes)+1)
	scaleIn, scaleOut := math.Pow10(int(decimalsIn)), math.Pow10(int(decimalsOut))
	var previousIn, previousOut, deltaIn, deltaOut, bufferU uint256.Int
	bufferU.SetUint64(uint64(buffer))
	for _, probe := range probes {
		if probe.AmountIn == nil || probe.AmountOut == nil {
			return nil, fmt.Errorf("%w: nil level", ErrInvalidBook)
		}
		// buffer <= 10000, so the result fits.
		var bufferedOut uint256.Int
		big256.MulDivDown(&bufferedOut, probe.AmountOut, &bufferU, big256.UBasisPoint)
		if !probe.AmountIn.Gt(&previousIn) || !bufferedOut.Gt(&previousOut) {
			continue
		}
		// neither wraps: both are greater than the previous level
		in, _ := deltaIn.Sub(probe.AmountIn, &previousIn).ToBig().Float64()
		out, _ := deltaOut.Sub(&bufferedOut, &previousOut).ToBig().Float64()
		size := in / scaleIn
		price := out / scaleOut / size
		if price <= 0 || math.IsInf(price, 0) {
			return nil, fmt.Errorf("%w: level cannot be represented", ErrInvalidBook)
		}
		levels = append(levels, orderbook.Level{size, price})
		previousIn.Set(probe.AmountIn)
		previousOut.Set(&bufferedOut)
	}
	if len(levels) == 1 {
		return nil, nil
	}
	return levels, nil
}
