package syntropiaprop

import (
	"bytes"
	"context"
	"fmt"
	"math"
	"math/big"
	"slices"
	"sync/atomic"

	"github.com/KyberNetwork/ethrpc"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/goccy/go-json"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	orderbook "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/order-book"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	pooltrack "github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool/tracker"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/bignumber"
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
	if headroom := haircutBps(s.rules); t.config.Buffer > 10_000-headroom {
		return entity.Pool{}, fmt.Errorf("%w: buffer=%d, the rules need %d bps headroom",
			ErrBufferTooHigh, t.config.Buffer, headroom)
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
		Extra:  orderbook.Extra{LevelsFrom: [2][]orderbook.Level{bids, asks}},
		Expiry: int64(s.pairState.Expiry),
	})
	if err != nil {
		return entity.Pool{}, err
	}

	p.Extra = string(extraBytes)
	p.Reserves = entity.PoolReserves{s.available[0].String(), s.available[1].String()}
	p.BlockNumber = s.blockNumber
	p.Timestamp = s.book.BlockTimestamp.Int64()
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
	if resp.BlockNumber == nil || s.book.BlockTimestamp == nil || !s.book.BlockTimestamp.IsInt64() ||
		s.book.BlockTimestamp.Sign() <= 0 {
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

// haircutBps is the most, in bps rounded up, a fill can pay below the lens: the decay fee near
// expiry plus the priority-fee penalty. The lens's gasless call triggers neither.
func haircutBps(r rules) int64 {
	return (int64(r.DecayMax) + int64(r.PriorityPenalty) + 99) / 100
}

// levelsToOrderbook turns cumulative probes into marginal levels at each stretch's average
// price, keeping `buffer` bps of every output. A leading zero-size level means no minimum trade.
func levelsToOrderbook(probes []Level, decimalsIn, decimalsOut uint8, buffer int64) ([]orderbook.Level, error) {
	levels := make([]orderbook.Level, 1, len(probes)+1)
	scaleIn, scaleOut := math.Pow10(int(decimalsIn)), math.Pow10(int(decimalsOut))
	bufferBI := big.NewInt(buffer)
	var previousIn, previousOut, deltaIn, deltaOut big.Int
	for _, probe := range probes {
		if probe.AmountIn == nil || probe.AmountOut == nil {
			return nil, fmt.Errorf("%w: nil level", ErrInvalidBook)
		}
		bufferedOut := new(big.Int).Mul(probe.AmountOut, bufferBI)
		bufferedOut.Div(bufferedOut, bignumber.BasisPoint)
		if probe.AmountIn.Cmp(&previousIn) <= 0 || bufferedOut.Cmp(&previousOut) <= 0 {
			continue
		}
		in, _ := deltaIn.Sub(probe.AmountIn, &previousIn).Float64()
		out, _ := deltaOut.Sub(bufferedOut, &previousOut).Float64()
		size := in / scaleIn
		price := out / scaleOut / size
		if price <= 0 || math.IsInf(price, 0) {
			return nil, fmt.Errorf("%w: level cannot be represented", ErrInvalidBook)
		}
		levels = append(levels, orderbook.Level{size, price})
		previousIn.Set(probe.AmountIn)
		previousOut.Set(bufferedOut)
	}
	if len(levels) == 1 {
		return nil, nil
	}
	return levels, nil
}
