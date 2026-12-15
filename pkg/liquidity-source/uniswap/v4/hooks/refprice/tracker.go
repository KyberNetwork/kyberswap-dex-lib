package refprice

import (
	"context"
	"errors"
	"fmt"
	"math"
	"math/big"
	"slices"

	"github.com/KyberNetwork/ethrpc"
	"github.com/ethereum/go-ethereum/accounts/abi"
	"github.com/ethereum/go-ethereum/common"
	"github.com/holiman/uint256"

	uniswapv4 "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/uniswap/v4"
	abiutil "github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/abi"
)

func add(req *ethrpc.Request, contract abi.ABI, target common.Address, method string, out any, args ...any) {
	req.AddCall(&ethrpc.Call{ABI: contract, Target: target.Hex(), Method: method, Params: args}, []any{out})
}

// ladder returns the sizes to sample, ascending, around top: the input worth the per-swap limit.
func ladder(top float64) (sizes []*big.Int) {
	fractions := slices.Clone(topRungs)
	for i := range rungs {
		fractions = append(fractions, math.Pow(ladderSpan, -float64(i)/float64(rungs-1)))
	}
	slices.Sort(fractions)
	for _, f := range fractions {
		size, _ := big.NewFloat(top * f).Int(nil)
		if size.Sign() > 0 && (len(sizes) == 0 || sizes[len(sizes)-1].Cmp(size) < 0) {
			sizes = append(sizes, size)
		}
	}
	return sizes
}

// readState reads the pool, then samples quote() at the same block. A size the hook refuses is
// recorded with a zero output: a paused hook refuses all of them.
func readState(ctx context.Context, param *uniswapv4.HookParam) (*State, error) {
	request := func(block *big.Int) *ethrpc.Request {
		req := param.RpcClient.NewRequest().SetContext(ctx).SetOverrides(param.Overrides)
		if block != nil {
			req.SetBlockNumber(block)
		}
		return req
	}
	hook := param.HookAddress

	var (
		base, quote, chainlink common.Address
		source                 common.Address
		limits                 struct{ Stop, MaxQuoteDeviation, MaxFill uint64 }
		holdings               struct{ BaseHeld, QuoteHeld *big.Int }
	)
	req := request(param.BlockNumber)
	add(req, hookABI, hook, "base", &base)
	add(req, hookABI, hook, "quoteToken", &quote)
	add(req, hookABI, hook, "chainlink", &chainlink)
	add(req, hookABI, hook, "source", &source)
	add(req, hookABI, hook, "limits", &limits)
	add(req, hookABI, hook, "holdings", &holdings)
	res, err := req.TryBlockAndAggregate()
	if err != nil {
		return nil, fmt.Errorf("refprice: read pool: %w", err)
	} else if slices.Contains(res.Result, false) {
		return nil, errors.New("refprice: a hook getter reverted")
	}
	block := res.BlockNumber

	// Chainlink and the decimals only size the sell ladder.
	var (
		baseDecimals, quoteDecimals, feedDecimals uint8
		round                                     struct {
			RoundId, Answer, StartedAt, UpdatedAt, AnsweredInRound *big.Int
		}
	)
	req = request(block)
	add(req, abiutil.Erc20ABI, base, abiutil.Erc20DecimalsMethod, &baseDecimals)
	add(req, abiutil.Erc20ABI, quote, abiutil.Erc20DecimalsMethod, &quoteDecimals)
	add(req, externalABI, chainlink, "decimals", &feedDecimals)
	add(req, externalABI, chainlink, "latestRoundData", &round)
	if _, err := req.Aggregate(); err != nil {
		return nil, fmt.Errorf("refprice: read price scale: %w", err)
	} else if round.Answer.Sign() <= 0 {
		return nil, errors.New("refprice: invalid Chainlink answer")
	}
	price, _ := round.Answer.Float64()
	price /= math.Pow10(int(feedDecimals)) // quote tokens per base token

	// The largest fill, in quote atoms, is bounded by the per-swap limit and by what the hook holds
	// of the token it pays out.
	baseAtomsPerQuoteAtom := math.Pow10(int(baseDecimals)-int(quoteDecimals)) / price
	maxFill := float64(limits.MaxFill)
	baseHeld, _ := holdings.BaseHeld.Float64()
	quoteHeld, _ := holdings.QuoteHeld.Float64()
	buys := ladder(min(maxFill, baseHeld/baseAtomsPerQuoteAtom))
	sells := ladder(min(maxFill, quoteHeld) * baseAtomsPerQuoteAtom)
	sizes := append(slices.Clone(buys), sells...)
	outs := make([]*big.Int, len(sizes))
	req = request(block)
	for i, size := range sizes {
		add(req, hookABI, hook, "quote", &outs[i], i < len(buys), size)
	}
	quoted, err := req.TryBlockAndAggregate()
	if err != nil {
		return nil, fmt.Errorf("refprice: sample quotes: %w", err)
	}

	state := &State{
		Base: base, Quote: quote, Source: source,
		BaseHeld: uint256.MustFromBig(holdings.BaseHeld), QuoteHeld: uint256.MustFromBig(holdings.QuoteHeld),
	}
	for i, size := range sizes {
		out := new(uint256.Int)
		if quoted.Result[i] {
			out = uint256.MustFromBig(outs[i])
		}
		side := &state.Sell
		if i < len(buys) {
			side = &state.Buy
		}
		side.Points = append(side.Points, Point{In: uint256.MustFromBig(size), Out: out})
	}
	return state, nil
}
