// Package revert models an EVM revert: the custom error (or panic) a call of the pair raises, and how a port raises and
// catches it.
//
// A Solidity revert unwinds the whole call: no write survives and the caller sees one error. The port does the same
// with a Go panic carrying an *Error, thrown where the contract reverts (Throw) and caught only at an exported entry
// point (Recover), on a state the call works on alone. The math then reads line by line like the Solidity it ports,
// without an error return on each of the hundreds of checked operations.
package revert

import (
	"errors"
	"fmt"
	"strings"

	"github.com/holiman/uint256"
)

// Error is one revert of the pair: its error's name and arguments.
type Error struct {
	Name string
	Args []uint256.Int
}

func (e *Error) Error() string {
	args := make([]string, len(e.Args))
	for i := range e.Args {
		args[i] = e.Args[i].Dec()
	}
	return e.Name + "(" + strings.Join(args, ",") + ")"
}

// ErrInternal is a panic that is not a revert of the contract: a defect of the port.
var ErrInternal = errors.New("unipool-v3: internal simulator error")

// Throw reverts the call in progress with e. It never returns.
func Throw(e *Error) {
	panic(e)
}

// Recover is deferred by an exported entry point: it turns a Throw into *err, and any other panic into an ErrInternal.
func Recover(err *error) {
	switch r := recover().(type) {
	case nil:
	case *Error:
		*err = r
	default:
		*err = fmt.Errorf("%w: %v", ErrInternal, r)
	}
}

// Panic is Solidity's Panic(uint256) with the given code.
func Panic(code uint64) *Error {
	return &Error{Name: "Panic", Args: []uint256.Int{*uint256.NewInt(code)}}
}

// The Panic codes the ported paths can raise.
const (
	PanicAssert     = 0x01
	PanicOverflow   = 0x11
	PanicDivByZero  = 0x12
	PanicArrayIndex = 0x32
)
