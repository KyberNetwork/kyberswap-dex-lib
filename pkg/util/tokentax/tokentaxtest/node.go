// Package tokentaxtest is a node for tests whose code runs tokentax's probe: it answers the probe's
// deployless calls with the taxes a test sets, and records them. It takes the probe contract
// (tokentax.ProbeContract) as an argument, so that tokentax's own tests can use it too.
package tokentaxtest

import (
	"sync/atomic"
	"testing"

	"github.com/holiman/uint256"
	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/ephemeral"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/testutil"
)

// Tax is one token's entry of the probe's result.
type Tax = struct {
	Status  uint8
	BuyBps  *uint256.Int
	SellBps *uint256.Int
}

// Probed is the entry of a token with status and rates.
func Probed(status uint8, buy, sell uint64) Tax {
	return Tax{Status: status, BuyBps: uint256.NewInt(buy), SellBps: uint256.NewInt(sell)}
}

// Answer answers a probe run with taxes, one per token probed.
func Answer(t testing.TB, probe *ephemeral.Contract, taxes ...Tax) func() ([]byte, error) {
	return func() ([]byte, error) {
		payload, err := probe.PackResult(taxes)
		require.NoError(t, err)
		return nil, testutil.Revert(payload)
	}
}

// Node is a node at block head whose deployless calls are probe runs, answered by answer; it counts
// them and records the arguments, block tag and gas of the last.
type Node struct {
	*testutil.NodeStub
	Calls atomic.Int32
	Args  []any
	Tag   string
	Gas   uint64
}

// NewNode is a Node. state answers every other eth_call (nil: a test that calls none).
func NewNode(t testing.TB, probe *ephemeral.Contract, chainID, head uint64, answer func() ([]byte, error),
	state func(testutil.NodeCall) ([]byte, error)) *Node {
	t.Helper()
	n := &Node{}
	n.NodeStub = testutil.NewNodeStub(t, chainID, head, func(c testutil.NodeCall) ([]byte, error) {
		if c.To != nil {
			require.NotNil(t, state, "only the probe is called")
			return state(c)
		}
		args, err := probe.UnpackArgs(c.Data)
		require.NoError(t, err)
		n.Args, n.Tag, n.Gas = args, c.Tag, c.Gas
		n.Calls.Add(1)
		return answer()
	})
	return n
}
