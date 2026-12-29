package someswapv1

import (
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/core/types"
	"github.com/stretchr/testify/require"
)

// The tracker takes reserves from the latest Sync log, so the event must decode into uint256.
func TestDecodeSyncEvent(t *testing.T) {
	t.Parallel()
	data := append(common.BigToHash(common.Big32).Bytes(), common.BigToHash(common.Big257).Bytes()...)
	got, err := decodeSyncEvent(types.Log{Data: data})
	require.NoError(t, err)
	require.Equal(t, "32", got.Reserve0.String())
	require.Equal(t, "257", got.Reserve1.String())
}
