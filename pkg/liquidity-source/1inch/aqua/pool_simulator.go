package oneinchaqua

import (
	"strings"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/goccy/go-json"
	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/big256"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/valueobject"
)

// PoolSimulator quotes one Aqua strategy of a SwapVM router. Tokens follow the entity pool order.
type PoolSimulator struct {
	pool.Sim
	State       state
	StaticExtra StaticExtra

	program   []Instruction
	launch    bool
	limitKeys [2]string
	token0Lt  bool
}

var (
	_ = pool.RegisterUseSwapLimit(valueobject.ExchangeOneInchAqua)
	_ = pool.RegisterFactory(DexType, func(params pool.FactoryParams) (*PoolSimulator, error) {
		return NewPoolSimulator(params.EntityPool)
	})
)

var (
	_ pool.IPoolSim              = (*PoolSimulator)(nil)
	_ pool.ISwapLimitMergePolicy = (*PoolSimulator)(nil)
	_ pool.ICalcAmtIn            = (*PoolSimulator)(nil)
)

func NewPoolSimulator(entityPool entity.Pool) (*PoolSimulator, error) {
	if len(entityPool.Tokens) != 2 || len(entityPool.Reserves) != 2 {
		return nil, ErrInvalidState
	}
	s := &PoolSimulator{}
	var extra Extra
	if err := json.Unmarshal([]byte(entityPool.Extra), &extra); err != nil {
		return nil, err
	}
	s.State = extra.state()
	if err := json.Unmarshal([]byte(entityPool.StaticExtra), &s.StaticExtra); err != nil {
		return nil, err
	}
	order, err := s.StaticExtra.order()
	if err != nil {
		return nil, err
	}
	s.launch = s.StaticExtra.Launch
	if s.program, err = ParseOrder(order, s.launch); err != nil {
		return nil, err
	}

	sim, err := pool.SimFromEntity(entityPool)
	if err != nil {
		return nil, err
	}
	sim.Info.Address = strings.ToLower(sim.Info.Address)
	s.Sim = sim
	tokens := sim.Info.Tokens
	if tokens[0] == tokens[1] {
		return nil, ErrInvalidState
	}
	s.token0Lt = tokens[0] < tokens[1]
	maker := strings.ToLower(s.StaticExtra.Maker)
	s.limitKeys = [2]string{limitKey(maker, tokens[0]), limitKey(maker, tokens[1])}
	s.StaticExtra.Maker = maker
	s.StaticExtra.App = strings.ToLower(s.StaticExtra.App)
	if !common.IsHexAddress(s.StaticExtra.Aqua) || common.HexToAddress(s.StaticExtra.Aqua) == (common.Address{}) {
		return nil, ErrInvalidState
	}
	s.StaticExtra.Aqua = strings.ToLower(s.StaticExtra.Aqua)

	return s, nil
}

func (s *StaticExtra) order() (*Order, error) {
	traits, err := parseUint256Hex(s.Traits)
	if err != nil {
		return nil, ErrInvalidState
	}
	data, err := hexutil.Decode(s.Data)
	if err != nil {
		return nil, ErrInvalidState
	}
	return &Order{Maker: common.HexToAddress(s.Maker), Traits: *traits, Data: data}, nil
}

func limitKey(maker, token string) string { return maker + ":" + token }

// live reports whether the strategy can be quoted at all.
func (s *PoolSimulator) live() bool { return !s.State.Docked && !s.State.Inactive }

// snapshotLimit is min(maker wallet balance, allowance to Aqua) of token i at the last wallet read.
func (s *PoolSimulator) snapshotLimit(i int) uint256.Int {
	bal, allow := &s.State.Wallet[i], &s.State.Allowance[i]
	if allow.Lt(bal) {
		return *allow
	}
	return *bal
}

