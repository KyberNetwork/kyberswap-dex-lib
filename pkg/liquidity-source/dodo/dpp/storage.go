package dpp

import (
	"github.com/KyberNetwork/blockchain-toolkit/number"
	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/dodo/libv2"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/dodo/shared"
)

// https://github.com/DODOEX/contractV2/blob/c58c067c4038437610a9cc8aef8f8025e2af4f63/contracts/DODOPrivatePool/impl/DPPStorage.sol#L51
//
// It returns the adjusted state refreshAdjusted cached for the current state. Without one (the adjustment failed,
// or the simulator was not built by NewPoolSimulator) it adjusts again, which reports a failure as it always has.
func (p *PoolSimulator) getPMMState() libv2.PMMState {
	if p.adjusted != nil {
		return *p.adjusted
	}
	clonedState := p.PMMState
	libv2.AdjustedTarget(&clonedState)
	return clonedState
}

// refreshAdjusted caches the adjusted state of the current PMMState. Call it after every write to PMMState.
func (p *PoolSimulator) refreshAdjusted() {
	p.adjusted = libv2.AdjustedState(p.PMMState)
}

// AfterMsgpackUnmarshal caches the adjusted state of a decoded simulator, as the cache is not encoded.
func (p *PoolSimulator) AfterMsgpackUnmarshal() error {
	p.refreshAdjusted()
	return nil
}

// updateStateSellBase writes the state sellBase leaves
// (https://github.com/DODOEX/contractV2/blob/c58c067c4038437610a9cc8aef8f8025e2af4f63/contracts/DODOPrivatePool/impl/DPPTrader.sol#L42):
// both reserves set to the balances after the transfers out (so both unsynced surpluses are taken in; the lp fee
// stays in the pool, the mt fee leaves it) and, when R changes, R and the target of the token sold.
func (p *PoolSimulator) updateStateSellBase(swapInfo shared.V2SwapInfo, receiveQuoteAmount *uint256.Int) {
	p.B = number.Add(p.B, swapInfo.PayAmount)
	p.Q = number.Sub(number.Add(p.Q, &p.quoteSurplus), number.Add(receiveQuoteAmount, swapInfo.MtFee))
	p.baseSurplus.Clear()
	p.quoteSurplus.Clear()
	if p.R != swapInfo.NewR {
		p.B0 = new(uint256.Int).Set(swapInfo.NewTarget)
		p.R = swapInfo.NewR
	}

	p.refreshAdjusted()
}

// updateStateSellQuote is updateStateSellBase for sellQuote:
// https://github.com/DODOEX/contractV2/blob/c58c067c4038437610a9cc8aef8f8025e2af4f63/contracts/DODOPrivatePool/impl/DPPTrader.sol#L77
func (p *PoolSimulator) updateStateSellQuote(swapInfo shared.V2SwapInfo, receiveBaseAmount *uint256.Int) {
	p.B = number.Sub(number.Add(p.B, &p.baseSurplus), number.Add(receiveBaseAmount, swapInfo.MtFee))
	p.Q = number.Add(p.Q, swapInfo.PayAmount)
	p.baseSurplus.Clear()
	p.quoteSurplus.Clear()
	if p.R != swapInfo.NewR {
		p.Q0 = new(uint256.Int).Set(swapInfo.NewTarget)
		p.R = swapInfo.NewR
	}

	p.refreshAdjusted()
}
