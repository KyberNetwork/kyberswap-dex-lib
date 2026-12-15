package conditional

import (
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/ethclient/gethclient"
	"github.com/stretchr/testify/require"
)

// Only storage diffs reach the call; an account without any is dropped, and the result is a copy.
func TestCallOverrides(t *testing.T) {
	a, b := common.HexToAddress("0xa"), common.HexToAddress("0xb")
	s := State{Overrides: map[common.Address]gethclient.OverrideAccount{
		a: {StateDiff: map[common.Hash]common.Hash{{1}: {2}}, Nonce: 7},
		b: {Nonce: 1},
	}}
	got := s.CallOverrides()
	require.Len(t, got, 1)
	require.Equal(t, s.Overrides[a].StateDiff, got[a].StateDiff)
	require.Zero(t, got[a].Nonce)
	got[b] = gethclient.OverrideAccount{}
	require.Len(t, s.Overrides, 2)
}