// limitOf is the fillable cap of token i: the shared limit when the caller tracks one, else the pool's
// own wallet snapshot. A key the shared limit does not hold means the maker has no balance.
func (s *PoolSimulator) limitOf(i int, limit pool.SwapLimit) uint256.Int {
	if limit == nil {
		return s.snapshotLimit(i)
	}
	v := limit.GetLimit(s.limitKeys[i])
	if v == nil {
		return uint256.Int{}
	}
	return *v
}

// quoteAlloc is everything a successful CalcAmtOut hands out, in one allocation: the result, its token
// amount, the swap info and the buffer the fee amounts are collected in.
type quoteAlloc struct {
	result    pool.CalcAmtOutResult
	out       pool.TokenAmt
	info      SwapInfo
	run       quoteResult
	feeBuffer [4]uint256.Int
}

// CalcAmtOut quotes an exact-in swap.
func (s *PoolSimulator) CalcAmtOut(params pool.CalcAmtOutParams) (*pool.CalcAmtOutResult, error) {
	in, out := s.GetTokenIndex(params.TokenAmountIn.Token), s.GetTokenIndex(params.TokenOut)
	if in < 0 || out < 0 || in == out {
		return nil, ErrInvalidToken
	}
	if params.TokenAmountIn.Amount.IsZero() {
		return nil, ErrInvalidAmountIn
	}
	if err := s.checkQuotable(); err != nil {
		return nil, err
	}
	amountIn := params.TokenAmountIn.Amount
	q := new(quoteAlloc)
	if err := s.quote(q, in, out, &amountIn, params.Limit); err != nil {
		return nil, err
	}
	return &q.result, nil
}

// tracked reports whether the tracker has read the strategy: the lister leaves BlockNumber at zero, and every
// tracker read sets it.
func (s *PoolSimulator) tracked() bool { return s.Info.BlockNumber != 0 }

// checkQuotable refuses a strategy that is terminal or that the tracker has not read yet.
func (s *PoolSimulator) checkQuotable() error {
	if !s.live() {
		return ErrStrategyTerminal
	}
	if !s.tracked() {
		return ErrNoWalletSnapshot
	}
	return nil
}

// quote prices an exact-in swap of amountIn (above zero) and fills q.result.
func (s *PoolSimulator) quote(q *quoteAlloc, in, out int, amountIn *uint256.Int, limit pool.SwapLimit) error {
	q.run.FeeIns = q.feeBuffer[:0]
	tokenInLt := (in == 0) == s.token0Lt
	if err := runProgram(&q.run, s.program, &s.State.Raw[in], &s.State.Raw[out], amountIn, tokenInLt); err != nil {
		return err
	}
	return s.settle(q, in, out, amountIn, limit)
}

// settle turns the program result in q.run for amountIn into q.result. It is the one place the caps, the
// fee pulls and the push bound are applied, for CalcAmtOut and for CalcAmtIn.
func (s *PoolSimulator) settle(q *quoteAlloc, in, out int, amountIn *uint256.Int, limit pool.SwapLimit) error {
	rawIn, rawOut := &s.State.Raw[in], &s.State.Raw[out]
	amountOut := &q.run.AmountOut
	if amountOut.IsZero() {
		return ErrZeroAmountOut
	}
	if amountOut.Gt(rawOut) {
		return ErrInsufficientRaw
	}
	if limitOut := s.limitOf(out, limit); amountOut.Gt(&limitOut) {
		return ErrInsufficientWallet
	}

	info := &q.info
	if err := s.collectFees(info, q.run.FeeIns, rawIn, in, limit); err != nil {
		return err
	}
	// The push credits the full amountIn on top of what the fee pulls left in the strategy.
	var after uint256.Int
	after.Sub(rawIn, &info.FeeCollected) // collectFees never collects more than rawIn
	if _, overflow := after.AddOverflow(&after, amountIn); overflow || after.Gt(uMaxUint248) {
		return ErrOverflow
	}
	info.AmountIn, info.AmountOut = *amountIn, *amountOut

	gas := int64(defaultGas)
	if !info.FeeCollected.IsZero() {
		gas = defaultGasFeeCollected
	}
	q.out = pool.TokenAmt{Token: s.Info.Tokens[out], Amount: *amountOut}
	q.result = pool.CalcAmtOutResult{TokenAmountOut: &q.out, Gas: gas, SwapInfo: info}
	return nil
}

