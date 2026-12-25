package shared

import (
	"strings"

	"github.com/ethereum/go-ethereum/common"
	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/valueobject"
)

func BatchRouter(chainID valueobject.ChainID, exchange string) (common.Address, bool) {
	prefix, _, _ := strings.Cut(exchange, "-")
	router, ok := BatchRouterMap[prefix]
	if !ok {
		router = BatchRouterMap[""]
	}
	v, ok := router[chainID]
	if !ok {
		v, ok = router[ChainIDDefault]
	}
	return v, ok
}

func Vault(chainID valueobject.ChainID, exchange string) common.Address {
	prefix, _, _ := strings.Cut(exchange, "-")
	if override, ok := VaultOverrideMap[prefix][chainID]; ok {
		return override
	}
	vault, ok := VaultMap[prefix]
	if !ok {
		vault = VaultMap[""]
	}
	return vault
}

var (
	feeMask  = uint256.NewInt(1<<24 - 1)
	feeScale = uint256.NewInt(1e11) // FEE_SCALING_FACTOR
)

const aggregateSwapFeeOffset = 42 // PoolConfigConst.AGGREGATE_SWAP_FEE_OFFSET

// AggregateSwapFee decodes the aggregate swap fee from poolConfigBits, the same source the Vault's
// getPoolConfig (and VaultExplorer.getAggregateFeePercentages) reads.
func (r *RpcResult) AggregateSwapFee() *uint256.Int {
	v := new(uint256.Int).SetBytes32(r.PoolData.PoolConfigBits[:])
	v.Rsh(v, aggregateSwapFeeOffset)
	v.And(v, feeMask)
	return v.Mul(v, feeScale)
}
