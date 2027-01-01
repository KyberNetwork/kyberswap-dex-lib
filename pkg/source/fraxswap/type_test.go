package fraxswap

import (
	"math/big"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestUnpackReserveAfterTwamm(t *testing.T) {
	t.Parallel()
	one, two := big.NewInt(1), big.NewInt(2)
	data, err := pairABI.Methods[poolMethodGetReserveAfterTwamm].Outputs.Pack(one, two, one, one, one)
	require.NoError(t, err)

	var out ReserveAfterTwammOutput
	require.NoError(t, pairABI.UnpackIntoInterface(&out, poolMethodGetReserveAfterTwamm, data))
	assert.Equal(t, one, out.Reserve0)
	assert.Equal(t, two, out.Reserve1)
}
