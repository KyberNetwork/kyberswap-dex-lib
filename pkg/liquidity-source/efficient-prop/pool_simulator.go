package efficientprop

import (
	"math/big"
	"strings"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/goccy/go-json"
	"github.com/holiman/uint256"
	"github.com/samber/lo"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/ladder"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/valueobject"
)

// PoolSimulator quotes one listing door from the ladders its tracker sampled at one block (curve).
type PoolSimulator struct {
	pool.Pool

	curves [2]curve
	// custody is what the listing's pool holds of each token: it pays every listing of that pool.
	custody [2]uint256.Int
	// filled marks a direction that took a fill in this route: it takes no other. The fill moved the side's board by
	// its output, rounded up to a board unit of the output token, which can carry a later fill past a level's end or
	// the side's total where the route's own amounts would not
	filled [2]bool

	staticExtra StaticExtra
	tipCapWei   uint64
	// gas is each direction's (0: token0 in, 1: token1 in): the tracker's figures (Extra.Gas), else its class's
	// (gasOfClass); on a listing with a credit mode, its fills' inside the custody (Credit)
	gas [2]int64
	// credit is whether the listing has a credit mode (Extra.Credit): a fill at or past its ladder's first routed point
	// is a route, charged routeGas and paid past the custody, and a fill in either direction ends both, since a fill
	// moves the custody and a route the pool's debt, which every later quote of either side reads. Its pool's other
	// listings are out of the route with it: the source takes one swap a route (valueobject.SingleSwapSourceSet)
	credit   bool
	routeGas [2]int64
	// routeLimit is, per direction, the gas limit known for a route fill, which every size of the listing carries, 0
	// where none is
	routeLimit [2]int64
	// noneHeld is, per token, whether the pool held none of it at the state's block (Extra.NoneHeld): a fill with it
	// in is charged gasFirstOfInput more
	noneHeld [2]bool
	// validUntil is the last unix second a fill quoted from the state may land, the end of the sampled window
	// (Extra.ValidUntil); route finding (staleCheck) quotes no fill that lands after it, a fill landing allowance
	// seconds after its quote.
	validUntil uint64
	allowance  uint64
	// validUntilMs and allowanceMs are the same in milliseconds (Extra.ValidUntilMs, AllowanceMs) where the state has
	// them, else zero: validAt then reads the second figures.
	validUntilMs uint64
	allowanceMs  uint64
	staleCheck   bool
	// feeDoor, where set, is the listing's verified PropAMMFeeDoor (lowercase hex); empty routes directly to the front.
	// feeDoorGas is the extra gas of the door route over the front route (added to Gas and non-zero GasLimit).
	feeDoor    string
	feeDoorGas int64
}

var (
	_ = pool.RegisterFactory(DexType, NewPoolSimulator)
	// Listings of one pool pay out of the same custody: share the limit across them, keyed by pool and token.
	_ = pool.RegisterUseSwapLimit(DexType)
)

// SwapInfo is a fill's class when it was quoted: whether it is a credit route, and on a listing with a credit mode the
// gas limit a route fill needs, where one is known. The front classes the fill again as it lands, so a size quoted inside
// the custody carries that limit too. The limit is not the charge: Gas is the least fill's of the class quoted, which a
// route through the pool's dearer lending venue spends more than, and GasLimit covers that one.
type SwapInfo struct {
	Routed   bool  `json:"routed,omitempty"`
	GasLimit int64 `json:"gasLimit,omitempty"`
}

