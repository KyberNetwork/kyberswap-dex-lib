package boltprop

import (
	"math"
	"time"

	"github.com/goccy/go-json"
	"github.com/holiman/uint256"
	"github.com/samber/lo"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/ladder"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
)

// PoolSimulator quotes a token pair from one probed ladder per direction, each backed by its own Bolt
// pool. A direction without a pool has an empty ladder and never quotes.
type PoolSimulator struct {
	*ladder.PoolSimulator

	staticExtra StaticExtra
}

var _ = pool.RegisterFactory(DexType, NewPoolSimulator)

func NewPoolSimulator(params pool.FactoryParams) (*PoolSimulator, error) {
	ep := params.EntityPool
	base, err := ladder.NewPoolSimulatorWith(ep,
		lo.Ternary[time.Duration](params.Opts.StaleCheck, maxAge, math.MaxInt64))
	if err != nil {
		return nil, err
	}
	base.Gas = defaultGas

	var staticExtra StaticExtra
	if err := json.Unmarshal([]byte(ep.StaticExtra), &staticExtra); err != nil {
		return nil, err
	}
	// Entities of the former one-pool-per-route layout would double the liquidity of the pair entities.
	if staticExtra.Pools == [2]string{} {
		return nil, ErrNoPool
	}
	return &PoolSimulator{PoolSimulator: base, staticExtra: staticExtra}, nil
}

func (s *PoolSimulator) CloneState() pool.IPoolSimulator {
	cloned := *s
	cloned.PoolSimulator = s.PoolSimulator.CloneState().(*ladder.PoolSimulator)
	return &cloned
}

// UpdateState and UpdateBalance keep the input token's reserve: it is the base reserve of the other
// direction's pool, which a swap in this direction never touches.
func (s *PoolSimulator) UpdateState(params pool.UpdateStateParams) {
	r0, r1 := s.Reserve0, s.Reserve1
	s.PoolSimulator.UpdateState(params)
	s.keepReserve(s.GetTokenIndex(params.TokenAmountIn.Token), r0, r1)
}

func (s *PoolSimulator) UpdateBalance(params pool.UpdateBalanceParams) {
	r0, r1 := s.Reserve0, s.Reserve1
	s.PoolSimulator.UpdateBalance(params)
	s.keepReserve(s.GetTokenIndex(params.TokenAmountIn.Token), r0, r1)
}

func (s *PoolSimulator) keepReserve(i int, r0, r1 *uint256.Int) {
	switch i {
	case 0:
		s.Reserve0, s.Info.Reserves[0] = r0, r0.ToBig()
	case 1:
		s.Reserve1, s.Info.Reserves[1] = r1, r1.ToBig()
	}
}

func (s *PoolSimulator) GetMetaInfo(tokenIn, _ string) any {
	meta := PoolMeta{BlockNumber: s.Info.BlockNumber}
	if i := s.GetTokenIndex(tokenIn); i >= 0 {
		meta.Pool = s.staticExtra.Pools[i]
	}
	return meta
}
