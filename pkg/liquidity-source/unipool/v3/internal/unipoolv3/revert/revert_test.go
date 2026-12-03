package revert

import (
	"errors"
	"fmt"
	"testing"

	"github.com/holiman/uint256"
)

func TestIsMatchesBySelectorThenArgs(t *testing.T) {
	t.Parallel()
	paused := ErrUniPoolPairPaused.WithArgs(*uint256.NewInt(1))
	if !errors.Is(paused, ErrUniPoolPairPaused) {
		t.Error("a pause with a flag must match the bare sentinel")
	}
	if !errors.Is(Panic(PanicOverflow), Panic(PanicOverflow)) {
		t.Error("Panic(0x11) must match itself")
	}
	if errors.Is(Panic(PanicOverflow), Panic(PanicDivByZero)) {
		t.Error("Panic(0x11) must not match Panic(0x12)")
	}
	if errors.Is(ErrUniPoolPairExcessiveSpread, ErrUniPoolPairInsufficientSwapLiquidity) {
		t.Error("two errors with different selectors must not match")
	}
}

func TestDataIsTheChainsRevertData(t *testing.T) {
	t.Parallel()
	if got, want := ErrUniPoolPairInsufficientSwapLiquidity.DataHex(), "0xdca9e934"; got != want {
		t.Errorf("DataHex = %s, want %s", got, want)
	}
	want := "0x4e487b71" + "0000000000000000000000000000000000000000000000000000000000000011"
	if got := Panic(PanicOverflow).DataHex(); got != want {
		t.Errorf("Panic(0x11).DataHex = %s, want %s", got, want)
	}
}

func TestRecoverTurnsAThrowIntoItsErrorAndAnyOtherPanicIntoErrInternal(t *testing.T) {
	t.Parallel()
	thrown := func() (err error) {
		defer Recover(&err)
		Throw(ErrCryptoSwapInvalidInput)
		return nil
	}
	if err := thrown(); !errors.Is(err, ErrCryptoSwapInvalidInput) {
		t.Errorf("thrown revert came back as %v", err)
	}
	broken := func() (err error) {
		defer Recover(&err)
		var s []int
		_ = s[1]
		return nil
	}
	err := broken()
	if !errors.Is(err, ErrInternal) {
		t.Errorf("a runtime panic came back as %v, want ErrInternal", err)
	}
	var rev *Error
	if errors.As(err, &rev) {
		t.Errorf("a runtime panic must never read as a contract revert: %v", err)
	}
	fine := func() (err error) {
		defer Recover(&err)
		return fmt.Errorf("plain")
	}
	if err := fine(); err == nil || err.Error() != "plain" {
		t.Errorf("Recover must leave a normal return alone, got %v", err)
	}
}
