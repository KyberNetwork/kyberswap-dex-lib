package syncswap

import (
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/holiman/uint256"
	"github.com/stretchr/testify/assert"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
)

// The vault holds WETH as native ETH: its WETH balance is zero, which would reject every swap of a WETH pool.
func TestVaultBalances_WETHIsNative(t *testing.T) {
	t.Parallel()
	weth := common.HexToAddress("0xe5D7C2a44FfDDf6b295A15c148167daaAf5Cf34f")
	p := entity.Pool{Tokens: []*entity.PoolToken{
		{Address: "0x2416092f143378750bb29b79ed961ab195cceea5"}, {Address: "0xe5d7c2a44ffddf6b295a15c148167daaaf5cf34f"}}}
	v := vaultBalances{tokens: [2]*uint256.Int{uint256.NewInt(5), new(uint256.Int)}, wETH: weth, native: uint256.NewInt(9)}
	assert.Equal(t, "5", v.of(p, 0).Dec())
	assert.Equal(t, "9", v.of(p, 1).Dec())
}
