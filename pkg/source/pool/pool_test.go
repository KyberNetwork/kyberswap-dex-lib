package pool

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestSim_CanSwapTo(t *testing.T) {
	t.Parallel()
	s := &Sim{Info: SimInfo{Tokens: []string{"token1", "token2", "token3"}}}
	assert.Equal(t, []string{"token2", "token3"}, s.CanSwapTo("token1"))
	assert.Equal(t, []string{"token1", "token3"}, s.CanSwapFrom("token2"))
	assert.Nil(t, s.CanSwapTo("token4"))
}
