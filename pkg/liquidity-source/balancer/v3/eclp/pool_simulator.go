package eclp

import (
	"github.com/KyberNetwork/int256"
	"github.com/goccy/go-json"
	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/balancer/v3/base"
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
	} else if extra.Extra == nil {
		return nil, shared.ErrInvalidExtra
	} else if extra.Buffers == nil {
		extra.Buffers = make([]*shared.ExtraBuffer, len(entityPool.Tokens))
	}

	var staticExtra shared.StaticExtra
	if err := json.Unmarshal([]byte(entityPool.StaticExtra), &staticExtra); err != nil {
		return nil, err
	}

	return base.NewPoolSimulator(params, extra.Extra, &staticExtra, newSwapper(extra), nil)
}

func newSwapper(extra Extra) *PoolSimulator {
	return &PoolSimulator{
		eclpParams: extra.ECLPParams,
		inv:        newInvariantAt(extra.BalancesLiveScaled18, extra.ECLPParams),
	}
}

type PoolSimulator struct {
	eclpParams *ECLPParams

	// inv is the invariant of the balances the pool was built with: every quote needs the invariant of its
	// balances, and it depends on nothing else. Found by NewPoolSimulator, never written after, and used only for
	// those balances. nil (after msgpack decoding) is unused.
	inv *invariantAt `msgpack:"-"`
}

// invariantAt is CalculateInvariantWithError's result for one pair of balances: the invariant and its error, or
// the error finding them.
type invariantAt struct {
	balances          [2]uint256.Int
	invariant, invErr *int256.Int
	err               error
}

func newInvariantAt(balances []*uint256.Int, params *ECLPParams) *invariantAt {
	if params == nil || len(balances) != 2 || balances[0] == nil || balances[1] == nil {
		return nil
	}
	at := &invariantAt{balances: [2]uint256.Int{*balances[0], *balances[1]}}
	at.invariant, at.invErr, at.err = math.GyroECLPMath.CalculateInvariantWithError(balances, &params.Params, &params.D)
	return at
}

// invariantOf is CalculateInvariantWithError for balances, taken from inv when they are its balances. The caller
// gets its own copies.
func (p *PoolSimulator) invariantOf(balances []*uint256.Int) (*int256.Int, *int256.Int, error) {
	if at := p.inv; at != nil && len(balances) == 2 && balances[0] != nil && balances[1] != nil &&
		balances[0].Eq(&at.balances[0]) && balances[1].Eq(&at.balances[1]) {
		if at.err != nil {
			return nil, nil, at.err
		}
		return at.invariant.Clone(), at.invErr.Clone(), nil
	}
	return math.GyroECLPMath.CalculateInvariantWithError(balances, &p.eclpParams.Params, &p.eclpParams.D)
}

func (p *PoolSimulator) BaseGas() int64 {
	return baseGas
}

// OnSwap https://arbiscan.io/address/0xc09a98b0138d8cfceff0e4ef672e8bd30ec6eda9#code#F1#L156
func (p *PoolSimulator) OnSwap(param shared.PoolSwapParams) (amountOutScaled18 *uint256.Int, err error) {
	eclpParams, derivedECLPParams := &p.eclpParams.Params, &p.eclpParams.D
	invariant := &math.Vector2{}
	{
		currentInvariant, invErr, err := p.invariantOf(param.BalancesScaled18)
		if err != nil {
			return nil, err
		}

		invariant.X = new(int256.Int)
		invariant.X = invariant.X.Add(
			currentInvariant,
			invariant.X.Mul(math.I2, invErr),
		)

		invariant.Y = currentInvariant
	}

	if param.Kind == shared.ExactIn {
		amountOutScaled18, err = math.GyroECLPMath.CalcOutGivenIn(
			param.BalancesScaled18,
			param.AmountGivenScaled18,
			param.IndexIn == 0,
			eclpParams,
			derivedECLPParams,
			invariant,
		)
	} else {
		amountOutScaled18, err = math.GyroECLPMath.CalcInGivenOut(
			param.BalancesScaled18,
			param.AmountGivenScaled18,
			param.IndexIn == 0,
			eclpParams,
			derivedECLPParams,
			invariant,
		)
	}

	if err != nil {
		return nil, err
	}

	return
}