// collectFees decides which protocol fee pulls the router completes, in pull order, and records the total
// fee and the collected part in info. A pull needs the strategy's tokenIn balance and the maker's wallet
// limit to cover it, after the pulls before it. The current router skips a pull it cannot make; the launch
// router reverts, so the quote is refused.
func (s *PoolSimulator) collectFees(info *SwapInfo, feeIns []uint256.Int, rawIn *uint256.Int, in int, limit pool.SwapLimit) error {
	if len(feeIns) == 0 {
		return nil
	}
	limitIn := s.limitOf(in, limit)
	for i := range feeIns {
		fee := &feeIns[i]
		info.FeeIn.Add(&info.FeeIn, fee) // each fee is a share of what is left of amountIn: the sum stays below it
		if fee.IsZero() {
			continue
		}
		var rawLeft, limitLeft uint256.Int
		rawLeft.Sub(rawIn, &info.FeeCollected) // collected never exceeds either bound: each pull is checked below
		limitLeft.Sub(&limitIn, &info.FeeCollected)
		if !fee.Gt(&rawLeft) && !fee.Gt(&limitLeft) {
			info.FeeCollected.Add(&info.FeeCollected, fee)
			continue
		}
		if s.launch {
			return ErrFeeShortfall
		}
	}
	return nil
}

func (s *PoolSimulator) CloneState() pool.IPoolSim {
	cloned := *s
	return &cloned
}

// UpdateState applies a swap on the strategy and on the pool's own wallet snapshot, and on the shared
// limit when the router tracks one.
func (s *PoolSimulator) UpdateState(params pool.UpdateStateParams) {
	info, ok := params.SwapInfo.(*SwapInfo)
	if !ok || info == nil {
		return
	}
	in, out := s.GetTokenIndex(params.TokenAmountIn.Token), s.GetTokenIndex(params.TokenAmountOut.Token)
	if in < 0 || out < 0 || in == out {
		return
	}

	rawIn, rawOut := &s.State.Raw[in], &s.State.Raw[out]
	// info comes from a quote on this state, which bounds FeeCollected by rawIn and AmountOut by rawOut.
	rawIn.Sub(rawIn, &info.FeeCollected)
	rawIn.Add(rawIn, &info.AmountIn)
	rawOut.Sub(rawOut, &info.AmountOut)

	s.updateWallet(in, out, info)

	s.publishReserves()

	if params.SwapLimit == nil {
		return
	}
	var credit uint256.Int
	if s.State.Allowance[in].Cmp(uUnlimitedAllowance) >= 0 {
		credit = info.AmountIn
	}
	if _, _, err := params.SwapLimit.UpdateLimit(s.limitKeys[out], s.limitKeys[in], &info.AmountOut, &credit); err != nil {
		return
	}
	if info.FeeIn.IsZero() {
		return
	}
	// UpdateLimit refuses a decrease above the balance instead of flooring at zero.
	cur := params.SwapLimit.GetLimit(s.limitKeys[in])
	if cur == nil {
		return
	}
	debit := info.FeeIn
	if cur.Lt(&debit) {
		debit = *cur
	}
	if !debit.IsZero() {
		_, _, _ = params.SwapLimit.UpdateLimit(s.limitKeys[in], s.limitKeys[in], &debit, new(uint256.Int))
	}
}

// updateWallet mirrors the swap on the pool's own wallet snapshot: tokenOut leaves the wallet through a
// pull (which also lowers a finite allowance), tokenIn arrives by the taker's push minus the fee that
// left through its pull.
func (s *PoolSimulator) updateWallet(in, out int, info *SwapInfo) {
	subFloor(&s.State.Wallet[out], &info.AmountOut)
	if a := &s.State.Allowance[out]; a.Lt(uUnlimitedAllowance) {
		subFloor(a, &info.AmountOut)
	}
	subFloor(&s.State.Wallet[in], &info.FeeCollected)
	s.State.Wallet[in].Add(&s.State.Wallet[in], &info.AmountIn)
	if a := &s.State.Allowance[in]; a.Lt(uUnlimitedAllowance) {
		subFloor(a, &info.FeeCollected)
	}
}

