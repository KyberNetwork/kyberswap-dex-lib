package quartzbackstop

import (
	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/abi"
)

// The ABIs hold only what the lister and the tracker call. Every uint256 view the package reads is
// declared with a bytes32 output: a static uint256 return is one big-endian 32-byte word, so the
// tracker reads it straight into a uint256.Int (word), with no arbitrary-precision decoding. A
// selector depends only on the name and the inputs, which keep their real types.
var (
	registryABI = abi.MustParseABI(registryABIData)
	vaultABI    = abi.MustParseABI(vaultABIData)
	shareABI    = abi.MustParseABI(shareABIData)
)

// word is a uint256 return value read as its 32-byte ABI word.
func word(b *[32]byte) *uint256.Int {
	return new(uint256.Int).SetBytes32(b[:])
}
