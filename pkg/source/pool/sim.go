package pool

import (
	"fmt"
	"slices"
	"strings"

	"github.com/holiman/uint256"
	"github.com/samber/lo"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
)

type SimInfo struct {
	Address     string
	Exchange    string
	Type        string
	Tokens      []string
	Reserves    []uint256.Int
	BlockNumber uint64
}

// Sim is the base of a simulator, which embeds it and adds CalcAmtOut, UpdateState, CloneState and
// GetMetaInfo to implement IPoolSim. It leaves out CloneState on purpose, so that forgetting it does not go unnoticed.
type Sim struct {
	Info SimInfo
}

// SimFromEntity builds a Sim from e. An empty reserve is zero; a malformed one is an error.
func SimFromEntity(e entity.Pool) (Sim, error) {
	reserves := make([]uint256.Int, len(e.Reserves))
	for i, r := range e.Reserves {
		if r == "" {
			continue
		}
		if err := reserves[i].SetFromDecimal(r); err != nil {
			return Sim{}, fmt.Errorf("reserve %d %q: %w", i, r, err)
		}
	}
	return Sim{SimInfo{
		Address:     e.Address,
		Exchange:    e.Exchange,
		Type:        e.Type,
		Tokens:      lo.Map(e.Tokens, func(t *entity.PoolToken, _ int) string { return strings.ToLower(t.Address) }),
		Reserves:    reserves,
		BlockNumber: e.BlockNumber,
	}}, nil
}

func (s *Sim) GetTokens() []string { return s.Info.Tokens }

// GetReserves returns the simulator's own reserves: callers must not write to them, and UpdateState can
// change the values in place, so copy them to keep them across a swap.
func (s *Sim) GetReserves() []uint256.Int { return s.Info.Reserves }

func (s *Sim) GetAddress() string { return s.Info.Address }

func (s *Sim) GetExchange() string { return s.Info.Exchange }

func (s *Sim) GetType() string { return s.Info.Type }

func (s *Sim) GetTokenIndex(address string) int { return slices.Index(s.Info.Tokens, address) }

func (s *Sim) CalcLimit() map[string]*uint256.Int { return nil }

func (s *Sim) GetApprovalAddress(_, _ string) string { return "" }

// CanSwapTo returns every other token. Pools with custom logic override it, and CanSwapFrom with it.
func (s *Sim) CanSwapTo(address string) []string {
	if s.GetTokenIndex(address) < 0 {
		return nil
	}
	return lo.Without(s.Info.Tokens, address)
}

func (s *Sim) CanSwapFrom(address string) []string { return s.CanSwapTo(address) }