// subFloor sets z = max(z-x, 0).
func subFloor(z, x *uint256.Int) {
	if z.Lt(x) {
		z.Clear()
		return
	}
	z.Sub(z, x)
}

// publishReserves replaces the pool reserves with the fillable amount of each token, min(strategy balance,
// wallet limit). The slice is new, so a clone made before keeps its own.
func (s *PoolSimulator) publishReserves() {
	reserves := make([]uint256.Int, 2)
	for i := range reserves {
		limit := s.snapshotLimit(i)
		fillable := &s.State.Raw[i]
		if limit.Lt(fillable) {
			fillable = &limit
		}
		reserves[i] = *fillable
	}
	s.Info.Reserves = reserves
}

// CalcLimit publishes the maker's wallet limit per token. A strategy that is terminal or has no
// wallet snapshot yet publishes nothing: under the min merge a key without a read would pin the limit
// of every other strategy of the maker at zero.
func (s *PoolSimulator) CalcLimit() map[string]*uint256.Int {
	if !s.live() || !s.tracked() {
		return nil
	}
	l0, l1 := s.snapshotLimit(0), s.snapshotLimit(1)
	return map[string]*uint256.Int{s.limitKeys[0]: &l0, s.limitKeys[1]: &l1}
}

// GetLimitMergePolicy several strategies of one maker publish snapshots of the same wallet taken at
// different times; the lowest can only understate.
func (s *PoolSimulator) GetLimitMergePolicy(string) pool.SwapLimitMergePolicy {
	return pool.SwapLimitMergeMin
}

func (s *PoolSimulator) GetMetaInfo(_, _ string) any {
	return PoolMeta{
		BlockNumber:     s.Info.BlockNumber,
		ApprovalAddress: s.StaticExtra.Aqua,
		Router:          s.StaticExtra.App,
		Maker:           s.StaticExtra.Maker,
		Traits:          s.StaticExtra.Traits,
		Data:            s.StaticExtra.Data,
	}
}

func (s *PoolSimulator) GetApprovalAddress(_, _ string) string { return s.StaticExtra.Aqua }

// maxRefineSteps bounds the walk from the closed-form amountIn to the smallest one that quotes the amount
// out. The closed form is exact, so the walk does not move; it guards the result against a rounding rule
// the inversion has wrong.
const maxRefineSteps = 8

// quoteInAlloc is everything a successful CalcAmtIn hands out, in one allocation: the exact-in quote it
// is built from plus its own result.
type quoteInAlloc struct {
	quoteAlloc
	result    pool.CalcAmtInResult
	amountIn  pool.TokenAmt
	remaining pool.TokenAmt
}

