package stable

import (
	"github.com/goccy/go-json"
	"github.com/holiman/uint256"
	"github.com/samber/lo"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/balancer/v3/base"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/balancer/v3/hooks"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/balancer/v3/math"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/balancer/v3/shared"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
)

var _ = pool.RegisterFactory(DexType, NewPoolSimulator)

func NewPoolSimulator(params pool.FactoryParams) (*base.PoolSimulator, error) {
	entityPool := params.EntityPool
	var extra Extra
	if err := json.Unmarshal([]byte(entityPool.Extra), &extra); err != nil {
		return nil, err
	}

	var staticExtra shared.StaticExtra
	if err := json.Unmarshal([]byte(entityPool.StaticExtra), &staticExtra); err != nil {
		return nil, err
	}

	var hook hooks.IHook
	switch staticExtra.HookType {
	case shared.StableSurgeHookType:
		if isRisky(extra.SurgePercentages, entityPool, params.ChainID) {
			return nil, shared.ErrUnsupportedHook
		}
		hook = hooks.NewStableSurgeHook(extra.MaxSurgeFeePercentage, extra.SurgeThresholdPercentage)
	}

	sim := &PoolSimulator{currentAmp: extra.AmplificationParameter}
	sim.cacheInvariant(extra.BalancesLiveScaled18)
	return base.NewPoolSimulator(params, extra.Extra, &staticExtra, sim, hook)
}

type PoolSimulator struct {
	currentAmp *uint256.Int

	// invariant is the invariant of the pool's live balances when it was made, or the error computing it. Clones
	// share this PoolSimulator, so it is never written after the pool is made: OnSwap uses it when its balances
	// are those balances and computes the invariant as before otherwise.
	invariant *invariantEntry `msgpack:"-"`
}

type invariantEntry struct {
	balances  []uint256.Int
	invariant uint256.Int
	err       error
}

// cacheInvariant computes the invariant of balances. It caches nothing when computing it panics, so a quote
// then panics as it did.
func (p *PoolSimulator) cacheInvariant(balances []*uint256.Int) {
	defer func() {
		if recover() != nil {
			p.invariant = nil
		}
	}()
	if p.currentAmp == nil {
		return
	}
	for _, b := range balances {
		if b == nil {
			return
		}
	}
	e := &invariantEntry{balances: make([]uint256.Int, len(balances))}
	for i, b := range balances {
		e.balances[i].Set(b)
	}
	inv, err := p.computeInvariant(balances, shared.RoundDown)
	if e.err = err; err == nil {
		e.invariant.Set(inv)
	}
	p.invariant = e
}

// cachedInvariant returns the invariant of balances rounded down, or the error computing it, when cached, and
// (nil, nil) when not. The invariant is new, so the caller may change it.
func (p *PoolSimulator) cachedInvariant(balances []*uint256.Int) (*uint256.Int, error) {
	e := p.invariant
	if e == nil || len(e.balances) != len(balances) {
		return nil, nil
	}
	for i := range balances {
		if balances[i] == nil || !e.balances[i].Eq(balances[i]) {
			return nil, nil
		}
	}
	if e.err != nil {
		return nil, e.err
	}
	return new(uint256.Int).Set(&e.invariant), nil
}

func (p *PoolSimulator) BaseGas() int64 {
	return baseGas
}

// OnSwap from https://etherscan.io/address/0xc1d48bb722a22cc6abf19facbe27470f08b3db8c#code#F1#L169
func (p *PoolSimulator) OnSwap(param shared.PoolSwapParams) (*uint256.Int, error) {
	invariant, err := p.cachedInvariant(param.BalancesScaled18)
	if invariant == nil && err == nil {
		invariant, err = p.computeInvariant(param.BalancesScaled18, shared.RoundDown)
	}
	if err != nil {
		return nil, err
	}

	return lo.Ternary(param.Kind == shared.ExactIn,
		math.StableMath.ComputeOutGivenExactIn, math.StableMath.ComputeInGivenExactOut,
	)(
		p.currentAmp,
		param.BalancesScaled18,
		param.IndexIn,
		param.IndexOut,
		param.AmountGivenScaled18,
		invariant,
	)
}

func (p *PoolSimulator) computeInvariant(balancesLiveScaled18 []*uint256.Int, rounding shared.Rounding) (*uint256.Int,
	error) {
	invariant, err := math.StableMath.ComputeInvariant(p.currentAmp, balancesLiveScaled18)
	if err != nil {
		return nil, err
	}

	if invariant.Sign() > 0 && rounding == shared.RoundUp {
		return invariant.AddUint64(invariant, 1), nil
	}

	return invariant, nil
}
