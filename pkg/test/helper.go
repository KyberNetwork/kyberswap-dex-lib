package test

import (
	"os"
	"testing"
)

func SkipCI(t *testing.T) {
	t.Helper()
	if os.Getenv("CI") != "" {
		t.Skip("Skipping testing in CI environment")
	}
	if testing.Short() {
		t.Skip("Skipping testing under -short")
	}
}
