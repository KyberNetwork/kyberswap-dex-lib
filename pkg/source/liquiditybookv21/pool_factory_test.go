package liquiditybookv21

import (
	"context"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	ethtypes "github.com/ethereum/go-ethereum/core/types"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A creation log must be filed under the new pool, not the factory, or its state is never read.
func TestPoolFactory_DecodePoolAddressesFromFactoryLog(t *testing.T) {
	t.Parallel()

	factory := NewPoolFactory(&Config{DexID: "x"})
	pool := common.HexToAddress("0x1111111111111111111111111111111111111111")

	for _, name := range []string{"LBPairCreated", "LBPairCreated0"} {
		event := factoryABI.Events[name]
		log := ethtypes.Log{
			Address: common.HexToAddress("0x2222222222222222222222222222222222222222"),
			Topics:  []common.Hash{event.ID},
		}
		for _, arg := range event.Inputs {
			var word common.Hash
			switch {
			case arg.Indexed:
				log.Topics = append(log.Topics, word)
				continue
			case arg.Type.String() == "address": // the only unindexed address is the pool
				word = common.BytesToHash(pool[:])
			}
			log.Data = append(log.Data, word[:]...)
		}

		addrs, err := factory.DecodePoolAddressesFromFactoryLog(context.Background(), log)
		require.NoError(t, err, name)
		assert.Equal(t, []string{hexutil.Encode(pool[:])}, addrs, name)
	}

	other, err := factory.DecodePoolAddressesFromFactoryLog(context.Background(),
		ethtypes.Log{Topics: []common.Hash{{}}})
	require.NoError(t, err)
	assert.Empty(t, other)
}