func NewPoolSimulator(params pool.FactoryParams) (*PoolSimulator, error) {
	ep := params.EntityPool
	if params.Opts.StaleCheck && time.Since(time.Unix(ep.Timestamp, 0)) > maxAge {
		return nil, ladder.ErrStale
	}
	if len(ep.Tokens) != 2 || len(ep.Reserves) != 2 {
		return nil, ErrInvalidState
	}
	var extra Extra
	if err := json.Unmarshal([]byte(ep.Extra), &extra); err != nil {
		return nil, err
	}
	var staticExtra StaticExtra
	if err := json.Unmarshal([]byte(ep.StaticExtra), &staticExtra); err != nil {
		return nil, err
	}
	// a listing's gas: the figures its tracker decided (Extra.Gas), its credit figures where it has a credit mode
	// (below), else its class's (keyed on chain and the pool's on-chain poolCodeVersion())
	baseIn, quoteIn, ok := gasOfClass(extra.ChainID, extra.PoolCodeVersion, extra.Builder, extra.Past)
	if g := extra.Gas; g != nil {
		if g[0] <= 0 || g[1] <= 0 {
			return nil, ErrInvalidState
		}
		baseIn, quoteIn, ok = g[0], g[1], true
	}
	// a class with no figure: the tracker quotes no such listing, so a state with a ladder of
	// one is not the tracker's (a credit listing's ladders ride in Credit, at its configured figures)
	if !ok && (len(extra.Ladders[0]) > 0 || len(extra.Ladders[1]) > 0) {
		return nil, ErrInvalidState
	}

	ladders := extra.ladders()
	if params.Opts.StaleCheck && (len(ladders[0]) > 0 || len(ladders[1]) > 0) &&
		!extra.validAt(uint64(time.Now().UnixMilli())) {
		return nil, ladder.ErrStale
	}
	// Extra.FeeDoor is the single source of truth for the fee-door route (never fall back to StaticExtra).
	feeDoor := extra.FeeDoor
	var feeDoorGas int64
	if feeDoor != "" {
		if !common.IsHexAddress(feeDoor) || common.HexToAddress(feeDoor) == (common.Address{}) {
			return nil, ErrInvalidState
		}
		var ok bool
		if feeDoorGas, ok = resolveFeeDoorGas(extra.FeeDoorGas); !ok {
			return nil, ErrInvalidState
		}
		addr := common.HexToAddress(feeDoor)
		feeDoor = hexutil.Encode(addr[:])
	} else if extra.FeeDoorGas != 0 {
		return nil, ErrInvalidState
	}

	s := &PoolSimulator{
		Pool: pool.Pool{Info: pool.PoolInfo{
			Address:     ep.Address,
			Exchange:    ep.Exchange,
			Type:        ep.Type,
			Tokens:      lo.Map(ep.Tokens, func(t *entity.PoolToken, _ int) string { return t.Address }),
			Reserves:    make([]*big.Int, 2),
			BlockNumber: ep.BlockNumber,
		}},
		staticExtra:  staticExtra,
		tipCapWei:    extra.TipCapWei,
		gas:          [2]int64{baseIn, quoteIn},
		validUntil:   extra.ValidUntil,
		allowance:    extra.Allowance,
		validUntilMs: extra.ValidUntilMs,
		allowanceMs:  extra.AllowanceMs,
		staleCheck:   params.Opts.StaleCheck,
		noneHeld:     [2]bool{extra.NoneHeld&1 != 0, extra.NoneHeld&2 != 0},
		feeDoor:      feeDoor,
		feeDoorGas:   feeDoorGas,
	}
	if extra.BaseToken1 {
		s.gas = [2]int64{quoteIn, baseIn}
	}
	var from [2]int
	for i := range 2 {
		from[i] = len(ladders[i])
	}
	if c := extra.Credit; c != nil {
		// a listing with a credit mode is quoted with each class at its configured figure, its ladders in Credit alone
		if extra.CreditMode == 0 || len(extra.Ladders[0]) > 0 || len(extra.Ladders[1]) > 0 {
			return nil, ErrInvalidState
		}
		for i := range 2 {
			// a side with no route figure holds no routed point
			routes := c.From[i] >= 0 && c.From[i] < len(c.Ladders[i])
			if c.Gas[i][0] <= 0 || c.Gas[i][1] < 0 || c.Gas[i][1] == 0 && routes {
				return nil, ErrInvalidState
			}
		}
		s.credit, from = true, c.From
		s.gas, s.routeGas = [2]int64{c.Gas[0][0], c.Gas[1][0]}, [2]int64{c.Gas[0][1], c.Gas[1][1]}
		if c.Limit != nil {
			// a limit covers the gas it is for
			for i := range 2 {
				if c.Limit[i] != 0 && c.Limit[i] < c.Gas[i][1] {
					return nil, ErrInvalidState
				}
			}
			s.routeLimit = *c.Limit
		}
	} else if extra.CreditMode != 0 && (len(extra.Ladders[0]) > 0 || len(extra.Ladders[1]) > 0) {
		return nil, ErrInvalidState
	}
	for i := range 2 {
		c, err := newCurve(ladders[i], from[i])
		if err != nil {
			return nil, err
		}
		s.curves[i] = c
		if err := s.custody[i].SetFromDecimal(ep.Reserves[i]); err != nil {
			return nil, ErrInvalidState
		}
		s.Info.Reserves[i] = s.custody[i].ToBig()
	}
	return s, nil
}

