package cloberlib

import (
	"github.com/holiman/uint256"
)

func DecodeOrderId(orderId *uint256.Int) (string, Tick) {
	bookId := new(uint256.Int).Rsh(orderId, 64)
	tickUint := new(uint256.Int).Rsh(orderId, 40).Uint64() & 0xffffff

	tick := Tick(tickUint)
	if tickUint >= 0x800000 {
		tick -= 0x1000000
	}

	return bookId.Dec(), tick
}
