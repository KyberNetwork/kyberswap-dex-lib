package angstrom

import (
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/stretchr/testify/assert"
)

// The contract's key is bytes27(hash << 40): a hash with a leading zero byte must not be re-aligned.
func TestKeyFromAssets_LeadingZeroHash(t *testing.T) {
	t.Parallel()
	asset0 := common.HexToAddress("0x1")
	for i := int64(2); i < 10_000; i++ {
		var asset1 common.Address
		asset1[18], asset1[19] = byte(i>>8), byte(i)
		hash := crypto.Keccak256(common.LeftPadBytes(asset0[:], 32), common.LeftPadBytes(asset1[:], 32))
		if hash[0] == 0 {
			assert.Equal(t, hash[5:32], keyFromAssetsUnchecked(asset0, asset1))
			return
		}
	}
	t.Fatal("no pair with a leading zero hash byte")
}