func (s *PoolSimulator) CalcAmountOut(params pool.CalcAmountOutParams) (*pool.CalcAmountOutResult, error) {
	in, out := s.GetTokenIndex(params.TokenAmountIn.Token), s.GetTokenIndex(params.TokenOut)
	if in < 0 || out < 0 || in == out {
		return nil, ladder.ErrInvalidToken
	}
	if s.staleCheck && !s.validAtMs(uint64(time.Now().UnixMilli())) {
		return nil, ladder.ErrStale
	}
	if s.filled[in] {
		return nil, ErrSecondFill
	}
	if params.TokenAmountIn.Amount == nil || params.TokenAmountIn.Amount.Sign() <= 0 {
		return nil, ladder.ErrZeroAmountIn
	}
	amountIn, overflow := uint256.FromBig(params.TokenAmountIn.Amount)
	if overflow {
		return nil, ladder.ErrAmountInTooLarge
	}

	var grossOut uint256.Int
	if err := s.curves[in].quote(amountIn, &grossOut); err != nil {
		return nil, err
	}
	if grossOut.IsZero() {
		return nil, ladder.ErrNoQuote
	}
	// a route pays past the custody (it may borrow the token it pays): its reach is its ladder's, sampled on the
	// custody as the refresh found it, so it is quoted only on a pool no fill of the route has touched
	routed := s.credit && s.curves[in].routes(amountIn)
	// the pool pays grossOut (from custody when !routed, or via its credit route when routed); on a fee-door route the door keeps fee and forwards net
	if !routed && grossOut.Gt(&s.custody[out]) {
		return nil, ladder.ErrInsufficientLiquidity
	}
	grossBig := grossOut.ToBig()
	if limit := params.Limit; limit != nil && !routed {
		if l := limit.GetLimit(s.limitKey(out)); l == nil || grossBig.Cmp(l) > 0 {
			return nil, pool.ErrNotEnoughInventory
		}
	}

	// On a fee-door route the partner quotes GROSS output (identical to the front route); the router applies its own
	// per-swap extraFeePpm to the gross output and writes word 3 (0-indexed; 4th word, bytes 96..127) of the executor calldata.
	//
	// The front picks the custody or the route when the fill lands: where another fill took the custody first, a size
	// quoted inside it is routed. So each size of the listing carries the route's limit, and its own gas.
	gas, info := s.gas[in], SwapInfo{Routed: routed, GasLimit: s.routeLimit[in]}
	if routed {
		gas = s.routeGas[in]
	}
	if s.feeDoor != "" {
		gas += s.feeDoorGas
		if info.GasLimit > 0 {
			info.GasLimit += s.feeDoorGas
		}
	}
	// the pool's first write of the input, but on a routed fill: that one as a rule hands the input on to the lender, so
	// the balance is cleared again and most of the write refunded
	if s.noneHeld[in] && !routed {
		gas += gasFirstOfInput
	}
	return &pool.CalcAmountOutResult{
		TokenAmountOut: &pool.TokenAmount{Token: params.TokenOut, Amount: grossBig},
		Fee:            &pool.TokenAmount{Token: params.TokenAmountIn.Token, Amount: new(big.Int)},
		Gas:            gas,
		SwapInfo:       info,
	}, nil
}

func (s *PoolSimulator) UpdateBalance(params pool.UpdateBalanceParams) {
	in, out := s.GetTokenIndex(params.TokenAmountIn.Token), s.GetTokenIndex(params.TokenAmountOut.Token)
	if in < 0 || out < 0 || in == out {
		return
	}
	amountIn, inOverflow := uint256.FromBig(params.TokenAmountIn.Amount)
	amountOut, outOverflow := uint256.FromBig(params.TokenAmountOut.Amount)
	if inOverflow || outOverflow {
		return
	}
	s.filled[in], s.noneHeld[in] = true, false
	if s.credit {
		s.filled[out] = true
	}
	if _, overflow := s.custody[in].AddOverflow(&s.custody[in], amountIn); overflow {
		s.custody[in].SetAllOne()
	}
	if amountOut.Gt(&s.custody[out]) {
		s.custody[out].Clear()
	} else {
		s.custody[out].Sub(&s.custody[out], amountOut)
	}
	s.Info.Reserves = []*big.Int{s.custody[0].ToBig(), s.custody[1].ToBig()}

	if limit := params.SwapLimitBig; limit != nil {
		// the input adds nothing to the pool's room for it: time alone refills an outflow bucket
		_, _, _ = limit.UpdateLimit(s.limitKey(out), s.limitKey(in), params.TokenAmountOut.Amount, new(big.Int))
	}
}