// CalcAmtIn returns the smallest amountIn for which CalcAmtOut gives at least TokenAmountOut, and the
// CalcAmtOut result of that amountIn. Swaps are sent exact-in, so the router's exact-out rounding is not
// ported. The pipeline is inverted from xycSwap outwards (invertFees).
func (s *PoolSimulator) CalcAmtIn(params pool.CalcAmtInParams) (*pool.CalcAmtInResult, error) {
	in, out := s.GetTokenIndex(params.TokenIn), s.GetTokenIndex(params.TokenAmountOut.Token)
	if in < 0 || out < 0 || in == out {
		return nil, ErrInvalidToken
	}
	target := params.TokenAmountOut.Amount
	if target.IsZero() {
		return nil, ErrInvalidAmountOut
	}
	if err := s.checkQuotable(); err != nil {
		return nil, err
	}

	// No amountIn can pay out more than the strategy balance or the wallet limit; refuse before the search
	// so that the error does not depend on whether the search overflows.
	rawIn, rawOut := &s.State.Raw[in], &s.State.Raw[out]
	if target.Gt(rawOut) {
		return nil, ErrInsufficientRaw
	}
	if limitOut := s.limitOf(out, params.Limit); target.Gt(&limitOut) {
		return nil, ErrInsufficientWallet
	}

	tokenInLt := (in == 0) == s.token0Lt
	effIn, effOut := *rawIn, *rawOut
	if err := effectiveBalances(s.program, &effIn, &effOut, tokenInLt); err != nil {
		return nil, err
	}
	if effIn.IsZero() || effOut.IsZero() {
		return nil, ErrZeroBalance
	}
	if !target.Lt(&effOut) { // xycSwap pays out strictly less than the balance
		return nil, ErrInsufficientRaw
	}

	var den, net, amountIn uint256.Int
	den.Sub(&effOut, &target)
	if !mulDivCeil(&net, &target, &effIn, &den) {
		return nil, ErrOverflow
	}
	if err := invertFees(&amountIn, s.program, &net); err != nil {
		return nil, err
	}
	q := new(quoteInAlloc)
	if err := refineAmountIn(&q.quoteAlloc, s.program, &amountIn, &target, &effIn, &effOut, tokenInLt); err != nil {
		return nil, err
	}
	// refineAmountIn left the result of amountIn - 1 in q.run: run amountIn itself on the effective balances
	// (no second square root) and settle it exactly like CalcAmountOut does.
	if _, err := forwardOut(&q.quoteAlloc, s.program, &amountIn, &effIn, &effOut, tokenInLt); err != nil {
		return nil, err
	}
	if err := s.settle(&q.quoteAlloc, in, out, &amountIn, params.Limit); err != nil {
		return nil, err
	}
	q.amountIn = pool.TokenAmt{Token: s.Info.Tokens[in], Amount: amountIn}
	// The amount out is at least the target, so nothing of it remains.
	q.remaining = pool.TokenAmt{Token: s.Info.Tokens[out]}
	q.result = pool.CalcAmtInResult{
		TokenAmountIn:           &q.amountIn,
		RemainingTokenAmountOut: &q.remaining,
		Gas:                     q.quoteAlloc.result.Gas,
		SwapInfo:                q.quoteAlloc.result.SwapInfo,
	}
	return &q.result, nil
}

// forwardOut runs the program for amountIn on balances that are already effective, into q.run, and returns
// the amountOut. It runs in the buffers of q, so that the search allocates nothing of its own.
func forwardOut(q *quoteAlloc, prog []Instruction, amountIn, effIn, effOut *uint256.Int, tokenInLt bool) (uint256.Int, error) {
	q.run.FeeIns = q.feeBuffer[:0]
	err := runProgramFrom(&q.run, prog, effIn, effOut, amountIn, tokenInLt, true)
	return q.run.AmountOut, err
}

// refineAmountIn moves amountIn to the smallest value whose amountOut reaches target, checking it forward:
// out(amountIn) >= target > out(amountIn-1). The output never falls as amountIn grows, so it walks one wei
// at a time and gives up with ErrNoConvergence after maxRefineSteps steps.
func refineAmountIn(q *quoteAlloc, prog []Instruction, amountIn, target, effIn, effOut *uint256.Int, tokenInLt bool) error {
	for range maxRefineSteps {
		got, err := forwardOut(q, prog, amountIn, effIn, effOut, tokenInLt)
		if err != nil {
			return err
		}
		if got.Lt(target) {
			if _, overflow := amountIn.AddOverflow(amountIn, big256.U1); overflow {
				return ErrOverflow
			}
			continue
		}
		if amountIn.Eq(big256.U1) {
			return nil
		}
		var prev uint256.Int
		prev.SubUint64(amountIn, 1)
		less, err := forwardOut(q, prog, &prev, effIn, effOut, tokenInLt)
		if err != nil {
			return err
		}
		if less.Lt(target) {
			return nil
		}
		*amountIn = prev
	}
	return ErrNoConvergence
}
