package fraxswap

import (
	"math/big"
	"testing"

	"github.com/KyberNetwork/ethrpc/abi"
	"github.com/holiman/uint256"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestUnpackReserveAfterTwamm(t *testing.T) {
	t.Parallel()
	one, two := big.NewInt(1), big.NewInt(2)
	data, err := pairABI.Methods[poolMethodGetReserveAfterTwamm].Outputs.Pack(one, two, one, one, one)
	require.NoError(t, err)

	var out ReserveAfterTwammOutput
	require.NoError(t, abi.UnpackIntoInterface(&pairABI, &out, poolMethodGetReserveAfterTwamm, data))
	assert.Equal(t, uint256.NewInt(1), out.Reserve0)
	assert.Equal(t, uint256.NewInt(2), out.Reserve1)
}
