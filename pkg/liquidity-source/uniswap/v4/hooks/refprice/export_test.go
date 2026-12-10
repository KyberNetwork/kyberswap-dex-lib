package refprice

import (
	"testing"
	"time"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
)

// SampledSimulator is the unit tests' simulator and a swap it fills.
func SampledSimulator(t *testing.T) (pool.IPoolSimulator, pool.CalcAmountOutParams) {
	return simulator(t, testState(), time.Now().Unix()), buyParams(2500)
}
