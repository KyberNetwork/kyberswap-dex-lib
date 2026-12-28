package uniswapv3

import (
	"testing"

	"github.com/goccy/go-json"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The stored cursor must stay a plain number: older releases cannot read a quoted one after a rollback.
func TestMetadataCursorIsPlainNumber(t *testing.T) {
	out, err := json.Marshal(Metadata{LastCreatedAtTimestamp: 123})
	require.NoError(t, err)
	assert.JSONEq(t, `{"lastCreatedAtTimestamp":123}`, string(out))

	for in, want := range map[string]uint64{
		`{"lastCreatedAtTimestamp":123}`:  123,
		`{"lastCreatedAtTimestamp":null}`: 0,
		`{}`:                              0,
	} {
		var m Metadata
		require.NoError(t, json.Unmarshal([]byte(in), &m), in)
		assert.Equal(t, want, m.LastCreatedAtTimestamp, in)
	}
}
