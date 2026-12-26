package oortprop

import (
	"encoding/json"
	"slices"
	"time"

	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/big256"
)

var _ = pool.RegisterFactory(DexType, NewPoolSimulator)

// Prepaid swap estimate. The isolated Foundry trace at ae26ed4 measured
// 147,314 gas at PairPool plus 34,304 for the separate input transfer.
// Round up to leave headroom for token and routing overhead.
const swapGas = 210_000

type PoolSimulator struct {
	pool.Pool
	curve          curve
	staleCheck     bool
	expiresAtMs    int64
	executorExempt bool
	mevTaxed       bool
}

func NewPoolSimulator(params pool.FactoryParams) (*PoolSimulator, error) {
	p := params.EntityPool
	// Skip the tracker's position history and replay metadata.
	var extra struct {
		Snapshot       Snapshot `json:"snapshot"`
		ExpiresAtMs    int64    `json:"expiresAtMs"`
		ExecutorExempt bool     `json:"executorExempt"`
		MevTaxed       bool     `json:"mevTaxed"`
	}
	if err := json.Unmarshal([]byte(p.Extra), &extra); err != nil {
		return nil, err
	}
	if len(p.Tokens) != 2 || p.Tokens[0] == nil || p.Tokens[1] == nil ||
		p.Tokens[0].Address == "" || p.Tokens[1].Address == "" || p.Tokens[0].Address == p.Tokens[1].Address ||
		len(p.Reserves) != 2 || p.Reserves[0] != extra.Snapshot.Reserve0.Dec() || p.Reserves[1] != extra.Snapshot.Reserve1.Dec() {
		return nil, errInvalidSnapshot
	}
	sim := &PoolSimulator{
		Pool: pool.Pool{Info: pool.PoolInfo{
			Address: p.Address, Type: DexType, Exchange: p.Exchange, BlockNumber: p.BlockNumber,
			Tokens: []string{p.Tokens[0].Address, p.Tokens[1].Address},
		}},
		staleCheck: params.Opts.StaleCheck, expiresAtMs: extra.ExpiresAtMs,
		executorExempt: extra.ExecutorExempt, mevTaxed: extra.MevTaxed,
	}
	if sim.expired() {
		return nil, errQuoteUnavailable
	}
	c, err := prepareCurve(extra.Snapshot)
	if err != nil {
		return nil, err
	}
	sim.curve = c
	return sim, nil
}

func (s *PoolSimulator) expired() bool {
	return s.staleCheck && time.Now().UnixMilli() >= s.expiresAtMs
}

// The caller's tip is unknown here. Without the exemption a tip above the cap
// reverts. With a MEV tax on, a tipped swap receives less than the quote.
func (s *PoolSimulator) direction(in, out string) (bool, error) {
	if !s.executorExempt || s.mevTaxed || s.expired() {
		return false, errQuoteUnavailable
	}
	if in == out || s.GetTokenIndex(in) < 0 || s.GetTokenIndex(out) < 0 {
		return false, pool.ErrTokenNotAvailable
	}
	return in == s.Info.Tokens[0], nil
}

func (s *PoolSimulator) CalcAmtOut(params pool.CalcAmtOutParams) (*pool.CalcAmtOutResult, error) {
	in := params.TokenAmountIn
	forward, err := s.direction(in.Token, params.TokenOut)
	if err != nil {
		return nil, err
	}
	p := s.curve.pair(forward)
	amount := in.Amount
	if amount.Gt(&p.capacity) {
		amount = p.capacity
	}
	q, err := s.curve.quoteExactIn(forward, amount)
	if err == errQuoteUnavailable && !amount.IsZero() {
		// An oversized order can use the last obtainable output. Never
		// increase a dust input or bypass a failed fee settlement.
		q, err = s.curve.routeExactOut(forward, p.reserveOut)
		if err == nil && !q.AmountIn.Lt(&amount) {
			return nil, errQuoteUnavailable
		}
	}
	if err != nil {
		return nil, err
	}
	result := &pool.CalcAmtOutResult{
		TokenAmountOut: &pool.TokenAmt{Token: params.TokenOut, Amount: q.AmountOut},
		Gas:            swapGas, SwapInfo: q,
	}
	if q.AmountIn != in.Amount {
		result.RemainingTokenAmountIn = &pool.TokenAmt{Token: in.Token, Amount: sub(in.Amount, q.AmountIn)}
	}
	return result, nil
}

func (s *PoolSimulator) CalcAmtIn(params pool.CalcAmtInParams) (*pool.CalcAmtInResult, error) {
	out := params.TokenAmountOut
	forward, err := s.direction(params.TokenIn, out.Token)
	if err != nil {
		return nil, err
	}
	q, err := s.curve.routeExactOut(forward, out.Amount)
	if err != nil {
		return nil, err
	}
	result := &pool.CalcAmtInResult{
		TokenAmountIn: &pool.TokenAmt{Token: params.TokenIn, Amount: q.AmountIn},
		Gas:           swapGas, SwapInfo: q,
	}
	if q.AmountOut.Lt(&out.Amount) {
		result.RemainingTokenAmountOut = &pool.TokenAmt{Token: out.Token, Amount: sub(out.Amount, q.AmountOut)}
	}
	return result, nil
}

// PairQuoteMath rounds the inverse up to the first input covering target.
// Settle as exact input so any rounding surplus changes reserves and fees.
func (c *curve) routeExactOut(forward bool, target uint256.Int) (quoteResult, error) {
	p := c.pair(forward)
	if target.Gt(&p.reserveOut) {
		target = p.reserveOut
	}
	if target.IsZero() {
		return quoteResult{}, errQuoteUnavailable
	}
	seed, err := c.quoteAmount(forward, target, false)
	bound := p.capacity
	if err == nil {
		q, err := c.quoteExactIn(forward, seed)
		if err != errQuoteUnavailable {
			return q, err
		}
		// An input atom can buy several output atoms. If the rounded
		// input overshoots the reserve, the preceding atom is the limit.
		bound = sub(seed, *big256.U1)
	}
	// The input reserve can also hit uint112 before target is reachable.
	// Minimize again at the achievable output to avoid paying for dust.
	filled, err := c.quoteAmount(forward, bound, true)
	if err != nil {
		return quoteResult{}, err
	}
	seed, err = c.quoteAmount(forward, filled, false)
	if err != nil {
		return quoteResult{}, err
	}
	return c.quoteExactIn(forward, seed)
}

func (s *PoolSimulator) CloneState() pool.IPoolSim {
	clone := *s
	clone.Info.Tokens = slices.Clone(s.Info.Tokens)
	return &clone
}

func (s *PoolSimulator) UpdateState(params pool.UpdateStateParams) {
	q, ok := params.SwapInfo.(quoteResult)
	if !ok {
		return
	}
	// quote already checked reserve capacity, liquidity and fee accounting.
	// Applying its private result must always advance this route.
	s.curve = buildCurve(q.Next)
}

func (s *PoolSimulator) GetReserves() []uint256.Int {
	return []uint256.Int{s.curve.snapshot.Reserve0, s.curve.snapshot.Reserve1}
}

func (s *PoolSimulator) CalcLimit() map[string]*uint256.Int { return nil }

// PoolMeta gives the encoder the swapExactIn direction.
type PoolMeta struct {
	BlockNumber uint64 `json:"blockNumber"`
	ZeroForOne  bool   `json:"zeroForOne"`
}

func (s *PoolSimulator) GetMetaInfo(tokenIn, _ string) any {
	return PoolMeta{BlockNumber: s.Info.BlockNumber, ZeroForOne: tokenIn == s.Info.Tokens[0]}
}
