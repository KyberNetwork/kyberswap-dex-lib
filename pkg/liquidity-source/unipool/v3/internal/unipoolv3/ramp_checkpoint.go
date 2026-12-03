//nolint:unused // reached through SwapExactIn once the swap commit is ported
package unipoolv3

import (
	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/unipool/v3/internal/unipoolv3/curve"
	fp "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/unipool/v3/internal/unipoolv3/fixedpoint"
)

// The checkpoint writers of UniPoolPairRamp that the swap's
// preamble reaches through the liquidation's checkpoint refresh (UniPoolPairRepeg.refreshCheckpoint).
// The reads are package curve's and ramp.go's; _checkpointD's two-argument
// overload, _checkpointScaledD and the ramp setters are reached by no swap's preamble.

// checkpointD writes s.invariantD and stamps it with the (ann, gamma) it was solved under.
//
// port of UniPoolPairRamp._checkpointD(Storage,uint256,uint256,uint256).
func (x *call) checkpointD(d, ann, gamma *uint256.Int) {
	p := &x.s.Pair
	p.InvariantD = *d
	p.InvariantDAnn = fp.ToUint64(ann)
	p.InvariantDGamma = fp.ToUint64(gamma)
}

// markCheckpointUnsolved flags the checkpoint as no longer a solve of the committed reserves.
//
// port of UniPoolPairRamp._markCheckpointUnsolved.
func (x *call) markCheckpointUnsolved() {
	p := &x.s.Pair
	p.InvariantDGamma = p.InvariantDGamma | curve.CheckpointUnsolved
}

// dischargeRampDebt clears the ramp re-baseline debt (s.futureAGammaTime) once block.timestamp reached it; mid-ramp,
// and at zero (already discharged), it stays.
//
// port of UniPoolPairRamp._dischargeRampDebt.
func (x *call) dischargeRampDebt() {
	p := &x.s.Pair
	rampDebt := p.FutureAGammaTime
	if rampDebt != 0 && x.now >= rampDebt {
		p.FutureAGammaTime = 0
	}
}
