package prop

import (
	"errors"
	"time"

	"github.com/ethereum/go-ethereum/common"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/kipseli"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/valueobject"
)

const (
	DexType = "kipseli-prop"

	// defaultGas is the mean of direction means across 38 cold Base executeKipseliPromm
	// (0x5c91...5e7f) fork measurements (4 pairs x 2 dirs: 537k-587k; 10 Tenderly traces avg 551.7k).
	defaultGas = 558_839

	// maxAge bounds how long a probed ladder may be quoted against before a
	// fresher one is required — mirrors titan-prop's freshnessTTL.
	maxAge = 30 * time.Second
)

// defaultGasByChain overrides defaultGas for chains whose helper path differs.
var defaultGasByChain = map[valueobject.ChainID]int64{
	// Ethereum executeKipseliTitan (0x7081...57cd): mean of direction means across 26 cold
	// mainnet traces (7 dirs: 356k-402k) incl. per-token helper overhead.
	valueobject.ChainIDEthereum: 382_451,
}

// defaultDest is the KyberSwap executor, the `dest` kipseli keys its
// per-taker quoters by (QuoteRouter.signerToDest on the prop venues).
var defaultDest = common.HexToAddress("0x8f10b468b06c6fd214b65f87778827f7d113f996")

var (
	ErrInvalidToken          = kipseli.ErrInvalidToken
	ErrInsufficientLiquidity = kipseli.ErrInsufficientLiquidity

	ErrUnexpectedLensRevert = errors.New("kipseli-prop: lens reverted without a snapshot")
	ErrNoQuoter             = errors.New("kipseli-prop: no quoter resolved for dest")
)
