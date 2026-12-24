package daikonprop

import (
	"slices"
	"time"

	"github.com/goccy/go-json"
	"github.com/holiman/uint256"
	"github.com/samber/lo"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
)

// PoolSimulator prices a Daikon pAMM pair. Tokens are [base, quote].
type PoolSimulator struct {
	pool.Sim
	Extra
	StaticExtra

	// staleCheck gates on the observation TTL. The liquidity indexer runs with it off.
	staleCheck bool
}

var _ = pool.RegisterFactory(DexType, NewPoolSimulator)

func NewPoolSimulator(params pool.FactoryParams) (*PoolSimulator, error) {
	ep := params.EntityPool
	if len(ep.Tokens) != 2 || len(ep.Reserves) != 2 {
		return nil, ErrInvalidToken
	}
	var extra Extra
	if err := json.Unmarshal([]byte(ep.Extra), &extra); err != nil {
		return nil, err
	}
	if extra.BaseDecimals > 18 || extra.QuoteDecimals > 18 {
		return nil, ErrInvalidToken
	}
	var staticExtra StaticExtra
	if err := json.Unmarshal([]byte(ep.StaticExtra), &staticExtra); err != nil {
		return nil, err
	}
	extra.normalize()
	sim, err := pool.SimFromEntity(ep)
	if err != nil {
		return nil, err
	}
	return &PoolSimulator{
		Sim:         sim,
		Extra:       extra,
		StaticExtra: staticExtra,
		staleCheck:  params.Opts.StaleCheck,
	}, nil
}

// CalcAmtOut quotes in uint256 amounts at the static fee.
func (s *PoolSimulator) CalcAmtOut(params pool.CalcAmtOutParams) (*pool.CalcAmtOutResult, error) {
	return s.CalcAmtOutWithFee(params, s.FeePpm)
}

// CalcAmtOutWithFee is CalcAmtOut with a per-swap swapData fee. feePpm above MaxFeePpm is cut.
func (s *PoolSimulator) CalcAmtOutWithFee(params pool.CalcAmtOutParams, feePpm uint64) (*pool.CalcAmtOutResult, error) {
	indexIn, indexOut := s.GetTokenIndex(params.TokenAmountIn.Token), s.GetTokenIndex(params.TokenOut)
	if indexIn < 0 || indexOut < 0 || indexIn == indexOut {
		return nil, ErrInvalidToken
	}
	if params.TokenAmountIn.Amount.IsZero() {
		return nil, ErrZeroAmountIn
	}
	if s.Paused || s.ObservedAtMs == 0 {
		return nil, ErrNotTrading
	}
	// Mirrors the pair: live while observedAtMs/1000 + ttl >= block.timestamp.
	if s.staleCheck && s.ObservedAtMs/1000+s.TTL < uint64(time.Now().Unix()) {
		return nil, ErrExpired
	}

	buy := indexIn == 1 // quote in is BuyBase
	var amountOut uint256.Int
	var info SwapInfo
	if err := s.quoteExactIn(&params.TokenAmountIn.Amount, buy, feePpm, &amountOut, &info); err != nil {
		return nil, err
	}
	if amountOut.IsZero() {
		return nil, ErrZeroAmountOut
	}
	vault := s.VaultBase
	if !buy {
		vault = s.VaultQuote
	}
	if amountOut.Gt(vault) {
		return nil, ErrVaultInventory
	}

	return &pool.CalcAmtOutResult{
		TokenAmountOut: &pool.TokenAmt{Token: params.TokenOut, Amount: amountOut},
		Gas:            lo.Ternary(buy, gasBuyBase, gasSellBase),
		SwapInfo:       info,
	}, nil
}

// UpdateState spends the capacity tiers and custody inventory the swap consumed.
func (s *PoolSimulator) UpdateState(params pool.UpdateStateParams) {
	info, ok := params.SwapInfo.(SwapInfo)
	if !ok {
		return
	}
	c1, c2, vault, vaultIdx := s.SellC1, s.SellC2, s.VaultQuote, 1
	if info.BuyBase {
		c1, c2, vault, vaultIdx = s.BuyC1, s.BuyC2, s.VaultBase, 0
	}
	c1.Sub(c1, info.C1Used)
	c2.Sub(c2, info.C2Used)
	vault.Sub(vault, &params.TokenAmountOut.Amount)

	s.Info.Reserves = slices.Clone(s.Info.Reserves)
	// A stale SwapInfo would wrap, as the old two's-complement view of a negative reserve did.
	s.Info.Reserves[vaultIdx].Sub(&s.Info.Reserves[vaultIdx], &params.TokenAmountOut.Amount)
}

// CloneState deep-copies the capacity and inventory ints UpdateState writes in place.
func (s *PoolSimulator) CloneState() pool.IPoolSim {
	cloned := *s
	cloned.BuyC1, cloned.BuyC2 = s.BuyC1.Clone(), s.BuyC2.Clone()
	cloned.SellC1, cloned.SellC2 = s.SellC1.Clone(), s.SellC2.Clone()
	cloned.VaultBase, cloned.VaultQuote = s.VaultBase.Clone(), s.VaultQuote.Clone()
	return &cloned
}

func (s *PoolSimulator) GetMetaInfo(_, _ string) any {
	return MetaInfo{
		Router:          s.Router,
		ApprovalAddress: s.Router,
		PartnerID:       s.PartnerID,
		FeePpm:          min(s.FeePpm, MaxFeePpm),
		BlockNumber:     s.Info.BlockNumber,
	}
}
