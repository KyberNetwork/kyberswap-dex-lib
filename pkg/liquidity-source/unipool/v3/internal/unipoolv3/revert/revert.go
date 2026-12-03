// Package revert models an EVM revert: the custom error (or panic) a call of the pair raises, and how a port
// raises and catches it.
//
// A Solidity revert unwinds the whole call: no write survives and the caller sees one error. The port does the
// same with a Go panic carrying an *Error, thrown where the contract reverts (Throw) and caught only at an exported
// API boundary (Recover), on a state the call works on alone. The math then reads line by line like the Solidity
// it ports, without an error return on each of the hundreds of checked operations.
//
// Recover turns an *Error into the call's error. Any other panic (an index out of range, a nil map) is a defect of
// the port, never a revert of the contract: Recover reports it as ErrInternal, so a caller (and a parity test) can
// tell "the pair refuses" from "the simulator broke".
package revert

import (
	"encoding/hex"
	"errors"
	"fmt"

	"github.com/holiman/uint256"
)

// Error is one revert of the pair: its error's name and selector, plus the ABI words of its arguments, if any.
type Error struct {
	// Name is the Solidity error's name, e.g. "UniPoolPairInsufficientSwapLiquidity", or "Panic".
	Name string
	// Selector is the first four bytes of the revert data.
	Selector [4]byte
	// Args are the ABI-encoded static arguments after the selector, one word each (Panic's code,
	// UniPoolPairPaused's flag); nil for an error without arguments.
	Args []uint256.Int
}

// Error implements the error interface: the name, then the arguments in decimal.
func (e *Error) Error() string {
	if len(e.Args) == 0 {
		return e.Name + "()"
	}
	s := e.Name + "("
	for i := range e.Args {
		if i > 0 {
			s += ","
		}
		s += e.Args[i].Dec()
	}
	return s + ")"
}

// Is reports whether target is a revert with the same selector, and, when target carries arguments, the same
// arguments: errors.Is(err, ErrUniPoolPairPaused) matches any pause flag, errors.Is(err, Panic(0x11)) only an
// arithmetic overflow.
func (e *Error) Is(target error) bool {
	t, ok := target.(*Error)
	if !ok || t.Selector != e.Selector {
		return false
	}
	if len(t.Args) == 0 {
		return true
	}
	if len(t.Args) != len(e.Args) {
		return false
	}
	for i := range t.Args {
		if !t.Args[i].Eq(&e.Args[i]) {
			return false
		}
	}
	return true
}

// Data is the revert data as the chain returns it: the selector, then each argument as a 32-byte word.
func (e *Error) Data() []byte {
	out := make([]byte, 4, 4+32*len(e.Args))
	copy(out, e.Selector[:])
	for i := range e.Args {
		w := e.Args[i].Bytes32()
		out = append(out, w[:]...)
	}
	return out
}

// DataHex is Data as 0x-prefixed lowercase hex, the form the chain's revert data is compared in.
func (e *Error) DataHex() string {
	return "0x" + hex.EncodeToString(e.Data())
}

// WithArgs is a copy of e carrying the given argument words.
func (e *Error) WithArgs(args ...uint256.Int) *Error {
	c := *e
	c.Args = append([]uint256.Int(nil), args...)
	return &c
}

// Throw reverts the call in progress with e. It never returns.
func Throw(e *Error) {
	panic(e)
}

// Recover is deferred by an exported entry point: it turns a Throw into *err, and any other panic into an
// ErrInternal wrapping it, so no panic ever leaves the package. Use as `defer revert.Recover(&err)`.
func Recover(err *error) {
	r := recover()
	if r == nil {
		return
	}
	if e, ok := r.(*Error); ok {
		*err = e
		return
	}
	*err = fmt.Errorf("%w: %v", ErrInternal, r)
}

// Panic is Solidity's Panic(uint256) with the given code: 0x01 assert, 0x11 arithmetic over/underflow, 0x12
// division or modulo by zero, 0x21 enum conversion, 0x32 array index out of bounds.
func Panic(code uint64) *Error {
	return &Error{Name: "Panic", Selector: [4]byte{0x4e, 0x48, 0x7b, 0x71}, Args: []uint256.Int{*uint256.NewInt(code)}}
}

// The Panic codes the ported paths can raise.
const (
	PanicAssert     = 0x01
	PanicOverflow   = 0x11
	PanicDivByZero  = 0x12
	PanicEnum       = 0x21
	PanicArrayIndex = 0x32
)

// ErrInternal marks a panic that is not a revert of the contract: a defect of the port. Never a contract outcome.
var ErrInternal = errors.New("unipoolv3: internal simulator error")
