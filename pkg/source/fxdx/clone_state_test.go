package fxdx

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

// FeeUtilsV2 reads vault.usdfAmounts, so a clone's fees must follow the clone's vault.
func TestPoolSimulator_CloneStateFeeUtilsVault(t *testing.T) {
	t.Parallel()
	vault := NewVault()
	p := &PoolSimulator{vault: vault, feeUtils: &FeeUtilsV2{Vault: vault}}

	cloned := p.CloneState().(*PoolSimulator)

	assert.Same(t, cloned.vault, cloned.feeUtils.Vault)
	assert.Same(t, p.vault, p.feeUtils.Vault)
}