// validAt reports whether a fill quoted in unix second now, landing within the allowance, lands within the sampled
// window, where the sampled word and its maker's consent certainly stand.
func (s *PoolSimulator) validAt(now uint64) bool {
	return s.validAtMs(now * 1000)
}

// validAtMs is validAt for a quote at unix millisecond now (Extra.validAt).
func (s *PoolSimulator) validAtMs(now uint64) bool {
	return Extra{ValidUntil: s.validUntil, Allowance: s.allowance, ValidUntilMs: s.validUntilMs,
		AllowanceMs: s.allowanceMs}.validAt(now)
}

// CloneState copies what UpdateBalance writes: the custody and filled arrays are values, and Info.Reserves is replaced
// whole. The curves never change after construction, so clones share them.
func (s *PoolSimulator) CloneState() pool.IPoolSimulator {
	cloned := *s
	cloned.Info.Reserves = []*big.Int{new(big.Int).Set(s.Info.Reserves[0]), new(big.Int).Set(s.Info.Reserves[1])}
	return &cloned
}

// CalculateLimit is, for each token, what the ladder paying it out proves its pool pays at the refresh from its
// custody: its last point's output inside the custody (a credit listing's last custody point), no more than the pool
// holds (none where no ladder pays it). It is keyed by pool and token, so the listings of one pool share it, the larger
// of theirs standing (the default merge): a pool's room for a token (its balance less any fee owed, its outflow
// bucket, its cap) is shared by its listings and may be under its balance, and each ladder's top is under a fill the
// room took at the refresh. A route's reach past the custody is its own listing's (CalcAmountOut).
func (s *PoolSimulator) CalculateLimit() map[string]*big.Int {
	limits := make(map[string]*big.Int, 2)
	for out := range 2 {
		var l uint256.Int
		if c := &s.curves[1-out]; c.from > 0 {
			l.Set(&c.y[c.from-1])
		}
		if l.Gt(&s.custody[out]) {
			l.Set(&s.custody[out])
		}
		limits[s.limitKey(out)] = l.ToBig()
	}
	return limits
}

func (s *PoolSimulator) limitKey(i int) string {
	return strings.ToLower(s.staticExtra.Custody) + ":" + s.Info.Tokens[i]
}

// GetMetaInfo names what the executor data is built from and the contract the adapter may approve:
// the fee door when this listing routes through one, else the front. On a door route, word 3 (0-indexed; 4th word, bytes 96..127) of the
// executor data (extraFeePpm) is written by the router's encoder per swap and is never carried here.
func (s *PoolSimulator) GetMetaInfo(_, _ string) any {
	front := strings.ToLower(s.staticExtra.Front)
	approval := front
	if s.feeDoor != "" {
		approval = s.feeDoor
	}
	return PoolMeta{
		BlockNumber:     s.Info.BlockNumber,
		Front:           front,
		Listing:         s.staticExtra.Listing,
		ApprovalAddress: approval,
		TipCapWei:       s.tipCapWei,
		FeeDoor:         s.feeDoor,
	}
}

// gasOfClass is a listing's class figures, keyed on its chain, its pool's on-chain poolCodeVersion(), its front's
// build (builder: read through /state), and whether its pair is past its pool's hook pair: ok only where builder
// matches the chain's build kind (builderChains), the (chain, poolCodeVersion) pair is known, and both figures were
// measured (constant.go). Fails closed: an unknown or unread (0) poolCodeVersion, a build-kind mismatch, or any
// unmeasured chain or class (all but version 5's hook pair on Ethereum) returns ok=false, so such a listing is quoted
// only with figures its front's config names (Front.ListingGas, Front.ClassGas).
func gasOfClass(chainID valueobject.ChainID, poolCodeVersion uint32, builder, past bool) (baseIn, quoteIn int64, ok bool) {
	if builder != builderChains[chainID] {
		return 0, 0, false
	}
	t, known := classGasByChainVersion[classGasKey{chainID: chainID, poolCodeVersion: poolCodeVersion}]
	if !known {
		return 0, 0, false
	}
	if past {
		baseIn, quoteIn = t.pastBaseIn, t.pastQuoteIn
	} else {
		baseIn, quoteIn = t.hookBaseIn, t.hookQuoteIn
	}
	return baseIn, quoteIn, baseIn > 0 && quoteIn > 0
}
