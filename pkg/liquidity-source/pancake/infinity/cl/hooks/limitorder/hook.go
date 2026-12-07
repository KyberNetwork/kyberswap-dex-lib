package limitorder

import (
	"github.com/ethereum/go-ethereum/common"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/pancake/infinity/cl"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/bignumber"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/valueobject"
)

// CLLimitOrderHook._afterSwap looks for an order at every tick spacing between the pool's ticks before and after the
// swap. Each step costs stepGas and leaves stepWords words in memory, whose expansion cost is quadratic.
// Filling the orders it finds costs extra and is not counted.
const (
	baseGas   = 17_000
	stepGas   = 3_560
	stepWords = 15
)

var _ = cl.RegisterHooksFactory(func(param *cl.HookParam) cl.Hook {
	return &Hook{BaseHook: cl.NewBaseHook(valueobject.ExchangePancakeInfinityCLLO, param)}
}, common.HexToAddress("0x6AdC560aF85377f9a73d17c658D798c9B39186e8"))

type Hook struct{ *cl.BaseHook }

func (h *Hook) AfterSwap(params *cl.AfterSwapParams) (*cl.AfterSwapResult, error) {
	var steps int64
	if params.TickSpacing > 0 {
		steps = int64(tickIndex(params.NextTick, params.TickSpacing) - tickIndex(params.Tick, params.TickSpacing))
		steps = max(steps, -steps)
	}
	words := steps * stepWords
	return &cl.AfterSwapResult{
		HookFee: bignumber.ZeroBI,
		Gas:     baseGas + steps*stepGas + words*words/512,
	}, nil
}

// tickIndex is tick / spacing rounded down, as in CLLimitOrderHook.getTickLower.
func tickIndex(tick, spacing int) int {
	index := tick / spacing
	if tick%spacing < 0 {
		index--
	}
	return index
}
